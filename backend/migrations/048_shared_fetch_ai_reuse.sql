-- Only trusted background workers may read/write generated public results.
-- Never backfill from tenant articles: historical output lacks safe provenance.
CREATE TABLE IF NOT EXISTS shared_default_ai_results (
    cache_key TEXT PRIMARY KEY,
    result JSONB NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL DEFAULT (now() + interval '7 days')
);
CREATE INDEX IF NOT EXISTS idx_shared_default_ai_expiry ON shared_default_ai_results(expires_at);
ALTER TABLE shared_default_ai_results ENABLE ROW LEVEL SECURITY;
ALTER TABLE shared_default_ai_results FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS shared_default_ai_worker ON shared_default_ai_results;
CREATE POLICY shared_default_ai_worker ON shared_default_ai_results
    USING (app_rls_bypass()) WITH CHECK (app_rls_bypass());
