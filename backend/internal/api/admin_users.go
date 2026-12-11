package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bytedance/rss-pal/internal/useranalytics"
	"github.com/gin-gonic/gin"
)

// AdminUsersHeadersMiddleware protects analytics responses even when JWT
// authentication aborts the request before the handler is reached.
func AdminUsersHeadersMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Header("Vary", "Authorization")
		c.Next()
	}
}

type AdminUsersHandler struct {
	db      *sql.DB
	service *useranalytics.Service
}

func NewAdminUsersHandler(db *sql.DB, s *useranalytics.Service) *AdminUsersHandler {
	return &AdminUsersHandler{db: db, service: s}
}
func (h *AdminUsersHandler) requireAdmin(c *gin.Context) bool {
	c.Header("Cache-Control", "no-store")
	c.Header("Vary", "Authorization")
	uid := getUserID(c)
	if uid <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return false
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
	defer cancel()
	var admin bool
	err := h.db.QueryRowContext(ctx, `SELECT COALESCE(is_admin, false) FROM users WHERE id = $1`, uid).Scan(&admin)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !admin {
		c.JSON(http.StatusForbidden, gin.H{"error": "admin only"})
		return false
	}
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "用户数据暂时不可用"})
		return false
	}
	return true
}
func excludeAdmins(c *gin.Context) (bool, bool) {
	value := c.Query("exclude_admins")
	switch value {
	case "", "false":
		return false, true
	case "true":
		return true, true
	default:
		c.JSON(400, gin.H{"error": "exclude_admins must be true or false"})
		return false, false
	}
}
func (h *AdminUsersHandler) queryError(c *gin.Context, err error) {
	message := "用户数据暂时不可用"
	if errors.Is(err, useranalytics.ErrBusy) {
		message = "用户数据查询繁忙，请稍后重试"
	}
	c.JSON(503, gin.H{"error": message})
}
func (h *AdminUsersHandler) Overview(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	days := 30
	switch c.Query("days") {
	case "", "30":
	case "7":
		days = 7
	case "90":
		days = 90
	default:
		c.JSON(400, gin.H{"error": "days must be 7, 30, or 90"})
		return
	}
	exclude, ok := excludeAdmins(c)
	if !ok {
		return
	}
	out, err := h.service.Overview(c.Request.Context(), days, exclude)
	if err != nil {
		h.queryError(c, err)
		return
	}
	c.JSON(200, out)
}
func validUserSearch(q string) bool {
	if !utf8.ValidString(q) || utf8.RuneCountInString(strings.TrimSpace(q)) > 64 {
		return false
	}
	for _, r := range q {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
func userListParams(c *gin.Context) (useranalytics.ListParams, bool) {
	p := useranalytics.ListParams{Q: strings.TrimSpace(c.Query("q")), Segment: c.Query("segment"), Sort: c.Query("sort"), Limit: 20}
	if !validUserSearch(c.Query("q")) {
		c.JSON(400, gin.H{"error": "invalid search query"})
		return p, false
	}
	var ok bool
	p.ExcludeAdmins, ok = excludeAdmins(c)
	if !ok {
		return p, false
	}
	switch p.Segment {
	case "":
		p.Segment = "all"
	case "all", "active_7d", "inactive_30d", "subscribed", "no_feeds":
	default:
		c.JSON(400, gin.H{"error": "invalid segment"})
		return p, false
	}
	switch p.Sort {
	case "":
		p.Sort = "created_desc"
	case "created_desc", "last_active_desc", "feeds_desc":
	default:
		c.JSON(400, gin.H{"error": "invalid sort"})
		return p, false
	}
	for _, entry := range []struct {
		name     string
		target   *int
		min, max int
		message  string
	}{{"limit", &p.Limit, 1, 50, "limit must be 1..50"}, {"offset", &p.Offset, 0, 100000, "offset must be 0..100000"}} {
		if raw := c.Query(entry.name); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < entry.min || n > entry.max {
				c.JSON(400, gin.H{"error": entry.message})
				return p, false
			}
			*entry.target = n
		}
	}
	return p, true
}
func (h *AdminUsersHandler) List(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	params, ok := userListParams(c)
	if !ok {
		return
	}
	out, err := h.service.List(c.Request.Context(), params)
	if err != nil {
		h.queryError(c, err)
		return
	}
	c.JSON(200, out)
}
