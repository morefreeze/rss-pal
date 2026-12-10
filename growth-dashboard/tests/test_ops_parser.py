import json
import os
import tempfile
import unittest
from datetime import datetime, timedelta, timezone

from ops_parser import CST, compute_cooldowns, load_ops_state, parse_growth_log


SAMPLE_MD = """# RSS Pal 0 → 100 增长运营台账

> 目标：0 → 100 真实有效新用户（从 2026-12-05 基线 `total_users = 12` 起算，目标 `112`）。

## 1. 实时漏斗追踪（2026-12-08 13:32 生产库聚合）
| 指标 | 12-08 13:32 |
|---|---|
| 总用户数 | 13 |

## 2. 已发布动作与审核状态台账
| 时间 | 平台 | 标题 / 摘要 | 链接 / ID | 状态 | 备注与应对 |
|---|---|---|---|---|---|
| 12-07 20:33 | 即刻 (`MoreFreeze_5OQk`) | 公测第 3 天真实迭代动态 | 已发布至即刻动态 | ✅ 已上线 | 正常 |
| 12-08 10:35 | 小红书 (`MoreFreeze`) | v5《清单》 | `abc` | ✅ 已发布（浏览 46） | 合规 |
| 12-08 10:35 | X 周二早间新鲜热帖 #1/#2 | 回复 `@leo_xiaolei`、`@RainG999` | `https://x.com/a/status/1` | ✅ 已发送 | 新鲜热帖 |

## 3. SOP
"""


class OpsParserTest(unittest.TestCase):
    def test_parse_growth_log_extracts_goal_and_actions(self) -> None:
        now = datetime(2026, 12, 8, 13, 32, tzinfo=CST)
        parsed = parse_growth_log(SAMPLE_MD, now_cst=now)
        self.assertEqual(parsed["goal"]["baseline_users"], 12)
        self.assertEqual(parsed["goal"]["target_users"], 112)
        self.assertEqual(parsed["goal"]["goal_net_new"], 100)
        self.assertEqual(parsed["log_updated_label"], "2026-12-08 13:32 生产库聚合")
        self.assertEqual(len(parsed["actions"]), 3)
        # Reversed order (newest first)
        self.assertEqual(parsed["actions"][0]["platform_key"], "x")
        self.assertTrue(parsed["actions"][0]["is_x_reply"])
        self.assertEqual(parsed["actions"][0]["reply_batch_count"], 2)
        self.assertEqual(parsed["actions"][0]["url"], "https://x.com/a/status/1")

    def test_compute_cooldowns_in_cooldown_window(self) -> None:
        now = datetime(2026, 12, 8, 13, 35, tzinfo=CST)
        cd = compute_cooldowns(
            now_cst=now,
            last_x_reply=datetime(2026, 12, 8, 10, 35, tzinfo=CST),
            today_x_replies=2,
            last_xhs_post=datetime(2026, 12, 8, 10, 35, tzinfo=CST),
            last_jike_post=datetime(2026, 12, 7, 20, 33, tzinfo=CST),
        )
        self.assertEqual(cd["x_reply"]["state"], "cooldown")
        self.assertEqual(cd["x_reply"]["next_slot_cst"], "12-08 16:30")
        self.assertEqual(cd["xiaohongshu_post"]["state"], "cooldown")
        self.assertEqual(cd["xiaohongshu_post"]["next_slot_cst"], "12-09 10:30")
        self.assertEqual(cd["jike_post"]["state"], "cooldown")
        self.assertEqual(cd["jike_post"]["next_slot_cst"], "12-09 22:30")
        self.assertEqual(cd["next_patrol"]["at_cst"], "12-08 16:30")

    def test_compute_cooldowns_quota_full_and_ready(self) -> None:
        now = datetime(2026, 12, 8, 19, 30, tzinfo=CST)
        cd = compute_cooldowns(
            now_cst=now,
            last_x_reply=datetime(2026, 12, 8, 12, 0, tzinfo=CST),
            today_x_replies=4,
            last_xhs_post=datetime(2026, 12, 7, 10, 35, tzinfo=CST),
            last_jike_post=datetime(2026, 12, 6, 10, 0, tzinfo=CST),
        )
        self.assertEqual(cd["x_reply"]["state"], "quota_full")
        self.assertEqual(cd["x_reply"]["next_slot_cst"], "12-09 01:30")
        self.assertEqual(cd["xiaohongshu_post"]["state"], "ready")
        self.assertEqual(cd["jike_post"]["state"], "ready")

    def test_load_ops_state_detects_blocked_active_note(self) -> None:
        with tempfile.TemporaryDirectory() as tmpdir:
            with open(os.path.join(tmpdir, "growth-ops-log.md"), "w", encoding="utf-8") as f:
                f.write(SAMPLE_MD)
            snap = {
                "captured_at": "2026-12-08 13:32:00",
                "channels": {
                    "xiaohongshu": {
                        "note_manager_checked_at": "2026-12-08 13:31",
                        "notes": [
                            {"id": "1", "title": "active ok", "status": "已发布", "deprecated": False, "comments": 0},
                            {"id": "2", "title": "active blocked", "status": "未通过", "deprecated": False, "comments": 0},
                            {"id": "3", "title": "old blocked", "status": "未通过", "deprecated": True, "comments": 0},
                        ],
                    },
                    "x": {"pending_replies": 1, "today_reply_count": 2},
                },
            }
            with open(os.path.join(tmpdir, "growth-ops-snapshot.json"), "w", encoding="utf-8") as f:
                json.dump(snap, f)

            state = load_ops_state(tmpdir, now_cst=datetime(2026, 12, 8, 14, 0, tzinfo=CST))
            self.assertFalse(state["compliance"]["all_healthy"])
            self.assertEqual(state["compliance"]["xhs_active_total"], 2)
            self.assertEqual(state["compliance"]["xhs_active_published"], 1)
            self.assertEqual(len(state["compliance"]["xhs_blocked_active"]), 1)
            self.assertEqual(state["pending_replies_total"], 1)


if __name__ == "__main__":
    unittest.main()
