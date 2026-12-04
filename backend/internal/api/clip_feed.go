package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/rss"
	"github.com/gin-gonic/gin"
)

type clipFeedCacheEntry struct {
	suggestion *rss.ClipFeedSuggestion
	expires    time.Time
}
type ClipFeedHandler struct {
	articles   *repository.ArticleRepository
	feeds      *repository.FeedRepository
	discover   func(context.Context, string) (*rss.ClipFeedSuggestion, error)
	rsshubBase string
	mu         sync.Mutex
	cache      map[string]clipFeedCacheEntry
	pending    map[string]chan struct{}
	slots      chan struct{}
}

func NewClipFeedHandler(articles *repository.ArticleRepository, feeds *repository.FeedRepository, rsshubBase string) *ClipFeedHandler {
	return &ClipFeedHandler{articles: articles, feeds: feeds, discover: rss.NewPublicFetcher(rsshubBase).DiscoverClipFeed, rsshubBase: rsshubBase, cache: make(map[string]clipFeedCacheEntry), pending: make(map[string]chan struct{}), slots: make(chan struct{}, 4)}
}
func (h *ClipFeedHandler) cached(ctx context.Context, key, raw string) (*rss.ClipFeedSuggestion, error) {
	h.mu.Lock()
	if entry, ok := h.cache[key]; ok && time.Now().Before(entry.expires) {
		h.mu.Unlock()
		return entry.suggestion, nil
	}
	if done, ok := h.pending[key]; ok {
		h.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-done:
			return h.cached(ctx, key, raw)
		}
	}
	select {
	case h.slots <- struct{}{}:
	default:
		h.mu.Unlock()
		return nil, fmt.Errorf("discovery capacity reached")
	}
	done := make(chan struct{})
	h.pending[key] = done
	h.mu.Unlock()
	result, err := h.discover(ctx, raw)
	h.mu.Lock()
	if err == nil && ctx.Err() == nil {
		if len(h.cache) >= 512 {
			for k := range h.cache {
				delete(h.cache, k)
				break
			}
		}
		ttl := 30 * time.Minute
		if result == nil {
			ttl = 5 * time.Minute
		}
		h.cache[key] = clipFeedCacheEntry{result, time.Now().Add(ttl)}
	}
	delete(h.pending, key)
	close(done)
	h.mu.Unlock()
	<-h.slots
	return result, err
}
func (h *ClipFeedHandler) Get(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	user := getUserID(c)
	// Explicit owner check in the repository remains mandatory before any cache
	// lookup or external request, even for admin/bypass-RLS database connections.
	article, kind, err := h.articles.WithCtx(c).GetByIDWithFeedType(id, user)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "article not found"})
		return
	}
	if kind != "clip" || article.Kind == "pdf" {
		c.JSON(http.StatusOK, gin.H{"suggestion": nil})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
	defer cancel()
	suggestion, err := h.cached(ctx, fmt.Sprintf("%d:%d:%s", user, id, article.URL), article.URL)
	if err != nil || suggestion == nil {
		c.JSON(http.StatusOK, gin.H{"suggestion": nil})
		return
	}
	feeds, err := h.feeds.WithCtx(c).GetVisibleByUser(user)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not check subscriptions"})
		return
	}
	identity := clipSubscriptionIdentity(suggestion.URL, h.rsshubBase)
	for _, feed := range feeds {
		// Shared feeds visible to administrators do not mean this user subscribed.
		if feed.OwnerID == nil || *feed.OwnerID != user {
			continue
		}
		if clipSubscriptionIdentity(feed.URL, h.rsshubBase) == identity {
			c.JSON(http.StatusOK, gin.H{"suggestion": nil})
			return
		}
		if feed.FeedType == "twitter:user" && feed.ProviderSourceID != nil && strings.HasPrefix(suggestion.Scope, "Twitter / X · @") && strings.EqualFold(strings.TrimPrefix(*feed.ProviderSourceID, "@"), strings.TrimPrefix(suggestion.Scope, "Twitter / X · @")) {
			c.JSON(http.StatusOK, gin.H{"suggestion": nil})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"suggestion": suggestion})
}

// Feed redirects commonly only add a terminal slash. Preserve meaningful path
// and query values while normalizing equivalent URL spellings for deduplication.
func clipSubscriptionIdentity(raw, rsshubBase string) string {
	raw = rss.CanonicalFeedURL(rss.ResolveFeedURL(raw, rsshubBase))
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Host = strings.ToLower(u.Host)
	u.Scheme = strings.ToLower(u.Scheme)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	u.Fragment = ""
	u.RawQuery = u.Query().Encode()
	return u.String()
}
