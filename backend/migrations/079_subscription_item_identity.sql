BEGIN;

ALTER TABLE articles ADD COLUMN IF NOT EXISTS subscription_item_key BYTEA;

CREATE UNIQUE INDEX IF NOT EXISTS articles_feed_subscription_item_key_idx
    ON articles (feed_id, subscription_item_key)
    WHERE subscription_item_key IS NOT NULL;

-- BestBlogs uses issueNNN as its RSS GUID. It was also part of the old URLs,
-- so a bookmark from before the domain migration can keep the same article ID.
WITH legacy AS (
    SELECT a.id, a.feed_id,
           substring(a.url FROM '^https?://(?:www\.)?bestblogs\.dev/(?:en/|zh/)?newsletter/(issue[0-9]+)/?(?:[?#].*)?$') AS guid
    FROM articles a
    JOIN feeds f ON f.id = a.feed_id
    WHERE f.feed_type = 'rss'
      AND a.parent_article_id IS NULL AND NOT a.is_clip
      AND f.url ~ '^https?://(?:www\.)?bestblogs\.dev/(?:en/|zh/)?feeds/rss/newsletter/?(?:[?#].*)?$'
), originals AS (
    SELECT DISTINCT ON (feed_id, guid) id, feed_id, sha256(convert_to(guid, 'UTF8')) AS item_key
    FROM legacy
    WHERE guid IS NOT NULL
    ORDER BY feed_id, guid, id
)
UPDATE articles a
SET subscription_item_key = o.item_key
FROM originals o
WHERE a.id = o.id AND a.subscription_item_key IS NULL
  AND NOT EXISTS (
      SELECT 1 FROM articles existing
      WHERE existing.feed_id = o.feed_id AND existing.subscription_item_key = o.item_key
  );

COMMIT;
