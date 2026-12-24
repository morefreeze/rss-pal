package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/taskbudget"
	"github.com/gin-gonic/gin"
)

// TOC derivation runs one small-model call on the read path, so it is bounded
// well below the interactive request ceiling: a slow provider must degrade to
// "no TOC yet" instead of pinning the request.
const (
	tocGenerationTimeout = 45 * time.Second
	tocWriteTimeout      = 10 * time.Second
)

// tocResponse is the wire shape for both fresh and cached derivations. `state`
// is "ready" | "none" | "pending". Only "ready" carries entries; "ready" and
// "none" are terminal, so the reader can stop asking.
type tocResponse struct {
	Entries []model.ArticleTOCEntry `json:"entries,omitempty"`
	State   string                  `json:"state"`
	Reason  string                  `json:"reason,omitempty"`
}

// WithTOCBudget configures the same interactive admission used by other
// expensive routes. TOC defers it until a leased derivation needs a model.
func (h *ArticleHandler) WithTOCBudget(store *taskbudget.Store, policy taskbudget.Policy) *ArticleHandler {
	h.tocAdmission = func(ctx context.Context) (func(), error) {
		return store.Acquire(ctx, taskbudget.Owner(ctx), "interactive", 1, policy)
	}
	return h
}

// GetArticleTOC returns the cached reader table of contents or derives it once.
//
// Generation is single-flight per article through the toc lease columns, so
// several readers opening the same article pay for at most one model call. The
// article is always resolved through the request's RLS transaction first: a
// reader can never derive a TOC for an article they cannot read.
func (h *ArticleHandler) GetArticleTOC(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	userID := getUserID(c)
	writer := repository.ArticleTOCWriter{UserID: userID, IsAdmin: c.GetBool("isAdmin")}
	requestCtx := c.Request.Context()

	source, err := h.articleRepo.WithCtx(c).GetArticleTOCSource(id)
	if errors.Is(err, sql.ErrNoRows) {
		c.JSON(http.StatusNotFound, gin.H{"error": "article not found"})
		return
	}
	if err != nil {
		log.Printf("toc: read article %d: %v", id, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取文章失败"})
		return
	}
	if source.State.Valid {
		c.JSON(http.StatusOK, cachedTOCResponse(source))
		return
	}
	// Without a body there is nothing to index and no reason to burn an attempt:
	// the content trigger makes the article claimable again once it arrives.
	if strings.TrimSpace(source.Content) == "" {
		c.JSON(http.StatusOK, tocResponse{State: "pending"})
		return
	}

	if h.summarizer == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "AI 未配置"})
		return
	}
	// The request has done only its RLS-authorized read. Return the
	// connection before opening the autonomous lease transaction or waiting
	// for AI; unmetered pending reads must not pin the whole app pool.
	if raw, exists := c.Get(CtxKeyTx); exists {
		tx, ok := raw.(*sql.Tx)
		if !ok || tx.Commit() != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "目录授权验证失败，请重试"})
			return
		}
		c.Set(readAuthorizationCommittedKey, true)
	}
	admit := h.tocAdmission
	if admit == nil {
		admit = func(context.Context) (func(), error) { return nil, taskbudget.ErrUnavailable }
	}

	claimCtx, claimCancel := context.WithTimeout(requestCtx, tocWriteTimeout)
	claimed, claimErr := h.articleRepo.ClaimArticleTOC(claimCtx, writer, id)
	claimCancel()
	if claimErr != nil {
		log.Printf("toc: claim article %d: %v", id, claimErr)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法锁定目录生成任务"})
		return
	}
	if !claimed {
		// Another reader holds the lease, or the retry backoff has not elapsed.
		c.JSON(http.StatusOK, tocResponse{State: "pending"})
		return
	}

	// Budget the call as automatic enrichment of a shared article, so a heavy
	// reading day cannot starve explicitly requested manual summaries.
	genCtx := taskbudget.WithBucket(taskbudget.WithOwner(requestCtx, userID), "ai_auto")
	genCtx, genCancel := context.WithTimeout(genCtx, tocGenerationTimeout)
	defer genCancel()

	generation, genErr := h.summarizer.GenerateTOC(genCtx, source.Title, source.Content, source.MediaType, admit)
	// Use a fresh write deadline after provider work. Persist a successful
	// verdict or clear the lease even when the reader has navigated away.
	writeCtx, writeCancel := context.WithTimeout(context.WithoutCancel(requestCtx), tocWriteTimeout)
	defer writeCancel()
	if genErr != nil {
		// Never cache a transient failure as "no TOC": release the lease so a
		// later open retries after the backoff.
		if releaseErr := h.articleRepo.ReleaseArticleTOCLease(writeCtx, writer, id); releaseErr != nil {
			log.Printf("toc: release lease for article %d: %v", id, releaseErr)
		}
		if writeTaskBudgetError(c, genErr) {
			return
		}
		log.Printf("toc: generate article %d: %v", id, genErr)
		if errors.Is(genErr, context.DeadlineExceeded) || errors.Is(genErr, context.Canceled) {
			c.JSON(http.StatusGatewayTimeout, gin.H{"error": "目录生成超时，请稍后再试"})
			return
		}
		// Provider replies may embed keys or prompt text; keep them server-side.
		c.JSON(http.StatusBadGateway, gin.H{"error": "目录生成失败，请稍后再试"})
		return
	}

	if storeErr := h.articleRepo.StoreArticleTOC(writeCtx, writer, id, generation); storeErr != nil {
		if errors.Is(storeErr, repository.ErrArticleTOCNotWritable) {
			// Defensive: the read above already passed the same policy, so this
			// only trips if ownership moved mid-flight.
			c.JSON(http.StatusNotFound, gin.H{"error": "article not found"})
			return
		}
		log.Printf("toc: store article %d: %v", id, storeErr)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存目录失败"})
		return
	}

	c.JSON(http.StatusOK, tocResponse{State: generation.State, Reason: generation.Reason, Entries: generation.Entries})
}

// cachedTOCResponse decodes a stored derivation, degrading to "none" when the
// payload is unreadable so a corrupted cache never blocks the reader.
func cachedTOCResponse(source *repository.ArticleTOCSource) tocResponse {
	state := source.State.String
	var generation model.ArticleTOCGeneration
	if len(source.Generation) > 0 {
		if err := json.Unmarshal(source.Generation, &generation); err != nil {
			return tocResponse{State: model.ArticleTOCStateNone, Reason: "目录缓存已失效"}
		}
	}
	if generation.State != "" {
		state = generation.State
	}
	if state == "" {
		state = model.ArticleTOCStateNone
	}
	return tocResponse{State: state, Reason: generation.Reason, Entries: generation.Entries}
}
