package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bytedance/rss-pal/internal/ai"
	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/englife"
	"github.com/bytedance/rss-pal/internal/imagefetch"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/rss"
	"github.com/bytedance/rss-pal/internal/service"
	"github.com/bytedance/rss-pal/internal/transcript"
	"github.com/gin-gonic/gin"
)

type ArticleHandler struct {
	noteRepo          *repository.CaptureNoteRepository
	articleRepo       *repository.ArticleRepository
	bindRepo          *repository.ArticleUserTagRepository
	progressRepo      *repository.ProgressRepository
	prefRepo          *repository.PreferenceRepository
	hiddenRepo        *repository.HiddenArticleRepository
	summarizer        *service.SummarizerService
	tocAdmission      ai.Admission
	templateRepo      *repository.TemplateRepository
	cfg               *config.Config
	contentFetcher    *rss.ContentFetcher
	transcriptFetcher transcript.Fetcher
}

func (h *ArticleHandler) GetUnreadCount(c *gin.Context) {
	count, err := h.articleRepo.WithCtx(c).GetUnreadCount(getUserID(c))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"count": count})
}

func (h *ArticleHandler) MarkAllRead(c *gin.Context) {
	var feedID *int
	if fid := c.Query("feed_id"); fid != "" {
		if id, err := strconv.Atoi(fid); err == nil {
			feedID = &id
		}
	}
	unreadOnly := c.Query("unread") == "true"
	savedOnly := c.Query("saved") == "true"

	// 网摘 mode forwards the same tag/source filters used by /api/clip
	// so the user's current selection is the unit of work.
	clip := repository.MarkAllReadClipFilter{
		Mode: strings.ToLower(c.DefaultQuery("mode", "and")),
	}
	if c.Query("untagged") == "true" {
		clip.Untagged = true
	} else if v := c.Query("tag_ids"); v != "" {
		for _, s := range strings.Split(v, ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n > 0 {
				clip.TagIDs = append(clip.TagIDs, n)
			}
		}
	}
	if v := c.Query("source"); v != "" {
		if i := strings.Index(v, ":"); i > 0 {
			kind := v[:i]
			value := v[i+1:]
			if kind == "feed" || kind == "host" {
				clip.SourceKind = kind
				clip.SourceValue = value
			}
		}
	}

	result, err := h.progressRepo.WithCtx(c).MarkAllReadWithUndo(getUserID(c), feedID, unreadOnly, savedOnly, clip)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	jsonAfterCommit(c, http.StatusOK, gin.H{"message": "已全部标记为已读", "count": len(result.ArticleIDs), "article_ids": result.ArticleIDs, "undo_token": result.UndoToken})
}

func NewArticleHandler(articleRepo *repository.ArticleRepository, bindRepo *repository.ArticleUserTagRepository, progressRepo *repository.ProgressRepository, prefRepo *repository.PreferenceRepository, hiddenRepo *repository.HiddenArticleRepository, summarizer *service.SummarizerService, contentFetcher *rss.ContentFetcher) *ArticleHandler {
	return &ArticleHandler{
		articleRepo:    articleRepo,
		bindRepo:       bindRepo,
		progressRepo:   progressRepo,
		prefRepo:       prefRepo,
		hiddenRepo:     hiddenRepo,
		summarizer:     summarizer,
		contentFetcher: contentFetcher,
	}
}

// SetTemplateRepo allows injecting templateRepo after construction (called from main).
func (h *ArticleHandler) SetTemplateRepo(templateRepo *repository.TemplateRepository, cfg *config.Config) {
	h.templateRepo = templateRepo
	h.cfg = cfg
}

// SetTranscriptFetcher lets the summary endpoint opportunistically enrich
// video/audio articles with captions before building the AI prompt.
func (h *ArticleHandler) SetTranscriptFetcher(fetcher transcript.Fetcher) {
	h.transcriptFetcher = fetcher
}

// GetGrouped returns the /articles 分组 view: top-N category buckets plus
// an unclassified bucket. Filter semantics mirror GetAll. The response
// JSON keeps the "topic" key (now carrying a category enum slug, e.g.
// "ai_eng") for backward compatibility with the v1 frontend; the label
// map on the frontend renders it into the displayed Chinese name.
func (h *ArticleHandler) GetGrouped(c *gin.Context) {
	var feedID *int
	if fid := c.Query("feed_id"); fid != "" {
		if id, err := strconv.Atoi(fid); err == nil {
			feedID = &id
		}
	}
	unreadOnly := c.Query("unread") == "true"
	savedOnly := c.Query("saved") == "true"

	grouped, err := h.articleRepo.WithCtx(c).GetGroupedByCategory(getUserID(c), feedID, unreadOnly, savedOnly)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if grouped.Groups == nil {
		grouped.Groups = []model.TopicGroup{}
	}
	if grouped.Unclassified.Articles == nil {
		grouped.Unclassified.Articles = []model.Article{}
	}
	c.JSON(http.StatusOK, grouped)
}

func (h *ArticleHandler) GetAll(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	limit = repository.NormalizeArticleListLimit(limit)
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))

	if offset < 0 {
		offset = 0
	}

	var feedID *int
	if fid := c.Query("feed_id"); fid != "" {
		id, err := strconv.Atoi(fid)
		if err == nil {
			feedID = &id
		}
	}

	unreadOnly := c.Query("unread") == "true"
	savedOnly := c.Query("saved") == "true"

	var tagID *int
	if s := c.Query("tag_id"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "tag_id must be an integer"})
			return
		}
		tagID = &n
	}
	untagged := c.Query("untagged") == "true"
	if tagID != nil && untagged {
		c.JSON(http.StatusBadRequest, gin.H{"error": "tag_id and untagged cannot be combined"})
		return
	}

	sort := repository.SortPublished
	if c.Query("sort") == "captured" {
		sort = repository.SortCaptured
	}

	dir := repository.SortDesc
	if c.Query("order") == "asc" {
		dir = repository.SortAsc
	}

	userID := getUserID(c)
	articles, err := h.articleRepo.WithCtx(c).GetAll(limit, offset, feedID, unreadOnly, savedOnly, userID, tagID, untagged, sort, dir)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// Batch-load manual tags so every list item shows the chips that
	// the per-article TagBar already lets users add.
	ids := make([]int, len(articles))
	for i, a := range articles {
		ids[i] = a.ID
	}
	tagMap, err := h.bindRepo.WithCtx(c).GetManualForArticles(ids, userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	out := make([]ArticleListItem, len(articles))
	for i, a := range articles {
		out[i] = articleToListItem(a, tagMap[a.ID])
	}

	c.Header("Cache-Control", "private, no-cache")

	signature := fmt.Sprintf("u=%d|f=%v|unread=%v|saved=%v|tag=%v|untagged=%v|sort=%v|dir=%v|limit=%d|offset=%d",
		userID, derefIntPtr(feedID), unreadOnly, savedOnly, derefIntPtr(tagID), untagged, sort, dir, limit, offset)
	etag := ComputeListETag(signature, out)
	c.Header("ETag", etag)
	if match := c.GetHeader("If-None-Match"); match != "" && match == etag {
		c.Status(http.StatusNotModified)
		return
	}

	c.JSON(http.StatusOK, out)
}

func (h *ArticleHandler) Search(c *gin.Context) {
	query := strings.TrimSpace(c.Query("q"))
	if query == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "q is required"})
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if limit > 50 {
		limit = 50
	}
	articles, err := h.articleRepo.WithCtx(c).Search(query, getUserID(c), limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// Project to the lean DTO so search results carry the same weak-network
	// budget as GET /api/articles. Search results don't ship manual tags
	// today, so pass nil and let articleToListItem normalize to [].
	out := make([]ArticleSearchItem, len(articles))
	for i, a := range articles {
		out[i] = articleToSearchItem(a, query)
	}
	c.JSON(http.StatusOK, out)
}

func (h *ArticleHandler) GetByID(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}

	article, feedType, err := h.articleRepo.WithCtx(c).GetByIDWithFeedType(id, getUserID(c))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "article not found"})
		return
	}

	job, jobErr := h.articleRepo.GetSummaryJob(c.Request.Context(), id)
	if jobErr != nil {
		c.JSON(500, gin.H{"error": jobErr.Error()})
		return
	}
	history, err := h.articleRepo.WithCtx(c).GetSummaryHistory(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "load summary history"})
		return
	}
	userID := getUserID(c)

	progress, _ := h.progressRepo.WithCtx(c).GetByArticleAndUser(id, userID)
	signals, _ := h.prefRepo.WithCtx(c).GetUserSignals(userID, id)
	hidden, _, _ := h.hiddenRepo.WithCtx(c).IsHidden(userID, id)

	response := gin.H{
		"article":          article,
		"summary_job":      job,
		"summary_history":  history,
		"progress":         progress,
		"signals":          signals,
		"from_bookmarklet": feedType == "clip",
		"hidden":           hidden,
	}
	if article.LinksExtendable != nil && *article.LinksExtendable {
		articleRepo := h.articleRepo.WithCtx(c)
		children, err := articleRepo.GetVisibleChildren(article.ID, userID)
		if err == nil {
			response["children"] = children
		} else {
			response["children"] = []model.Article{}
		}
		fetchedLinkURLs, err := articleRepo.GetChildURLs(article.ID)
		if err == nil {
			response["fetched_link_urls"] = fetchedLinkURLs
		} else {
			response["fetched_link_urls"] = []string{}
		}
	}

	// no-cache (not no-store) lets the browser retain large article bodies but
	// requires revalidation. The validator must represent the whole private
	// response, not only article content: link-set promotion, children, progress,
	// signals, and hidden state all change the UI without changing fetched_at.
	body, etag, err := MarshalDetailResponse(response)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "encode article detail"})
		return
	}
	c.Header("Cache-Control", "private, no-cache")
	c.Header("ETag", etag)
	if c.GetHeader("If-None-Match") == etag {
		c.Status(http.StatusNotModified)
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", body)
}

func (h *ArticleHandler) GetSummaries(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	repo := h.articleRepo.WithCtx(c)
	if _, _, err := repo.GetByIDWithFeedType(id, getUserID(c)); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "article not found"})
		return
	}
	items, err := repo.GetSummaryHistory(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "load summary history"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// Hide POST /api/articles/:id/hide — soft-delete an article for the current user.
// Idempotent: a second call returns the original hidden_at.
func (h *ArticleHandler) Hide(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	userID := getUserID(c)
	// Existence + tenancy check via GetByID (which already filters by feed
	// visibility). Hidden articles are still reachable here on purpose —
	// the hide is idempotent.
	if _, err := h.articleRepo.WithCtx(c).GetByID(id, userID); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "article not found"})
		return
	}
	ts, err := h.hiddenRepo.WithCtx(c).Hide(userID, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	jsonAfterCommit(c, http.StatusOK, gin.H{"hidden": true, "hidden_at": ts})
}

// Unhide DELETE /api/articles/:id/hide — restore a previously hidden article.
// Idempotent: no error when the row never existed.
func (h *ArticleHandler) Unhide(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	userID := getUserID(c)
	if _, err := h.articleRepo.WithCtx(c).GetByID(id, userID); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "article not found"})
		return
	}
	if err := h.hiddenRepo.WithCtx(c).Unhide(userID, id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	jsonAfterCommit(c, http.StatusOK, gin.H{"hidden": false})
}

func (h *ArticleHandler) GetRecommended(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "10"))

	articles, err := h.articleRepo.WithCtx(c).GetRecommended(limit, getUserID(c))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, articles)
}

const staleSummaryRetryMessage = "文章内容已更新，请重试总结"

func (h *ArticleHandler) GenerateSummary(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}

	userID := getUserID(c)
	articleRepo := h.articleRepo.WithCtx(c)

	article, err := articleRepo.GetByID(id, userID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "article not found"})
		return
	}

	clientCtx := c.Request.Context()
	summaryCtx, cancelSummary := context.WithTimeout(clientCtx, 6*time.Minute)
	defer cancelSummary()
	c.Request = c.Request.WithContext(summaryCtx)
	token, claimErr := h.articleRepo.ClaimSummary(c.Request.Context(), id, true)
	if claimErr != nil {
		if errors.Is(claimErr, repository.ErrSummaryInProgress) {
			c.JSON(http.StatusConflict, gin.H{"code": "summary_in_progress", "error": "文章正在生成总结，请稍候"})
		} else {
			c.JSON(500, gin.H{"error": claimErr.Error()})
		}
		return
	}
	settled := false
	failUnsettled := func() {
		if !settled {
			h.recordManualSummaryFailure(clientCtx, id, token, errors.New("总结未完成，请重试"))
		}
	}
	if _, hasTx := c.Get(CtxKeyTx); hasTx {
		afterCommit(c, failUnsettled)
	} else {
		defer failUnsettled()
	}
	afterRollback(c, func() {
		h.recordManualSummaryFailure(clientCtx, id, token, errors.New("保存总结失败，请重试"))
	})
	// User keys never reach the server. This legacy path uses site-operated AI only.
	summarizerToUse := h.summarizer

	// Parse optional template_id from JSON body or query
	var bodyReq struct {
		TemplateID int `json:"template_id"`
	}
	if h.templateRepo != nil {
		_ = c.ShouldBindJSON(&bodyReq)
		if templateIDStr := c.Query("template_id"); bodyReq.TemplateID == 0 && templateIDStr != "" {
			bodyReq.TemplateID, _ = strconv.Atoi(templateIDStr)
		}
	}

	streaming := c.Query("stream") == "1"
	var stagedTranscript *repository.SummaryTranscript
	if content, duration, ok, ferr := fetchTranscriptContentForSummary(c.Request.Context(), h.transcriptFetcher, article); ferr != nil {
		if errors.Is(ferr, englife.ErrPending) || errors.Is(ferr, englife.ErrFailed) || errors.Is(ferr, englife.ErrExpired) || errors.Is(ferr, englife.ErrQuota) || errors.Is(ferr, englife.ErrUnavailable) {
			c.JSON(http.StatusConflict, gin.H{"error": "视频整理尚未完成；可稍后重试，管理员可在第三方服务查看状态"})
			return
		}
		log.Printf("summary transcript fetch article=%d: %v", article.ID, ferr)
	} else if ok {
		wc, rm := rss.ComputeMetrics(content)
		if streaming {
			stagedTranscript = &repository.SummaryTranscript{OriginalContent: article.Content, WordCount: wc, ReadingMinutes: rm, DurationSeconds: duration}
		} else if err := articleRepo.UpdateTranscriptContent(id, content, wc, rm, duration); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		article.Content = content
		if duration > 0 {
			article.MediaDurationSeconds = duration
		}
	}
	if lacksSummarizableMediaContent(article) {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "未找到可用于总结的字幕或正文"})
		return
	}

	if streaming {
		settled = h.streamSummary(c, id, article, summarizerToUse, bodyReq.TemplateID, token, stagedTranscript)
		return
	}

	var brief, detailed string

	if h.templateRepo != nil && bodyReq.TemplateID > 0 {
		tpl, terr := h.templateRepo.WithCtx(c).GetByID(bodyReq.TemplateID)
		if terr == nil && tpl != nil {
			brief, detailed, err = summarizerToUse.SummarizeWithTemplate(
				c.Request.Context(), article, tpl.BriefPrompt, tpl.DetailedPrompt,
			)
			if err != nil {
				h.recordManualSummaryFailure(clientCtx, id, token, err)
				settled = true
				if writeTaskBudgetError(c, err) {
					return
				}
				c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
				return
			}
			if article.SummaryGeneration != nil {
				article.SummaryGeneration.EntryPoint = "api-manual"
			}
			article.SummaryGeneration.BindTemplate(bodyReq.TemplateID, tpl.BriefPrompt, tpl.DetailedPrompt)
			updated, err := articleRepo.CompleteSummary(id, token, article.Content, brief, detailed, article.SummaryGeneration)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
				return
			}
			if !updated {
				c.JSON(http.StatusConflict, gin.H{"error": staleSummaryRetryMessage})
				return
			}
			settled = true
			jsonAfterCommit(c, http.StatusOK, gin.H{
				"summary_brief":    brief,
				"summary_detailed": detailed,
			})
			return
		}
	}

	// Default summarization
	brief, detailed, err = summarizerToUse.Summarize(c.Request.Context(), article)
	if err != nil {
		h.recordManualSummaryFailure(clientCtx, id, token, err)
		settled = true
		if writeTaskBudgetError(c, err) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	if article.SummaryGeneration != nil {
		article.SummaryGeneration.EntryPoint = "api-manual"
	}
	updated, err := articleRepo.CompleteSummary(id, token, article.Content, brief, detailed, article.SummaryGeneration)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if !updated {
		c.JSON(http.StatusConflict, gin.H{"error": staleSummaryRetryMessage})
		return
	}

	settled = true
	jsonAfterCommit(c, http.StatusOK, gin.H{
		"summary_brief":    brief,
		"summary_detailed": detailed,
	})
}

func (h *ArticleHandler) streamSummary(c *gin.Context, id int, article *model.Article, summarizerToUse *service.SummarizerService, templateID int, token string, stagedTranscript *repository.SummaryTranscript) bool {
	c.Writer.Header().Set("Content-Type", "application/x-ndjson")
	c.Writer.Header().Set("Cache-Control", "no-store, no-transform")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.WriteHeader(http.StatusOK)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		writeFrame(c, map[string]any{"type": "error", "msg": "streaming unsupported"})
		return false
	}

	stream := newSummaryStreamWriter(c.Request.Context(), c.Writer, flusher, summaryHeartbeatInterval)
	defer stream.stopHeartbeat()
	writeAndFlush := stream.writeAndFlush

	briefDone := false
	onBrief := func(delta string) {
		writeAndFlush(map[string]any{"type": "brief_delta", "text": delta})
	}
	onBriefReady := func() {
		if !briefDone {
			briefDone = true
			writeAndFlush(map[string]any{"type": "brief_phase_done"})
		}
	}
	onDetailed := func(delta string) {
		onBriefReady()
		writeAndFlush(map[string]any{"type": "detailed_delta", "text": delta})
	}
	// Existing first-time clients keep their phase event on the first detailed
	// delta. Regeneration opts in to seeing the phase change before TTFT.
	var phaseHooks []func()
	if c.Query("early_brief_phase") == "1" {
		phaseHooks = append(phaseHooks, onBriefReady)
	}

	var brief, detailed string
	var serr error

	// Vision routing: caller passes ?force_vision=1 on the regen button. We
	// also require the article to actually have at least one usable image URL;
	// otherwise fall through to the text path so we don't pay vision model
	// cost for a no-image article.
	visionUsed := false
	if c.Query("force_vision") == "1" && h.cfg != nil && summarizerToUse.Summarizer().VisionModel() != "" {
		urls := ai.ExtractImageURLs(article.Content)
		urls = filterCandidateImageURLsForAPI(urls, h.cfg.AI.Vision.MaxImages)
		if len(urls) > 0 {
			ifCfg := imagefetch.Config{
				Dir:                   h.cfg.AI.Vision.CacheDir,
				LocalArticleImagesDir: filepath.Join(h.cfg.Backup.Dir, "article_images"),
				MaxLongSide:           h.cfg.AI.Vision.MaxLongSide,
				TTL:                   h.cfg.AI.Vision.CacheTTL,
			}
			paths, gotURLs, _ := imagefetch.FetchAndStore(c.Request.Context(), id, urls, ifCfg)
			if len(paths) > 0 {
				brief, detailed, serr = summarizerToUse.SummarizeWithImagesStream(c.Request.Context(), article, paths, gotURLs, onBrief, onDetailed, phaseHooks...)
				visionUsed = true
			}
		}
	}

	if !visionUsed {
		if h.templateRepo != nil && templateID > 0 {
			tpl, terr := h.templateRepo.WithCtx(c).GetByID(templateID)
			if terr == nil && tpl != nil {
				brief, detailed, serr = summarizerToUse.SummarizeWithTemplateStream(
					c.Request.Context(), article, tpl.BriefPrompt, tpl.DetailedPrompt, onBrief, onDetailed, phaseHooks...,
				)
				if serr == nil {
					article.SummaryGeneration.BindTemplate(templateID, tpl.BriefPrompt, tpl.DetailedPrompt)
				}
			} else {
				brief, detailed, serr = summarizerToUse.SummarizeStream(c.Request.Context(), article, onBrief, onDetailed, phaseHooks...)
			}
		} else {
			brief, detailed, serr = summarizerToUse.SummarizeStream(c.Request.Context(), article, onBrief, onDetailed, phaseHooks...)
		}
	}

	if serr != nil {
		if errors.Is(c.Request.Context().Err(), context.Canceled) {
			log.Printf("summary stream canceled article=%d template=%d: %v", id, templateID, serr)
			_ = h.articleRepo.CancelSummary(id, token)
		} else {
			log.Printf("summary stream failed article=%d template=%d: %v", id, templateID, serr)
			_ = h.articleRepo.FailSummary(id, token, serr)
		}
		stream.stopHeartbeat()
		if payload, denied := taskBudgetErrorPayload(serr); denied {
			payload["type"] = "error"
			payload["msg"] = payload["error"]
			delete(payload, "error")
			writeAndFlush(payload)
		} else {
			writeAndFlush(map[string]any{"type": "error", "msg": serr.Error()})
		}
		return false
	}

	if article.SummaryGeneration != nil {
		article.SummaryGeneration.EntryPoint = "api-manual-stream"
	}
	historyID, err := h.articleRepo.WithCtx(c).CompleteStreamSummary(id, token, article.Content, brief, detailed, stagedTranscript, article.SummaryGeneration)
	stream.stopHeartbeat()
	if err != nil {
		writeAndFlush(map[string]any{"type": "error", "msg": "保存总结失败，请重试"})
		return false
	}
	if historyID == 0 {
		writeAndFlush(map[string]any{"type": "error", "msg": staleSummaryRetryMessage})
		return false
	}

	afterRollback(c, func() { writeAndFlush(map[string]any{"type": "error", "msg": "保存总结失败，请重试"}) })
	afterCommit(c, func() {
		writeAndFlush(map[string]any{"type": "brief_done", "text": brief})
		writeAndFlush(map[string]any{"type": "detailed_done", "text": detailed})

		writeAndFlush(map[string]any{"type": "done", "summary_history_id": historyID})
	})
	return true
}

func (h *ArticleHandler) recordManualSummaryFailure(clientCtx context.Context, id int, token string, cause error) {
	if clientCtx != nil && errors.Is(clientCtx.Err(), context.Canceled) {
		_ = h.articleRepo.CancelSummary(id, token)
		return
	}
	_ = h.articleRepo.FailSummary(id, token, cause)
}

func writeFrame(c *gin.Context, frame map[string]any) {
	bs, err := json.Marshal(frame)
	if err != nil {
		return
	}
	c.Writer.Write(bs)
	c.Writer.Write([]byte("\n"))
}

func (h *ArticleHandler) RecordClick(c *gin.Context) {
	var req model.PreferenceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Click will be handled by preference handler
	c.Status(http.StatusOK)
}

// ExpandChild queues a stub or failed link_set child for the worker's next cycle.
func (h *ArticleHandler) ExpandChild(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	articleRepo := h.articleRepo.WithCtx(c)
	// Authorise: the article must be visible to this user.
	if _, err := articleRepo.GetByID(id, getUserID(c)); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "article not found"})
		return
	}
	n, err := articleRepo.QueueLinkSetChild(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if n == 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "文章当前无法加入抓取队列"})
		return
	}
	jsonAfterCommit(c, http.StatusOK, gin.H{"article_id": id, "state": "processing"})
}

func (h *ArticleHandler) GetLinkSetRecommended(c *gin.Context) {
	days, _ := strconv.Atoi(c.DefaultQuery("days", "7"))
	if days <= 0 || days > 30 {
		days = 7
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	articles, err := h.articleRepo.WithCtx(c).GetLinkSetRecommendations(getUserID(c), days, limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if articles == nil {
		articles = []model.Article{}
	}
	c.JSON(http.StatusOK, articles)
}

// CandidateView is one extractable link as shown in the batch_fetch modal.
type CandidateView struct {
	Title          string `json:"title"`
	URL            string `json:"url"`
	EditorNote     string `json:"editor_note,omitempty"`
	AlreadyFetched bool   `json:"already_fetched"`
}

// GetCandidates returns the batch-fetch modal candidates. Reads from the
// link_set_candidates cache written by the worker (~10ms). Falls back to
// live HTML extraction for articles detected before the cache was added.
func (h *ArticleHandler) GetCandidates(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	articleRepo := h.articleRepo.WithCtx(c)
	if _, err := articleRepo.GetByID(id, getUserID(c)); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "article not found"})
		return
	}

	cached, fetched, err := articleRepo.GetLinkSetCandidates(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	if len(cached) > 0 {
		out := make([]CandidateView, 0, len(cached))
		for _, cd := range cached {
			out = append(out, CandidateView{
				Title:          cd.Title,
				URL:            cd.URL,
				EditorNote:     cd.EditorNote,
				AlreadyFetched: fetched[cd.URL],
			})
		}
		c.JSON(http.StatusOK, gin.H{"candidates": out, "from_cache": true})
		return
	}

	// Fallback: cache empty — extract live (slow path). This happens for
	// articles detected before this cache was added.
	article, err := articleRepo.GetByID(id, getUserID(c))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "article not found"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	doc, err := h.contentFetcher.FetchHTMLDocument(ctx, article.URL)
	if err != nil || doc == nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "无法获取原页面"})
		return
	}
	rawHTML, _ := doc.Html()
	cands := rss.ExtractCandidates(rawHTML, article.URL)

	// Opportunistically persist for next time.
	repoCands := make([]repository.LinkSetCandidate, 0, len(cands))
	for i, cd := range cands {
		repoCands = append(repoCands, repository.LinkSetCandidate{
			ParentArticleID: id,
			Title:           cd.Title,
			URL:             cd.URL,
			EditorNote:      cd.EditorNote,
			Position:        i,
		})
	}
	bestEffort(c, "link-set candidates cache", func() error { return articleRepo.ReplaceLinkSetCandidates(id, repoCands) })

	children, _ := articleRepo.GetChildren(id)
	existing := make(map[string]struct{}, len(children))
	for _, ch := range children {
		existing[ch.URL] = struct{}{}
	}
	out := make([]CandidateView, 0, len(cands))
	for _, cd := range cands {
		_, dup := existing[cd.URL]
		out = append(out, CandidateView{
			Title:          cd.Title,
			URL:            cd.URL,
			EditorNote:     cd.EditorNote,
			AlreadyFetched: dup,
		})
	}
	c.JSON(http.StatusOK, gin.H{"candidates": out, "from_cache": false})
}

// BatchFetch creates child article rows for the user-selected candidates
// and queues them for content fetching (processing_state='processing').
func (h *ArticleHandler) BatchFetch(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	articleRepo := h.articleRepo.WithCtx(c)
	parent, err := articleRepo.GetByID(id, getUserID(c))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "article not found"})
		return
	}
	var req BatchFetchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	candidates, err := validateBatchFetchCandidates(req.Candidates)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	inputs := linkSetChildInputs(parent, candidates)
	n, err := articleRepo.EnableAndInsertLinkSetChildren(parent.ID, inputs)
	if err != nil {
		if errors.Is(err, repository.ErrCaptureNoteTooLong) {
			captureNoteError(c, err)
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	jsonAfterCommit(c, http.StatusOK, gin.H{"inserted": n})
}

// CancelLinkFetch removes an unfinished child task from its parent's list.
func (h *ArticleHandler) CancelLinkFetch(c *gin.Context) {
	parentID, parentErr := strconv.Atoi(c.Param("id"))
	childID, childErr := strconv.Atoi(c.Param("childId"))
	if parentErr != nil || childErr != nil || parentID <= 0 || childID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid article id"})
		return
	}
	err := h.articleRepo.WithCtx(c).CancelLinkFetch(parentID, childID, getUserID(c))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		c.JSON(http.StatusNotFound, gin.H{"error": "抓取任务不存在"})
	case errors.Is(err, repository.ErrLinkFetchNotCancelable):
		c.JSON(http.StatusConflict, gin.H{"error": "该任务当前无法删除"})
	case err != nil:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除抓取任务失败"})
	default:
		jsonAfterCommit(c, http.StatusNoContent, nil)
	}
}

// ConfirmLinkSetSuggestion is called when the user accepts the
// "suggested link list" prompt on an rss-typed article. It flips
// links_extendable=true so the standard batch-fetch flow takes over.
func (h *ArticleHandler) ConfirmLinkSetSuggestion(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	articleRepo := h.articleRepo.WithCtx(c)
	article, err := articleRepo.GetByID(id, getUserID(c))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "article not found"})
		return
	}
	if article.LinksExtendable != nil && *article.LinksExtendable {
		c.JSON(http.StatusOK, gin.H{"already_confirmed": true})
		return
	}
	if article.LinkSetSuggested == nil || !*article.LinkSetSuggested {
		c.JSON(http.StatusBadRequest, gin.H{"error": "no suggestion to confirm"})
		return
	}
	if err := articleRepo.ConfirmLinkSetSuggestion(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"confirmed": true})
}

func derefIntPtr(p *int) any {
	if p == nil {
		return "nil"
	}
	return *p
}

func fetchTranscriptContentForSummary(ctx context.Context, fetcher transcript.Fetcher, article *model.Article) (string, int, bool, error) {
	if fetcher == nil || article == nil || !isTranscriptBackedMedia(article.MediaType) || articleHasTranscript(article.Content) {
		return "", 0, false, nil
	}
	result, err := fetcher.Fetch(ctx, article)
	if err != nil {
		return "", 0, false, err
	}
	if result == nil || strings.TrimSpace(result.Text) == "" {
		return "", 0, false, nil
	}
	return appendTranscriptToContent(article.Content, result), max(0, result.DurationSeconds), true, nil
}

func isTranscriptBackedMedia(mediaType string) bool {
	return strings.HasPrefix(mediaType, "video/") || strings.HasPrefix(mediaType, "audio/")
}

func lacksSummarizableMediaContent(article *model.Article) bool {
	return article == nil || strings.TrimSpace(article.Content) == ""
}

func articleHasTranscript(content string) bool {
	content = strings.TrimSpace(content)
	return strings.HasPrefix(content, "## 字幕") || strings.Contains(content, "\n## 字幕") || strings.HasPrefix(content, "## 视频整理（englife）") || strings.Contains(content, "\n## 视频整理（englife）")
}

func appendTranscriptToContent(existing string, r *transcript.Result) string {
	existing = strings.TrimSpace(existing)
	var b strings.Builder
	if existing != "" {
		b.WriteString(existing)
		b.WriteString("\n\n---\n\n")
	}
	b.WriteString("## " + r.Heading() + "\n\n")
	if r.Source != "" {
		b.WriteString("> 来源：")
		b.WriteString(r.Source)
		b.WriteString("\n\n")
	}
	b.WriteString(strings.TrimSpace(r.Text))
	return b.String()
}

// filterCandidateImageURLsForAPI is the api-side equivalent of the worker's
// filter helper. Kept separate to avoid a circular dep between worker and api
// over a small piece of logic; if a third caller appears, factor into a shared
// internal/ai helper.
func filterCandidateImageURLsForAPI(urls []string, maxImages int) []string {
	out := make([]string, 0, len(urls))
	for _, u := range urls {
		if rss.IsAvatarImageURL(u, "") {
			continue
		}
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			out = append(out, u)
		} else if strings.HasPrefix(u, "/api/articles/") && strings.Contains(u, "/images/") {
			out = append(out, u)
		}
		if len(out) >= maxImages {
			break
		}
	}
	return out
}
