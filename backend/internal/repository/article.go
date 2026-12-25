package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/pdfextract"
	"github.com/bytedance/rss-pal/internal/repository/ctxkey"
	"github.com/lib/pq"
)

// ArticleFilter captures the dimensions used by both the article list
// query and the sidebar counts. Keeping these together guarantees the
// sidebar tag counts equal what the list returns under the same filter.
type ArticleFilter struct {
	UserID     int
	FeedID     *int
	UnreadOnly bool
	SavedOnly  bool
	TagID      *int // when non-nil, only articles bound to this tag by UserID
	Untagged   bool // when true, only articles with zero manual tags by UserID
}

// buildArticleFilterSQL returns SQL fragments that callers splice into a
// query operating on the `articles` table (must be aliased as `articles`
// or `a` — the helper emits both forms via the alias arg).
// nextArg is the next positional placeholder index to start at, given
// that callers may have placed other args before the filter args.
func buildArticleFilterSQL(f ArticleFilter, alias string, nextArg int) (
	joinSQL string,
	whereFragments []string,
	args []any,
	finalArg int,
) {
	args = []any{}
	userArg := nextArg
	// Reading-progress join is always emitted because unread filter and
	// is_read field both need it. Caller already aliases reading-progress
	// result as `rp`.
	joinSQL = fmt.Sprintf(`
LEFT JOIN reading_progress rp ON %s.id = rp.article_id AND rp.user_id = $%d`, alias, nextArg)
	args = append(args, f.UserID)
	nextArg++

	// Per-user hide overlay: hidden articles are filtered from every list
	// surface that goes through this helper.
	joinSQL += fmt.Sprintf(`
LEFT JOIN hidden_articles ha ON %s.id = ha.article_id AND ha.user_id = $%d`, alias, nextArg)
	args = append(args, f.UserID)
	nextArg++
	whereFragments = append(whereFragments, "ha.id IS NULL")

	if f.FeedID != nil {
		whereFragments = append(whereFragments, fmt.Sprintf("%s.feed_id = $%d", alias, nextArg))
		args = append(args, *f.FeedID)
		nextArg++
	}
	if f.UnreadOnly {
		whereFragments = append(whereFragments, "COALESCE(rp.is_completed, false) = false")
	}
	if f.SavedOnly {
		joinSQL += fmt.Sprintf(`
LEFT JOIN user_preferences up_save ON %s.id = up_save.article_id AND up_save.user_id = $%d AND up_save.signal_type = 'save'`, alias, userArg) // reuse user_id arg
		// Note: we don't append user_id again because we already pushed it
		// for the rp join. But we DO need a literal 1.0 arg.
		whereFragments = append(whereFragments, fmt.Sprintf("up_save.signal_value = $%d", nextArg))
		args = append(args, 1.0)
		nextArg++
	}
	if f.TagID != nil {
		whereFragments = append(whereFragments, fmt.Sprintf(
			`EXISTS (SELECT 1 FROM article_user_tags aut
                 WHERE aut.article_id = %s.id
                   AND aut.user_id = $%d
                   AND aut.tag_id = $%d)`, alias, nextArg, nextArg+1))
		args = append(args, f.UserID, *f.TagID)
		nextArg += 2
	}
	if f.Untagged {
		whereFragments = append(whereFragments, fmt.Sprintf(
			`NOT EXISTS (SELECT 1 FROM article_user_tags aut
                     WHERE aut.article_id = %s.id
                       AND aut.user_id = $%d)`, alias, nextArg))
		args = append(args, f.UserID)
		nextArg++
	}
	finalArg = nextArg
	return
}

type ArticleRepository struct {
	db        Querier
	summaryDB *sql.DB
	// tocDB is the app pool used for the autonomous article-TOC lease and cache
	// writes. It stays off summaryDB on purpose: summaryDB is the bypass pool
	// (admin connection) and these writes must remain subject to RLS.
	tocDB *sql.DB
	// imageBaseDir is the root for PDF clip image storage. Callers that
	// need Delete() to clean image dirs MUST call SetImageBaseDir at
	// startup. Forgetting silently turns image cleanup into a no-op.
	imageBaseDir string
}

func NewArticleRepository(db *sql.DB) *ArticleRepository {
	return &ArticleRepository{db: db, summaryDB: db, tocDB: db}
}

// WithCtx returns a repository view bound to the per-request transaction
// stashed under ctxkey.Tx by RLSTxMiddleware. Falls back to the underlying
// handle if no tx is present (e.g. worker code, tests that bypass
// middleware). ctxkey.CtxGetter is a structural interface so we accept
// *gin.Context without importing gin from the repository package.
func (r *ArticleRepository) WithCtx(c ctxkey.CtxGetter) *ArticleRepository {
	if v, ok := c.Get(ctxkey.Tx); ok {
		if q, ok := v.(Querier); ok {
			return &ArticleRepository{db: q, summaryDB: r.summaryDB, tocDB: r.tocDB, imageBaseDir: r.imageBaseDir}
		}
	}
	return r
}

// SetImageBaseDir tells the repo where PDF clip images live, so Delete
// can clean them up. Pass the same value as config.Backup.Dir.
func (r *ArticleRepository) SetImageBaseDir(path string) {
	r.imageBaseDir = path
}

// Delete removes the article row and best-effort cleans up its PDF image
// directory under imageBaseDir (no-op if SetImageBaseDir was never called).
//
// SECURITY: Delete does NOT enforce ownership — callers MUST verify the
// caller's user owns the article before invoking this. Most other methods
// in this file enforce it at the SQL level; Delete intentionally does
// not, to keep the cleanup path single-purpose. See the article handler
// in internal/api for the ownership check.
//
// Image cleanup runs AFTER the DB commit; a concurrent GET on
// /api/articles/:id/images/:idx may briefly succeed even after the row
// is gone. Acceptable since no UI references the deleted article.
//
// NOTE: child rows cascaded by parent_article_id FK ON DELETE CASCADE do
// NOT have their image dirs cleaned by this call. Safe today because PDF
// clip articles are never link_set parents (PDFs don't set
// links_extendable=true). If that ever changes, expand cleanup to all
// affected article IDs.
func (r *ArticleRepository) Delete(id int) error {
	if _, err := r.db.Exec(`DELETE FROM articles WHERE id = $1`, id); err != nil {
		return err
	}
	if r.imageBaseDir != "" {
		_ = pdfextract.RemoveImageDir(r.imageBaseDir, id) // best-effort
	}
	return nil
}

func (r *ArticleRepository) scanArticle(rows *sql.Rows) ([]model.Article, error) {
	var articles []model.Article
	for rows.Next() {
		var a model.Article
		var content, summaryBrief, summaryDetailed, feedTitle, mediaURL, mediaType, kind sql.NullString
		var mediaDuration sql.NullInt64
		var isRead sql.NullBool
		var linksExtendable sql.NullBool
		var parentArticleID sql.NullInt64
		var processingState, processingError, editorNote sql.NullString
		var prerankScore sql.NullFloat64
		err := rows.Scan(&a.ID, &a.FeedID, &a.Title, &a.URL, &content, &a.PublishedAt, &summaryBrief, &summaryDetailed, &a.FetchedAt, &a.WordCount, &a.ReadingMinutes, &mediaURL, &mediaType, &mediaDuration, &feedTitle, &isRead, &linksExtendable, &parentArticleID, &processingState, &processingError, &prerankScore, &editorNote, &kind)
		if err != nil {
			return nil, err
		}
		a.Content = content.String
		a.SummaryBrief = summaryBrief.String
		a.SummaryDetailed = summaryDetailed.String
		a.FeedTitle = feedTitle.String
		a.IsRead = isRead.Bool
		a.Kind = kind.String
		if linksExtendable.Valid {
			v := linksExtendable.Bool
			a.LinksExtendable = &v
		}
		if parentArticleID.Valid {
			v := int(parentArticleID.Int64)
			a.ParentArticleID = &v
		}
		a.ProcessingState = processingState.String
		a.ProcessingError = processingError.String
		if prerankScore.Valid {
			v := prerankScore.Float64
			a.PrerankScore = &v
		}
		a.EditorNote = editorNote.String
		a.MediaURL = mediaURL.String
		a.MediaType = mediaType.String
		a.MediaDurationSeconds = int(mediaDuration.Int64)
		a.ResolveSource()
		articles = append(articles, a)
	}
	return articles, nil
}

func (r *ArticleRepository) scanArticleNoFeedTitle(rows *sql.Rows) ([]model.Article, error) {
	var articles []model.Article
	for rows.Next() {
		var a model.Article
		var content, summaryBrief, summaryDetailed, mediaURL, mediaType, kind sql.NullString
		var mediaDuration sql.NullInt64
		var linksExtendable sql.NullBool
		var parentArticleID sql.NullInt64
		var processingState, processingError, editorNote sql.NullString
		var prerankScore sql.NullFloat64
		err := rows.Scan(&a.ID, &a.FeedID, &a.Title, &a.URL, &content, &a.PublishedAt, &summaryBrief, &summaryDetailed, &a.FetchedAt, &a.WordCount, &a.ReadingMinutes, &mediaURL, &mediaType, &mediaDuration, &linksExtendable, &parentArticleID, &processingState, &processingError, &prerankScore, &editorNote, &kind)
		if err != nil {
			return nil, err
		}
		a.Content = content.String
		a.SummaryBrief = summaryBrief.String
		a.SummaryDetailed = summaryDetailed.String
		a.Kind = kind.String
		if linksExtendable.Valid {
			v := linksExtendable.Bool
			a.LinksExtendable = &v
		}
		if parentArticleID.Valid {
			v := int(parentArticleID.Int64)
			a.ParentArticleID = &v
		}
		a.ProcessingState = processingState.String
		a.ProcessingError = processingError.String
		if prerankScore.Valid {
			v := prerankScore.Float64
			a.PrerankScore = &v
		}
		a.EditorNote = editorNote.String
		a.MediaURL = mediaURL.String
		a.MediaType = mediaType.String
		a.MediaDurationSeconds = int(mediaDuration.Int64)
		a.ResolveSource()
		articles = append(articles, a)
	}
	return articles, nil
}

// scanArticleWithParentTitle is like scanArticleNoFeedTitle but expects an
// extra trailing column `parent_title` from a JOIN against the parent article.
// Used by GetLinkSetRecommendations primary and fallback queries.
func (r *ArticleRepository) scanArticleWithParentTitle(rows *sql.Rows) ([]model.Article, error) {
	var articles []model.Article
	for rows.Next() {
		var a model.Article
		var content, summaryBrief, summaryDetailed, mediaURL, mediaType, parentTitle, kind sql.NullString
		var mediaDuration sql.NullInt64
		var linksExtendable sql.NullBool
		var parentArticleID sql.NullInt64
		var processingState, processingError, editorNote sql.NullString
		var prerankScore sql.NullFloat64
		err := rows.Scan(
			&a.ID, &a.FeedID, &a.Title, &a.URL, &content, &a.PublishedAt,
			&summaryBrief, &summaryDetailed, &a.FetchedAt, &a.WordCount,
			&a.ReadingMinutes, &mediaURL, &mediaType, &mediaDuration,
			&linksExtendable, &parentArticleID, &processingState, &processingError,
			&prerankScore, &editorNote, &kind, &parentTitle,
		)
		if err != nil {
			return nil, err
		}
		a.Content = content.String
		a.SummaryBrief = summaryBrief.String
		a.SummaryDetailed = summaryDetailed.String
		a.Kind = kind.String
		if linksExtendable.Valid {
			v := linksExtendable.Bool
			a.LinksExtendable = &v
		}
		if parentArticleID.Valid {
			v := int(parentArticleID.Int64)
			a.ParentArticleID = &v
		}
		a.ProcessingState = processingState.String
		a.ProcessingError = processingError.String
		if prerankScore.Valid {
			v := prerankScore.Float64
			a.PrerankScore = &v
		}
		a.EditorNote = editorNote.String
		a.MediaURL = mediaURL.String
		a.MediaType = mediaType.String
		a.MediaDurationSeconds = int(mediaDuration.Int64)
		a.ParentTitle = parentTitle.String
		a.ResolveSource()
		articles = append(articles, a)
	}
	return articles, nil
}

// SortMode selects which timestamp orders the /articles list:
//   - SortPublished: the smart published_at sort with a 7-day fetched-at
//     floor that bubbles freshly-subscribed backlog briefly to the top.
//     Reflects when content was *authored* — the default for chronological
//     RSS reading.
//   - SortCaptured: strict fetched_at DESC. Reflects when *we* saw an
//     article. The bookmarklet capture path uses this so freshly saved
//     items always surface at the top, regardless of the underlying
//     tweet's posting time.
type SortMode int

const (
	SortPublished SortMode = iota
	SortCaptured
)

// SortDir selects ascending vs descending for the chosen SortMode. Defaults
// to SortDesc; SortAsc is exposed so the UI can flip per field independently.
type SortDir int

const (
	SortDesc SortDir = iota
	SortAsc
)

func (d SortDir) sql() string {
	if d == SortAsc {
		return "ASC"
	}
	return "DESC"
}

const (
	ArticleAliasFormal  = "articles"
	ArticleAliasExplore = "explore_articles"
)

// ArticleOrderClause is the single source of truth for chronological article
// ordering. The alias is deliberately restricted to internal constants: it is
// interpolated into SQL and must never accept request input.
func ArticleOrderClause(alias string, sort SortMode, dir SortDir) string {
	if alias != ArticleAliasFormal && alias != ArticleAliasExplore {
		return ""
	}
	keys := articleSortExpressions(alias, sort)
	for i := range keys {
		keys[i] += " " + dir.sql()
	}
	return "ORDER BY " + strings.Join(keys, ", ")
}

// Shared timestamp keys for list sorting and inclusive read-range boundaries.
func articleSortExpressions(alias string, sort SortMode) []string {
	if sort == SortCaptured {
		return []string{alias + ".fetched_at"}
	}
	return []string{
		fmt.Sprintf("DATE_TRUNC('day', GREATEST(COALESCE(%s.published_at, %s.fetched_at), %s.fetched_at - INTERVAL '7 days'))", alias, alias, alias),
		fmt.Sprintf("COALESCE(%s.published_at, %s.fetched_at)", alias, alias),
	}
}

const MaxArticleListLimit = 100

func NormalizeArticleListLimit(limit int) int {
	if limit <= 0 {
		return 20
	}
	if limit > MaxArticleListLimit {
		return MaxArticleListLimit
	}
	return limit
}

func (r *ArticleRepository) GetAll(limit, offset int, feedID *int, unreadOnly bool, savedOnly bool, userID int, tagID *int, untagged bool, sort SortMode, dir SortDir) ([]model.Article, error) {
	limit = NormalizeArticleListLimit(limit)
	if offset < 0 {
		offset = 0
	}
	// Keep the shared scanner shape without reading TOASTed body/summary columns.
	filter := ArticleFilter{
		UserID:     userID,
		FeedID:     feedID,
		UnreadOnly: unreadOnly,
		SavedOnly:  savedOnly,
		TagID:      tagID,
		Untagged:   untagged,
	}
	joins, whereFrags, args, nextArg := buildArticleFilterSQL(filter, "articles", 1)

	query := `SELECT articles.id, articles.feed_id, articles.title, articles.url, NULL::text AS content, articles.published_at, articles.summary_brief, NULL::text AS summary_detailed, articles.fetched_at, articles.word_count, articles.reading_minutes, articles.media_url, articles.media_type, articles.media_duration_seconds, feeds.title as feed_title, COALESCE(rp.is_completed, false) as is_read, articles.links_extendable, articles.parent_article_id, articles.processing_state, COALESCE(articles.processing_error, '') as processing_error, articles.prerank_score, articles.editor_note, articles.kind
FROM articles
JOIN feeds ON articles.feed_id = feeds.id` + joins

	// Only return articles from this user's subscriptions.
	allFrags := append([]string{"(feeds.owner_id = $1)"}, whereFrags...)

	if len(allFrags) > 0 {
		query += " WHERE " + allFrags[0]
		for i := 1; i < len(allFrags); i++ {
			query += " AND " + allFrags[i]
		}
	}

	query += fmt.Sprintf(" %s LIMIT $%d OFFSET $%d", ArticleOrderClause(ArticleAliasFormal, sort, dir)+", articles.id "+dir.sql(), nextArg, nextArg+1)
	args = append(args, limit, offset)

	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return r.scanArticle(rows)
}

func (r *ArticleRepository) GetByID(id, userID int) (*model.Article, error) {
	query := `
		SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at, a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count, a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds, f.title as feed_title, a.links_extendable, a.link_set_suggested, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind, a.image_dimensions, a.summary_generation
		FROM articles a
		JOIN feeds f ON a.feed_id = f.id
		WHERE a.id = $1 AND (f.owner_id = $2)`
	var a model.Article
	var content, summaryBrief, summaryDetailed, feedTitle, mediaURL, mediaType, kind sql.NullString
	var mediaDuration sql.NullInt64
	var linksExtendable, linkSetSuggested sql.NullBool
	var parentArticleID sql.NullInt64
	var processingState, processingError, editorNote sql.NullString
	var prerankScore sql.NullFloat64
	var imageDimensions, summaryGeneration []byte
	err := r.db.QueryRow(query, id, userID).Scan(&a.ID, &a.FeedID, &a.Title, &a.URL, &content, &a.PublishedAt, &summaryBrief, &summaryDetailed, &a.FetchedAt, &a.WordCount, &a.ReadingMinutes, &mediaURL, &mediaType, &mediaDuration, &feedTitle, &linksExtendable, &linkSetSuggested, &parentArticleID, &processingState, &processingError, &prerankScore, &editorNote, &kind, &imageDimensions, &summaryGeneration)
	if err != nil {
		return nil, err
	}
	a.Content = content.String
	a.SummaryBrief = summaryBrief.String
	a.SummaryDetailed = summaryDetailed.String
	if len(summaryGeneration) > 0 {
		_ = json.Unmarshal(summaryGeneration, &a.SummaryGeneration)
	}
	a.FeedTitle = feedTitle.String
	a.Kind = kind.String
	if linksExtendable.Valid {
		v := linksExtendable.Bool
		a.LinksExtendable = &v
	}
	if linkSetSuggested.Valid {
		v := linkSetSuggested.Bool
		a.LinkSetSuggested = &v
	}
	if parentArticleID.Valid {
		v := int(parentArticleID.Int64)
		a.ParentArticleID = &v
	}
	a.ProcessingState = processingState.String
	a.ProcessingError = processingError.String
	if prerankScore.Valid {
		v := prerankScore.Float64
		a.PrerankScore = &v
	}
	a.EditorNote = editorNote.String
	a.MediaURL = mediaURL.String
	a.MediaType = mediaType.String
	a.MediaDurationSeconds = int(mediaDuration.Int64)
	a.ImageDimensions = decodeImageDimensions(imageDimensions)
	a.ResolveSource()
	return &a, nil
}

// decodeImageDimensions parses the JSONB column into a typed map. Returns
// nil on empty / parse failure so the frontend sees omitempty and falls
// back to the no-dimensions render path.
func decodeImageDimensions(raw []byte) map[string][2]int {
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string][2]int)
	if err := json.Unmarshal(raw, &out); err != nil || len(out) == 0 {
		return nil
	}
	return out
}

// GetByIDWithFeedType returns the article alongside its feed's feed_type
// (e.g., "rss" / "clip" / "youtube"). Used by the article handler to derive
// the from_bookmarklet response field without modifying model.Article.
func (r *ArticleRepository) GetByIDWithFeedType(id, userID int) (*model.Article, string, error) {
	query := `
		SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at, a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count, a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds, f.title as feed_title, f.feed_type, a.links_extendable, a.link_set_suggested, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind, a.image_dimensions, a.summary_generation, p.title, COALESCE(cn.capture_note, '')
		FROM articles a
		JOIN feeds f ON a.feed_id = f.id
		LEFT JOIN articles p ON p.id = a.parent_article_id AND p.feed_id = a.feed_id
		LEFT JOIN article_capture_notes cn ON cn.article_id=a.id AND cn.user_id=$2
		WHERE a.id = $1 AND (f.owner_id = $2)`
	var a model.Article
	var content, summaryBrief, summaryDetailed, feedTitle, feedType, mediaURL, mediaType, kind sql.NullString
	var mediaDuration sql.NullInt64
	var linksExtendable, linkSetSuggested sql.NullBool
	var parentArticleID sql.NullInt64
	var processingState, processingError, editorNote sql.NullString
	var prerankScore sql.NullFloat64
	var imageDimensions, summaryGeneration []byte
	var parentTitle sql.NullString
	err := r.db.QueryRow(query, id, userID).Scan(
		&a.ID, &a.FeedID, &a.Title, &a.URL, &content, &a.PublishedAt,
		&summaryBrief, &summaryDetailed, &a.FetchedAt, &a.WordCount, &a.ReadingMinutes,
		&mediaURL, &mediaType, &mediaDuration,
		&feedTitle, &feedType,
		&linksExtendable, &linkSetSuggested, &parentArticleID, &processingState, &processingError, &prerankScore, &editorNote, &kind, &imageDimensions, &summaryGeneration, &parentTitle, &a.CaptureNote,
	)
	if err != nil {
		return nil, "", err
	}
	a.ParentTitle = parentTitle.String
	a.Content = content.String
	a.SummaryBrief = summaryBrief.String
	a.SummaryDetailed = summaryDetailed.String
	if len(summaryGeneration) > 0 {
		_ = json.Unmarshal(summaryGeneration, &a.SummaryGeneration)
	}
	a.FeedTitle = feedTitle.String
	a.Kind = kind.String
	if linksExtendable.Valid {
		v := linksExtendable.Bool
		a.LinksExtendable = &v
	}
	if linkSetSuggested.Valid {
		v := linkSetSuggested.Bool
		a.LinkSetSuggested = &v
	}
	if parentArticleID.Valid {
		v := int(parentArticleID.Int64)
		a.ParentArticleID = &v
	}
	a.ProcessingState = processingState.String
	a.ProcessingError = processingError.String
	if prerankScore.Valid {
		v := prerankScore.Float64
		a.PrerankScore = &v
	}
	a.EditorNote = editorNote.String
	a.MediaURL = mediaURL.String
	a.MediaType = mediaType.String
	a.MediaDurationSeconds = int(mediaDuration.Int64)
	a.ImageDimensions = decodeImageDimensions(imageDimensions)
	a.ResolveSource()
	return &a, feedType.String, nil
}

func (r *ArticleRepository) Create(article *model.Article) error {
	_, err := r.createArticle(article, false, "")
	return err
}

func (r *ArticleRepository) CreateSubscriptionArticle(article *model.Article, guid string) (bool, error) {
	return r.createArticle(article, true, guid)
}

func (r *ArticleRepository) createArticle(article *model.Article, ignoreDuplicate bool, guid string) (bool, error) {
	query := `INSERT INTO articles (feed_id, title, url, content, published_at, word_count, reading_minutes, media_url, media_type, media_duration_seconds, parent_article_id, processing_state, prerank_score, editor_note, is_clip, kind, subscription_item_key) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17) RETURNING id, fetched_at`
	if ignoreDuplicate {
		query = strings.Replace(query, " RETURNING", " ON CONFLICT DO NOTHING RETURNING", 1)
	}
	mediaURL := nullableString(article.MediaURL)
	mediaType := nullableString(article.MediaType)
	mediaDuration := nullableInt(article.MediaDurationSeconds)
	var parentArticleID sql.NullInt64
	if article.ParentArticleID != nil {
		parentArticleID = sql.NullInt64{Int64: int64(*article.ParentArticleID), Valid: true}
	}
	var prerankScore sql.NullFloat64
	if article.PrerankScore != nil {
		prerankScore = sql.NullFloat64{Float64: *article.PrerankScore, Valid: true}
	}
	state := article.ProcessingState
	if state == "" {
		state = "ready"
	}
	kind := article.Kind
	if kind == "" {
		kind = "article"
	}
	err := r.db.QueryRow(query, article.FeedID, article.Title, article.URL, article.Content, article.PublishedAt, article.WordCount, article.ReadingMinutes, mediaURL, mediaType, mediaDuration, parentArticleID, state, prerankScore, article.EditorNote, article.IsClip, kind, subscriptionItemKey(guid)).Scan(&article.ID, &article.FetchedAt)
	if ignoreDuplicate && err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// nullableString returns a sql.NullString that's NULL when s is empty.
func nullableString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

// nullableInt returns a sql.NullInt64 that's NULL when n is zero.
func nullableInt(n int) sql.NullInt64 {
	if n == 0 {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(n), Valid: true}
}

// UpdateMediaIfNull fills the three media columns for an existing row, but
// only when media_url is currently NULL. Idempotent: subsequent calls on a
// row that already has media are no-ops. Used by the worker to backfill
// historical podcast episodes the first time we see them after this feature
// ships, without overwriting hand-edited or richer data.
func (r *ArticleRepository) UpdateMediaIfNull(feedID int, url, mediaURL, mediaType string, durationSeconds int) error {
	if mediaURL == "" {
		return nil
	}
	_, err := r.db.Exec(`
		UPDATE articles
		SET media_url = $3, media_type = $4, media_duration_seconds = $5
		WHERE feed_id = $1 AND url = $2 AND media_url IS NULL
	`, feedID, url, mediaURL, nullableString(mediaType), nullableInt(durationSeconds))
	return err
}

// UpdateMedia refreshes media metadata for an explicitly re-captured article.
// Unlike background backfill, a user-initiated capture is authoritative and
// may replace an obsolete media URL.
func (r *ArticleRepository) UpdateMedia(articleID int, mediaURL, mediaType string, durationSeconds int) error {
	_, err := r.db.Exec(`
		UPDATE articles
		SET media_url = $2,
		    media_type = $3,
		    media_duration_seconds = $4,
		    transcript_fetched_at = NULL,
            transcript_retry_started_at = NULL, transcript_next_attempt_at = NULL, transcript_retry_attempts = 0
		WHERE id = $1
	`, articleID, nullableString(mediaURL), nullableString(mediaType), nullableInt(durationSeconds))
	return err
}

func (r *ArticleRepository) Exists(feedID int, url string) (bool, error) {
	query := `SELECT EXISTS(SELECT 1 FROM articles WHERE feed_id = $1 AND url = $2)`
	var exists bool
	err := r.db.QueryRow(query, feedID, url).Scan(&exists)
	return exists, err
}

// SubscriptionArticleURL finds the stored URL for a feed item. Prefer the
// stable ID so a URL change doesn't reprocess an already known article.
func (r *ArticleRepository) SubscriptionArticleURL(feedID int, articleURL, guid string) (string, error) {
	var storedURL string
	err := r.db.QueryRow(`
		SELECT url FROM articles
		WHERE feed_id = $1 AND (url = $2 OR subscription_item_key = $3)
		ORDER BY (subscription_item_key = $3) DESC NULLS LAST
		LIMIT 1`, feedID, articleURL, subscriptionItemKey(guid)).Scan(&storedURL)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return storedURL, err
}

// RememberSubscriptionGUID learns the identity when a pre-upgrade article's
// URL still appears in its feed. The unique index arbitrates concurrent claims.
func (r *ArticleRepository) RememberSubscriptionGUID(feedID int, articleURL, guid string) error {
	key := subscriptionItemKey(guid)
	if key == nil {
		return nil
	}
	_, err := r.db.Exec(`
		UPDATE articles SET subscription_item_key = $3
		WHERE feed_id = $1 AND url = $2 AND subscription_item_key IS NULL
		  AND parent_article_id IS NULL AND NOT is_clip
		  AND NOT EXISTS (
			SELECT 1 FROM articles WHERE feed_id = $1 AND subscription_item_key = $3
		  )`, feedID, articleURL, key)
	return err
}

func subscriptionItemKey(guid string) any {
	guid = strings.TrimSpace(guid)
	if guid == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(guid))
	return sum[:]
}

// FindByOwnerAndURL returns the article matching exactURL within any feed
// owned by ownerID. Returns (nil, nil) if no match. Caller is responsible
// for passing a normalized URL (see util.NormalizeURL).
func (r *ArticleRepository) FindByOwnerAndURL(ownerID int, exactURL string) (*model.Article, error) {
	query := `
		SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at, a.summary_brief, a.summary_detailed, a.fetched_at, a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind
		FROM articles a
		JOIN feeds f ON a.feed_id = f.id
		WHERE (f.owner_id = $1) AND a.url = $2
		ORDER BY a.fetched_at DESC
		LIMIT 1
	`
	var a model.Article
	var content, summaryBrief, summaryDetailed, kind sql.NullString
	var linksExtendable sql.NullBool
	var parentArticleID sql.NullInt64
	var processingState, processingError, editorNote sql.NullString
	var prerankScore sql.NullFloat64
	err := r.db.QueryRow(query, ownerID, exactURL).Scan(
		&a.ID, &a.FeedID, &a.Title, &a.URL, &content, &a.PublishedAt,
		&summaryBrief, &summaryDetailed, &a.FetchedAt,
		&linksExtendable, &parentArticleID, &processingState, &processingError, &prerankScore, &editorNote, &kind,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	a.Content = content.String
	a.SummaryBrief = summaryBrief.String
	a.SummaryDetailed = summaryDetailed.String
	if linksExtendable.Valid {
		v := linksExtendable.Bool
		a.LinksExtendable = &v
	}
	if parentArticleID.Valid {
		v := int(parentArticleID.Int64)
		a.ParentArticleID = &v
	}
	a.ProcessingState = processingState.String
	a.ProcessingError = processingError.String
	if prerankScore.Valid {
		v := prerankScore.Float64
		a.PrerankScore = &v
	}
	a.EditorNote = editorNote.String
	a.Kind = kind.String
	a.ResolveSource()
	return &a, nil
}

// UpdateSummary writes brief+detailed summaries. If the article was in
// processing_state='processing' (a link_set child whose content fetch
// completed and is now being summarised), transition it to 'ready'.
// Non-link_set articles default to 'ready' from creation, so the CASE
// is a no-op for them.
func (r *ArticleRepository) UpdateSummary(id int, summaryBrief, summaryDetailed string) error {
	_, err := r.db.Exec(`
		UPDATE articles
		SET summary_generation = NULL, summary_brief = $1,
		    summary_detailed = $2,
		    processing_state = CASE
		        WHEN processing_state = 'processing' THEN 'ready'
		        ELSE processing_state
		    END
		WHERE id = $3
	`, summaryBrief, summaryDetailed, id)
	return err
}

// UpdateSummaryIfContentUnchanged writes generated summaries only when the
// article content still matches the snapshot used to generate them.
func (r *ArticleRepository) UpdateSummaryIfContentUnchanged(id int, expectedContent, summaryBrief, summaryDetailed string) (bool, error) {
	result, err := r.db.Exec(`
		UPDATE articles
		SET summary_generation = NULL, summary_brief = $1,
		    summary_detailed = $2,
		    processing_state = CASE
		        WHEN processing_state = 'processing' THEN 'ready'
		        ELSE processing_state
		    END
		WHERE id = $3
		  AND content IS NOT DISTINCT FROM $4
	`, summaryBrief, summaryDetailed, id, expectedContent)
	if err != nil {
		return false, err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return rowsAffected > 0, nil
}

func (r *ArticleRepository) UpdateContent(id int, content string, wordCount, readingMinutes int) error {
	_, err := r.db.Exec(`UPDATE articles SET content = $1, word_count = $2, reading_minutes = $3, refetch_attempts = 0, refetch_retry_started_at = NULL, refetch_next_attempt_at = NULL,
        summary_brief = CASE WHEN content IS DISTINCT FROM $1 THEN NULL ELSE summary_brief END,
        summary_detailed = CASE WHEN content IS DISTINCT FROM $1 THEN NULL ELSE summary_detailed END,
		processing_state = CASE WHEN processing_state IN ('queued','failed') AND $1<>'' THEN 'ready' ELSE processing_state END,
		processing_error = CASE WHEN processing_state IN ('queued','failed') AND $1<>'' THEN '' ELSE processing_error END
		WHERE id = $4`, content, wordCount, readingMinutes, id)
	return err
}

func (r *ArticleRepository) UpdateEnrichedContentIfChanged(feedID int, articleURL, content string, wordCount, readingMinutes int) (bool, error) {
	result, err := r.db.Exec(`
		UPDATE articles
		SET content = $3,
		    word_count = $4,
		    reading_minutes = $5,
		    summary_brief = NULL,
		    summary_detailed = NULL,
		    refetch_attempts = 0, refetch_retry_started_at = NULL, refetch_next_attempt_at = NULL
		WHERE feed_id = $1
		  AND url = $2
		  AND parent_article_id IS NULL
		  AND NOT is_clip
		  AND content IS DISTINCT FROM $3
	`, feedID, articleURL, content, wordCount, readingMinutes)
	if err != nil {
		return false, err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return rowsAffected > 0, nil
}

// UpdateTitle overwrites the article's title. Used when a bookmarklet
// re-capture refreshes a Twitter article's content — the new title from
// the tweet's first-clause heuristic should replace whatever stale title
// the previous capture left behind.
func (r *ArticleRepository) UpdateTitle(id int, title string) error {
	_, err := r.db.Exec(`UPDATE articles SET title = $1 WHERE id = $2`, title, id)
	return err
}

// GetMediaArticlesWithoutTranscript returns up to limit video/audio
// articles that have not yet had a transcript fetch attempt.
func (r *ArticleRepository) GetMediaArticlesWithoutTranscript(limit int) ([]model.Article, error) {
	query := `
		SELECT id, feed_id, title, url, content, published_at, summary_brief, summary_detailed, fetched_at, word_count, reading_minutes, media_url, media_type, media_duration_seconds, links_extendable, parent_article_id, processing_state, COALESCE(processing_error, '') as processing_error, prerank_score, editor_note, kind
		FROM articles
		WHERE transcript_fetched_at IS NULL
          AND (transcript_next_attempt_at IS NULL OR transcript_next_attempt_at <= statement_timestamp())
          AND (transcript_retry_started_at IS NULL OR transcript_retry_started_at + interval '72 hours' > statement_timestamp())
		  AND media_type IS NOT NULL
		  AND (media_type LIKE 'video/%' OR media_type LIKE 'audio/%')
		ORDER BY fetched_at DESC
		LIMIT $1
	`
	rows, err := r.db.Query(query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return r.scanArticleNoFeedTitle(rows)
}

// UpdateContentAndResetSummary atomically updates content + recomputed
// metrics, clears any existing summary, and stamps transcript_fetched_at.
// Used when transcript fetching succeeds. Clearing the summary is what
// feeds the article back to backfillSummaries on the next worker cycle.
func (r *ArticleRepository) UpdateContentAndResetSummary(id int, content string, wordCount, readingMinutes int) error {
	return r.UpdateTranscriptContent(id, content, wordCount, readingMinutes, 0)
}

func (r *ArticleRepository) UpdateTranscriptContent(id int, content string, wordCount, readingMinutes, durationSeconds int) error {
	_, err := r.db.Exec(`
		UPDATE articles
		SET content = $1,
		    transcript_retry_started_at = NULL, transcript_next_attempt_at = NULL, transcript_retry_attempts = 0,
		    word_count = $2,
		    reading_minutes = $3,
		    media_duration_seconds = CASE WHEN $5 > 0 THEN $5 ELSE media_duration_seconds END,
		    summary_brief = NULL,
		    summary_detailed = NULL,
		    transcript_fetched_at = NOW(),
		    refetch_attempts = 0
		WHERE id = $4
	`, content, wordCount, readingMinutes, id, durationSeconds)
	return err
}

// MarkTranscriptFetchAttempted records that we tried and failed to find
// a transcript for the article, preventing retries.
func (r *ArticleRepository) MarkTranscriptFetchAttempted(id int) error {
	_, err := r.db.Exec(`UPDATE articles SET transcript_fetched_at = NOW(), transcript_retry_started_at = NULL, transcript_next_attempt_at = NULL, transcript_retry_attempts = 0 WHERE id = $1`, id)
	return err
}

func (r *ArticleRepository) UpdatePublishedAtIfNull(feedID int, url string, publishedAt *time.Time) error {
	if publishedAt == nil {
		return nil
	}
	query := `UPDATE articles SET published_at = $1 WHERE feed_id = $2 AND url = $3 AND published_at IS NULL`
	_, err := r.db.Exec(query, publishedAt, feedID, url)
	return err
}

// UpdateArticlePublishedAtIfNull preserves existing dates and uses the caller's
// RLS transaction through WithCtx. TIMESTAMP columns store UTC wall time.
func (r *ArticleRepository) UpdateArticlePublishedAtIfNull(id int, publishedAt *time.Time) error {
	if publishedAt == nil {
		return nil
	}
	_, err := r.db.Exec(`UPDATE articles SET published_at=$1 WHERE id=$2 AND published_at IS NULL`, publishedAt.UTC(), id)
	return err
}

func (r *ArticleRepository) GetRecommended(limit int, userID int) ([]model.Article, error) {
	query := `
		SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at, a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count, a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds, a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind
		FROM articles a
		LEFT JOIN (
			SELECT article_id, SUM(
				CASE signal_type
					WHEN 'like' THEN 5.0 * signal_value
					WHEN 'dislike' THEN -10.0 * signal_value
					WHEN 'save' THEN 3.0 * signal_value
					WHEN 'read_duration' THEN signal_value / 60.0
					WHEN 'completed_listen' THEN 8.0 * signal_value
					ELSE 1.0 * signal_value
				END
			) as score
			FROM user_preferences
			WHERE created_at > NOW() - INTERVAL '30 days'
			AND user_id = $2
			GROUP BY article_id
		) p ON a.id = p.article_id
		LEFT JOIN reading_progress rp ON a.id = rp.article_id AND rp.user_id = $2
		LEFT JOIN hidden_articles ha ON a.id = ha.article_id AND ha.user_id = $2
		WHERE p.score IS NOT NULL AND p.score > 0
		AND COALESCE(rp.is_completed, false) = false
		AND ha.id IS NULL
		ORDER BY p.score DESC, a.published_at DESC NULLS LAST
		LIMIT $1
	`
	rows, err := r.db.Query(query, limit, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return r.scanArticleNoFeedTitle(rows)
}

func (r *ArticleRepository) GetArticlesForTopicExtraction(limit int) ([]model.Article, error) {
	query := `
		SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at, a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count, a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds, a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind
		FROM articles a
		JOIN user_preferences p ON a.id = p.article_id
		WHERE p.signal_type IN ('like', 'save', 'completed_listen')
		AND a.content IS NOT NULL AND a.content != ''
		ORDER BY p.created_at DESC
		LIMIT $1
	`
	rows, err := r.db.Query(query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return r.scanArticleNoFeedTitle(rows)
}

func (r *ArticleRepository) GetArticlesWithoutSummary(ctx context.Context, limit int) ([]model.Article, error) {
	query := `
		WITH owner_activity AS (SELECT f.owner_id, MAX(j.updated_at) AS last_served FROM article_summary_jobs j JOIN articles a ON a.id=j.article_id JOIN feeds f ON f.id=a.feed_id GROUP BY f.owner_id), eligible AS (
 SELECT articles.id AS article_id, articles.fetched_at AS rank_fetched, ROW_NUMBER() OVER (PARTITION BY f.owner_id ORDER BY articles.fetched_at DESC, articles.id DESC) AS owner_turn, activity.last_served
 FROM articles JOIN feeds f ON f.id=articles.feed_id
 LEFT JOIN owner_activity activity ON activity.owner_id IS NOT DISTINCT FROM f.owner_id
 WHERE EXISTS (SELECT 1 FROM feeds f WHERE f.id=articles.feed_id AND f.status='active' AND f.is_active)
 AND (summary_brief IS NULL OR summary_brief = '')
		AND LENGTH(content) > 100
 AND COALESCE(published_at, fetched_at) >= (statement_timestamp() AT TIME ZONE 'UTC') - interval '7 days'
 AND NOT EXISTS (SELECT 1 FROM article_summary_jobs j WHERE j.article_id=articles.id AND (j.state='skipped' OR j.attempts >= $2 OR (j.state='running' AND j.lease_expires_at>clock_timestamp()) OR (j.state='failed' AND j.retry_at>clock_timestamp())))
		AND NOT (
		    media_type IS NOT NULL
		    AND (media_type LIKE 'video/%' OR media_type LIKE 'audio/%')
		    AND transcript_fetched_at IS NULL
		    AND (transcript_retry_started_at IS NULL OR transcript_retry_started_at + interval '72 hours' > statement_timestamp())
		)
 ), picked AS (
 SELECT article_id, owner_turn, last_served FROM eligible
 ORDER BY owner_turn, last_served NULLS FIRST, rank_fetched DESC, article_id DESC LIMIT $1
 )
 SELECT id, feed_id, title, url, content, published_at, summary_brief, summary_detailed, fetched_at, word_count, reading_minutes, media_url, media_type, media_duration_seconds, links_extendable, parent_article_id, processing_state, COALESCE(processing_error, '') as processing_error, prerank_score, editor_note, kind
 FROM articles JOIN picked ON picked.article_id=articles.id
 ORDER BY picked.owner_turn, picked.last_served NULLS FIRST, articles.fetched_at DESC, articles.id DESC
	`
	rows, err := r.db.QueryContext(ctx, query, limit, MaxAutomaticAIAttempts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return r.scanArticleNoFeedTitle(rows)
}

func (r *ArticleRepository) GetArticlesWithShortContent(minLength int) ([]model.Article, error) {
	query := `
		SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at, a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count, a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds, a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind
		FROM articles a
		JOIN feeds f ON a.feed_id = f.id
		WHERE a.url != '' AND f.status = 'active' AND f.is_active
		  AND (a.refetch_next_attempt_at IS NULL OR a.refetch_next_attempt_at <= statement_timestamp())
		  AND (a.refetch_retry_started_at + interval '72 hours' > statement_timestamp()
		       OR a.refetch_retry_started_at IS NULL AND a.refetch_attempts < 5)
		  AND f.feed_type NOT IN ('youtube', 'podcast', 'twitter:user', 'twitter:list')
		  AND (a.media_type IS NULL OR (a.media_type NOT LIKE 'video/%' AND a.media_type NOT LIKE 'audio/%'))
		  AND COALESCE(a.processing_state, 'ready') NOT IN ('stub', 'queued', 'processing', 'failed')
		  AND (
		       (COALESCE(LENGTH(a.content), 0) < $1 AND a.fetched_at > NOW() - INTERVAL '7 days')
		       OR (a.content LIKE '%<%>%' AND a.fetched_at > NOW() - INTERVAL '30 days')
		  )
		  AND (a.is_clip OR COALESCE(a.published_at, a.fetched_at) >= NOW() - INTERVAL '30 days')
		ORDER BY ROW_NUMBER() OVER (PARTITION BY f.owner_id ORDER BY a.fetched_at DESC, a.id DESC), a.fetched_at DESC, a.id DESC
		LIMIT 50
	`
	rows, err := r.db.Query(query, minLength)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return r.scanArticleNoFeedTitle(rows)
}

const unreadArticlesFrom = `
	FROM articles a
	JOIN feeds f ON a.feed_id = f.id
	LEFT JOIN reading_progress rp ON a.id = rp.article_id AND rp.user_id = $1
	LEFT JOIN hidden_articles ha ON a.id = ha.article_id AND ha.user_id = $1
	WHERE f.owner_id = $1
	  AND COALESCE(rp.is_completed, false) = false
	  AND ha.id IS NULL
`

func (r *ArticleRepository) GetUnreadCount(userID int) (int, error) {
	var total int
	err := r.db.QueryRow("SELECT COUNT(*)"+unreadArticlesFrom, userID).Scan(&total)
	return total, err
}

// UnreadDigest counts with the same rules as the app and captures a checkpoint
// for this read. A concurrent article insert that commits later stays eligible
// for the next digest, even when it started before this one.
func UnreadDigest(ctx context.Context, db Querier, userID int, previous string) (total, recent, latestArticleID int, title, checkpoint string, err error) {
	query := `WITH unread AS (
		SELECT a.id, a.title, a.fetched_at,
			NOT pg_visible_in_snapshot(a.mobile_push_arrival_xid, $2::pg_snapshot) AS is_new
		` + unreadArticlesFrom + `
	)
	SELECT COUNT(*), COUNT(*) FILTER (WHERE is_new),
 COALESCE((SELECT id FROM unread WHERE is_new ORDER BY fetched_at DESC NULLS LAST, id DESC LIMIT 1), 0),
		COALESCE((SELECT title FROM unread WHERE is_new
			ORDER BY fetched_at DESC NULLS LAST, id DESC LIMIT 1), ''),
		pg_current_snapshot()::text
	FROM unread`
	err = db.QueryRowContext(ctx, query, userID, previous).Scan(&total, &recent, &latestArticleID, &title, &checkpoint)
	return
}

// Split cross-table OR into independently indexable candidate sets. UNION
// removes articles matching both paths before the original sort and limit.
// Each branch needs at most limit visible rows in the same order: this bounds
// deduplication even when a feed name matches an entire subscription.
// ILIKE is not leakproof in PG15, so RLS blocks trigram index conditions.
// RLS requests use a narrowly scoped ID-only definer function below. Choose
// the query separately to avoid planning both paths and triggering JIT.
// Keep explicit ownership in both branches and the final query; RLS remains
// in force for request transactions and is never bypassed for index use.
const articleSearchIndexedSQL = `
        WITH matched_articles AS (
            (SELECT a.id
            FROM articles a JOIN feeds f ON f.id = a.feed_id
            LEFT JOIN hidden_articles ha ON a.id = ha.article_id AND ha.user_id = $2
            WHERE f.owner_id = $2
              AND ha.id IS NULL
              AND (a.title ILIKE $1 OR a.url ILIKE $1 OR a.summary_brief ILIKE $1 OR a.content ILIKE $1)
            ORDER BY DATE_TRUNC('day', GREATEST(COALESCE(a.published_at, a.fetched_at), a.fetched_at - INTERVAL '7 days')) DESC,
                     COALESCE(a.published_at, a.fetched_at) DESC
            LIMIT $3)
            UNION
            (SELECT a.id
            FROM feeds f JOIN articles a ON a.feed_id = f.id
            LEFT JOIN hidden_articles ha ON a.id = ha.article_id AND ha.user_id = $2
            WHERE f.owner_id = $2 AND (f.title ILIKE $1 OR f.url ILIKE $1)
              AND ha.id IS NULL
            ORDER BY DATE_TRUNC('day', GREATEST(COALESCE(a.published_at, a.fetched_at), a.fetched_at - INTERVAL '7 days')) DESC,
                     COALESCE(a.published_at, a.fetched_at) DESC
            LIMIT $3)
        )
		SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at, a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count, a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds, f.title as feed_title,
		       COALESCE(rp.is_completed, false) as is_read, a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind
		FROM matched_articles m
		JOIN articles a ON a.id = m.id
		JOIN feeds f ON a.feed_id = f.id
		LEFT JOIN reading_progress rp ON a.id = rp.article_id AND rp.user_id = $2
		LEFT JOIN hidden_articles ha ON a.id = ha.article_id AND ha.user_id = $2
		WHERE (f.owner_id = $2)
		  AND ha.id IS NULL
		ORDER BY DATE_TRUNC('day', GREATEST(COALESCE(a.published_at, a.fetched_at), a.fetched_at - INTERVAL '7 days')) DESC,
		         COALESCE(a.published_at, a.fetched_at) DESC
		LIMIT $3
	`

// The definer function derives ownership from app.user_id, never $2. Bodies,
// overlays and explicit caller ownership are checked again under request RLS.
const articleSearchRLSSQL = `
SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at, a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count, a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds, f.title as feed_title,
       COALESCE(rp.is_completed, false) as is_read, a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind
FROM search_current_user_article_ids($1, $3) matched
JOIN articles a ON a.id = matched.article_id
JOIN feeds f ON a.feed_id = f.id
LEFT JOIN reading_progress rp ON a.id = rp.article_id AND rp.user_id = $2
LEFT JOIN hidden_articles ha ON a.id = ha.article_id AND ha.user_id = $2
WHERE f.owner_id = $2 AND ha.id IS NULL
ORDER BY DATE_TRUNC('day', GREATEST(COALESCE(a.published_at, a.fetched_at), a.fetched_at - INTERVAL '7 days')) DESC,
         COALESCE(a.published_at, a.fetched_at) DESC
LIMIT $3`

// A policy bypass flag still has the PG15 predicate barrier; preserve the
// original explicit-user SQL for these sessions rather than expanding it.
const articleSearchBypassSQL = `
SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at, a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count, a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds, f.title as feed_title,
       COALESCE(rp.is_completed, false) as is_read, a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind
FROM articles a
JOIN feeds f ON a.feed_id = f.id
LEFT JOIN reading_progress rp ON a.id = rp.article_id AND rp.user_id = $2
LEFT JOIN hidden_articles ha ON a.id = ha.article_id AND ha.user_id = $2
WHERE f.owner_id = $2 AND ha.id IS NULL
  AND (a.title ILIKE $1 OR a.url ILIKE $1 OR a.summary_brief ILIKE $1 OR a.content ILIKE $1 OR f.title ILIKE $1 OR f.url ILIKE $1)
ORDER BY DATE_TRUNC('day', GREATEST(COALESCE(a.published_at, a.fetched_at), a.fetched_at - INTERVAL '7 days')) DESC,
         COALESCE(a.published_at, a.fetched_at) DESC
LIMIT $3`

// Request repositories are transaction-bound. RLS users use session-derived
// candidates; privileged and explicit bypass callers retain their existing
// explicit-user query. Never cache this decision across pooled transactions.
func (r *ArticleRepository) searchSQL() (string, error) {
	var rlsActive, bypass bool
	if err := r.db.QueryRow(`SELECT row_security_active('articles') OR row_security_active('feeds'),
COALESCE(current_setting('app.bypass_rls', true), '') = 'true'`).Scan(&rlsActive, &bypass); err != nil {
		return "", err
	}
	if rlsActive {
		if bypass {
			return articleSearchBypassSQL, nil
		}
		return articleSearchRLSSQL, nil
	}
	return articleSearchIndexedSQL, nil
}

func (r *ArticleRepository) Search(query string, userID, limit int) ([]model.Article, error) {
	q := "%" + strings.ReplaceAll(query, "%", "\\%") + "%"

	sqlStr, err := r.searchSQL()
	if err != nil {
		return nil, err
	}
	rows, err := r.db.Query(sqlStr, q, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	articles, err := r.scanArticle(rows)
	if err != nil {
		return nil, err
	}
	if len(articles) >= limit {
		return articles, nil
	}
	pinyinMatches, err := r.searchByPinyin(query, userID, limit-len(articles), articles)
	if err != nil {
		return nil, err
	}
	return append(articles, pinyinMatches...), nil
}

func (r *ArticleRepository) searchByPinyin(query string, userID, remaining int, existing []model.Article) ([]model.Article, error) {
	if remaining <= 0 || normalizePinyinToken(query) == "" {
		return nil, nil
	}
	seen := make(map[int]bool, len(existing))
	for _, article := range existing {
		seen[article.ID] = true
	}
	candidateLimit := remaining * 100
	if candidateLimit < 1000 {
		candidateLimit = 1000
	}
	if candidateLimit > 5000 {
		candidateLimit = 5000
	}
	sqlStr := `
		SELECT a.id, a.feed_id, a.title, a.url, '' as content, a.published_at, a.summary_brief, '' as summary_detailed, a.fetched_at, a.word_count, a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds, f.title as feed_title,
		       COALESCE(rp.is_completed, false) as is_read, a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind
		FROM articles a
		JOIN feeds f ON a.feed_id = f.id
		LEFT JOIN reading_progress rp ON a.id = rp.article_id AND rp.user_id = $1
		LEFT JOIN hidden_articles ha ON a.id = ha.article_id AND ha.user_id = $1
		WHERE (f.owner_id = $1)
		  AND ha.id IS NULL
		ORDER BY DATE_TRUNC('day', GREATEST(COALESCE(a.published_at, a.fetched_at), a.fetched_at - INTERVAL '7 days')) DESC,
		         COALESCE(a.published_at, a.fetched_at) DESC
		LIMIT $2
	`
	rows, err := r.db.Query(sqlStr, userID, candidateLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	candidates, err := r.scanArticle(rows)
	if err != nil {
		return nil, err
	}
	matches := make([]model.Article, 0, remaining)
	for _, article := range candidates {
		if seen[article.ID] || !articleMatchesPinyinSearch(article, query) {
			continue
		}
		matches = append(matches, article)
		if len(matches) >= remaining {
			break
		}
	}
	return matches, nil
}

// GetByIDsForUser fetches the given article IDs in the order they appear in
// `ids`. Used by the weekly digest to honor the "frozen snapshot" semantic:
// once a digest is generated for a week, the article set is locked.
func (r *ArticleRepository) GetByIDsForUser(userID int, ids []int) ([]model.Article, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	int64s := make(pq.Int64Array, len(ids))
	for i, id := range ids {
		int64s[i] = int64(id)
	}
	query := `
		SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at, a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count, a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds, f.title as feed_title, COALESCE(rp.is_completed, false) as is_read, a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind
		FROM articles a
		JOIN feeds f ON a.feed_id = f.id
		LEFT JOIN reading_progress rp ON a.id = rp.article_id AND rp.user_id = $1
		WHERE a.id = ANY($2) AND (f.owner_id = $1)
		ORDER BY array_position($2, a.id)
	`
	rows, err := r.db.Query(query, userID, int64s)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return r.scanArticle(rows)
}

// GetTopArticlesInRange returns up to `limit` articles from feeds visible to
// `userID` whose published_at falls in [start, end). Ranks by personalization
// score (mirrors GetRecommended), tie-breaking by published_at desc. Falls
// back to recency for users with no preference signals.
func (r *ArticleRepository) GetTopArticlesInRange(userID int, start, end time.Time, limit int) ([]model.Article, error) {
	query := `
		WITH scored AS (
			SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at, a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count, a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds, f.title as feed_title, COALESCE(rp.is_completed, false) as is_read, a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind,
			       COALESCE(p.score, 0)
			         + ln(1.0 + GREATEST(COALESCE(ic.weight, 0), 0))
			         + ln(1.0 + GREATEST(COALESCE(it.weight, 0), 0)) AS total_score
			FROM articles a
			JOIN feeds f ON a.feed_id = f.id
			LEFT JOIN reading_progress rp ON a.id = rp.article_id AND rp.user_id = $1
			LEFT JOIN (
				SELECT article_id, SUM(
					CASE signal_type
						WHEN 'like' THEN 5.0 * signal_value
						WHEN 'dislike' THEN -10.0 * signal_value
						WHEN 'save' THEN 3.0 * signal_value
						WHEN 'read_duration' THEN CASE WHEN signal_value >= 30 THEN signal_value / 60.0 ELSE 0.0 END
						WHEN 'completed_listen' THEN 8.0 * signal_value
						ELSE 1.0 * signal_value
					END
				) as score
				FROM user_preferences
				WHERE user_id = $1
				GROUP BY article_id
			) p ON a.id = p.article_id
			LEFT JOIN interest_categories ic ON ic.user_id = $1 AND ic.category = a.category
			LEFT JOIN interest_topics it ON it.user_id = $1 AND it.topic = a.topic
			WHERE (f.owner_id = $1)
			  AND a.published_at >= $2 AND a.published_at < $3
			  AND length(trim(COALESCE(a.content, ''))) >= 200
			  AND COALESCE(p.score, 0) >= 0
		), ranked AS (
			SELECT *, ROW_NUMBER() OVER (PARTITION BY feed_id ORDER BY total_score DESC, published_at DESC, id DESC) AS feed_rank
			FROM scored
		)
		SELECT id, feed_id, title, url, content, published_at, summary_brief, summary_detailed, fetched_at, word_count, reading_minutes, media_url, media_type, media_duration_seconds, feed_title, is_read, links_extendable, parent_article_id, processing_state, processing_error, prerank_score, editor_note, kind
		FROM ranked
		ORDER BY CASE WHEN feed_rank <= 2 THEN 0 ELSE 1 END, total_score DESC, published_at DESC, id DESC
		LIMIT $4
	`
	// articles.published_at is TIMESTAMP WITHOUT TIME ZONE storing UTC.
	// Convert the bounds to UTC explicitly so lib/pq's local-time formatting
	// doesn't skew the comparison by the start's tz offset.
	rows, err := r.db.Query(query, userID, start.UTC(), end.UTC(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return r.scanArticle(rows)
}

// GroupedTopN and GroupedPerGroupCap bound the /api/articles/grouped
// response server-side; the frontend renders 5 per group with an
// "展开更多" affordance up to PerGroupCap.
const (
	GroupedTopN        = 8
	GroupedPerGroupCap = 20
)

// GetGroupedByCategory returns the per-category view of articles visible to
// userID under the given filters. Top-N category groups are ranked by
// interest_categories.weight (falling back to article count for cold-start
// users); within each group articles are ranked by the same preference
// score formula that GetTopArticlesInRange uses. Unclassified articles
// (category IS NULL OR ”) always come back in their own bucket. Category
// groups that don't make the top-N are not returned.
//
// The response JSON keeps the "topic" key for backward compat with the v1
// frontend; the value is now a category enum slug (e.g. "ai_eng") rather
// than a 2-4 字 中文 noun — the frontend label map renders it.
func (r *ArticleRepository) GetGroupedByCategory(userID int, feedID *int, unreadOnly, savedOnly bool) (*model.GroupedArticles, error) {
	// The same WHERE-clause shape used by GetAll, expressed as a string
	// fragment plus positional args we'll re-thread into each of the two
	// queries below. $1 is always userID.
	args := []interface{}{userID}
	conditions := []string{"(f.owner_id = $1)", "ha.id IS NULL"}
	joins := " LEFT JOIN hidden_articles ha ON ha.article_id = a.id AND ha.user_id = $1"
	argIdx := 2
	if feedID != nil {
		conditions = append(conditions, fmt.Sprintf("a.feed_id = $%d", argIdx))
		args = append(args, *feedID)
		argIdx++
	}
	if unreadOnly {
		conditions = append(conditions, "COALESCE(rp.is_completed, false) = false")
	}
	if savedOnly {
		joins += " LEFT JOIN user_preferences up_save ON up_save.article_id = a.id AND up_save.user_id = $1 AND up_save.signal_type = 'save'"
		conditions = append(conditions, fmt.Sprintf("up_save.signal_value = $%d", argIdx))
		args = append(args, 1.0)
		argIdx++
	}
	where := strings.Join(conditions, " AND ")

	visibleCTE := `
WITH visible AS (
    SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at,
           a.summary_brief, a.summary_detailed, a.fetched_at,
           a.word_count, a.reading_minutes,
           a.media_url, a.media_type, a.media_duration_seconds,
           a.category,
           f.title AS feed_title,
           COALESCE(rp.is_completed, false) AS is_read,
           a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind
    FROM articles a
    JOIN feeds f ON a.feed_id = f.id
    LEFT JOIN reading_progress rp ON a.id = rp.article_id AND rp.user_id = $1` + joins + `
    WHERE ` + where + `
),
score AS (
    SELECT article_id, SUM(
        CASE signal_type
            WHEN 'like' THEN 5.0 * signal_value
            WHEN 'dislike' THEN -10.0 * signal_value
            WHEN 'save' THEN 3.0 * signal_value
            WHEN 'read_duration' THEN signal_value / 60.0
            WHEN 'completed_listen' THEN 8.0 * signal_value
            ELSE 1.0 * signal_value
        END
    ) AS s
    FROM user_preferences
    WHERE user_id = $1
    GROUP BY article_id
)`

	// --- Query 1: top-N category groups + up to PerGroupCap articles each ---
	groupsQuery := visibleCTE + fmt.Sprintf(`,
classified AS (
    SELECT * FROM visible WHERE category IS NOT NULL AND category <> ''
),
cat_stats AS (
    SELECT c.category,
           COUNT(*)::int AS article_count,
           COALESCE(MAX(ic.weight), 0) AS weight
    FROM classified c
    LEFT JOIN interest_categories ic ON ic.user_id = $1 AND ic.category = c.category
    GROUP BY c.category
    ORDER BY weight DESC, article_count DESC, c.category ASC
    LIMIT %d
),
ranked AS (
    SELECT c.*, COALESCE(s.s, 0) AS score,
           ROW_NUMBER() OVER (PARTITION BY c.category
                              ORDER BY COALESCE(s.s, 0) DESC, c.published_at DESC NULLS LAST, c.id DESC) AS rn
    FROM classified c
    LEFT JOIN score s ON c.id = s.article_id
    WHERE c.category IN (SELECT category FROM cat_stats)
)
SELECT cs.category, cs.article_count, cs.weight,
       r.id, r.feed_id, r.title, r.url, r.content, r.published_at,
       r.summary_brief, r.summary_detailed, r.fetched_at,
       r.word_count, r.reading_minutes,
       r.media_url, r.media_type, r.media_duration_seconds,
       r.feed_title, r.is_read,
       r.links_extendable, r.parent_article_id, r.processing_state, r.processing_error, r.prerank_score, r.editor_note, r.kind,
       r.rn
FROM cat_stats cs
JOIN ranked r ON r.category = cs.category AND r.rn <= %d
ORDER BY cs.weight DESC, cs.article_count DESC, cs.category ASC, r.rn ASC
`, GroupedTopN, GroupedPerGroupCap)

	groups, err := r.scanTopicGroups(groupsQuery, args)
	if err != nil {
		return nil, err
	}

	// --- Query 2a: unclassified bucket size ---
	unclassifiedCountQuery := visibleCTE + `
SELECT COUNT(*)::int FROM visible WHERE category IS NULL OR category = ''`
	var unclassifiedTotal int
	if err := r.db.QueryRow(unclassifiedCountQuery, args...).Scan(&unclassifiedTotal); err != nil {
		return nil, err
	}

	// --- Query 2b: top-PerGroupCap unclassified articles ---
	unclassifiedArticlesQuery := visibleCTE + fmt.Sprintf(`,
unclassified AS (
    SELECT * FROM visible WHERE category IS NULL OR category = ''
)
SELECT u.id, u.feed_id, u.title, u.url, u.content, u.published_at,
       u.summary_brief, u.summary_detailed, u.fetched_at,
       u.word_count, u.reading_minutes,
       u.media_url, u.media_type, u.media_duration_seconds,
       u.feed_title, u.is_read,
       u.links_extendable, u.parent_article_id, u.processing_state, u.processing_error, u.prerank_score, u.editor_note, u.kind
FROM unclassified u
LEFT JOIN score s ON u.id = s.article_id
ORDER BY COALESCE(s.s, 0) DESC, u.published_at DESC NULLS LAST, u.id DESC
LIMIT %d`, GroupedPerGroupCap)

	unclassified, err := r.scanFlatGroup(unclassifiedArticlesQuery, args, unclassifiedTotal)
	if err != nil {
		return nil, err
	}

	return &model.GroupedArticles{
		Groups:       groups,
		Unclassified: unclassified,
	}, nil
}

// scanTopicGroups consumes rows shaped by the groupsQuery: each row is
// (topic, article_count, weight, article fields, rn). Rows for the same
// topic arrive contiguously thanks to the outer ORDER BY, so we group
// linearly while preserving the SQL-side ordering.
func (r *ArticleRepository) scanTopicGroups(query string, args []interface{}) ([]model.TopicGroup, error) {
	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var groups []model.TopicGroup
	var currentTopic string
	var currentIdx = -1
	for rows.Next() {
		var topic string
		var articleCount int
		var weight float64
		var rn int
		var a model.Article
		var content, summaryBrief, summaryDetailed, feedTitle, mediaURL, mediaType, kind sql.NullString
		var mediaDuration sql.NullInt64
		var isRead sql.NullBool
		var linksExtendable sql.NullBool
		var parentArticleID sql.NullInt64
		var processingState, processingError, editorNote sql.NullString
		var prerankScore sql.NullFloat64
		if err := rows.Scan(
			&topic, &articleCount, &weight,
			&a.ID, &a.FeedID, &a.Title, &a.URL, &content, &a.PublishedAt,
			&summaryBrief, &summaryDetailed, &a.FetchedAt,
			&a.WordCount, &a.ReadingMinutes,
			&mediaURL, &mediaType, &mediaDuration,
			&feedTitle, &isRead,
			&linksExtendable, &parentArticleID, &processingState, &processingError, &prerankScore, &editorNote, &kind,
			&rn,
		); err != nil {
			return nil, err
		}
		a.Content = content.String
		a.SummaryBrief = summaryBrief.String
		a.SummaryDetailed = summaryDetailed.String
		a.FeedTitle = feedTitle.String
		a.IsRead = isRead.Bool
		if linksExtendable.Valid {
			v := linksExtendable.Bool
			a.LinksExtendable = &v
		}
		if parentArticleID.Valid {
			v := int(parentArticleID.Int64)
			a.ParentArticleID = &v
		}
		a.ProcessingState = processingState.String
		a.ProcessingError = processingError.String
		if prerankScore.Valid {
			v := prerankScore.Float64
			a.PrerankScore = &v
		}
		a.EditorNote = editorNote.String
		a.Kind = kind.String
		a.MediaURL = mediaURL.String
		a.MediaType = mediaType.String
		a.MediaDurationSeconds = int(mediaDuration.Int64)

		if topic != currentTopic || currentIdx < 0 {
			groups = append(groups, model.TopicGroup{
				Topic:      topic,
				TotalCount: articleCount,
				Articles:   []model.Article{},
			})
			currentTopic = topic
			currentIdx = len(groups) - 1
		}
		a.ResolveSource()
		groups[currentIdx].Articles = append(groups[currentIdx].Articles, a)
	}
	return groups, rows.Err()
}

// scanFlatGroup consumes rows shaped like (article fields) — no topic
// column, no rn. Used for the unclassified bucket. totalCount is plumbed
// in from a separate COUNT(*) query.
func (r *ArticleRepository) scanFlatGroup(query string, args []interface{}, totalCount int) (model.TopicGroup, error) {
	rows, err := r.db.Query(query, args...)
	if err != nil {
		return model.TopicGroup{}, err
	}
	defer rows.Close()

	group := model.TopicGroup{Topic: "", TotalCount: totalCount, Articles: []model.Article{}}
	for rows.Next() {
		var a model.Article
		var content, summaryBrief, summaryDetailed, feedTitle, mediaURL, mediaType, kind sql.NullString
		var mediaDuration sql.NullInt64
		var isRead sql.NullBool
		var linksExtendable sql.NullBool
		var parentArticleID sql.NullInt64
		var processingState, processingError, editorNote sql.NullString
		var prerankScore sql.NullFloat64
		if err := rows.Scan(
			&a.ID, &a.FeedID, &a.Title, &a.URL, &content, &a.PublishedAt,
			&summaryBrief, &summaryDetailed, &a.FetchedAt,
			&a.WordCount, &a.ReadingMinutes,
			&mediaURL, &mediaType, &mediaDuration,
			&feedTitle, &isRead,
			&linksExtendable, &parentArticleID, &processingState, &processingError, &prerankScore, &editorNote, &kind,
		); err != nil {
			return model.TopicGroup{}, err
		}
		a.Content = content.String
		a.SummaryBrief = summaryBrief.String
		a.SummaryDetailed = summaryDetailed.String
		a.FeedTitle = feedTitle.String
		a.IsRead = isRead.Bool
		if linksExtendable.Valid {
			v := linksExtendable.Bool
			a.LinksExtendable = &v
		}
		if parentArticleID.Valid {
			v := int(parentArticleID.Int64)
			a.ParentArticleID = &v
		}
		a.ProcessingState = processingState.String
		a.ProcessingError = processingError.String
		if prerankScore.Valid {
			v := prerankScore.Float64
			a.PrerankScore = &v
		}
		a.EditorNote = editorNote.String
		a.Kind = kind.String
		a.MediaURL = mediaURL.String
		a.MediaType = mediaType.String
		a.MediaDurationSeconds = int(mediaDuration.Int64)
		a.ResolveSource()
		group.Articles = append(group.Articles, a)
	}
	return group, rows.Err()
}

// FindArticlesNeedingClassification returns a bounded, owner-fair batch of
// uncategorized articles. Owner recency persists across batches (including
// failed attempts); row_number prevents a large import filling a whole batch.
func (r *ArticleRepository) FindArticlesNeedingClassification(limit int) ([]model.Article, error) {
	query := `
		WITH owner_activity AS (SELECT f.owner_id, MAX(a.classification_attempted_at) AS last_served FROM articles a JOIN feeds f ON f.id=a.feed_id GROUP BY f.owner_id), eligible AS (
 SELECT a.id AS article_id, a.fetched_at AS rank_fetched, ROW_NUMBER() OVER (PARTITION BY f.owner_id ORDER BY a.fetched_at DESC, a.id DESC) AS owner_turn, activity.last_served
 FROM articles a JOIN feeds f ON f.id=a.feed_id
 LEFT JOIN owner_activity activity ON activity.owner_id IS NOT DISTINCT FROM f.owner_id
 WHERE a.category IS NULL
		  AND a.content IS NOT NULL AND a.content <> '' AND NOT a.classification_skipped AND COALESCE(a.published_at, a.fetched_at) >= (statement_timestamp() AT TIME ZONE 'UTC') - interval '7 days' AND a.classification_attempts < $2 AND (a.classification_attempted_at IS NULL OR a.classification_attempted_at < statement_timestamp()-` + classificationRetryCooldownExpr("a.classification_attempts") + `)
 ), picked AS (
 SELECT article_id, owner_turn, last_served FROM eligible
 ORDER BY owner_turn, last_served NULLS FIRST, rank_fetched DESC, article_id DESC LIMIT $1
 )
 SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at, a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count, a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds, a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind
 FROM articles a JOIN picked ON picked.article_id=a.id
 ORDER BY picked.owner_turn, picked.last_served NULLS FIRST, a.fetched_at DESC, a.id DESC
	`
	rows, err := r.db.Query(query, limit, MaxAutomaticAIAttempts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return r.scanArticleNoFeedTitle(rows)
}

// SetClassification writes topic + tags + category onto an article. Pass
// empty strings / empty slice to mark the article as "AI returned nothing"
// for that field (still cached at the row level via the column being
// non-NULL... see SetCategory). Use nullableString so an empty category
// stays NULL — both the worker pass and the grouping query treat NULL as
// "not yet classified" and re-attempt / hide-in-unclassified accordingly.
func (r *ArticleRepository) SetClassification(articleID int, topic string, tags []string, category string) error {
	_, err := r.db.Exec(
		`UPDATE articles SET topic = $1, tags = $2, category = $3 WHERE id = $4`,
		topic, pq.Array(tags), nullableString(category), articleID,
	)
	return err
}

// GetClassification reads the cached topic + tags for one article.
// Returns ("", nil, nil) when not yet classified.
func (r *ArticleRepository) GetClassification(articleID int) (string, []string, error) {
	var topic sql.NullString
	var tags pq.StringArray
	err := r.db.QueryRow(
		`SELECT topic, tags FROM articles WHERE id = $1`, articleID,
	).Scan(&topic, &tags)
	if err != nil {
		return "", nil, err
	}
	return topic.String, []string(tags), nil
}

// GetTopTopicVocabulary returns the most-frequent topics across articles, used
// as a recommendation list for the AI classifier (B3 self-stabilizing vocabulary).
func (r *ArticleRepository) GetTopTopicVocabulary(limit int) ([]string, error) {
	rows, err := r.db.Query(`
		SELECT topic
		FROM articles
		WHERE topic IS NOT NULL AND topic <> ''
		GROUP BY topic
		ORDER BY COUNT(*) DESC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// GetTopTagVocabulary returns the most-frequent AI-generated article tags.
// The automatic user-tag binder uses this as a controlled vocabulary so sparse
// users can still converge on shared tag names instead of accumulating aliases.
func (r *ArticleRepository) GetTopTagVocabulary(limit int) ([]string, error) {
	rows, err := r.db.Query(`
		SELECT tag
		FROM articles, unnest(tags) AS tag
		WHERE tags IS NOT NULL AND tag <> ''
		GROUP BY tag
		ORDER BY COUNT(*) DESC, tag ASC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// FindParentsNeedingExpansion is kept for backward compat but is no longer
// called by the worker (replaced by FindArticlesNeedingLinkCheck).
func (r *ArticleRepository) FindParentsNeedingExpansion(limit int) ([]model.Article, error) {
	query := `
		SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at,
		       a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count,
		       a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds,
		       a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind
		FROM articles a
		WHERE a.links_extendable = true
		  AND NOT EXISTS (SELECT 1 FROM articles c WHERE c.parent_article_id = a.id)
		ORDER BY a.fetched_at DESC
		LIMIT $1
	`
	rows, err := r.db.Query(query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return r.scanArticleNoFeedTitle(rows)
}

// GetChildren returns children of a parent ordered by prerank_score DESC, id ASC.
// scanArticleNoFeedTitle already populates all link_set fields, so no supplemental
// query is needed.
//
// This variant is hidden-unaware and is used by internal dedup paths (e.g.,
// candidate listing needs to see hidden children so we don't re-create them).
// User-facing reads should use GetVisibleChildren instead.
func (r *ArticleRepository) GetChildren(parentID int) ([]model.Article, error) {
	query := `
		SELECT id, feed_id, title, url, content, published_at,
		       summary_brief, summary_detailed, fetched_at, word_count,
		       reading_minutes, media_url, media_type, media_duration_seconds,
		       links_extendable, parent_article_id, processing_state, COALESCE(processing_error, '') as processing_error, prerank_score, editor_note, kind
		FROM articles
		WHERE parent_article_id = $1
		ORDER BY prerank_score DESC NULLS LAST, id ASC
	`
	rows, err := r.db.Query(query, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return r.scanArticleNoFeedTitle(rows)
}

// GetVisibleChildren is GetChildren minus articles the user has hidden.
// Used when rendering the link-set children section on the article page.
func (r *ArticleRepository) GetVisibleChildren(parentID, userID int) ([]model.Article, error) {
	query := `
		SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at,
		       a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count,
		       a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds,
		       a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind
		FROM articles a
		LEFT JOIN hidden_articles ha ON ha.article_id = a.id AND ha.user_id = $2
		WHERE a.parent_article_id = $1
		  AND ha.id IS NULL
		ORDER BY a.prerank_score DESC NULLS LAST, a.id ASC
	`
	rows, err := r.db.Query(query, parentID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return r.scanArticleNoFeedTitle(rows)
}

// GetChildURLs returns every child URL, including children hidden by a user.
// The article detail endpoint uses this projection for fetched-state dedup;
// hiding a child removes it from display but must not make its URL fetchable
// again. Ordering by id keeps the response and its ETag deterministic.
func (r *ArticleRepository) GetChildURLs(parentID int) ([]string, error) {
	rows, err := r.db.Query(`
		SELECT url
		FROM articles
		WHERE parent_article_id = $1
		ORDER BY id ASC
	`, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	urls := make([]string, 0)
	for rows.Next() {
		var url string
		if err := rows.Scan(&url); err != nil {
			return nil, err
		}
		urls = append(urls, url)
	}
	return urls, rows.Err()
}

// QueueLinkSetChild gives a stub or failed child a fresh set of fetch attempts.
func (r *ArticleRepository) QueueLinkSetChild(id int) (int64, error) {
	res, err := r.db.Exec(`
		UPDATE articles
		SET processing_state = 'processing', refetch_attempts = 0, processing_error = '',
            refetch_retry_started_at = NULL, refetch_next_attempt_at = NULL
		WHERE id = $1 AND parent_article_id IS NOT NULL AND processing_state IN ('stub', 'failed')
	`, id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// GetProcessingChildren returns due link fetches and expires failed retry windows.
func (r *ArticleRepository) GetProcessingChildren(limit int) ([]model.Article, error) {
	if _, err := r.db.Exec(`
		UPDATE articles SET processing_state='failed', processing_error='抓取重试已超过 3 天'
		WHERE parent_article_id IS NOT NULL AND processing_state='processing'
		  AND refetch_retry_started_at <= statement_timestamp() - interval '72 hours'`); err != nil {
		return nil, err
	}
	query := `
		SELECT id, feed_id, title, url, content, published_at,
		       summary_brief, summary_detailed, fetched_at, word_count, reading_minutes,
		       media_url, media_type, media_duration_seconds,
		       links_extendable, parent_article_id, processing_state, COALESCE(processing_error, '') as processing_error, prerank_score, editor_note, kind
		FROM articles
		WHERE processing_state = 'processing'
		  AND parent_article_id IS NOT NULL
		  AND (refetch_next_attempt_at IS NULL OR refetch_next_attempt_at <= statement_timestamp())
		  AND (refetch_retry_started_at + interval '72 hours' > statement_timestamp()
		       OR refetch_retry_started_at IS NULL AND coalesce(refetch_attempts, 0) < 3)
		ORDER BY row_number() OVER (PARTITION BY (SELECT owner_id FROM feeds WHERE id = articles.feed_id) ORDER BY prerank_score DESC NULLS LAST, id), prerank_score DESC NULLS LAST, id ASC
		LIMIT $1
	`
	rows, err := r.db.Query(query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return r.scanArticleNoFeedTitle(rows)
}

// MarkFailed transitions an article unconditionally to 'failed'.
func (r *ArticleRepository) MarkFailed(id int) error {
	_, err := r.db.Exec(`UPDATE articles SET processing_state = 'failed' WHERE id = $1`, id)
	return err
}

// GetLinkSetRecommendations returns processed children from link_set parents
// fetched in the last `days` days. It runs a primary preference-ranked query
// (excludes already-read) and tops up from a quality-gated fallback query
// (allows already-read) if primary returns fewer than `limit` results.
//
// Articles from the fallback are marked with IsFallback=true so the UI can
// label them. Both queries JOIN the parent article to surface parent_title.
func (r *ArticleRepository) GetLinkSetRecommendations(userID, days, limit int) ([]model.Article, error) {
	primary, err := r.queryLinkSetPrimary(userID, days, limit)
	if err != nil {
		return nil, err
	}
	return combineLinkSetResults(primary, func() ([]model.Article, error) {
		excludeIDs := collectArticleIDs(primary)
		return r.queryLinkSetFallback(userID, days, limit-len(primary), excludeIDs)
	}, limit)
}

// queryLinkSetPrimary is the preference-ranked recommendation query.
// Filters: ready, has parent, parent fetched within `days`, visible to user,
// not already completed. Ordered by (pref_score + prerank_score) DESC then
// published_at DESC.
func (r *ArticleRepository) queryLinkSetPrimary(userID, days, limit int) ([]model.Article, error) {
	query := `
		SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at,
		       a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count,
		       a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds,
		       a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error,
		       a.prerank_score, a.editor_note, a.kind, parent.title AS parent_title
		FROM articles a
		JOIN articles parent ON a.parent_article_id = parent.id
		JOIN feeds f ON a.feed_id = f.id
		LEFT JOIN (
			SELECT article_id, SUM(
				CASE signal_type
					WHEN 'like' THEN 5.0 * signal_value
					WHEN 'dislike' THEN -10.0 * signal_value
					WHEN 'save' THEN 3.0 * signal_value
					WHEN 'read_duration' THEN signal_value / 60.0
					WHEN 'completed_listen' THEN 8.0 * signal_value
					ELSE 1.0 * signal_value
				END
			) AS pref_score
			FROM user_preferences
			WHERE created_at > NOW() - INTERVAL '30 days' AND user_id = $1
			GROUP BY article_id
		) p ON a.id = p.article_id
		LEFT JOIN reading_progress rp ON a.id = rp.article_id AND rp.user_id = $1
		LEFT JOIN hidden_articles ha ON a.id = ha.article_id AND ha.user_id = $1
		WHERE a.processing_state = 'ready'
		  AND a.parent_article_id IS NOT NULL
		  AND parent.fetched_at > NOW() - ($2 || ' days')::INTERVAL
		  AND (f.owner_id = $1)
		  AND COALESCE(rp.is_completed, false) = false
		  AND ha.id IS NULL
		ORDER BY COALESCE(p.pref_score, 0) + COALESCE(a.prerank_score, 0) DESC,
		         a.published_at DESC NULLS LAST
		LIMIT $3
	`
	rows, err := r.db.Query(query, userID, days, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return r.scanArticleWithParentTitle(rows)
}

// queryLinkSetFallback is the quality-gated fallback used when primary
// returns fewer than `limit`. Drops the pref_score JOIN and the
// is_completed=false filter, adds word_count >= 500 and summary_brief IS
// NOT NULL as quality gates, excludes IDs already returned by primary.
func (r *ArticleRepository) queryLinkSetFallback(userID, days, limit int, excludeIDs []int) ([]model.Article, error) {
	if limit <= 0 {
		return nil, nil
	}
	query := `
		SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at,
		       a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count,
		       a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds,
		       a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error,
		       a.prerank_score, a.editor_note, a.kind, parent.title AS parent_title
		FROM articles a
		JOIN articles parent ON a.parent_article_id = parent.id
		JOIN feeds f ON a.feed_id = f.id
		LEFT JOIN hidden_articles ha ON a.id = ha.article_id AND ha.user_id = $1
		WHERE a.processing_state = 'ready'
		  AND a.parent_article_id IS NOT NULL
		  AND parent.fetched_at > NOW() - ($2 || ' days')::INTERVAL
		  AND (f.owner_id = $1)
		  AND ha.id IS NULL
		  AND a.word_count >= 500
		  AND a.summary_brief IS NOT NULL
		  AND a.summary_brief <> ''
		  AND NOT (a.id = ANY($4::int[]))
		ORDER BY a.prerank_score DESC NULLS LAST,
		         a.published_at DESC NULLS LAST
		LIMIT $3
	`
	rows, err := r.db.Query(query, userID, days, limit, pq.Array(excludeIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return r.scanArticleWithParentTitle(rows)
}

// GetInterestCandidates returns up to (unreadLimit + readLimit) candidate
// articles for the AI prompt:
//
//   - unread block: visible to userID, not yet completed, ranked by score
//     (existing user_preferences signal weighting) DESC, then published_at
//     DESC NULLS LAST. Caps at unreadLimit. AlreadyRead=false.
//
//   - past-favorites block: visible to userID, is_completed=true, has at
//     least one 'like' or 'save' signal, last_read_at between 30 and 180
//     days ago. Same score+recency ranking. Caps at readLimit. AlreadyRead=true.
//
// The two blocks are concatenated (unread first). They are disjoint by
// is_completed, so no extra dedup is needed.
func (r *ArticleRepository) GetInterestCandidates(userID, unreadLimit, readLimit int) ([]model.InterestCandidate, error) {
	const unreadQuery = `
SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at,
       a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count, a.reading_minutes,
       a.media_url, a.media_type, a.media_duration_seconds,
       f.title AS feed_title,
       a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind
FROM articles a
JOIN feeds f ON a.feed_id = f.id
LEFT JOIN reading_progress rp ON a.id = rp.article_id AND rp.user_id = $1
LEFT JOIN (
    SELECT article_id, SUM(
        CASE signal_type
            WHEN 'like' THEN 5.0 * signal_value
            WHEN 'dislike' THEN -10.0 * signal_value
            WHEN 'save' THEN 3.0 * signal_value
            WHEN 'read_duration' THEN signal_value / 60.0
            WHEN 'completed_listen' THEN 8.0 * signal_value
            ELSE 1.0 * signal_value
        END
    ) AS score
    FROM user_preferences
    WHERE user_id = $1 AND created_at > NOW() - INTERVAL '30 days'
    GROUP BY article_id
) p ON a.id = p.article_id
WHERE (f.owner_id = $1)
  AND COALESCE(rp.is_completed, false) = false
ORDER BY COALESCE(p.score, 0) DESC, a.published_at DESC NULLS LAST
LIMIT $2
`
	const readQuery = `
SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at,
       a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count, a.reading_minutes,
       a.media_url, a.media_type, a.media_duration_seconds,
       f.title AS feed_title,
       a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind
FROM articles a
JOIN feeds f ON a.feed_id = f.id
JOIN reading_progress rp ON a.id = rp.article_id AND rp.user_id = $1
JOIN (
    SELECT article_id, SUM(
        CASE signal_type
            WHEN 'like' THEN 5.0 * signal_value
            WHEN 'save' THEN 3.0 * signal_value
            WHEN 'completed_listen' THEN 2.0 * signal_value
            ELSE 0
        END
    ) AS score
    FROM user_preferences
    WHERE user_id = $1 AND signal_type IN ('like','save','completed_listen')
    GROUP BY article_id
) p ON a.id = p.article_id
WHERE (f.owner_id = $1)
  AND rp.is_completed = true
  AND rp.last_read_at BETWEEN NOW() - INTERVAL '180 days' AND NOW() - INTERVAL '30 days'
  AND p.score > 0
ORDER BY p.score DESC, rp.last_read_at DESC
LIMIT $2
`

	scan := func(rows *sql.Rows, alreadyRead bool, out *[]model.InterestCandidate) error {
		defer rows.Close()
		for rows.Next() {
			var a model.Article
			var content, summaryBrief, summaryDetailed, feedTitle, mediaURL, mediaType, kind sql.NullString
			var mediaDuration sql.NullInt64
			var linksExtendable sql.NullBool
			var parentArticleID sql.NullInt64
			var processingState, processingError, editorNote sql.NullString
			var prerankScore sql.NullFloat64
			if err := rows.Scan(&a.ID, &a.FeedID, &a.Title, &a.URL, &content, &a.PublishedAt,
				&summaryBrief, &summaryDetailed, &a.FetchedAt, &a.WordCount, &a.ReadingMinutes,
				&mediaURL, &mediaType, &mediaDuration,
				&feedTitle,
				&linksExtendable, &parentArticleID, &processingState, &processingError, &prerankScore, &editorNote, &kind); err != nil {
				return err
			}
			a.Content = content.String
			a.SummaryBrief = summaryBrief.String
			a.SummaryDetailed = summaryDetailed.String
			a.FeedTitle = feedTitle.String
			if linksExtendable.Valid {
				v := linksExtendable.Bool
				a.LinksExtendable = &v
			}
			if parentArticleID.Valid {
				v := int(parentArticleID.Int64)
				a.ParentArticleID = &v
			}
			a.ProcessingState = processingState.String
			a.ProcessingError = processingError.String
			if prerankScore.Valid {
				v := prerankScore.Float64
				a.PrerankScore = &v
			}
			a.EditorNote = editorNote.String
			a.Kind = kind.String
			a.MediaURL = mediaURL.String
			a.MediaType = mediaType.String
			a.MediaDurationSeconds = int(mediaDuration.Int64)
			brief := []rune(a.SummaryBrief)
			if len(brief) > 60 {
				brief = brief[:60]
			}
			a.ResolveSource()
			*out = append(*out, model.InterestCandidate{
				Article:     a,
				AlreadyRead: alreadyRead,
				BriefShort:  string(brief),
			})
		}
		return rows.Err()
	}

	var out []model.InterestCandidate
	if unreadLimit > 0 {
		rows, err := r.db.Query(unreadQuery, userID, unreadLimit)
		if err != nil {
			return nil, err
		}
		if err := scan(rows, false, &out); err != nil {
			return nil, err
		}
	}
	if readLimit > 0 {
		rows, err := r.db.Query(readQuery, userID, readLimit)
		if err != nil {
			return nil, err
		}
		if err := scan(rows, true, &out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// FindArticlesNeedingLinkCheck returns articles where links_extendable IS NULL
// (not yet checked), scoped to link_set + saved feed types (the only ones
// likely to be link-rich). Bounded by limit per cycle.
func (r *ArticleRepository) FindArticlesNeedingLinkCheck(limit int) ([]model.Article, error) {
	query := `
		SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at,
		       a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count,
		       a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds,
		       a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error,
		       a.prerank_score, a.editor_note, a.kind
		FROM articles a
		JOIN feeds f ON a.feed_id = f.id
		WHERE a.links_extendable IS NULL
		  AND a.parent_article_id IS NULL
		  AND f.feed_type IN ('link_set', 'clip')
		ORDER BY a.fetched_at DESC
		LIMIT $1
	`
	rows, err := r.db.Query(query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return r.scanArticleNoFeedTitle(rows)
}

// SetLinksExtendable records detection only if the user has not promoted the article.
func (r *ArticleRepository) SetLinksExtendable(id int, val bool) error {
	_, err := r.db.Exec(`UPDATE articles SET links_extendable = $1 WHERE id = $2 AND links_extendable IS NULL`, val, id)
	return err
}

// FindArticlesNeedingSuggestionCheck returns recent rss-typed articles that
// have not yet been checked by the link-set suggestion detector. Excludes
// articles already promoted to link_set (links_extendable IS NOT NULL),
// inactive feeds, and historical articles older than 30 days.
func (r *ArticleRepository) FindArticlesNeedingSuggestionCheck(limit int) ([]model.Article, error) {
	query := `
		SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at,
		       a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count,
		       a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds,
		       a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error,
		       a.prerank_score, a.editor_note, a.kind
		FROM articles a
		JOIN feeds f ON a.feed_id = f.id
		WHERE a.link_set_suggested IS NULL
		  AND a.links_extendable IS NULL
		  AND a.parent_article_id IS NULL
		  AND f.feed_type = 'rss'
		  AND f.status = 'active' AND f.is_active
		  AND a.fetched_at >= NOW() - INTERVAL '30 days'
		  AND COALESCE(a.published_at, a.fetched_at) >= NOW() - INTERVAL '30 days'
		ORDER BY ROW_NUMBER() OVER (PARTITION BY f.owner_id ORDER BY a.fetched_at DESC, a.id DESC), a.fetched_at DESC, a.id DESC
		LIMIT $1
	`
	rows, err := r.db.Query(query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return r.scanArticleNoFeedTitle(rows)
}

// SetLinkSetSuggested writes the boolean flag set by the rss-side detector.
// true = worker thinks this article is a link list; false = checked and not.
func (r *ArticleRepository) SetLinkSetSuggested(id int, val bool) error {
	_, err := r.db.Exec(`UPDATE articles SET link_set_suggested = $1 WHERE id = $2`, val, id)
	return err
}

// ConfirmLinkSetSuggestion promotes an article from "suggested" to a real
// link_set: links_extendable=true so the batch-fetch button appears.
func (r *ArticleRepository) ConfirmLinkSetSuggestion(id int) error {
	_, err := r.db.Exec(`UPDATE articles SET links_extendable = true WHERE id = $1`, id)
	return err
}

// CreatePDFStub inserts a placeholder article for an async-OCR PDF.
// Fills in article.ID and article.ProcessingState on success.
func (r *ArticleRepository) CreatePDFStub(a *model.Article) error {
	query := `
		INSERT INTO articles
			(feed_id, title, url, content, is_clip, processing_state, processing_error)
		VALUES ($1, $2, $3, '', true, 'processing', '')
		RETURNING id, fetched_at
	`
	if err := r.db.QueryRow(query, a.FeedID, a.Title, a.URL).Scan(&a.ID, &a.FetchedAt); err != nil {
		return err
	}
	// Round-trip the literals so the caller's local struct matches the row.
	a.IsClip = true
	a.Content = ""
	a.ProcessingState = "processing"
	a.ProcessingError = ""
	return nil
}

// UpdateContentAndMarkReady stores the extracted content + recomputed
// metrics, transitions processing_state from 'processing' to 'ready',
// clears any stale summary (so backfillSummaries regenerates it on the
// next worker tick), and clears any prior processing_error string.
// Used by the PDF clip sync fast-path and by the PDF OCR worker.
func (r *ArticleRepository) UpdateContentAndMarkReady(id int, content string, wordCount, readingMinutes int) error {
	_, err := r.db.Exec(`
		UPDATE articles
		SET content = $1,
		    word_count = $2,
		    reading_minutes = $3,
		    summary_brief = NULL,
		    summary_detailed = NULL,
		    processing_state = 'ready',
		    processing_error = ''
		WHERE id = $4
	`, content, wordCount, readingMinutes, id)
	return err
}

// MarkPDFFailed transitions a PDF article to failed and stores a human
// readable error message for the frontend to display.
func (r *ArticleRepository) MarkPDFFailed(id int, msg string) error {
	_, err := r.db.Exec(`
		UPDATE articles
		SET processing_state = 'failed',
		    processing_error = $1
		WHERE id = $2
	`, msg, id)
	return err
}

// ResetPDFToProcessing transitions a PDF clip article back into the
// 'processing' state so the OCR worker re-picks it up. Used when the
// user re-captures a scanned PDF that's already been stubbed or
// previously failed.
func (r *ArticleRepository) ResetPDFToProcessing(id int) error {
	_, err := r.db.Exec(`
		UPDATE articles
		SET processing_state = 'processing',
		    processing_error = ''
		WHERE id = $1
	`, id)
	return err
}

// UserOwnsArticle returns true if userID owns the article via the
// feed.owner_id link. Used by handlers that authorize per-article
// resource access (e.g. PDF image serving). A missing article — or
// a feed whose owner is someone else — both yield (false, nil); only
// driver-level failures return a non-nil error.
func (r *ArticleRepository) UserOwnsArticle(userID, articleID int) (bool, error) {
	var owns bool
	err := r.db.QueryRow(`
		SELECT EXISTS(
			SELECT 1 FROM articles a
			JOIN feeds f ON f.id = a.feed_id
			WHERE a.id = $1 AND f.owner_id = $2
		)
	`, articleID, userID).Scan(&owns)
	return owns, err
}

// GetPDFOCRPending returns clip articles awaiting OCR (processing_state
// = 'processing' AND is_clip = true AND parent_article_id IS NULL).
// The parent_article_id filter prevents collision with link_set's own
// use of processing_state for child fetches.
func (r *ArticleRepository) GetPDFOCRPending(limit int) ([]model.Article, error) {
	query := `
		SELECT id, feed_id, title, url, content, published_at,
		       summary_brief, summary_detailed, fetched_at, word_count, reading_minutes,
		       media_url, media_type, media_duration_seconds,
		       links_extendable, parent_article_id, processing_state,
		       COALESCE(processing_error, '') as processing_error,
		       prerank_score, editor_note, kind
		FROM articles
		WHERE processing_state = 'processing'
		  AND is_clip = true
		  AND parent_article_id IS NULL
		ORDER BY id ASC
		LIMIT $1
	`
	rows, err := r.db.Query(query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return r.scanArticleNoFeedTitle(rows)
}

// PDFOCRPending rechecks whether a selected PDF still needs worker processing.
func (r *ArticleRepository) PDFOCRPending(ctx context.Context, id int) (bool, error) {
	var pending bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM articles WHERE id=$1 AND processing_state='processing'
		  AND is_clip AND parent_article_id IS NULL
	)`, id).Scan(&pending)
	return pending, err
}

// querier returns the underlying Querier. Exposed (unexported) so the
// _internal_test.go file in this package can assert that WithCtx rebinds it.
// Do not call from production code.
func (r *ArticleRepository) querier() Querier { return r.db }

// ReplaceFetchedContent is a compare-and-swap so a slow fetch cannot overwrite
// another capture or transcript. Changed bodies invalidate both old summaries.
func (r *ArticleRepository) ReplaceFetchedContent(id int, expected, content string, wordCount, readingMinutes int) (bool, error) {
	result, err := r.db.Exec(`UPDATE articles SET content=$3, word_count=$4, reading_minutes=$5,
 summary_brief=CASE WHEN content IS DISTINCT FROM $3 THEN NULL ELSE summary_brief END,
 summary_detailed=CASE WHEN content IS DISTINCT FROM $3 THEN NULL ELSE summary_detailed END,
 refetch_attempts=0, refetch_retry_started_at=NULL, refetch_next_attempt_at=NULL,
 processing_state=CASE WHEN processing_state IN ('queued','failed') AND $3<>'' THEN 'ready' ELSE processing_state END,
 processing_error=CASE WHEN processing_state IN ('queued','failed') AND $3<>'' THEN '' ELSE processing_error END
 WHERE id=$1 AND COALESCE(content,'')=$2`, id, expected, content, wordCount, readingMinutes)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}
