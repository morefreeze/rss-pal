package api

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bytedance/rss-pal/internal/eink"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v4"
)

const einkMaxArticles = 5

type einkArticleStore interface {
	GetUnreadCount(userID int) (int, error)
	GetAll(limit, offset int, feedID *int, unreadOnly bool, savedOnly bool, userID int, tagID *int, untagged bool, sort repository.SortMode, dir repository.SortDir) ([]model.Article, error)
	GetByID(id, userID int) (*model.Article, error)
	WithCtx(c ctxkey.CtxGetter) einkArticleStore
}

type einkArticleRepoAdapter struct {
	repo *repository.ArticleRepository
}

func (a einkArticleRepoAdapter) GetUnreadCount(userID int) (int, error) {
	return a.repo.GetUnreadCount(userID)
}

func (a einkArticleRepoAdapter) GetAll(limit, offset int, feedID *int, unreadOnly bool, savedOnly bool, userID int, tagID *int, untagged bool, sort repository.SortMode, dir repository.SortDir) ([]model.Article, error) {
	return a.repo.GetAll(limit, offset, feedID, unreadOnly, savedOnly, userID, tagID, untagged, sort, dir)
}

func (a einkArticleRepoAdapter) GetByID(id, userID int) (*model.Article, error) {
	return a.repo.GetByID(id, userID)
}

func (a einkArticleRepoAdapter) WithCtx(c ctxkey.CtxGetter) einkArticleStore {
	return einkArticleRepoAdapter{repo: a.repo.WithCtx(c)}
}

// EinkHandler serves pre-rendered 1-bit monochrome e-ink bitmaps (416x240,
// 12,480 bytes) for hardware desk displays such as ESP32-C3.
type EinkHandler struct {
	articleRepo einkArticleStore
	jwtSecret   string
	renderer    *eink.Renderer
	now         func() time.Time
}

// NewEinkHandler builds an EinkHandler backed by the given article repository
// and JWT signing secret.
func NewEinkHandler(articleRepo *repository.ArticleRepository, jwtSecret string) *EinkHandler {
	return &EinkHandler{
		articleRepo: einkArticleRepoAdapter{repo: articleRepo},
		jwtSecret:   jwtSecret,
		renderer:    eink.NewRenderer(),
		now:         time.Now,
	}
}

// SetNow overrides the clock (used by deterministic unit tests).
func (h *EinkHandler) SetNow(fn func() time.Time) {
	if fn != nil {
		h.now = fn
	}
}

// ResolveOwner implements PublicTokenResolver for GET /api/eink/rss.bin.
// It accepts either:
//  1. Static personal token in query (?token=<bookmarklet_token>), OR
//  2. Standard HS256 JWT in Authorization: Bearer <jwt> (emitting X-New-Token
//     sliding renewal when <3 days remain, matching AuthMiddleware), OR
//  3. Static personal token in Authorization: Bearer <bookmarklet_token>.
//
// Missing or invalid credentials return ErrPublicTokenInvalid (-> 401).
func (h *EinkHandler) ResolveOwner(c *gin.Context, tx *sql.Tx) (int, error) {
	return h.resolveOwnerWithLookup(c, func(token string) (int, error) {
		return resolveBookmarkletTokenOwner(tx, token)
	})
}

func (h *EinkHandler) resolveOwnerWithLookup(c *gin.Context, lookupStatic func(string) (int, error)) (int, error) {
	if qToken := strings.TrimSpace(c.Query("token")); qToken != "" {
		return lookupStatic(qToken)
	}

	raw := bearerToken(c)
	if raw == "" {
		return 0, ErrPublicTokenInvalid
	}

	if uid, ok := h.resolveJWT(c, raw); ok {
		return uid, nil
	}

	return lookupStatic(raw)
}

func resolveBookmarkletTokenOwner(tx *sql.Tx, token string) (int, error) {
	var uid int
	err := tx.QueryRow(`SELECT id FROM users WHERE bookmarklet_token = $1`, token).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrPublicTokenInvalid
	}
	if err != nil {
		return 0, err
	}
	return uid, nil
}

func (h *EinkHandler) resolveJWT(c *gin.Context, tokenStr string) (int, bool) {
	if h.jwtSecret == "" {
		return 0, false
	}
	claims := &Claims{}
	token, err := jwt.ParseWithClaims(tokenStr, claims, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, jwt.ErrSignatureInvalid
		}
		return []byte(h.jwtSecret), nil
	})
	if err != nil || !token.Valid || claims.UserID <= 0 {
		return 0, false
	}

	// Sliding renewal matches AuthMiddleware so JWT-based ESP32 clients can
	// keep sessions alive without re-entering credentials.
	if claims.ExpiresAt != nil && time.Until(claims.ExpiresAt.Time) < tokenRenewBefore {
		freshClaims := Claims{
			UserID:   claims.UserID,
			Username: claims.Username,
			IsAdmin:  claims.IsAdmin,
			RegisteredClaims: jwt.RegisteredClaims{
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(tokenTTL)),
				IssuedAt:  jwt.NewNumericDate(time.Now()),
			},
		}
		if fresh, err := jwt.NewWithClaims(jwt.SigningMethodHS256, freshClaims).SignedString([]byte(h.jwtSecret)); err == nil {
			c.Writer.Header().Set(newTokenHeader, fresh)
		}
	}

	return claims.UserID, true
}

// GetRSSBitmap serves GET /api/eink/rss.bin.
// Fetches up to 5 latest unread articles (falling back to the latest 5 articles
// when the user has no unread items) and renders an exact 12,480-byte 416x240
// 1-bit monochrome bitmap (row-major, 52 bytes/row, MSB-first, 1=white, 0=black).
//
// Optional query parameters:
//   - sel: 0-indexed selected article (default 0, clamped to 0..len-1)
//   - view: "summary" renders the AI summary detail view for the selected article;
//     any other value renders the default article list view.
func (h *EinkHandler) GetRSSBitmap(c *gin.Context) {
	userID := getUserID(c)
	repo := h.articleRepo.WithCtx(c)

	unreadCount, err := repo.GetUnreadCount(userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load unread count"})
		return
	}

	articles, err := repo.GetAll(einkMaxArticles, 0, nil, true, false, userID, nil, false, repository.SortPublished, repository.SortDesc)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load articles"})
		return
	}

	showingFallback := false
	if len(articles) == 0 {
		articles, err = repo.GetAll(einkMaxArticles, 0, nil, false, false, userID, nil, false, repository.SortPublished, repository.SortDesc)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load fallback articles"})
			return
		}
		showingFallback = len(articles) > 0
	}

	rawSel := 0
	if s := strings.TrimSpace(c.Query("sel")); s != "" {
		if parsed, err := strconv.Atoi(s); err == nil {
			rawSel = parsed
		}
	}
	sel := eink.ClampSelection(rawSel, len(articles))
	view := "list"
	if strings.EqualFold(strings.TrimSpace(c.Query("view")), "summary") {
		view = "summary"
	}

	var buf []byte
	if view == "summary" {
		summaryData := eink.SummaryScreenData{
			Now:   h.now(),
			Index: sel,
			Total: len(articles),
		}
		if len(articles) > 0 {
			selected := articles[sel]
			if full, err := repo.GetByID(selected.ID, userID); err == nil && full != nil {
				selected = *full
			} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load article summary"})
				return
			}
			ts := selected.FetchedAt
			if selected.PublishedAt != nil && !selected.PublishedAt.IsZero() {
				ts = *selected.PublishedAt
			}
			summaryData.HasArticle = true
			summaryData.Title = selected.Title
			summaryData.FeedTitle = selected.FeedTitle
			summaryData.PublishedAt = ts
			summaryData.SummaryBrief = selected.SummaryBrief
			summaryData.SummaryDetailed = selected.SummaryDetailed
			summaryData.Content = selected.Content
		}
		buf = h.renderer.RenderSummaryBitmap(summaryData)
	} else {
		items := make([]eink.ArticleItem, 0, len(articles))
		for _, a := range articles {
			ts := a.FetchedAt
			if a.PublishedAt != nil && !a.PublishedAt.IsZero() {
				ts = *a.PublishedAt
			}
			items = append(items, eink.ArticleItem{
				Title:       a.Title,
				FeedTitle:   a.FeedTitle,
				PublishedAt: ts,
				IsRead:      a.IsRead,
			})
		}

		buf = h.renderer.RenderBitmap(eink.ScreenData{
			Now:             h.now(),
			UnreadCount:     unreadCount,
			Articles:        items,
			ShowingFallback: showingFallback,
			WiFiConnected:   true,
			SelectedIndex:   sel,
		})
	}

	sum := sha256.Sum256(buf)
	etag := `"` + hex.EncodeToString(sum[:12]) + `"`

	c.Header("Cache-Control", "private, no-cache")
	c.Header("ETag", etag)
	c.Header("X-Eink-Width", strconv.Itoa(eink.Width))
	c.Header("X-Eink-Height", strconv.Itoa(eink.Height))
	c.Header("X-Eink-View", view)
	c.Header("X-Eink-Selected", strconv.Itoa(sel))
	c.Header("X-Unread-Count", strconv.Itoa(unreadCount))
	if c.GetHeader("If-None-Match") == etag {
		c.Status(http.StatusNotModified)
		return
	}

	c.Header("Content-Length", strconv.Itoa(len(buf)))
	c.Data(http.StatusOK, "application/octet-stream", buf)
}
