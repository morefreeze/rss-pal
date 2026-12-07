package repository

import (
	"context"
	"database/sql"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/rss"
)

func publicCatalogContains(ctx context.Context, db Querier, raw string) (bool, error) {
	key := rss.SharedURLKey(raw)
	if key == "" {
		return false, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT url FROM public_feed_catalog WHERE published`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var candidate string
		if err := rows.Scan(&candidate); err != nil {
			return false, err
		}
		if rss.SharedURLKey(candidate) == key {
			return true, nil
		}
	}
	return false, rows.Err()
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
