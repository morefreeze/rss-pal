package api

import (
	"context"
	"database/sql"
	"github.com/bytedance/rss-pal/internal/opsmonitor"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/gin-gonic/gin"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type AdminMonitoringHandler struct {
	db      *sql.DB
	service *opsmonitor.Service
}

func NewAdminMonitoringHandler(db *sql.DB, s *opsmonitor.Service) *AdminMonitoringHandler {
	return &AdminMonitoringHandler{db, s}
}

func (h *AdminMonitoringHandler) requireAdmin(c *gin.Context) bool {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
	defer cancel()
	var admin bool
	err := h.db.QueryRowContext(ctx, `SELECT is_admin FROM users WHERE id=$1`, getUserID(c)).Scan(&admin)
	if err == sql.ErrNoRows || err == nil && !admin {
		c.JSON(http.StatusForbidden, gin.H{"error": "admin only"})
		return false
	}
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "运行监控暂时不可用"})
		return false
	}
	return true
}

func (h *AdminMonitoringHandler) Get(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !h.requireAdmin(c) {
		return
	}
	hours, err := strconv.Atoi(c.DefaultQuery("hours", "24"))
	if err != nil || !opsmonitor.ValidWindow(hours) {
		c.JSON(400, gin.H{"error": "hours must be 1, 3, 6, 24 or 168"})
		return
	}
	before, err := strconv.ParseInt(c.DefaultQuery("before_id", "0"), 10, 64)
	if err != nil || before < 0 {
		c.JSON(400, gin.H{"error": "invalid before_id"})
		return
	}
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if err != nil || limit < 1 || limit > 50 {
		c.JSON(400, gin.H{"error": "limit must be 1..50"})
		return
	}
	r, err := h.service.Snapshot(c.Request.Context(), hours, before, limit)
	if err != nil {
		c.JSON(503, gin.H{"error": "运行监控暂时不可用"})
		return
	}
	c.JSON(200, r)
}

func (h *AdminMonitoringHandler) ResetAIRetries(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !h.requireAdmin(c) {
		return
	}
	var req struct {
		Task      string `json:"task"`
		ArticleID int    `json:"article_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	task := strings.TrimSpace(req.Task)
	if task != "classification" && task != "summary" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "task must be classification or summary"})
		return
	}
	if req.ArticleID < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid article_id"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	repo := repository.NewArticleRepository(h.db)
	repo.SetSummaryJobDB(h.db)
	var (
		resetCount int64
		err        error
	)
	switch task {
	case "classification":
		if req.ArticleID > 0 {
			resetCount, err = repo.ResetClassificationRetriesCount(ctx, req.ArticleID)
		} else {
			resetCount, err = repo.ResetTerminalClassificationRetries(ctx)
		}
	case "summary":
		if req.ArticleID > 0 {
			resetCount, err = repo.ResetSummaryRetries(ctx, req.ArticleID)
		} else {
			resetCount, err = repo.ResetTerminalSummaryRetries(ctx)
		}
	}
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "重置重试失败，请稍后重试"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"task":        task,
		"reset_count": resetCount,
	})
}
