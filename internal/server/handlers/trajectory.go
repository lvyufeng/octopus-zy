package handlers

import (
	"net/http"

	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/server/middleware"
	"github.com/bestruirui/octopus/internal/server/resp"
	"github.com/bestruirui/octopus/internal/server/router"
	"github.com/bestruirui/octopus/internal/utils/log"
	"github.com/gin-gonic/gin"
)

func init() {
	router.NewGroupRouter("/api/v1/trajectory").
		Use(middleware.Auth()).
		AddRoute(
			router.NewRoute("/days", http.MethodGet).
				Handle(listTrajectoryDays),
		).
		AddRoute(
			router.NewRoute("/download", http.MethodGet).
				Handle(downloadTrajectoryDay),
		).
		AddRoute(
			router.NewRoute("/archive", http.MethodPost).
				Handle(archiveTrajectoryNow),
		).
		AddRoute(
			router.NewRoute("/clear", http.MethodDelete).
				Handle(clearTrajectory),
		)
}

// listTrajectoryDays 返回可下载的天，最新在前。
// 已归档的天和今天仍在写入的散文件合并在同一个列表里。
func listTrajectoryDays(c *gin.Context) {
	days, err := op.TrajectoryDays()
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp.Success(c, days)
}

// downloadTrajectoryDay 按日期下载某一天的全部轨迹。
//
// 日期由 StreamDay 严格校验成 YYYY-MM-DD 后才参与路径拼接，
// 因此无法用请求参数构造出归档目录以外的读取。
//
// 边打包边流式输出，不落临时文件；一旦开始写 body 就没法再改成错误响应，
// 中途出错只能记日志并截断连接，客户端会看到不完整的 gzip 而不是一个假装成功的空包。
func downloadTrajectoryDay(c *gin.Context) {
	date := c.Query("date")
	if date == "" {
		resp.Error(c, http.StatusBadRequest, "missing date")
		return
	}

	// 先确认这一天确实有数据，好在开始写 body 之前把 404 说清楚。
	days, err := op.TrajectoryDays()
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	found := false
	for _, day := range days {
		if day.Date == date {
			found = true
			break
		}
	}
	if !found {
		resp.Error(c, http.StatusNotFound, "no trajectories for "+date)
		return
	}

	c.Header("Content-Type", "application/gzip")
	c.Header("Content-Disposition", `attachment; filename="`+date+`.tar.gz"`)
	c.Status(http.StatusOK)

	if _, err := op.TrajectoryStreamDay(date, c.Writer); err != nil {
		log.Warnf("failed to stream trajectories for %s: %v", date, err)
	}
}

func archiveTrajectoryNow(c *gin.Context) {
	result, err := op.TrajectoryArchiveNow()
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp.Success(c, result)
}

func clearTrajectory(c *gin.Context) {
	if err := op.TrajectoryClear(); err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp.Success(c, nil)
}
