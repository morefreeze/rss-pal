package api

import (
	"net/http"
	"strings"

	"github.com/bytedance/rss-pal/internal/zaiquota"
	"github.com/gin-gonic/gin"
)

type AdminZAIQuotaHandler struct {
	service *zaiquota.Service
}

func NewAdminZAIQuotaHandler(service *zaiquota.Service) *AdminZAIQuotaHandler {
	return &AdminZAIQuotaHandler{service: service}
}

func (h *AdminZAIQuotaHandler) Get(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h == nil || h.service == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Z.AI 配额服务未初始化"})
		return
	}
	q := strings.ToLower(strings.TrimSpace(c.Query("refresh")))
	forceRefresh := q == "1" || q == "true"

	snap, err := h.service.GetQuota(c.Request.Context(), forceRefresh)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "暂时无法获取 Z.AI 配额信息，请稍后重试"})
		return
	}
	c.JSON(http.StatusOK, snap)
}
