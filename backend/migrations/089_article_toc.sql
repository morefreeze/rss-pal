-- Reader table of contents: a per-article, lazily derived navigation cache.
--
-- toc_state is NULL until a derivation attempt succeeds, then 'ready' (entries
-- usable for jump links) or 'none' (decided by hard rules or the model that
-- this article does not benefit from a TOC). Failures keep toc_state NULL so a
-- later reader can retry; toc_attempts/toc_attempted_at provide the cooldown and
-- toc_lease_until is the single-flight claim that stops concurrent readers from
-- paying for the same model call twice.
ALTER TABLE articles ADD COLUMN IF NOT EXISTS toc_state VARCHAR(16);
ALTER TABLE articles ADD COLUMN IF NOT EXISTS toc_generation JSONB;
ALTER TABLE articles ADD COLUMN IF NOT EXISTS toc_attempted_at TIMESTAMP;
ALTER TABLE articles ADD COLUMN IF NOT EXISTS toc_attempts INT NOT NULL DEFAULT 0;
ALTER TABLE articles ADD COLUMN IF NOT EXISTS toc_lease_until TIMESTAMP;

-- The cache is only valid for the exact inputs it was derived from. Any write
-- that replaces the title or the body (fetch refresh, capture repair, import,
-- manual edit) drops the derivation instead of silently serving stale anchors.
CREATE OR REPLACE FUNCTION invalidate_article_toc() RETURNS trigger AS $$
BEGIN
 IF NEW.title IS DISTINCT FROM OLD.title OR NEW.content IS DISTINCT FROM OLD.content THEN
  NEW.toc_state := NULL;
  NEW.toc_generation := NULL;
  NEW.toc_attempted_at := NULL;
  NEW.toc_attempts := 0;
  NEW.toc_lease_until := NULL;
 END IF;
 RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS articles_toc_invalidate ON articles;
CREATE TRIGGER articles_toc_invalidate
 BEFORE UPDATE OF title,content ON articles
 FOR EACH ROW EXECUTE FUNCTION invalidate_article_toc();
