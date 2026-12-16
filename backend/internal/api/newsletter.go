package api

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	n "github.com/bytedance/rss-pal/internal/newsletter"
	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
)

type NewsletterHandler struct {
	s      n.Store
	g      n.Generator
	origin string
}

func NewNewsletterHandler(db *sql.DB, g n.Generator, origin string) *NewsletterHandler {
	if !n.Valid(origin) {
		origin = shareMainOrigin
	}
	return &NewsletterHandler{n.Store{DB: db}, g, origin}
}

func (h *NewsletterHandler) RequireAdmin(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	uid := getUserID(c)
	if uid <= 0 {
		c.AbortWithStatusJSON(401, gin.H{"error": "请先登录"})
		return
	}
	var ok bool
	e := h.s.DB.QueryRowContext(c.Request.Context(), "select is_admin from users where id=$1", uid).Scan(&ok)
	if e != nil && e != sql.ErrNoRows {
		c.AbortWithStatusJSON(503, gin.H{"error": "无法确认管理员权限"})
		return
	}
	if !ok {
		c.AbortWithStatusJSON(403, gin.H{"error": "仅管理员可访问"})
		return
	}
	c.Next()
}

type newsFunc func(*gin.Context) (any, error)

func news(code int, f newsFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20)
		v, e := f(c)
		if e == nil {
			if v != nil {
				c.JSON(code, v)
			}
			return
		}
		var p *pq.Error
		switch {
		case errors.Is(e, sql.ErrNoRows):
			c.JSON(404, gin.H{"error": "未找到记录"})
		case errors.Is(e, n.Invalid) || errors.As(e, &p) && (p.Code.Class() == "23" || p.Code.Class() == "22"):
			c.JSON(400, gin.H{"error": n.Invalid.Error()})
		default:
			c.JSON(500, gin.H{"error": "周刊服务暂不可用"})
		}
	}
}

func (h *NewsletterHandler) Admin(a *gin.RouterGroup) {
	a.GET("/candidates", news(200, h.candidates))
	a.POST("/candidates/ai-score", news(200, h.candidates))
	a.PATCH("/candidates/state", news(200, h.state))
	a.POST("/candidates/manual", news(200, h.state))
	a.GET("/subscribers", news(200, h.subscribers))
	a.GET("/issues", news(200, h.issues("list")))
	a.POST("/issues", news(201, h.issues("create")))
	b := a.Group("/issues/:id")
	b.GET("", news(200, h.issues("get")))
	b.PUT("", news(200, h.issues("update")))
	b.DELETE("", news(200, h.issues("delete")))
	for _, action := range []string{"publish", "unpublish", "generate-editorial"} {
		b.POST("/"+action, news(200, h.issues(action)))
	}
	b.GET("/export", news(200, h.issues("export")))
	b.POST("/items/reorder", news(200, h.issues("reorder")))
	b.POST("/items", news(201, h.item))
	b.PUT("/items/:item_id", news(200, h.item))
	b.DELETE("/items/:item_id", news(200, h.item))
}

func (h *NewsletterHandler) Public(r *gin.Engine) {
	p := r.Group("/api/public/newsletter", NewShareRateLimiter(120, time.Minute, 4096, time.Now))
	p.GET("/issues", news(200, h.public))
	p.GET("/issues/:slug", news(200, h.public))
	p.GET("/rss.xml", news(200, func(c *gin.Context) (any, error) {
		b, e := h.s.RSS(c.Request.Context(), h.origin)
		if e == nil {
			c.Data(200, "application/rss+xml; charset=utf-8", b)
		}
		return nil, e
	}))
	p.POST("/subscribe", NewShareRateLimiter(10, time.Minute, 4096, time.Now), news(200, func(c *gin.Context) (any, error) {
		var x struct{ Email, Source string }
		if c.ShouldBindJSON(&x) != nil {
			return nil, n.Invalid
		}
		return gin.H{"ok": true, "message": "订阅成功，新一期周刊发布时我们会通知你。"}, h.s.Subscribe(c.Request.Context(), x.Email, x.Source)
	}))
	p.GET("/unsubscribe", news(200, func(c *gin.Context) (any, error) {
		c.Header("Cache-Control", "no-store")
		return gin.H{"ok": true, "message": "已取消订阅"}, h.s.Unsubscribe(c.Request.Context(), c.Query("token"))
	}))
}

func (h *NewsletterHandler) public(c *gin.Context) (any, error) {
	ctx := c.Request.Context()
	list, e := h.s.List(ctx, true)
	if e != nil {
		return nil, e
	}
	slug := c.Param("slug")
	if slug == "" {
		var count int
		e = h.s.DB.QueryRowContext(ctx, "select count(*) from newsletter_subscribers where status='active'").Scan(&count)
		return gin.H{"issues": list, "subscriber_count": count}, e
	}
	prev, next := "", ""
	for j, x := range list {
		if x.Slug == slug {
			if j > 0 {
				next = list[j-1].Slug
			}
			if j+1 < len(list) {
				prev = list[j+1].Slug
			}
			break
		}
	}
	i, e := h.s.Get(ctx, 0, slug)
	return gin.H{"issue": i, "prev_slug": prev, "next_slug": next}, e
}

func (h *NewsletterHandler) issues(action string) newsFunc {
	return func(c *gin.Context) (any, error) {
		ctx := c.Request.Context()
		uid := getUserID(c)
		if action == "list" {
			v, e := h.s.List(ctx, false)
			return gin.H{"issues": v}, e
		}
		var x n.Issue
		if action == "create" || action == "update" || action == "reorder" {
			if c.ShouldBindJSON(&x) != nil {
				return nil, n.Invalid
			}
		}
		id, _ := strconv.Atoi(c.Param("id"))
		var e error
		switch action {
		case "create":
			id, e = h.s.Create(ctx, x, uid)
		case "get", "export", "generate-editorial":
		default:
			e = h.s.Change(ctx, id, uid, action, x, x.Items)
			if action == "delete" {
				return gin.H{"deleted": true}, e
			}
		}
		if e != nil {
			return nil, e
		}
		i, e := h.s.Get(ctx, id, "")
		if e != nil {
			return nil, e
		}
		switch action {
		case "export":
			return n.Export(i, c.Query("format"))
		case "generate-editorial":
			if h.g == nil {
				c.JSON(503, gin.H{"error": "平台 AI 未配置"})
				return nil, nil
			}
			v, e := n.Editorial(ctx, h.g, i)
			if e != nil {
				c.JSON(502, gin.H{"error": e.Error()})
				return nil, nil
			}
			return v, nil
		}
		return gin.H{"issue": i}, nil
	}
}

func (h *NewsletterHandler) item(c *gin.Context) (any, error) {
	id, _ := strconv.Atoi(c.Param("id"))
	itemID, _ := strconv.Atoi(c.Param("item_id"))
	remove := c.Request.Method == "DELETE"
	if c.Request.Method != "POST" && itemID <= 0 {
		return nil, n.Invalid
	}
	var t n.Item
	if !remove && c.ShouldBindJSON(&t) != nil {
		return nil, n.Invalid
	}
	tx, e := h.s.DB.BeginTx(c.Request.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	t, e = n.SaveItem(tx, id, itemID, t, remove)
	if e != nil {
		return nil, e
	}
	if remove {
		return gin.H{"deleted": true}, tx.Commit()
	}
	return gin.H{"item": t}, tx.Commit()
}

func (h *NewsletterHandler) state(c *gin.Context) (any, error) {
	manual := c.Request.Method == "POST"
	var x n.Candidate
	var t n.Item
	if manual {
		if c.ShouldBindJSON(&t) != nil || n.Metadata(c.Request.Context(), &t) != nil {
			return nil, n.Invalid
		}
		t.SourceOrigin = "manual"
		x = n.Candidate{URL: t.URL, Title: t.Title, SourceName: t.SourceName, Summary: t.Summary, ManualNote: t.Summary, SourceOrigin: "manual", Status: "shortlisted", Category: t.SectionKey, InIssue: t.IssueID > 0}
	} else if c.ShouldBindJSON(&x) != nil {
		return nil, n.Invalid
	}
	tx, e := h.s.DB.BeginTx(c.Request.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var item *n.Item
	if manual && t.IssueID > 0 {
		t, e = n.SaveItem(tx, t.IssueID, 0, t, false)
		if e != nil {
			return nil, e
		}
		item = &t
	}
	x, e = n.SetState(tx, x, getUserID(c))
	if e != nil {
		return nil, e
	}
	if manual {
		return gin.H{"candidate": x, "item": item}, tx.Commit()
	}
	return gin.H{"state": x}, tx.Commit()
}

func (h *NewsletterHandler) candidates(c *gin.Context) (any, error) {
	var x struct {
		Days   int      `form:"days" json:"days"`
		Start  string   `form:"period_start" json:"period_start"`
		End    string   `form:"period_end" json:"period_end"`
		Issue  int      `form:"issue_id"`
		Limit  int      `form:"limit" json:"limit"`
		Offset int      `form:"offset"`
		URLs   []string `json:"urls"`
	}
	batch := c.Request.Method == "POST"
	if batch && c.ShouldBindJSON(&x) != nil || !batch && c.ShouldBindQuery(&x) != nil {
		return nil, n.Invalid
	}
	if x.Days == 0 {
		x.Days = 7
	}
	if x.Days < 1 || x.Days > 90 || x.Offset < 0 || x.Limit < 0 || len(x.URLs) > 15 {
		return nil, n.Invalid
	}
	end := time.Now()
	var e error
	if x.End != "" {
		end, e = time.Parse(time.RFC3339, x.End)
		if e != nil {
			return nil, n.Invalid
		}
	}
	start := end.AddDate(0, 0, -x.Days)
	if x.Start != "" {
		start, e = time.Parse(time.RFC3339, x.Start)
		if e != nil || !start.Before(end) {
			return nil, n.Invalid
		}
	}
	pool, e := h.s.Pool(c.Request.Context(), start, end, x.Issue)
	if e != nil {
		return nil, e
	}
	if batch {
		if h.g == nil {
			c.JSON(503, gin.H{"error": "平台 AI 未配置"})
			return nil, nil
		}
		return h.s.Batch(c.Request.Context(), h.g, pool, x.URLs, x.Limit, getUserID(c)), nil
	}
	out, stats := n.Filter(pool, c.Request.URL.Query())
	if x.Limit == 0 {
		x.Limit = 50
	}
	lo := min(x.Offset, len(out))
	return gin.H{"candidates": out[lo:min(len(out), lo+min(200, x.Limit))], "total": len(out), "stats": stats, "period_start": start, "period_end": end}, nil
}

func csvSafe(v string) string {
	trimmed := strings.TrimSpace(v)
	if strings.HasPrefix(v, "\t") || strings.HasPrefix(v, "\r") || strings.HasPrefix(v, "\n") || len(trimmed) > 0 && strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return "'" + v
	}
	return v
}

func (h *NewsletterHandler) subscribers(c *gin.Context) (any, error) {
	rows, active, total, e := h.s.Subscribers(c.Request.Context(), c.DefaultQuery("status", "active"))
	if e != nil {
		return nil, e
	}
	if c.Query("format") != "csv" {
		return gin.H{"active_count": active, "total_count": total, "subscribers": rows}, nil
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if e = w.Write([]string{"email", "source", "status", "subscribed_at", "unsubscribed_at"}); e != nil {
		return nil, e
	}
	for _, x := range rows {
		end := ""
		if x.Unsubscribed != nil {
			end = x.Unsubscribed.Format(time.RFC3339)
		}
		if e = w.Write([]string{csvSafe(x.Email), csvSafe(x.Source), x.Status, x.Subscribed.Format(time.RFC3339), end}); e != nil {
			return nil, e
		}
	}
	w.Flush()
	if e = w.Error(); e != nil {
		return nil, e
	}
	c.Header("Content-Disposition", "attachment; filename=subscribers.csv")
	c.Data(200, "text/csv; charset=utf-8", buf.Bytes())
	return nil, nil
}
