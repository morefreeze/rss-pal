-- Search uses four article fields and two feed fields. Multi-column GIN
-- supports each ILIKE independently, preserving NULL and field boundaries.
-- Install in public so per-schema test databases do not own the extension.
CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;

-- Run without a wrapping transaction (as status-migrate does). Concurrent
-- builds keep ingestion writable; no grants or RLS policies are changed.
-- PostgreSQL 15 cannot push non-leakproof ILIKE through RLS: these indexes
-- accelerate privileged queries, but do not bypass that security barrier.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_articles_search_trgm
    ON articles USING gin (title gin_trgm_ops, url gin_trgm_ops,
                           summary_brief gin_trgm_ops, content gin_trgm_ops);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_feeds_search_trgm
    ON feeds USING gin (title gin_trgm_ops, url gin_trgm_ops);

-- Ownership lives on feeds, while read/save state is a per-user overlay.
-- Existing reading_progress(user_id, article_id) already covers read joins.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_feeds_owner_id_id
    ON feeds (owner_id, id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_user_preferences_saved_articles
    ON user_preferences (user_id, article_id)
    WHERE signal_type = 'save' AND signal_value = 1.0;

-- Match the actual smart chronological order, including its seven-day floor,
-- rather than a plain published_at index that cannot satisfy this ordering.
-- Global order also supports the bounded pinyin fallback; feed-leading order
-- supports a single subscription. id is available for stable keyset paging.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_articles_smart_published
    ON articles (DATE_TRUNC('day', GREATEST(COALESCE(published_at, fetched_at), fetched_at - INTERVAL '7 days')) DESC,
                 COALESCE(published_at, fetched_at) DESC, id DESC);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_articles_feed_smart_published
    ON articles (feed_id,
                 DATE_TRUNC('day', GREATEST(COALESCE(published_at, fetched_at), fetched_at - INTERVAL '7 days')) DESC,
                 COALESCE(published_at, fetched_at) DESC, id DESC);
