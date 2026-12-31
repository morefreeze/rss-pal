package explore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository/ctxkey"
	"github.com/bytedance/rss-pal/internal/rss"
	"github.com/bytedance/rss-pal/internal/util"
	"github.com/lib/pq"
)

const (
	MaxSubscribeSources  = 12
	SubscribeSnapshotAge = 30 * 24 * time.Hour
)

var (
	ErrInvalidSubscribeRequest    = errors.New("invalid explore subscription request")
	ErrSubscribeSourceUnavailable = errors.New("explore source is not available to this user")
)

// Querier is the database surface needed by subscription promotion. Both
// *sql.DB and *sql.Tx implement it, which lets HTTP requests reuse their RLS
// transaction while workers and tests can start a short transaction here.
type Querier interface {
	Exec(query string, args ...interface{}) (sql.Result, error)
	ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
	Query(query string, args ...interface{}) (*sql.Rows, error)
	QueryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error)
	QueryRow(query string, args ...interface{}) *sql.Row
	QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row
}

type SubscribeResult struct {
	SourceID       int  `json:"source_id"`
	FeedID         int  `json:"feed_id"`
	Created        bool `json:"created"`
	CopiedArticles int  `json:"copied_articles"`
}

type SubscribeService struct {
	db           Querier
	contentCache Querier
	now          func() time.Time
}

func NewSubscribeService(db Querier, clocks ...func() time.Time) *SubscribeService {
	now := time.Now
	if len(clocks) > 0 && clocks[0] != nil {
		now = clocks[0]
	}
	return &SubscribeService{db: db, now: now}
}

func (s *SubscribeService) WithQuerier(db Querier) *SubscribeService {
	if s == nil {
		return nil
	}
	return &SubscribeService{db: db, contentCache: s.contentCache, now: s.now}
}

func (s *SubscribeService) WithCtx(c interface{ Get(string) (any, bool) }) *SubscribeService {
	if s == nil {
		return nil
	}
	if value, ok := c.Get(ctxkey.Tx); ok {
		if db, ok := value.(Querier); ok {
			return s.WithQuerier(db)
		}
	}
	return s
}

func (s *SubscribeService) SubscribeOne(userID, sourceID int) (SubscribeResult, error) {
	results, err := s.Subscribe(userID, []int{sourceID})
	if err != nil {
		return SubscribeResult{}, err
	}
	return results[0], nil
}

// Subscribe validates the complete selection before mutating anything, then
// promotes every source and its cached articles in one transaction.
func (s *SubscribeService) Subscribe(userID int, sourceIDs []int) ([]SubscribeResult, error) {
	if s == nil || s.db == nil || userID <= 0 || len(sourceIDs) == 0 || len(sourceIDs) > MaxSubscribeSources {
		return nil, ErrInvalidSubscribeRequest
	}
	seen := make(map[int]struct{}, len(sourceIDs))
	for _, sourceID := range sourceIDs {
		if sourceID <= 0 {
			return nil, ErrInvalidSubscribeRequest
		}
		if _, duplicate := seen[sourceID]; duplicate {
			return nil, ErrInvalidSubscribeRequest
		}
		seen[sourceID] = struct{}{}
	}

	tx, commit, rollback, err := subscribeTxOrBegin(s.db)
	if err != nil {
		return nil, err
	}
	defer rollback()

	now := s.now().UTC()
	// Serialize promotions for this owner before taking any feed row locks.
	if _, err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, fmt.Sprintf("explore-promotion:%d", userID)); err != nil {
		return nil, err
	}
	sources, err := loadPromotableSources(tx, userID, sourceIDs, now)
	if err != nil {
		return nil, err
	}
	if len(sources) != len(sourceIDs) {
		return nil, ErrSubscribeSourceUnavailable
	}

	// Mutate in one stable order to avoid reversed batch requests deadlocking
	// on owner/url uniqueness locks. Results are restored to request order.
	bySource := make(map[int]SubscribeResult, len(sources))
	newCount := 0
	for _, source := range sources {
		feed, created, err := GetOrCreateOwnerScopedFeed(tx, userID, source.URL, source.Title, source.FeedType)
		if err != nil {
			return nil, err
		}
		if created {
			newCount++
		}
		bySource[source.ID] = SubscribeResult{SourceID: source.ID, FeedID: feed.ID, Created: created}
	}
	index := 0
	for _, source := range sources {
		result := bySource[source.ID]
		var share *int
		if len(sourceIDs) > 1 {
			if !result.Created {
				continue // bulk promotions seed only newly created subscriptions
			}
			value := rss.BatchInitialShare(newCount, index)
			share = &value
			index++
			if _, err := tx.Exec(`UPDATE feeds SET batch_initial_remaining=$2 WHERE id=$1 AND owner_id=$3`, result.FeedID, value, userID); err != nil {
				return nil, err
			}
		} else if !result.Created {
			var imported bool
			if err := tx.QueryRow(`SELECT batch_initial_remaining IS NOT NULL FROM feeds WHERE id=$1 AND owner_id=$2`, result.FeedID, userID).Scan(&imported); err != nil {
				return nil, err
			}
			if imported {
				continue // retrying a batch feed individually must not reopen history
			}
		}
		copied, err := copyExploreArticles(tx, s.contentCache, userID, source.ID, result.FeedID, now, share)
		if err != nil {
			return nil, err
		}
		result.CopiedArticles = copied
		bySource[source.ID] = result
	}
	results := make([]SubscribeResult, len(sourceIDs))
	for index, sourceID := range sourceIDs {
		results[index] = bySource[sourceID]
	}
	if err := commit(); err != nil {
		return nil, err
	}
	return results, nil
}

type promotableSource struct {
	ID       int
	URL      string
	Title    string
	FeedType string
}

func visibleSubscribeNormalizedURLs(db Querier, userID int) ([]string, error) {
	rows, err := db.Query(`SELECT url FROM feeds WHERE owner_id=$1 ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]struct{}{}
	result := []string{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		normalized := util.NormalizeURL(strings.TrimSpace(raw))
		if normalized == "" {
			continue
		}
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		result = append(result, normalized)
	}
	return result, rows.Err()
}

func loadPromotableSources(db Querier, userID int, sourceIDs []int, now time.Time) ([]promotableSource, error) {
	formalURLs, err := visibleSubscribeNormalizedURLs(db, userID)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`
		WITH cold_ranked AS (
			SELECT source.id,COALESCE(source.health_score,0) AS health_score,observation.last_seen_at
			FROM recommended_feeds source
			JOIN LATERAL (
				SELECT item.last_seen_at,COALESCE(provider.topic,'') AS topic
				FROM explore_source_observations item
				JOIN explore_registry_providers provider ON provider.id=item.provider_id
				WHERE item.source_id=source.id AND provider.enabled
				  AND item.last_seen_at >= $3::timestamp - GREATEST(provider.sync_interval_minutes * 2 * INTERVAL '1 minute', INTERVAL '6 hours')
				ORDER BY item.last_seen_at DESC,item.id DESC LIMIT 1
			) observation ON true
			WHERE source.validation_status='valid' AND source.is_broken=false
			  AND source.merged_into_source_id IS NULL
			  AND source.url !~* '^https?://sandbox[.]getindico[.]io[.]?(:[0-9]+)?([/?#]|$)'
			  AND EXISTS (SELECT 1 FROM explore_articles article WHERE article.source_id=source.id
			      AND (article.published_at IS NULL OR article.published_at <= $3::timestamp + INTERVAL '24 hours'))
			  AND NOT EXISTS (
				SELECT 1 FROM explore_feedback hidden
				WHERE hidden.user_id=$1 AND hidden.source_id=source.id AND hidden.feedback_type='hide_source'
			  )
			  AND NOT EXISTS (
				SELECT 1 FROM explore_feedback dampened
				WHERE dampened.user_id=$1 AND dampened.feedback_type='dampen_topic'
				  AND dampened.topic=COALESCE(NULLIF(source.category,''),NULLIF(observation.topic,''),'')
			  )
			  AND NOT source.normalized_url=ANY($4)
			ORDER BY COALESCE(source.health_score,0) DESC,observation.last_seen_at DESC,source.id
			LIMIT 12
		), cold_sources AS (SELECT id FROM cold_ranked)
		SELECT source.id, source.url, source.title, COALESCE(NULLIF(source.feed_type,''),'rss')
		FROM recommended_feeds source
		WHERE source.id=ANY($2)
		  AND source.validation_status='valid'
		  AND source.is_broken=false
		  AND source.merged_into_source_id IS NULL
		  AND source.url !~* '^https?://sandbox[.]getindico[.]io[.]?(:[0-9]+)?([/?#]|$)'
		  AND (EXISTS (
		      SELECT 1
		      FROM explore_batch_sources batch_source
		      JOIN explore_batches batch
		        ON batch.id=batch_source.batch_id AND batch.user_id=batch_source.user_id
		      WHERE batch_source.user_id=$1
		        AND batch_source.source_id=source.id
		        AND batch.status='done'
		        AND batch.completed_at >= $3::timestamp - INTERVAL '30 days'
		  ) OR source.id IN (SELECT id FROM cold_sources) OR source.normalized_url=ANY($4))
		ORDER BY source.id
		FOR SHARE OF source`, userID, pq.Array(sourceIDs), now, pq.Array(formalURLs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sources := make([]promotableSource, 0, len(sourceIDs))
	for rows.Next() {
		var source promotableSource
		if err := rows.Scan(&source.ID, &source.URL, &source.Title, &source.FeedType); err != nil {
			return nil, err
		}
		sources = append(sources, source)
	}
	return sources, rows.Err()
}

const copyExploreArticleCandidatesSQL = `
	SELECT article.id,article.title,article.url,article.content,article.published_at,article.fetched_at,article.content_version
	FROM explore_articles article
	JOIN feeds target ON target.id=$2
	WHERE article.source_id=$1
	  AND target.owner_id=$3
	  AND ($4::int IS NULL OR article.published_at BETWEEN $5::timestamp AND $6::timestamp)
	ORDER BY CASE WHEN $4::int IS NOT NULL THEN article.published_at END DESC NULLS LAST,article.id
	LIMIT $4
	FOR SHARE OF target`

// Only a nonempty body at least as long as the current body may replace it.
// The condition is evaluated under the upsert row lock, including concurrent worker updates.
const copyExploreBodyAcceptedSQL = `btrim(COALESCE(EXCLUDED.content,''))<>'' AND char_length(COALESCE(EXCLUDED.content,''))>=char_length(COALESCE(articles.content,''))`
const copyExploreArticleUpsertSQL = `
 INSERT INTO articles(feed_id,title,url,content,published_at,fetched_at,word_count,reading_minutes)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
 ON CONFLICT (feed_id,url) WHERE parent_article_id IS NULL AND NOT is_clip
 DO UPDATE SET
 summary_brief=CASE WHEN articles.content IS DISTINCT FROM EXCLUDED.content AND ` + copyExploreBodyAcceptedSQL + ` THEN NULL ELSE articles.summary_brief END,
 summary_detailed=CASE WHEN articles.content IS DISTINCT FROM EXCLUDED.content AND ` + copyExploreBodyAcceptedSQL + ` THEN NULL ELSE articles.summary_detailed END,
 title=EXCLUDED.title,
 content=CASE WHEN ` + copyExploreBodyAcceptedSQL + ` THEN EXCLUDED.content ELSE articles.content END,
 published_at=EXCLUDED.published_at,
 fetched_at=GREATEST(articles.fetched_at,EXCLUDED.fetched_at),
 word_count=CASE WHEN ` + copyExploreBodyAcceptedSQL + ` THEN EXCLUDED.word_count ELSE articles.word_count END,
 reading_minutes=CASE WHEN ` + copyExploreBodyAcceptedSQL + ` THEN EXCLUDED.reading_minutes ELSE articles.reading_minutes END`

type exploreArticleCopyCandidate struct {
	id             int
	contentVersion int
	title          string
	url            string
	content        sql.NullString
	publishedAt    sql.NullTime
	fetchedAt      time.Time
}

func copyExploreArticles(db Querier, cache Querier, userID, sourceID, feedID int, now time.Time, share *int) (int, error) {
	rows, err := db.Query(copyExploreArticleCandidatesSQL, sourceID, feedID, userID, share, now.Add(-rss.BatchInitialMaxAge), now)
	if err != nil {
		return 0, err
	}
	candidates := make([]exploreArticleCopyCandidate, 0)
	for rows.Next() {
		var candidate exploreArticleCopyCandidate
		if err := rows.Scan(
			&candidate.id, &candidate.title, &candidate.url, &candidate.content,
			&candidate.publishedAt, &candidate.fetchedAt, &candidate.contentVersion,
		); err != nil {
			rows.Close()
			return 0, err
		}
		candidates = append(candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}

	originals, err := loadCopiedOriginals(cache, candidates)
	if err != nil {
		return 0, err
	}
	copied := 0
	for _, candidate := range candidates {
		if candidate.content.Valid && candidate.contentVersion < rss.FeedContentVersion {
			candidate.content.String = rss.NormalizeFeedContent(candidate.content.String, candidate.url)
		}
		if body, ok := originals[candidate.id]; ok && body.url == candidate.url && len([]rune(body.content)) > len([]rune(candidate.content.String)) {
			candidate.content = sql.NullString{String: body.content, Valid: true}
		}
		wordCount, readingMinutes := rss.ComputeMetrics(candidate.content.String)
		var content interface{}
		if candidate.content.Valid {
			content = candidate.content.String
		}
		var publishedAt interface{}
		if candidate.publishedAt.Valid {
			publishedAt = candidate.publishedAt.Time
		}
		args := []interface{}{
			feedID, candidate.title, candidate.url, content, publishedAt,
			candidate.fetchedAt, wordCount, readingMinutes,
		}
		result, err := db.Exec(copyExploreArticleUpsertSQL, args...)
		if err != nil {
			return 0, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		copied += int(count)
	}
	return copied, nil
}

// GetOrCreateOwnerScopedFeed creates one feed per owner+URL and safely
// re-reads the winner of a race. Other owners never supply a subscription.
func GetOrCreateOwnerScopedFeed(db Querier, ownerID int, url, title, feedType string) (*model.Feed, bool, error) {
	url = strings.TrimSpace(url)
	title = strings.TrimSpace(title)
	feedType = strings.TrimSpace(feedType)
	if db == nil || ownerID <= 0 || url == "" {
		return nil, false, ErrInvalidSubscribeRequest
	}
	if feedType == "" {
		feedType = "rss"
	}
	normalizedURL := util.NormalizeURL(url)
	if _, err := db.Exec(`SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, fmt.Sprintf("explore-subscribe:%d:%s", ownerID, normalizedURL)); err != nil {
		return nil, false, err
	}
	if owned, err := findNormalizedOwnerScopedFeed(db, ownerID, normalizedURL); err == nil {
		return owned, false, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}

	owner := ownerID
	feed := &model.Feed{URL: url, Title: title, OwnerID: &owner, FeedType: feedType, FetchIntervalMin: 60, IsActive: true, Status: "active"}
	err := db.QueryRow(`
		INSERT INTO feeds (url,title,fetch_interval_minutes,is_active,owner_id,feed_type,status,expand_links)
		VALUES ($1,$2,60,true,$3,$4,'active',false)
		ON CONFLICT ((COALESCE(owner_id,0)),url) DO NOTHING
		RETURNING id,created_at`, url, title, ownerID, feedType).Scan(&feed.ID, &feed.CreatedAt)
	if err == nil {
		return feed, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	feed, err = scanOwnerScopedFeed(db.QueryRow(`
		SELECT id,url,title,owner_id,feed_type,fetch_interval_minutes,is_active,status,created_at
		FROM feeds WHERE owner_id=$1 AND url=$2
		FOR SHARE`, ownerID, url))
	if err != nil {
		return nil, false, err
	}
	return feed, false, nil
}

func findNormalizedOwnerScopedFeed(db Querier, ownerID int, normalizedURL string) (*model.Feed, error) {
	rows, err := db.Query(`
		SELECT id,url,title,owner_id,feed_type,fetch_interval_minutes,is_active,status,created_at
		FROM feeds WHERE owner_id=$1 ORDER BY id FOR SHARE`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var feed model.Feed
		var title, feedType, status sql.NullString
		var owner sql.NullInt64
		if err := rows.Scan(&feed.ID, &feed.URL, &title, &owner, &feedType, &feed.FetchIntervalMin, &feed.IsActive, &status, &feed.CreatedAt); err != nil {
			return nil, err
		}
		if util.NormalizeURL(strings.TrimSpace(feed.URL)) != normalizedURL {
			continue
		}
		feed.Title, feed.FeedType, feed.Status = title.String, feedType.String, status.String
		if owner.Valid {
			value := int(owner.Int64)
			feed.OwnerID = &value
		}
		return &feed, nil
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return nil, sql.ErrNoRows
}

func scanOwnerScopedFeed(row *sql.Row) (*model.Feed, error) {
	var feed model.Feed
	var title, feedType, status sql.NullString
	var ownerID sql.NullInt64
	if err := row.Scan(&feed.ID, &feed.URL, &title, &ownerID, &feedType, &feed.FetchIntervalMin, &feed.IsActive, &status, &feed.CreatedAt); err != nil {
		return nil, err
	}
	feed.Title, feed.FeedType, feed.Status = title.String, feedType.String, status.String
	if ownerID.Valid {
		owner := int(ownerID.Int64)
		feed.OwnerID = &owner
	}
	return &feed, nil
}

func subscribeTxOrBegin(db Querier) (Querier, func() error, func() error, error) {
	if tx, ok := db.(*sql.Tx); ok {
		noop := func() error { return nil }
		return tx, noop, noop, nil
	}
	pool, ok := db.(*sql.DB)
	if !ok {
		return nil, nil, nil, fmt.Errorf("subscribe txOrBegin: Querier is neither *sql.Tx nor *sql.DB")
	}
	tx, err := pool.Begin()
	if err != nil {
		return nil, nil, nil, err
	}
	return tx, tx.Commit, tx.Rollback, nil
}
