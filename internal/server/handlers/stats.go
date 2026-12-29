package handlers

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/relay"
	"github.com/bestruirui/octopus/internal/server/middleware"
	"github.com/bestruirui/octopus/internal/server/resp"
	"github.com/bestruirui/octopus/internal/server/router"
	"github.com/gin-gonic/gin"
)

var activityMaxRequestCount int64     // 最近 54 周每日请求量的最大值。
var activityMaxCalculatedAt time.Time // 最大值上次计算时间。
var activityMaxMu sync.Mutex          // 保护最大值及计算时间的并发更新。

type statsDailyResponse struct {
	MaxRequestCount int64              `json:"max_request_count"` // 最近 54 周每日请求量的最大值。
	Items           []model.StatsDaily `json:"items"`             // 每日原始统计数据。
}

func init() {
	router.NewGroupRouter("/api/v1/stats").
		Use(middleware.Auth()).
		AddRoute(
			router.NewRoute("/daily", http.MethodGet).
				Handle(getStatsDaily),
		).
		AddRoute(
			router.NewRoute("/hourly", http.MethodGet).
				Handle(getStatsHourly),
		).
		AddRoute(
			router.NewRoute("/total", http.MethodGet).
				Handle(getStatsTotal),
		).
		AddRoute(
			router.NewRoute("/apikey", http.MethodGet).
				Handle(getStatsAPIKey),
		).
		AddRoute(
			router.NewRoute("/routing", http.MethodGet).
				Handle(getStatsRouting),
		).
		AddRoute(
			router.NewRoute("/concurrency", http.MethodGet).
				Handle(getStatsConcurrency),
		)
}

func getStatsDaily(c *gin.Context) {
	now := time.Now()
	since := now.AddDate(0, 0, -(int(now.Weekday()) + 53*7)).Format("20060102")
	statsDaily, err := op.StatsGetDaily(c.Request.Context(), since)
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	activityMaxMu.Lock()
	if activityMaxCalculatedAt.IsZero() || now.Sub(activityMaxCalculatedAt) >= 24*time.Hour {
		maxRequestCount := int64(0)
		for _, daily := range statsDaily {
			requestCount := daily.RequestSuccess + daily.RequestFailed
			if requestCount > maxRequestCount {
				maxRequestCount = requestCount
			}
		}
		activityMaxRequestCount = maxRequestCount
		activityMaxCalculatedAt = now
	}
	maxRequestCount := activityMaxRequestCount
	activityMaxMu.Unlock()

	resp.Success(c, statsDailyResponse{
		MaxRequestCount: maxRequestCount,
		Items:           statsDaily,
	})
}

func getStatsHourly(c *gin.Context) {
	resp.Success(c, op.StatsHourlyGet())
}

func getStatsTotal(c *gin.Context) {
	resp.Success(c, op.StatsTotalGet())
}

func getStatsAPIKey(c *gin.Context) {
	resp.Success(c, op.StatsAPIKeyList())
}

const (
	statsDefaultHours = 24  // 统计接口 hours 缺省值。
	statsMaxHours     = 720 // 统计接口 hours 最大值。
)

// parseStatsHours 解析统计接口共用的 hours 查询参数，缺省 24，仅接受 1..720。
// 参数非法时写入固定的 400 错误并返回 false，不回显参数内容。
func parseStatsHours(c *gin.Context) (int, bool) {
	hours := statsDefaultHours
	if raw, ok := c.GetQuery("hours"); ok {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > statsMaxHours {
			resp.Error(c, http.StatusBadRequest, "hours must be an integer between 1 and 720")
			return 0, false
		}
		hours = parsed
	}
	return hours, true
}

// getStatsRouting 返回最近 hours 个小时桶的路由聚合计数与渠道 Key 健康状态。
// hours 默认 24，仅接受 1..720；错误响应只返回固定文案，不回显参数或上游错误。
func getStatsRouting(c *gin.Context) {
	hours, ok := parseStatsHours(c)
	if !ok {
		return
	}

	rows, err := relay.RoutingReport(hours)
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, "failed to load routing stats")
		return
	}
	if rows == nil {
		rows = []model.RoutingStat{}
	}

	// 响应结构内联定义，避免与其他 handler 的包级类型重名。
	type statsRoutingResponse struct {
		Rows     []model.RoutingStat `json:"rows"`
		Health   []relay.KeyHealth   `json:"health"`
		Models   map[int]string      `json:"models"`
		Channels map[int]string      `json:"channels"`
	}
	models, channels := map[int]string{}, map[int]string{}
	for _, g := range op.ChannelGrantCandidates() {
		if grant, err := op.ChannelGrantGet(g.ID); err == nil {
			models[grant.ChannelModelID] = g.ModelName
			channels[g.ChannelID] = g.ChannelName
		}
	}
	resp.Success(c, statsRoutingResponse{
		Models: models, Channels: channels,
		Rows:   rows,
		Health: relay.RoutingHealth(),
	})
}
