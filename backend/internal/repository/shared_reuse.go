package repository

import (
	"context"
	"database/sql"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/rss"
)

func publishedPublicCatalogKeys(ctx context.Context, db Querier) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT url FROM public_feed_catalog WHERE published`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := make(map[string]bool)
	for rows.Next() {
		var candidate string
		if err := rows.Scan(&candidate); err != nil {
			return nil, err
		}
		if key := rss.SharedURLKey(candidate); key != "" {
			keys[key] = true
		}
	}
	return keys, rows.Err()
}

func publicCatalogContains(ctx context.Context, db Querier, raw string) (bool, error) {
	key := rss.SharedURLKey(raw)
	if key == "" {
		return false, nil
	}
	keys, err := publishedPublicCatalogKeys(ctx, db)
	if err != nil {
		return false, err
	}
	return keys[key], nil
}

func (r *FeedRepository) CanShareFetch(ctx context.Context, feed model.Feed) bool {
	if feed.ProviderSourceID != nil || feed.FeedType == "html" {
		return false
	}
	ok, err := publicCatalogContains(ctx, r.db, feed.URL)
	return err == nil && ok
}

type BackgroundAIInput struct {
	URL           string
	FeedURL       string
	PublicDefault bool
	Template      *model.SummaryTemplate
}

// Resolve stored ownership/config, never an API caller's assertion of default
// settings. Selecting ANY template (even system styles), or personal AI config,
// opts out. Language/style are currently expressed through those templates.
func (r *ArticleRepository) BackgroundAIInput(ctx context.Context, id int, title, content string) (*BackgroundAIInput, error) {
	var out BackgroundAIInput
	var templateID sql.NullInt64
	var owner sql.NullInt64
	var standard bool
	err := r.db.QueryRowContext(ctx, `SELECT a.url,f.url,f.owner_id,u.default_template_id,
	 COALESCE(NOT a.is_clip AND a.parent_article_id IS NULL AND f.feed_type='rss' AND f.provider_source_id IS NULL
	 AND NOT EXISTS(SELECT 1 FROM user_ai_configs c WHERE c.user_id=f.owner_id),false)
 FROM articles a JOIN feeds f ON f.id=a.feed_id LEFT JOIN users u ON u.id=f.owner_id
	 WHERE a.id=$1 AND a.title=$2 AND COALESCE(a.content,'')=$3`, id, title, content).Scan(&out.URL, &out.FeedURL, &owner, &templateID, &standard)
	if err != nil {
		return nil, err
	}
	if templateID.Valid {
		t := &model.SummaryTemplate{ID: int(templateID.Int64)}
		err := r.db.QueryRowContext(ctx, `SELECT brief_prompt,detailed_prompt FROM summary_templates
 WHERE id=$1 AND (is_system OR user_id=$2)`, t.ID, owner).Scan(&t.BriefPrompt, &t.DetailedPrompt)
		if err != nil {
			return nil, err
		}
		out.Template = t
		return &out, nil
	}
	if standard && rss.SharedURLKey(out.URL) != "" {
		out.PublicDefault, err = publicCatalogContains(ctx, r.db, out.FeedURL)
	}
	return &out, err
}

func (r *ArticleRepository) ReadSharedAI(ctx context.Context, key string) ([]byte, error) {
	var result []byte
	err := r.db.QueryRowContext(ctx, `SELECT result FROM shared_default_ai_results WHERE cache_key=$1 AND expires_at>now()`, key).Scan(&result)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return result, err
}

func (r *ArticleRepository) WriteSharedAI(ctx context.Context, key string, result []byte) error {
	// Expiration cleanup uses its index and bounds work per successful generation.
	_, err := r.db.ExecContext(ctx, `DELETE FROM shared_default_ai_results WHERE cache_key IN
 (SELECT cache_key FROM shared_default_ai_results WHERE expires_at<=now() LIMIT 100)`)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO shared_default_ai_results(cache_key,result) VALUES($1,$2)
 ON CONFLICT(cache_key) DO UPDATE SET result=EXCLUDED.result,expires_at=EXCLUDED.expires_at`, key, string(result))
	return err
}

// FindReusablePublicContent returns recently fetched clean full content for a
// query-free public URL when both the destination feed and the source article's
// feed belong to the published public catalog.
func (r *ArticleRepository) FindReusablePublicContent(ctx context.Context, feedURL, articleURL string, minLength int) (string, error) {
	return r.findReusablePublicContent(ctx, 0, feedURL, articleURL, minLength)
}

// FindReusablePublicContentForArticle resolves the target article's stored feed
// ownership/provenance before checking for reusable public-catalog content.
func (r *ArticleRepository) FindReusablePublicContentForArticle(ctx context.Context, articleID, minLength int) (string, error) {
	var feedURL, articleURL string
	var eligible bool
	err := r.db.QueryRowContext(ctx, `
		SELECT f.url, a.url,
		       COALESCE(NOT a.is_clip AND a.parent_article_id IS NULL
		                AND f.feed_type = 'rss' AND f.provider_source_id IS NULL, false)
		FROM articles a
		JOIN feeds f ON f.id = a.feed_id
		WHERE a.id = $1`, articleID).Scan(&feedURL, &articleURL, &eligible)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil || !eligible {
		return "", err
	}
	return r.findReusablePublicContent(ctx, articleID, feedURL, articleURL, minLength)
}

func (r *ArticleRepository) findReusablePublicContent(ctx context.Context, excludeArticleID int, feedURL, articleURL string, minLength int) (string, error) {
	feedKey := rss.SharedURLKey(feedURL)
	if feedKey == "" || rss.SharedURLKey(articleURL) == "" {
		return "", nil
	}
	catalogKeys, err := publishedPublicCatalogKeys(ctx, r.db)
	if err != nil || !catalogKeys[feedKey] {
		return "", err
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT a.content, f.url
		FROM articles a
		JOIN feeds f ON f.id = a.feed_id
		WHERE a.url = $1
		  AND a.id <> $2
		  AND NOT a.is_clip
		  AND a.parent_article_id IS NULL
		  AND f.feed_type = 'rss'
		  AND f.provider_source_id IS NULL
		  AND LENGTH(a.content) >= $3
		  AND a.content NOT LIKE '%<%>%'
		  AND a.fetched_at >= NOW() - INTERVAL '30 days'
		ORDER BY LENGTH(a.content) DESC, a.fetched_at DESC
		LIMIT 5`, articleURL, excludeArticleID, minLength)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var content, sourceFeedURL string
		if err := rows.Scan(&content, &sourceFeedURL); err != nil {
			return "", err
		}
		if catalogKeys[rss.SharedURLKey(sourceFeedURL)] {
			return content, nil
		}
	}
	return "", rows.Err()
}

// FindReusablePublicLinkSuggestion checks whether another published public-catalog
// article with the same query-free URL was already confirmed as NOT a link set
// within the last 30 days, avoiding redundant HTML fetches and background_fetch budget.
func (r *ArticleRepository) FindReusablePublicLinkSuggestion(ctx context.Context, articleID int) (bool, bool, error) {
	var feedURL, articleURL string
	var eligible bool
	err := r.db.QueryRowContext(ctx, `
		SELECT f.url, a.url,
		       COALESCE(NOT a.is_clip AND a.parent_article_id IS NULL
		                AND f.feed_type = 'rss' AND f.provider_source_id IS NULL, false)
		FROM articles a
		JOIN feeds f ON f.id = a.feed_id
		WHERE a.id = $1`, articleID).Scan(&feedURL, &articleURL, &eligible)
	if err == sql.ErrNoRows {
		return false, false, nil
	}
	if err != nil || !eligible {
		return false, false, err
	}
	feedKey := rss.SharedURLKey(feedURL)
	if feedKey == "" || rss.SharedURLKey(articleURL) == "" {
		return false, false, nil
	}
	catalogKeys, err := publishedPublicCatalogKeys(ctx, r.db)
	if err != nil || !catalogKeys[feedKey] {
		return false, false, err
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT f.url
		FROM articles a
		JOIN feeds f ON f.id = a.feed_id
		WHERE a.url = $1
		  AND a.id <> $2
		  AND NOT a.is_clip
		  AND a.parent_article_id IS NULL
		  AND f.feed_type = 'rss'
		  AND f.provider_source_id IS NULL
		  AND a.link_set_suggested = false
		  AND a.fetched_at >= NOW() - INTERVAL '30 days'
		ORDER BY a.fetched_at DESC
		LIMIT 5`, articleURL, articleID)
	if err != nil {
		return false, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var sourceFeedURL string
		if err := rows.Scan(&sourceFeedURL); err != nil {
			return false, false, err
		}
		if catalogKeys[rss.SharedURLKey(sourceFeedURL)] {
			return false, true, nil
		}
	}
	return false, false, rows.Err()
}
