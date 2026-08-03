package handlers

import (
	"net/http"
	"path/filepath"

	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/server/middleware"
	"github.com/bestruirui/octopus/internal/server/resp"
	"github.com/bestruirui/octopus/internal/server/router"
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
