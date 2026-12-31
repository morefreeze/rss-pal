ALTER TABLE feeds
    ADD COLUMN IF NOT EXISTS batch_initial_remaining INTEGER CHECK (batch_initial_remaining BETWEEN 0 AND 300),
    ADD COLUMN IF NOT EXISTS batch_observed_at TIMESTAMP,
    ADD COLUMN IF NOT EXISTS batch_undated_keys TEXT[] NOT NULL DEFAULT '{}';

-- Serialize article admission for batch feeds. The row lock lasts through
-- INSERT; the AFTER trigger spends a slot only for an actual inserted row,
-- not for retries that hit ON CONFLICT. Both run with the caller's RLS role.
CREATE OR REPLACE FUNCTION check_batch_feed_article() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    remaining INTEGER;
    observed TIMESTAMP;
    now_utc TIMESTAMP := statement_timestamp() AT TIME ZONE 'UTC';
BEGIN
    SELECT batch_initial_remaining, batch_observed_at INTO remaining, observed
      FROM feeds WHERE id = NEW.feed_id AND batch_initial_remaining IS NOT NULL FOR NO KEY UPDATE;
    IF NOT FOUND THEN RETURN NEW; END IF;
    IF observed IS NULL THEN
        IF remaining = 0 OR NEW.published_at IS NULL OR NEW.published_at < now_utc - INTERVAL '7 days' OR NEW.published_at > now_utc THEN
            RETURN NULL;
        END IF;
    ELSIF NEW.published_at <= observed THEN
        RETURN NULL;
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION spend_batch_feed_article() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE feeds SET batch_initial_remaining = batch_initial_remaining - 1
     WHERE id = NEW.feed_id AND batch_initial_remaining IS NOT NULL AND batch_observed_at IS NULL;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS articles_batch_feed_check ON articles;
CREATE TRIGGER articles_batch_feed_check BEFORE INSERT ON articles
FOR EACH ROW WHEN (NEW.parent_article_id IS NULL AND NOT NEW.is_clip) EXECUTE FUNCTION check_batch_feed_article();

DROP TRIGGER IF EXISTS articles_batch_feed_spend ON articles;
CREATE TRIGGER articles_batch_feed_spend AFTER INSERT ON articles
FOR EACH ROW WHEN (NEW.parent_article_id IS NULL AND NOT NEW.is_clip) EXECUTE FUNCTION spend_batch_feed_article();
