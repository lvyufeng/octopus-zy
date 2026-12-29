package handlers

import (
	"net/http"

	"github.com/bestruirui/octopus/internal/concurrency"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/relay"
	"github.com/bestruirui/octopus/internal/server/resp"
	"github.com/gin-gonic/gin"
)

// getStatsConcurrency 返回用户 API Key 与渠道的实时并发观测值。
// 请求层限额和渠道排队为实时数据，峰值和拦截按小时汇总。
// 响应不含 API Key 原值或渠道敏感配置, hours 与路由统计接口共用校验。
func getStatsConcurrency(c *gin.Context) {
	hours, ok := parseStatsHours(c)
	if !ok {
		return
	}

	metrics, err := concurrency.Report(hours)
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, "failed to load concurrency stats")
		return
	}
	apiKeys, err := op.APIKeyList(c.Request.Context())
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, "failed to load concurrency stats")
		return
	}

	// 响应结构内联定义，避免与其他 handler 的包级类型重名。
	type statsConcurrencyKey struct {
		ID       int    `json:"id"`
		Name     string `json:"name"`
		Enabled  bool   `json:"enabled"`
		Limit    int    `json:"limit"`
		Active   int    `json:"active"`
		Peak     int    `json:"peak"`
		Rejected int64  `json:"rejected"`
	}
	type statsConcurrencyChannel struct {
		ID      int    `json:"id"`
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
		Limit   int    `json:"limit"`
		Active  int    `json:"active"`
		Queued  int    `json:"queued"`
	}
	type statsConcurrencyResponse struct {
		Keys     []statsConcurrencyKey     `json:"keys"`
		Channels []statsConcurrencyChannel `json:"channels"`
	}

	// 配置且未被使用的 Key 也展示，缺省指标为零。
	keys := make([]statsConcurrencyKey, 0, len(apiKeys))
	for _, apiKey := range apiKeys {
		metric := metrics[apiKey.ID]
		keys = append(keys, statsConcurrencyKey{
			ID:       apiKey.ID,
			Name:     apiKey.Name,
			Enabled:  apiKey.Enabled,
			Limit:    apiKey.MaxConcurrency,
			Active:   metric.Active,
			Peak:     metric.Peak,
			Rejected: metric.Rejected,
		})
	}

	// 渠道摘要只来自缓存的轻量字段, 实时占用与排队数来自路由锁内复制的快照。
	loads := relay.ChannelConcurrencySnapshot()
	channelSummaries := op.ChannelConcurrencyList()
	channels := make([]statsConcurrencyChannel, 0, len(channelSummaries))
	for _, channel := range channelSummaries {
		load := loads[channel.ID]
		channels = append(channels, statsConcurrencyChannel{
			ID:      channel.ID,
			Name:    channel.Name,
			Enabled: channel.Enabled,
			Limit:   channel.Limit,
			Active:  load.Active,
			Queued:  load.Queued,
		})
	}

	resp.Success(c, statsConcurrencyResponse{
		Keys:     keys,
		Channels: channels,
	})
}
