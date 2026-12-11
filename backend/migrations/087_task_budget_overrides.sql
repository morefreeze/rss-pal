BEGIN;
SET LOCAL app.bypass_rls = 'true';
CREATE TABLE IF NOT EXISTS task_budget_overrides (
    id SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    revision BIGINT NOT NULL DEFAULT 0 CHECK (revision >= 0),
    overrides JSONB NOT NULL DEFAULT '{}'::jsonb,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
INSERT INTO task_budget_overrides (id, revision, overrides)
VALUES (1, 0, '{}'::jsonb)
ON CONFLICT (id) DO NOTHING;
ALTER TABLE task_budget_overrides ENABLE ROW LEVEL SECURITY;
ALTER TABLE task_budget_overrides FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS task_budget_overrides_admin ON task_budget_overrides;
CREATE POLICY task_budget_overrides_admin ON task_budget_overrides USING(app_rls_bypass()) WITH CHECK(app_rls_bypass());
COMMIT;
