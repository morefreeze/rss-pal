-- Older results are refreshed on the next authorized article open.
ALTER TABLE explore_article_content
    ADD COLUMN IF NOT EXISTS extraction_version INTEGER NOT NULL DEFAULT 0;
