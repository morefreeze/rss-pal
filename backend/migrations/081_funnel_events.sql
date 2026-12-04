BEGIN;

SET LOCAL app.bypass_rls = 'true';

CREATE TABLE IF NOT EXISTS funnel_collection (
    id BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
    started_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp()
);
INSERT INTO funnel_collection (id) VALUES (TRUE) ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS funnel_events (
    event_id UUID PRIMARY KEY,
    visitor_id UUID NOT NULL,
    at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    step TEXT NOT NULL CHECK (step IN ('public_view', 'cta_click', 'register_success', 'first_subscribe', 'first_read', 'd1_return')),
    entry TEXT NOT NULL CHECK (entry IN ('landing', 'share', 'direct', 'other'))
);
CREATE INDEX IF NOT EXISTS funnel_events_at ON funnel_events (at);
CREATE INDEX IF NOT EXISTS funnel_events_step_at ON funnel_events (step, at);

ALTER TABLE funnel_collection ENABLE ROW LEVEL SECURITY;
ALTER TABLE funnel_collection FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS funnel_collection_admin ON funnel_collection;
CREATE POLICY funnel_collection_admin ON funnel_collection
    USING (app_rls_bypass()) WITH CHECK (app_rls_bypass());

ALTER TABLE funnel_events ENABLE ROW LEVEL SECURITY;
ALTER TABLE funnel_events FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS funnel_events_admin ON funnel_events;
CREATE POLICY funnel_events_admin ON funnel_events
    USING (app_rls_bypass()) WITH CHECK (app_rls_bypass());

COMMIT;
