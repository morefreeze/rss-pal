-- Run after 060_article_summary_jobs and 047_worker_ai_stability.
-- No transaction: concurrent builds allow normal task/reader writes to continue.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ops_summary_recent
 ON article_summary_jobs(updated_at);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ops_summary_terminal
 ON article_summary_jobs(lease_expires_at)
 WHERE attempts >= 3 AND state IN ('failed','running');
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ops_classification_recent
 ON articles(classification_attempted_at)
 WHERE classification_attempts > 0;
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ops_classification_terminal
 ON articles(classification_attempted_at)
 WHERE classification_attempts >= 3 AND category IS NULL;
