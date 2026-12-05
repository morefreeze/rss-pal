-- User-leading indexes support RLS filters and list joins. The time-leading
-- event index supports bounded global retention without scanning every user.
-- Idempotent for both initial bootstrap and status-migrate upgrades.
CREATE INDEX IF NOT EXISTS idx_user_preferences_user_article ON user_preferences (user_id, article_id);
CREATE INDEX IF NOT EXISTS idx_reading_progress_user_article ON reading_progress (user_id, article_id);
CREATE INDEX IF NOT EXISTS idx_article_events_time_id ON article_events (occurred_at, id);
