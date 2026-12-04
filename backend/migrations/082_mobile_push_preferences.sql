BEGIN;

ALTER TABLE mobile_push_subscriptions
    ADD COLUMN IF NOT EXISTS frequency TEXT NOT NULL DEFAULT 'daily_2' CHECK (frequency IN ('daily_1', 'daily_2', 'every_3h')),
    ADD COLUMN IF NOT EXISTS quiet_hours_enabled BOOLEAN NOT NULL DEFAULT TRUE,
    ADD COLUMN IF NOT EXISTS quiet_start_hour SMALLINT NOT NULL DEFAULT 22 CHECK (quiet_start_hour BETWEEN 0 AND 23),
    ADD COLUMN IF NOT EXISTS quiet_end_hour SMALLINT NOT NULL DEFAULT 8 CHECK (quiet_end_hour BETWEEN 0 AND 23);

-- SQL inserts that omit due_at use the next default daily_2 window. Changing
-- the default never rewrites already scheduled subscriptions on replay.
ALTER TABLE mobile_push_subscriptions ALTER COLUMN due_at SET DEFAULT (
    (date_trunc('day', NOW() AT TIME ZONE 'Asia/Shanghai') +
        CASE
            WHEN (NOW() AT TIME ZONE 'Asia/Shanghai')::time < TIME '09:00' THEN INTERVAL '9 hours'
            WHEN (NOW() AT TIME ZONE 'Asia/Shanghai')::time < TIME '20:00' THEN INTERVAL '20 hours'
            ELSE INTERVAL '1 day 9 hours'
        END) AT TIME ZONE 'Asia/Shanghai'
);

-- Existing RLS policies and delivery checkpoints remain unchanged. The worker
-- reschedules any legacy three-hour due_at that is outside the new preferences.
COMMIT;
