BEGIN;
CREATE TABLE IF NOT EXISTS user_feedback (
    id SERIAL PRIMARY KEY,
    user_id INTEGER NULL REFERENCES users(id) ON DELETE SET NULL,
    category VARCHAR(32) NOT NULL CHECK (category IN ('bug', 'feature', 'experience', 'other')),
    title VARCHAR(200) NOT NULL DEFAULT '',
    content TEXT NOT NULL CHECK (char_length(content) BETWEEN 1 AND 5000),
    contact VARCHAR(200) NOT NULL DEFAULT '',
    page_url VARCHAR(500) NOT NULL DEFAULT '',
    client_context JSONB NOT NULL DEFAULT '{}'::jsonb,
    status VARCHAR(32) NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'in_progress', 'resolved', 'closed')),
    admin_reply TEXT NOT NULL DEFAULT '',
    admin_note TEXT NOT NULL DEFAULT '',
    replied_by INTEGER NULL REFERENCES users(id) ON DELETE SET NULL,
    replied_at TIMESTAMPTZ NULL,
    resolved_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE TABLE IF NOT EXISTS user_feedback_attachments (
    id SERIAL PRIMARY KEY,
    feedback_id INTEGER NOT NULL REFERENCES user_feedback(id) ON DELETE CASCADE,
    user_id INTEGER NULL REFERENCES users(id) ON DELETE SET NULL,
    storage_key VARCHAR(128) NOT NULL,
    content_type VARCHAR(64) NOT NULL CHECK (content_type IN ('image/png', 'image/jpeg', 'image/webp')),
    size_bytes INTEGER NOT NULL CHECK (size_bytes > 0 AND size_bytes <= 5242880),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (feedback_id, storage_key)
);
CREATE INDEX IF NOT EXISTS idx_user_feedback_user_created ON user_feedback (user_id, created_at DESC, id DESC) WHERE user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_user_feedback_created ON user_feedback (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_user_feedback_attachments_feedback ON user_feedback_attachments (feedback_id, id);

ALTER TABLE user_feedback ENABLE ROW LEVEL SECURITY;
ALTER TABLE user_feedback FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS user_feedback_user_isolation ON user_feedback;
CREATE POLICY user_feedback_user_isolation ON user_feedback
    USING (app_rls_bypass() OR user_id = app_current_user_id())
    WITH CHECK (app_rls_bypass() OR user_id = app_current_user_id());
ALTER TABLE user_feedback_attachments ENABLE ROW LEVEL SECURITY;
ALTER TABLE user_feedback_attachments FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS user_feedback_attachments_user_isolation ON user_feedback_attachments;
CREATE POLICY user_feedback_attachments_user_isolation ON user_feedback_attachments
    USING (app_rls_bypass() OR (user_id = app_current_user_id() AND EXISTS (SELECT 1 FROM user_feedback f WHERE f.id = feedback_id)))
    WITH CHECK (app_rls_bypass() OR (user_id = app_current_user_id() AND EXISTS (SELECT 1 FROM user_feedback f WHERE f.id = feedback_id)));
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'rsspal_app') THEN
        -- Migration 034's default privileges otherwise grant UPDATE/DELETE.
        REVOKE ALL ON user_feedback, user_feedback_attachments FROM rsspal_app;
        GRANT SELECT, INSERT ON user_feedback, user_feedback_attachments TO rsspal_app;
        REVOKE ALL ON SEQUENCE user_feedback_id_seq, user_feedback_attachments_id_seq FROM rsspal_app;
        GRANT USAGE, SELECT ON SEQUENCE user_feedback_id_seq, user_feedback_attachments_id_seq TO rsspal_app;
    END IF;
END $$;
COMMIT;
