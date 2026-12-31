"""Unit tests for the /review KPI strip and 12-day release series."""

import unittest
from datetime import datetime, timedelta, timezone

from review_insight import (
    CST,
    build_growth_insight,
    build_series,
    build_window,
    is_approved,
    parse_cst_datetime,
    publish_date,
)


def beijing(*args):
    return datetime(*args, tzinfo=CST)


def item(**kwargs):
    base = {
        "id": "post-1",
        "platform": "reddit",
        "status": "pending_review",
        "scheduled_at": "2026-12-31 10:00",
        "human_review": {"decision": None},
        "ai_review": {},
        "publish_result": {},
    }
    base.update(kwargs)
    return base


class WindowTests(unittest.TestCase):
    def test_window_is_seven_past_and_five_future_beijing_days(self):
        now, days, window = build_window(beijing(2026, 12, 31, 0, 30))
        self.assertEqual(len(days), 12)
        self.assertEqual(days[0].isoformat(), "2026-12-25")
        self.assertEqual(days[6].isoformat(), "2026-12-31")
        self.assertEqual(days[-1].isoformat(), "2027-01-05")
        self.assertEqual(window["today_index"], 6)
        self.assertEqual(window["past_days"], 7)
        self.assertEqual(window["future_days"], 5)
        self.assertEqual(window["start_date"], "2026-12-25")
        self.assertEqual(window["end_date"], "2027-01-05")

    def test_utc_evening_still_counts_as_the_same_beijing_day(self):
        # 2026-12-30T16:30Z is 2026-12-31 00:30 in Beijing: a UTC "today"
        # implementation would show the wrong day and shift the whole window.
        utc_now = datetime(2026, 12, 30, 16, 30, tzinfo=timezone.utc)
        _, days, window = build_window(utc_now)
        self.assertEqual(window["today_date"], "2026-12-31")
        self.assertEqual(days[-1].isoformat(), "2027-01-05")

    def test_parse_accepts_queue_wall_clock_and_iso_utc(self):
        self.assertEqual(parse_cst_datetime("2026-12-31 10:16").hour, 10)
        self.assertEqual(parse_cst_datetime("2026-12-31 10:16").utcoffset(), timedelta(hours=8))
        self.assertEqual(
            parse_cst_datetime("2026-12-30T16:30:00Z").isoformat(),
            "2026-12-31T00:30:00+08:00",
        )
        self.assertIsNone(parse_cst_datetime(""))
        self.assertIsNone(parse_cst_datetime(None))
        self.assertIsNone(parse_cst_datetime("not a time"))


class SeriesTests(unittest.TestCase):
    def setUp(self):
        self.now = beijing(2026, 12, 31, 11, 20)
        self.queue = {
            "items": [
                # published 12-31 (Beijing) while scheduled 12-30: the published
                # line must follow the real publish timestamp.
                item(
                    id="sent-today",
                    status="published",
                    scheduled_at="2026-12-30 10:00",
                    publish_result={"published_at": "2026-12-30T17:05:00Z"},
                    human_review={"decision": "approved"},
                ),
                # published without publish_result falls back to the schedule date.
                item(
                    id="sent-backfill",
                    status="published",
                    scheduled_at="2026-12-29 10:00",
                    human_review={"decision": "approved"},
                ),
                # approved but not yet sent: counts on its planned future date.
                item(id="approved-future", status="approved", scheduled_at="2027-01-02 10:00"),
                # AI-only approval is still an approval.
                item(
                    id="ai-approved",
                    status="pending_review",
                    scheduled_at="2026-12-31 18:00",
                    ai_review={"decision": "approved", "reviewed_at": "2026-12-31 09:00"},
                ),
                item(id="pending-today", status="pending_review", scheduled_at="2026-12-31 10:00"),
                item(id="pending-tomorrow", status="pending_review", scheduled_at="2027-01-01 10:00"),
                # rejected items belong to no line.
                item(
                    id="rejected",
                    status="rejected",
                    scheduled_at="2026-12-28 10:00",
                    human_review={"decision": "rejected"},
                ),
                # outside the window on both ends.
                item(id="too-old", status="published", scheduled_at="2026-12-20 10:00",
                     publish_result={"published_at": "2026-12-20 10:05"}),
                item(id="too-new", status="approved", scheduled_at="2027-01-10 10:00"),
            ]
        }

    def test_published_uses_real_publish_date(self):
        self.assertEqual(
            publish_date(item(status="published",
                              publish_result={"published_at": "2026-12-30T17:05:00Z"})).isoformat(),
            "2026-12-31",
        )
        self.assertEqual(
            publish_date(item(status="published", scheduled_at="2026-12-29 10:00")).isoformat(),
            "2026-12-29",
        )
        self.assertIsNone(publish_date(item(status="pending_review")))

    def test_is_approved_covers_status_and_reviews(self):
        self.assertTrue(is_approved(item(status="approved")))
        self.assertTrue(is_approved(item(status="pending_review",
                                        human_review={"decision": "approved"})))
        self.assertTrue(is_approved(item(status="pending_review",
                                        ai_review={"decision": "approved"})))
        self.assertFalse(is_approved(item(status="pending_review")))
        self.assertFalse(is_approved(item(status="rejected",
                                          human_review={"decision": "rejected"})))

    def test_series_lands_on_the_right_beijing_day(self):
        series = build_series(self.now, self.queue)
        by_date = {day["date"]: day for day in series["days"]}
        self.assertEqual(series["dates"][6]["date"], "2026-12-31")
        self.assertTrue(series["dates"][6]["is_today"])
        self.assertEqual(series["dates"][6]["label"], "12-31 周四")

        # published: 12-29 backfill + 12-31 UTC-converted publish
        self.assertEqual(series["series"]["published"][4], 1)
        self.assertEqual(series["series"]["published"][6], 1)
        # approved keyed by plan date: 12-29, 12-30 (sent-today), 12-31 (ai-approved),
        # 01-02 (approved-future, window index 8).
        self.assertEqual(series["series"]["approved"][4], 1)
        self.assertEqual(series["series"]["approved"][5], 1)
        self.assertEqual(series["series"]["approved"][6], 1)
        self.assertEqual(series["series"]["approved"][8], 1)
        # pending keyed by plan date: 12-31 + 01-01.
        self.assertEqual(series["series"]["pending"][6], 1)
        self.assertEqual(series["series"]["pending"][7], 1)
        # rejected / out-of-window items never appear.
        self.assertEqual(sum(series["series"]["pending"]), 2)
        self.assertEqual(by_date["2027-01-05"]["published"], 0)
        self.assertEqual(series["counts"]["published_past"], 2)
        self.assertEqual(series["counts"]["approved_future"], 1)
        # today's pending item belongs to the past zone; only 01-01 is future.
        self.assertEqual(series["counts"]["pending_past"], 1)
        self.assertEqual(series["counts"]["pending_future"], 1)

    def test_today_column_is_position_seven_and_series_length_is_twelve(self):
        series = build_series(self.now, self.queue)
        self.assertEqual(len(series["dates"]), 12)
        self.assertEqual([d["is_today"] for d in series["dates"]].index(True), 6)
        self.assertEqual(len(series["series"]["published"]), 12)
        self.assertEqual(len(series["days"]), 12)
        self.assertEqual(series["days"][6]["pending_items"], ["pending-today"])


class KpiTests(unittest.TestCase):
    def setUp(self):
        self.now = beijing(2026, 12, 31, 11, 20)
        self.goal = {"baseline_users": 12, "target_users": 112, "goal_net_new": 100}

    def test_kpi_reuses_goal_and_db_numbers(self):
        dates = [(self.now.date() - timedelta(days=offset)).isoformat() for offset in range(8)]
        traffic = [{"day": day, "landing_uv": 3 + index, "landing_pv": 4} for index, day in enumerate(dates)]
        insight = build_growth_insight(
            self.now,
            {"items": []},
            self.goal,
            {
                "users": {"total_users": 39, "new_24h": 2, "new_7d": 5},
                "daily_traffic_14d": traffic,
                "fetched_at_cst": "2026-12-31 11:18:00",
            },
            db_source="live",
            stale=False,
        )
        kpi = insight["kpi"]
        self.assertEqual(kpi["total_users"], 39)
        self.assertEqual(kpi["net_new"], 27)
        self.assertEqual(kpi["remaining"], 73)
        self.assertEqual(kpi["progress_pct"], 27.0)
        self.assertEqual(kpi["new_24h"], 2)
        self.assertEqual(kpi["new_7d"], 5)
        self.assertEqual(kpi["source_label"], "实时生产库")
        self.assertEqual(kpi["fetched_at_cst"], "2026-12-31 11:18:00")
        self.assertIsNotNone(kpi["landing_uv_today"])
        self.assertEqual(kpi["landing_uv_7d"], sum(row["landing_uv"] for row in traffic[:7]))

    def test_stale_snapshot_marks_the_source_and_never_crashes(self):
        insight = build_growth_insight(
            self.now,
            {"items": []},
            self.goal,
            None,
            db_source="snapshot",
            stale=True,
        )
        kpi = insight["kpi"]
        self.assertEqual(kpi["total_users"], 12)
        self.assertEqual(kpi["net_new"], 0)
        self.assertEqual(kpi["progress_pct"], 0.0)
        self.assertIsNone(kpi["new_24h"])
        self.assertIsNone(kpi["landing_uv_today"])
        self.assertTrue(kpi["data_stale"])
        self.assertIn("运营快照", kpi["source_label"])

    def test_cached_stale_source_is_labelled_expired(self):
        insight = build_growth_insight(
            self.now, {"items": []}, self.goal,
            {"users": {"total_users": 21}},
            db_source="live_stale_cache", stale=True,
        )
        self.assertIn("已过期", insight["kpi"]["source_label"])


if __name__ == "__main__":
    unittest.main()
