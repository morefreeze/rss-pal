BEGIN;
SET LOCAL app.bypass_rls = 'true';
CREATE TABLE IF NOT EXISTS ops_alert_feishu_target (
    id BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
    receive_id_type TEXT NOT NULL DEFAULT '' CHECK (receive_id_type IN ('', 'open_id', 'user_id', 'union_id', 'email', 'chat_id')),
    receive_id TEXT NOT NULL DEFAULT '',
    target_name TEXT NOT NULL DEFAULT '',
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
INSERT INTO ops_alert_feishu_target (id) VALUES (TRUE) ON CONFLICT DO NOTHING;
ALTER TABLE ops_alert_feishu_target ENABLE ROW LEVEL SECURITY;
ALTER TABLE ops_alert_feishu_target FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS ops_alert_feishu_target_admin ON ops_alert_feishu_target;
CREATE POLICY ops_alert_feishu_target_admin ON ops_alert_feishu_target
    USING (app_rls_bypass()) WITH CHECK (app_rls_bypass());
COMMIT;
