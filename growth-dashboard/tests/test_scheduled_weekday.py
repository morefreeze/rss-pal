"""Display-only Chinese weekday formatting for scheduled publishing times.

Storage/API/edit formats stay ``YYYY-MM-DD HH:MM``; these tests pin the
display-layer rendering (Beijing weekday, UTC-safe) across the Python card
builders, the review-dialogue prompts and the static review/dashboard JS.
"""
import json
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import Mock

import review_dialogue
from publish_queue import WEEKDAY_CN, format_cst_with_weekday
from review_notify import Feishu

STATIC_DIR = Path(__file__).resolve().parents[1] / "static"

# 2026-12-21 is a Monday, so this week pins Monday..Sunday in order.
MONDAY_WEEK = [
    ("2026-12-21", "周一"),
    ("2026-12-22", "周二"),
    ("2026-12-23", "周三"),
    ("2026-12-24", "周四"),
    ("2026-12-25", "周五"),
    ("2026-12-26", "周六"),
    ("2026-12-27", "周日"),
]


def card_item(**overrides):
    item = {
        "id": "item1", "platform": "x", "content_type": "short",
        "status": "pending_review", "title": "标题", "body": "正文",
        "scheduled_at": "2026-12-22 19:26", "images": [],
    }
    item.update(overrides)
    return item


def flatten_card(card):
    parts = [card["header"]["title"]["content"]]
    for element in card["elements"]:
        for key in ("content", "text"):
            value = element.get(key)
            if isinstance(value, dict):
                parts.append(str(value.get("content") or ""))
            elif isinstance(value, str):
                parts.append(value)
        parts.extend(str(a.get("text", {}).get("content") or "") or str(a.get("url") or "")
                     for a in element.get("actions", []))
    return "\n".join(parts)


def extract_js_helper(source):
    """Pull ``WEEKDAY_CN`` + ``formatCstWithWeekday`` out of a bundle."""
    start = source.index("const WEEKDAY_CN")
    fn_start = source.index("function formatCstWithWeekday(value) {", start)
    open_brace = source.index("{", fn_start)
    depth = 0
    for index in range(open_brace, len(source)):
        char = source[index]
        if char == "{":
            depth += 1
        elif char == "}":
            depth -= 1
            if depth == 0:
                return source[start:index + 1]
    raise AssertionError("unbalanced formatCstWithWeekday helper")


class PublishQueueWeekdayFormatTests(unittest.TestCase):
    def test_every_weekday_monday_to_sunday(self):
        for date, expected in MONDAY_WEEK:
            with self.subTest(date=date):
                self.assertEqual(format_cst_with_weekday(date + " 19:26"),
                                 f"{date}（{expected}）19:26")

    def test_weekday_table_is_monday_first(self):
        self.assertEqual(list(WEEKDAY_CN), ["周一", "周二", "周三", "周四", "周五", "周六", "周日"])

    def test_day_edges_keep_the_date_weekday(self):
        # 00:05 and 23:55 must not drift to the neighbouring weekday just because
        # the container runs in UTC.
        self.assertEqual(format_cst_with_weekday("2026-12-22 00:05"), "2026-12-22（周二）00:05")
        self.assertEqual(format_cst_with_weekday("2026-12-22 23:55"), "2026-12-22（周二）23:55")
        self.assertEqual(format_cst_with_weekday("2026-12-21 23:55"), "2026-12-21（周一）23:55")
        self.assertEqual(format_cst_with_weekday("2026-12-27 00:05"), "2026-12-27（周日）00:05")

    def test_iso_separator_is_accepted(self):
        self.assertEqual(format_cst_with_weekday("2026-12-22T19:26"), "2026-12-22（周二）19:26")

    def test_invalid_and_empty_input_degrade_safely(self):
        self.assertEqual(format_cst_with_weekday(""), "")
        self.assertEqual(format_cst_with_weekday(None), "")
        self.assertEqual(format_cst_with_weekday("   "), "")
        self.assertEqual(format_cst_with_weekday("not-a-time"), "not-a-time")
        self.assertEqual(format_cst_with_weekday("2026-13-45 10:00"), "2026-13-45 10:00")

    def test_optional_suffix(self):
        self.assertEqual(format_cst_with_weekday("2026-12-22 19:26", with_suffix=True),
                         "2026-12-22（周二）19:26 北京时间")
        self.assertEqual(format_cst_with_weekday("bad", with_suffix=True), "bad")


class FeishuCardWeekdayTests(unittest.TestCase):
    def build(self, item, **kwargs):
        feishu = Feishu()
        feishu.reviewer = "ou_test"
        return feishu.build_card(item, {"version": "a" * 64, "images": []}, **kwargs)

    def test_all_content_types_show_weekday(self):
        for content_type, platform in (("short", "x"), ("long_form", "wechat"), ("comment", "zhihu")):
            with self.subTest(content_type=content_type):
                card = self.build(card_item(content_type=content_type, platform=platform))
                text = flatten_card(card)
                self.assertIn("计划发布 · 2026-12-22（周二）19:26 北京时间", text)
                # The raw storage format must not leak into the display line.
                self.assertNotIn("计划发布 · 2026-12-22 19:26 北京时间", text)

    def test_terminal_cards_show_weekday(self):
        for status in ("approved", "rejected"):
            with self.subTest(status=status):
                card = self.build(card_item(status=status))
                self.assertIn("2026-12-22（周二）19:26", flatten_card(card))

    def test_remind_text_shows_weekday(self):
        api = Feishu()
        api.reviewer = "ou_test"
        api.request = Mock()
        api.remind({"message": "om_root", "version": "a" * 64}, 3, "2026-12-22 19:26")
        payload = json.loads(api.request.call_args.args[1]["content"])
        self.assertIn("距计划发布（2026-12-22（周二）19:26）", payload["text"])

    def test_remind_degrades_on_invalid_time(self):
        api = Feishu()
        api.reviewer = "ou_test"
        api.request = Mock()
        api.remind({"message": "om_root", "version": "a" * 64}, 3, "")
        payload = json.loads(api.request.call_args.args[1]["content"])
        self.assertIn("距计划发布（）", payload["text"])


class DialoguePromptWeekdayTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.item = card_item(scheduled_at="2026-12-22 19:26")
        self.config = review_dialogue.DialogueConfig()

    def test_first_prompt_shows_weekday(self):
        prompt = review_dialogue.build_first_prompt(self.item, "改一下", self.config, self.root)
        self.assertIn("【计划发布时间】2026-12-22（周二）19:26（北京时间）", prompt)

    def test_followup_prompt_shows_weekday(self):
        prompt = review_dialogue.build_followup_prompt(self.item, "再改", self.config, self.root)
        self.assertIn("【计划发布时间】2026-12-22（周二）19:26（北京时间）", prompt)

    def test_prompt_degrades_on_invalid_time(self):
        item = card_item(scheduled_at="")
        prompt = review_dialogue.build_first_prompt(item, "改一下", self.config, self.root)
        self.assertIn("【计划发布时间】（北京时间）", prompt)


class StaticJsWeekdayTests(unittest.TestCase):
    EXPECTED = {
        "2026-12-21 19:26": "2026-12-21（周一）19:26",
        "2026-12-22 00:05": "2026-12-22（周二）00:05",
        "2026-12-22 23:55": "2026-12-22（周二）23:55",
        "2026-12-27 00:05": "2026-12-27（周日）00:05",
        "2026-12-22T19:26": "2026-12-22（周二）19:26",
        "": "",
        "not-a-time": "not-a-time",
        "2026-13-45 10:00": "2026-13-45 10:00",
    }

    def helpers(self):
        return {
            name: extract_js_helper((STATIC_DIR / name).read_text(encoding="utf-8"))
            for name in ("review.js", "app.js")
        }

    def test_display_call_sites_use_the_helper(self):
        review = (STATIC_DIR / "review.js").read_text(encoding="utf-8")
        app = (STATIC_DIR / "app.js").read_text(encoding="utf-8")
        # /review and /review/<id>: schedule in detail, history and next cycle.
        self.assertIn("北京时间</dt><dd>${esc(formatCstWithWeekday(it.scheduled_at))}", review)
        self.assertIn("原排期 ${esc(formatCstWithWeekday(entry.scheduled_at))}", review)
        self.assertIn("下轮 ${esc(formatCstWithWeekday(it.next_cycle_at))}", review)
        self.assertIn('已顺延至 " + formatCstWithWeekday(scheduled) + "，待重新审批', review)
        # Dashboard queue card.
        self.assertIn("${esc(formatCstWithWeekday(it.scheduled_at))} CST", app)

    def test_edit_forms_keep_raw_storage_format(self):
        review = (STATIC_DIR / "review.js").read_text(encoding="utf-8")
        app = (STATIC_DIR / "app.js").read_text(encoding="utf-8")
        # datetime-local inputs and PATCH payloads must stay un-formatted.
        self.assertIn('value="${esc((it.scheduled_at || "").replace(" ", "T").slice(0, 16))}"', review)
        self.assertIn('scheduled_at: byId("ef-scheduled").value.replace("T"," ")', review)
        self.assertIn('document.getElementById("qf-scheduled").value.replace("T", " ")', app)

    def test_source_comments_document_utc_safe_weekday(self):
        for name in ("review.js", "app.js"):
            with self.subTest(name=name):
                source = (STATIC_DIR / name).read_text(encoding="utf-8")
                self.assertIn("Date.UTC", source)
                self.assertNotIn("getDay()", source)

    @unittest.skipUnless(shutil.which("node"), "node is required to execute the JS helper")
    def test_js_helper_matches_python_on_real_v8(self):
        for name, helper in self.helpers().items():
            with self.subTest(name=name):
                script = helper + "\nconst cases = " + json.dumps(list(self.EXPECTED)) + \
                    ";\nconsole.log(JSON.stringify(cases.map(formatCstWithWeekday)));"
                out = subprocess.run(["node", "-e", script], check=True,
                                     capture_output=True, text=True).stdout
                self.assertEqual(json.loads(out), list(self.EXPECTED.values()))

    def test_js_helpers_are_identical_in_both_bundles(self):
        review, app = self.helpers()["review.js"], self.helpers()["app.js"]
        self.assertEqual(review, app)

    @unittest.skipUnless(shutil.which("node"), "node is required to execute the JS helper")
    def test_js_helper_rejects_rolled_over_dates(self):
        helper = self.helpers()["review.js"]
        script = helper + "\nconsole.log(formatCstWithWeekday('2026-02-30 10:00'));"
        out = subprocess.run(["node", "-e", script], check=True,
                             capture_output=True, text=True).stdout
        self.assertEqual(out.strip(), "2026-02-30 10:00")


if __name__ == "__main__":
    unittest.main()
