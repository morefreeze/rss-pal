-- Allow non-retryable upstream content-filter rejections to be marked skipped
-- without tripping terminal-failure alerts or looping background retries.
ALTER TABLE article_summary_jobs DROP CONSTRAINT IF EXISTS article_summary_jobs_state_check;
ALTER TABLE article_summary_jobs ADD CONSTRAINT article_summary_jobs_state_check
 CHECK (state IN ('running', 'failed', 'done', 'skipped'));
ALTER TABLE articles ADD COLUMN IF NOT EXISTS classification_skipped BOOLEAN NOT NULL DEFAULT FALSE;
