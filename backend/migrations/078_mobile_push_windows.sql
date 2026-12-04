BEGIN;

-- status-migrate replays this file on every deploy. Preferences introduced in
-- 082 own the schedule once frequency exists (daily_2 includes 20:00 Beijing).
DO $$
BEGIN
IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_schema = current_schema()
      AND table_name = 'mobile_push_subscriptions' AND column_name = 'frequency'
) THEN
ALTER TABLE mobile_push_subscriptions ALTER COLUMN due_at SET DEFAULT (
    date_bin(INTERVAL '3 hours', NOW(), TIMESTAMPTZ '1970-01-01 16:00:00+00') + INTERVAL '3 hours'
);

-- Round the old per-device schedule up to a Beijing-time boundary.
UPDATE mobile_push_subscriptions
SET due_at = date_bin(INTERVAL '3 hours', due_at, TIMESTAMPTZ '1970-01-01 16:00:00+00') + INTERVAL '3 hours'
WHERE due_at <> date_bin(INTERVAL '3 hours', due_at, TIMESTAMPTZ '1970-01-01 16:00:00+00');
END IF;
END $$;

COMMIT;
