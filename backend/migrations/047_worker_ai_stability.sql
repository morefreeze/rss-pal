-- Independent of the existing 047 AI usage migration; safe on existing volumes.
-- Summary attempts already live in article_summary_jobs (060). Classification
-- has no job state, so keep its bounded retry state on the RLS-protected article.
ALTER TABLE articles ADD COLUMN IF NOT EXISTS classification_attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE articles ADD COLUMN IF NOT EXISTS classification_attempted_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_articles_classification_queue
 ON articles(feed_id, fetched_at DESC, id)
 WHERE category IS NULL AND classification_attempts < 3;
