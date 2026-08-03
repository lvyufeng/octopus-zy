package handlers

import (
	"net/http"
	"path/filepath"
	"time"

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
			router.NewRoute("/list", http.MethodGet).
				Handle(listTrajectoryArchives),
		).
		AddRoute(
			router.NewRoute("/download", http.MethodGet).
				Handle(downloadTrajectoryArchive),
		).
		AddRoute(
			router.NewRoute("/sessions", http.MethodGet).
				Handle(trajectorySessions),
		).
		AddRoute(
			router.NewRoute("/download-current", http.MethodGet).
				Handle(downloadCurrentSessions),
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

func listTrajectoryArchives(c *gin.Context) {
	archives, err := op.TrajectoryList()
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp.Success(c, archives)
}

func downloadTrajectoryArchive(c *gin.Context) {
	name := c.Query("name")
	if name == "" {
		resp.Error(c, http.StatusBadRequest, "missing archive name")
		return
	}

	// ResolveArchive 只接受归档目录里真实存在的条目名，构造任意路径不会通过。
	path, err := op.TrajectoryResolve(name)
	if err != nil {
		resp.Error(c, http.StatusNotFound, err.Error())
		return
	}

	c.Header("Content-Type", "application/gzip")
	c.Header("Content-Disposition", `attachment; filename="`+filepath.Base(path)+`"`)
	c.File(path)
}

func trajectorySessions(c *gin.Context) {
	info, err := op.TrajectorySessions()
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp.Success(c, info)
}

// downloadCurrentSessions 直接下载当天仍在写入的会话，无需等到隔日打包。
//
// 边打包边流式输出，不落临时文件；因此一旦开始写 body 就无法再改成错误响应，
// 中途出错只能记日志并截断连接（客户端会看到不完整的 gzip 而不是一个假装成功的空包）。
func downloadCurrentSessions(c *gin.Context) {
	info, err := op.TrajectorySessions()
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if info.Count == 0 {
		resp.Error(c, http.StatusNotFound, "no active session files")
		return
	}

	name := "trajectories-current-" + time.Now().Format("20060102-150405") + ".tar.gz"
	c.Header("Content-Type", "application/gzip")
	c.Header("Content-Disposition", `attachment; filename="`+name+`"`)
	c.Status(http.StatusOK)

	if _, err := op.TrajectoryStreamSessions(c.Writer); err != nil {
		log.Warnf("failed to stream current trajectories: %v", err)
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
