-- Preserve every accepted generation independently of the current article.
BEGIN;
-- Coordinate backfill/reruns with completion writers updating articles.
LOCK TABLE articles IN SHARE ROW EXCLUSIVE MODE;
CREATE TABLE IF NOT EXISTS article_summary_history (
    id SERIAL PRIMARY KEY,
    article_id INTEGER NOT NULL REFERENCES articles(id) ON DELETE CASCADE,
    user_id INTEGER REFERENCES users(id) ON DELETE CASCADE,
    template_id INTEGER REFERENCES summary_templates(id) ON DELETE SET NULL,
    template_key TEXT NOT NULL,
    template_name VARCHAR(255) NOT NULL DEFAULT '默认模板',
    version INTEGER NOT NULL DEFAULT 1,
    summary_brief TEXT NOT NULL DEFAULT '',
    summary_detailed TEXT NOT NULL DEFAULT '',
    entry_point VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    UNIQUE (article_id, template_key, version)
);
CREATE INDEX IF NOT EXISTS idx_article_summary_history_article_created
    ON article_summary_history (article_id, created_at DESC, id DESC);

ALTER TABLE article_summary_history ENABLE ROW LEVEL SECURITY;
ALTER TABLE article_summary_history FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS article_summary_history_visible ON article_summary_history;
-- Match article_summary_jobs: articles are scoped through feeds.owner_id.
-- user_id is an ownership snapshot, not a separate visibility authority.
CREATE POLICY article_summary_history_visible ON article_summary_history
    USING (app_rls_bypass() OR EXISTS (SELECT 1 FROM articles a WHERE a.id=article_id))
    WITH CHECK (app_rls_bypass() OR EXISTS (SELECT 1 FROM articles a WHERE a.id=article_id));

-- Legacy JSON is not guaranteed to contain typed, in-range values. Temporary
-- helpers also support PostgreSQL versions without pg_input_is_valid().
CREATE OR REPLACE FUNCTION pg_temp.summary_history_int(value TEXT) RETURNS INTEGER AS $$
BEGIN
    RETURN value::integer;
EXCEPTION WHEN data_exception THEN RETURN NULL;
END;
$$ LANGUAGE plpgsql;
CREATE OR REPLACE FUNCTION pg_temp.summary_history_time(value TEXT) RETURNS TIMESTAMPTZ AS $$
DECLARE parsed TIMESTAMPTZ;
BEGIN
    parsed := value::timestamptz;
    IF isfinite(parsed) THEN RETURN parsed; END IF;
    RETURN NULL;
EXCEPTION WHEN data_exception THEN RETURN NULL;
END;
$$ LANGUAGE plpgsql;

INSERT INTO article_summary_history
    (article_id, user_id, template_id, template_key, template_name, version,
     summary_brief, summary_detailed, entry_point, created_at)
-- articles stores its insertion time as fetched_at; it has no created_at.
SELECT a.id, f.owner_id, t.id,
       CASE WHEN t.id IS NULL THEN 'default' ELSE 'template:' || t.id END,
       COALESCE(t.name, '默认模板'), 1,
       COALESCE(a.summary_brief,''), COALESCE(a.summary_detailed,''), 'migration-backfill',
       COALESCE(pg_temp.summary_history_time(a.summary_generation->>'generated_at'), a.fetched_at, NOW())
FROM articles a
LEFT JOIN feeds f ON f.id=a.feed_id
LEFT JOIN summary_templates t ON t.id=pg_temp.summary_history_int(a.summary_generation->>'template_id')
WHERE (COALESCE(a.summary_brief,'')<>'' OR COALESCE(a.summary_detailed,'')<>'')
  AND NOT EXISTS (SELECT 1 FROM article_summary_history h WHERE h.article_id=a.id);

DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='rsspal_app') THEN
        GRANT SELECT,INSERT,UPDATE,DELETE ON article_summary_history TO rsspal_app;
        GRANT USAGE,SELECT ON SEQUENCE article_summary_history_id_seq TO rsspal_app;
    END IF;
END $$;
COMMIT;
