package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bytedance/rss-pal/internal/feedback"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/gin-gonic/gin"
)

type feedbackNotifier interface{ NotifyAsync(model.AdminFeedbackDTO) }
type FeedbackHandler struct {
	repo     *repository.FeedbackRepository
	adminDB  *sql.DB
	budgets  AuthAttemptStore
	verifier RegistrationVerifier
	baseDir  string
	storage  *feedback.Storage
	notifier feedbackNotifier
	slots    chan struct{}
}

func NewFeedbackHandler(repo *repository.FeedbackRepository, adminDB *sql.DB, budgets AuthAttemptStore, verifier RegistrationVerifier, baseDir string, notifier feedbackNotifier) *FeedbackHandler {
	return &FeedbackHandler{repo: repo, adminDB: adminDB, budgets: budgets, verifier: verifier, baseDir: baseDir, storage: feedback.NewStorage(baseDir), notifier: notifier, slots: make(chan struct{}, 6)}
}
func feedbackError(c *gin.Context, status int, message, code string) {
	c.AbortWithStatusJSON(status, gin.H{"error": message, "code": code})
}

var feedbackInternalBody = gin.H{"error": "反馈服务暂时不可用，请稍后重试", "code": "internal_error"}

func feedbackInternal(c *gin.Context, err error) {
	_ = c.Error(err)
	c.AbortWithStatusJSON(http.StatusInternalServerError, feedbackInternalBody)
}
func (h *FeedbackHandler) take(c *gin.Context, key string, limit int, window time.Duration) bool {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	if h.budgets == nil {
		feedbackError(c, 503, "反馈服务暂时不可用，请稍后重试", "service_unavailable")
		return false
	}
	ok, retry, err := h.budgets.Allow(ctx, key, limit, window)
	if err != nil {
		feedbackError(c, 503, "反馈服务暂时不可用，请稍后重试", "service_unavailable")
		return false
	}
	if !ok {
		c.Header("Retry-After", strconv.Itoa(max(1, int(retry.Seconds()))))
		feedbackError(c, 429, "提交过于频繁，请稍后再试", "rate_limited")
		return false
	}
	return true
}
func (h *FeedbackHandler) acquire(c *gin.Context) bool {
	select {
	case h.slots <- struct{}{}:
		return true
	default:
		c.Header("Retry-After", "5")
		feedbackError(c, 429, "当前提交人数较多，请稍后重试", "rate_limited")
		return false
	}
}
func (h *FeedbackHandler) verify(c *gin.Context) bool {
	proof := c.GetHeader("X-Captcha-Response")
	if strings.TrimSpace(proof) == "" || len(proof) > 2048 || !utf8.ValidString(proof) {
		feedbackError(c, 403, "请重新完成人机验证", "captcha_required")
		return false
	}
	err := ErrVerificationUnavailable
	if h.verifier != nil {
		if verifier, ok := h.verifier.(ActionVerifier); ok {
			err = verifier.VerifyAction(c.Request.Context(), proof, c.ClientIP(), "feedback")
		} else {
			err = h.verifier.Verify(c.Request.Context(), proof, c.ClientIP())
		}
	}
	if errors.Is(err, ErrVerificationRequired) {
		feedbackError(c, 403, "请重新完成人机验证", "captcha_required")
		return false
	}
	if err != nil {
		feedbackError(c, 503, "验证服务暂时不可用，请稍后重试", "captcha_unavailable")
		return false
	}
	return true
}

func parseFeedback(c *gin.Context) (model.AdminFeedbackDTO, []feedback.ValidatedAttachment, bool) {
	var item model.AdminFeedbackDTO
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, (16<<20)+(512<<10))
	err := c.Request.ParseMultipartForm(4 << 20)
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			feedbackError(c, 413, "请求体过大，最多支持 3 张 5MB 以内截图", "payload_too_large")
		} else {
			feedbackError(c, 400, "请使用有效的 multipart 表单提交反馈", "validation_error")
		}
		return item, nil, false
	}
	form := c.Request.MultipartForm
	if form == nil {
		feedbackError(c, 400, "请使用 multipart 表单提交反馈", "validation_error")
		return item, nil, false
	}
	item.Category = strings.TrimSpace(c.Request.FormValue("category"))
	item.Title = strings.TrimSpace(c.Request.FormValue("title"))
	item.Content = strings.TrimSpace(c.Request.FormValue("content"))
	item.Contact = strings.TrimSpace(c.Request.FormValue("contact"))
	item.PageURL = strings.TrimSpace(c.Request.FormValue("page_url"))
	if !model.ValidFeedbackCategory(item.Category) || !validFeedbackText(item.Title, 0, 200) || !validFeedbackText(item.Content, 1, 5000) || !validFeedbackText(item.Contact, 0, 200) || !validFeedbackText(item.PageURL, 0, 500) || !validFeedbackPageURL(item.PageURL) {
		feedbackError(c, 400, "反馈字段无效，请检查分类、字数和页面地址", "validation_error")
		return item, nil, false
	}
	// Share links are bearer capabilities: never persist /share/<token> or /s/<code>.
	item.PageURL = feedback.RedactPageURL(item.PageURL)
	contextJSON := c.Request.FormValue("client_context")
	if strings.TrimSpace(contextJSON) == "" {
		contextJSON = "{}"
	}
	if len(contextJSON) > 4096 || !utf8.ValidString(contextJSON) || !strings.HasPrefix(strings.TrimSpace(contextJSON), "{") {
		feedbackError(c, 400, "环境信息无效", "validation_error")
		return item, nil, false
	}
	decoder := json.NewDecoder(strings.NewReader(contextJSON))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&item.ClientContext); err != nil {
		feedbackError(c, 400, "环境信息无效", "validation_error")
		return item, nil, false
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		feedbackError(c, 400, "环境信息无效", "validation_error")
		return item, nil, false
	}
	cc := item.ClientContext
	if !validFeedbackText(cc.Viewport, 0, 64) || !validFeedbackText(cc.UserAgent, 0, 300) || !validFeedbackText(cc.Language, 0, 32) || !validFeedbackText(cc.Platform, 0, 64) || !validFeedbackText(cc.Theme, 0, 32) || !validFeedbackText(cc.AppVersion, 0, 64) {
		feedbackError(c, 400, "环境信息超出长度限制", "validation_error")
		return item, nil, false
	}
	for key := range form.File {
		if key != "attachments" {
			feedbackError(c, 400, "附件字段必须为 attachments", "validation_error")
			return item, nil, false
		}
	}
	if len(form.File["attachments"]) > 3 {
		feedbackError(c, 400, "最多上传 3 张截图", "validation_error")
		return item, nil, false
	}
	files := []feedback.ValidatedAttachment{}
	for _, header := range form.File["attachments"] {
		reader, err := header.Open()
		if err != nil {
			feedbackInternal(c, err)
			return item, nil, false
		}
		file, err := feedback.ValidateImage(reader)
		_ = reader.Close()
		if err != nil {
			switch {
			case errors.Is(err, feedback.ErrAttachmentTooLarge):
				feedbackError(c, 413, err.Error(), "attachment_too_large")
			case errors.Is(err, feedback.ErrInvalidAttachment):
				feedbackError(c, 400, err.Error(), "invalid_attachment")
			default:
				feedbackInternal(c, err)
			}
			return item, nil, false
		}
		files = append(files, file)
	}
	return item, files, true
}
func validFeedbackText(text string, min, max int) bool {
	n := utf8.RuneCountInString(text)
	return utf8.ValidString(text) && !strings.ContainsRune(text, '\x00') && n >= min && n <= max
}
func validFeedbackPageURL(value string) bool {
	return value == "" || (strings.HasPrefix(value, "/") && !strings.HasPrefix(value, "//")) || strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://")
}
func attachmentRows(files []feedback.ValidatedAttachment) []model.FeedbackAttachment {
	out := make([]model.FeedbackAttachment, 0, len(files))
	for _, f := range files {
		out = append(out, model.FeedbackAttachment{StorageKey: f.StorageKey, FeedbackAttachmentDTO: model.FeedbackAttachmentDTO{ContentType: f.ContentType, SizeBytes: f.SizeBytes}})
	}
	return out
}
func (h *FeedbackHandler) reserve(c *gin.Context, files []feedback.ValidatedAttachment) (func(), bool) {
	var total int64
	for _, f := range files {
		total += int64(f.SizeBytes)
	}
	release, err := h.storage.Reserve(total)
	if err != nil {
		if errors.Is(err, feedback.ErrStorageFull) {
			feedbackError(c, 503, err.Error(), "storage_full")
		} else {
			feedbackInternal(c, err)
		}
		return nil, false
	}
	return release, true
}
func (h *FeedbackHandler) notify(item model.AdminFeedbackDTO) {
	if h.notifier != nil {
		h.notifier.NotifyAsync(item)
	}
}
func (h *FeedbackHandler) cleanup(id int) {
	if err := feedback.RemoveFeedbackDir(h.baseDir, id); err != nil {
		log.Printf("feedback: attachment cleanup failed for #%d", id)
	}
}

func (h *FeedbackHandler) Create(c *gin.Context) {
	if !h.acquire(c) {
		return
	}
	defer func() { <-h.slots }()
	uid := getUserID(c)
	if uid <= 0 {
		feedbackError(c, 401, "请先登录", "unauthorized")
		return
	}
	if !h.take(c, "feedback:user:"+strconv.Itoa(uid), 10, time.Hour) {
		return
	}
	item, files, ok := parseFeedback(c)
	if !ok {
		return
	}
	item.UserID = &uid
	release, ok := h.reserve(c, files)
	if !ok {
		return
	}
	// A request transaction is mandatory: never acknowledge non-atomic inserts.
	if _, ok := c.Get(CtxKeyTx); !ok {
		release()
		feedbackInternal(c, errors.New("feedback missing request transaction"))
		return
	}
	afterRollback(c, release)
	afterCommit(c, release)
	if err := h.repo.WithCtx(c).Create(c.Request.Context(), &item, attachmentRows(files)); err != nil {
		feedbackInternal(c, err)
		return
	}
	afterRollback(c, func() { h.cleanup(item.ID) })
	if err := h.storage.Write(item.ID, files); err != nil {
		feedbackInternal(c, err)
		return
	}
	afterCommit(c, func() { h.notify(item) })
	// 201 is only written after RLSTxMiddleware commits; a failed commit keeps
	// the {"error","code"} contract and triggers afterRollback disk cleanup.
	jsonAfterCommitOrReject(c, http.StatusCreated, item.UserFeedbackDTO, feedbackInternalBody)
}
func (h *FeedbackHandler) CreatePublic(c *gin.Context) {
	if !h.acquire(c) {
		return
	}
	defer func() { <-h.slots }()
	sum := sha256.Sum256([]byte(authClientNetwork(c.ClientIP())))
	// Order matters: the per-network budget throttles a single source first, and
	// the shared global anonymous budget is charged only after captcha success
	// so unverified floods cannot exhaust it for real visitors.
	if !h.take(c, "feedback:pub:net:"+hex.EncodeToString(sum[:]), 5, 15*time.Minute) || !h.verify(c) || !h.take(c, "feedback:pub:global", 30, time.Hour) {
		return
	}
	item, files, ok := parseFeedback(c)
	if !ok {
		return
	}
	release, ok := h.reserve(c, files)
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	tx, err := h.adminDB.BeginTx(ctx, nil)
	if err != nil {
		feedbackInternal(c, err)
		return
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
			if item.ID > 0 {
				h.cleanup(item.ID)
			}
		}
	}()
	if err = repository.NewFeedbackRepository(tx).Create(ctx, &item, attachmentRows(files)); err != nil {
		feedbackInternal(c, err)
		return
	}
	if err = h.storage.Write(item.ID, files); err != nil {
		feedbackInternal(c, err)
		return
	}
	if err = tx.Commit(); err != nil {
		feedbackInternal(c, err)
		return
	}
	committed = true
	h.notify(item)
	c.JSON(201, model.PublicFeedbackReceiptDTO{ID: item.ID, Category: item.Category, Status: item.Status, AttachmentCount: len(item.Attachments), CreatedAt: item.CreatedAt})
}
func feedbackPagination(c *gin.Context) (int, int, bool) {
	limit, offset := 20, 0
	var err error
	if raw := c.Query("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 {
			feedbackError(c, 400, "分页参数无效", "validation_error")
			return 0, 0, false
		}
		limit = min(limit, 50)
	}
	if raw := c.Query("offset"); raw != "" {
		offset, err = strconv.Atoi(raw)
		if err != nil || offset < 0 {
			feedbackError(c, 400, "分页参数无效", "validation_error")
			return 0, 0, false
		}
	}
	return limit, offset, true
}
func (h *FeedbackHandler) ListMine(c *gin.Context) {
	limit, offset, ok := feedbackPagination(c)
	if !ok {
		return
	}
	uid := getUserID(c)
	items, total, err := h.repo.WithCtx(c).List(c.Request.Context(), repository.FeedbackFilter{UserID: &uid, Limit: limit, Offset: offset})
	if err != nil {
		feedbackInternal(c, err)
		return
	}
	out := make([]model.UserFeedbackDTO, 0, len(items))
	for _, item := range items {
		out = append(out, item.UserFeedbackDTO)
	}
	c.JSON(200, gin.H{"items": out, "total": total, "limit": limit, "offset": offset})
}
func (h *FeedbackHandler) RequireAdmin(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	var isAdmin bool
	err := h.adminDB.QueryRowContext(ctx, `SELECT is_admin FROM users WHERE id=$1`, getUserID(c)).Scan(&isAdmin)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		feedbackInternal(c, err)
		return
	}
	if !isAdmin {
		feedbackError(c, 403, "需要管理员权限", "forbidden")
		return
	}
	c.Next()
}
func (h *FeedbackHandler) ListAdmin(c *gin.Context) {
	limit, offset, ok := feedbackPagination(c)
	if !ok {
		return
	}
	filter := repository.FeedbackFilter{Status: c.Query("status"), Category: c.Query("category"), Source: c.Query("source"), Query: strings.TrimSpace(c.Query("q")), Limit: limit, Offset: offset}
	if (filter.Status != "" && !model.ValidFeedbackStatus(filter.Status)) || (filter.Category != "" && !model.ValidFeedbackCategory(filter.Category)) || (filter.Source != "" && filter.Source != "all" && filter.Source != "user" && filter.Source != "anonymous") || !validFeedbackText(filter.Query, 0, 100) {
		feedbackError(c, 400, "筛选参数无效", "validation_error")
		return
	}
	repo := repository.NewFeedbackRepository(h.adminDB)
	items, total, err := repo.List(c.Request.Context(), filter)
	if err != nil {
		feedbackInternal(c, err)
		return
	}
	counts, err := repo.Counts(c.Request.Context())
	if err != nil {
		feedbackInternal(c, err)
		return
	}
	c.JSON(200, gin.H{"items": items, "total": total, "limit": limit, "offset": offset, "counts": counts})
}
func feedbackID(c *gin.Context, key string) (int, bool) {
	id, err := strconv.Atoi(c.Param(key))
	if err != nil || id <= 0 {
		feedbackError(c, 404, "反馈或附件不存在", "not_found")
		return 0, false
	}
	return id, true
}
func feedbackResult(c *gin.Context, item model.AdminFeedbackDTO, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		feedbackError(c, 404, "反馈不存在", "not_found")
		return
	}
	if err != nil {
		feedbackInternal(c, err)
		return
	}
	c.JSON(200, item)
}
func (h *FeedbackHandler) GetAdmin(c *gin.Context) {
	id, ok := feedbackID(c, "id")
	if !ok {
		return
	}
	item, err := repository.NewFeedbackRepository(h.adminDB).Get(c.Request.Context(), id)
	feedbackResult(c, item, err)
}
func (h *FeedbackHandler) UpdateAdmin(c *gin.Context) {
	id, ok := feedbackID(c, "id")
	if !ok {
		return
	}
	var p model.FeedbackPatch
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		feedbackError(c, 400, "更新参数无效", "validation_error")
		return
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		feedbackError(c, 400, "更新参数无效", "validation_error")
		return
	}
	if p.Status != nil && !model.ValidFeedbackStatus(*p.Status) {
		feedbackError(c, 400, "状态无效", "validation_error")
		return
	}
	for _, field := range []*string{p.AdminReply, p.AdminNote} {
		if field != nil {
			*field = strings.TrimSpace(*field)
			if !validFeedbackText(*field, 0, 5000) {
				feedbackError(c, 400, "回复和备注不能超过 5000 字", "validation_error")
				return
			}
		}
	}
	item, err := repository.NewFeedbackRepository(h.adminDB).Update(c.Request.Context(), id, getUserID(c), p)
	feedbackResult(c, item, err)
}
func (h *FeedbackHandler) DeleteAdmin(c *gin.Context) {
	id, ok := feedbackID(c, "id")
	if !ok {
		return
	}
	err := repository.NewFeedbackRepository(h.adminDB).Delete(c.Request.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		feedbackError(c, 404, "反馈不存在", "not_found")
		return
	}
	if err != nil {
		feedbackInternal(c, err)
		return
	}
	h.cleanup(id)
	c.JSON(200, gin.H{"deleted": true})
}
func (h *FeedbackHandler) GetAttachment(c *gin.Context) {
	uid := getUserID(c)
	h.serveAttachment(c, h.repo.WithCtx(c), &uid)
}
func (h *FeedbackHandler) GetAdminAttachment(c *gin.Context) {
	h.serveAttachment(c, repository.NewFeedbackRepository(h.adminDB), nil)
}
func (h *FeedbackHandler) serveAttachment(c *gin.Context, repo *repository.FeedbackRepository, uid *int) {
	id, ok := feedbackID(c, "id")
	if !ok {
		return
	}
	aid, ok := feedbackID(c, "attachment_id")
	if !ok {
		return
	}
	a, err := repo.Attachment(c.Request.Context(), id, aid, uid)
	if errors.Is(err, sql.ErrNoRows) {
		feedbackError(c, 404, "附件不存在", "not_found")
		return
	}
	if err != nil {
		feedbackInternal(c, err)
		return
	}
	path, err := feedback.AttachmentPath(h.baseDir, id, a.StorageKey)
	if err != nil {
		feedbackError(c, 404, "附件不存在", "not_found")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		feedbackError(c, 404, "附件不存在", "not_found")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		feedbackError(c, 404, "附件不存在", "not_found")
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Authorization")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("Content-Disposition", fmt.Sprintf(`inline; filename="feedback-%d-%d%s"`, id, aid, filepath.Ext(a.StorageKey)))
	c.DataFromReader(200, info.Size(), a.ContentType, f, nil)
}
