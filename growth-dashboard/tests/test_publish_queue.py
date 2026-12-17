from __future__ import annotations

import json
import os
import tempfile
import threading
import unittest
import urllib.error
import urllib.request
from datetime import datetime, timedelta, timezone
from http.server import ThreadingHTTPServer

from publish_queue import (
    ASSETS_DIRNAME,
    create_queue_item,
    delete_queue_item,
    get_due_items,
    lint_queue_item,
    load_queue,
    review_queue_item,
    update_queue_item,
)
from server import create_handler
from test_server import FakeDBClient

CST = timezone(timedelta(hours=8))


class PublishQueueUnitTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmpdir = tempfile.TemporaryDirectory()
        self.now = datetime(2026, 12, 9, 12, 0, tzinfo=CST)

    def tearDown(self) -> None:
        self.tmpdir.cleanup()

    def test_next_cycle_preserves_draft_and_archives_decision(self):
        root = self.tmpdir.name
        draft = create_queue_item(root, dict(
            platform="wechat", title="原稿", body="原文", topics=["阅读"], images=["demo/card.png"],
            scheduled_at="2026-12-08 20:00", status="approved",
        ), self.now)
        payload = dict(next_cycle=True, scheduled_at="2026-12-15 20:00", expected_revision=draft["revision"])
        for invalid in (dict(expected_revision=None), dict(scheduled_at="2026-12-09 11:30"),
                        dict(body="覆盖原稿"), dict(expected_revision="old")):
            with self.assertRaises(ValueError):
                update_queue_item(root, draft["id"], {**payload, **invalid}, self.now)
        new = update_queue_item(root, draft["id"], payload, self.now)
        self.assertEqual(new["status"], "pending_review")
        self.assertEqual(new["scheduled_at"], payload["scheduled_at"])
        self.assertFalse(new["is_due"])
        self.assertIsNone(new["human_review"]["decision"])
        self.assertEqual(new["review_history"][0]["human_review"]["decision"], "approved")
        for field in ("id", "title", "body", "topics", "images", "require_human_approval"):
            self.assertEqual(new[field], draft[field])
        for revision in (draft["revision"], new["revision"]):
            with self.assertRaises(ValueError):
                update_queue_item(root, draft["id"], dict(payload, expected_revision=revision), self.now)
        self.assertEqual(len(load_queue(root, self.now)["items"]), 1)

    def test_next_cycle_keeps_weekday_and_rechecks_conflict(self):
        root = self.tmpdir.name
        old = create_queue_item(root, dict(platform="x", body="晚间稿", scheduled_at="2026-11-22 22:45"), self.now)
        self.assertEqual(old["next_cycle_at"], "2026-12-13 22:45")
        payload = dict(next_cycle=True, scheduled_at=old["next_cycle_at"], expected_revision=old["revision"])
        other = create_queue_item(root, dict(platform="x", body="占位", scheduled_at=old["next_cycle_at"]), self.now)
        self.assertIsNone(other["next_cycle_at"])
        with self.assertRaisesRegex(ValueError, "已有排期"):
            update_queue_item(root, old["id"], payload, self.now)
        review_queue_item(root, other["id"], "rejected", now_cst=self.now)
        with self.assertRaisesRegex(ValueError, "排期已变化"):
            update_queue_item(root, old["id"], payload, self.now + timedelta(days=7))
        new = update_queue_item(root, old["id"], payload, self.now)
        self.assertIsNone(new["next_cycle_at"])

    def test_crud_and_review_state_transitions(self) -> None:
        created = create_queue_item(
            self.tmpdir.name,
            {
                "platform": "xiaohongshu",
                "title": "AI总结防吃灰3步法",
                "body": "每天只要 10 分钟，先做 30 秒初筛再精读 1 篇好长文。",
                "topics": ["效率方法", "AI学习"],
                "images": ["xhs-v7/01.png"],
                "scheduled_at": "2026-12-09 11:30",
            },
            now_cst=self.now,
        )
        self.assertEqual(created["status"], "pending_review")
        self.assertTrue(created["is_due"])
        self.assertEqual(created["compliance_warnings"], [])
        self.assertEqual(created["image_urls"], ["/api/queue-assets/xhs-v7/01.png"])

        # Due list includes pending_review item past scheduled_at
        self.assertEqual(len(get_due_items(self.tmpdir.name, now_cst=self.now)), 1)

        # Reject removes it from due list
        rejected = review_queue_item(
            self.tmpdir.name, created["id"], decision="rejected", note="换更强的封面", now_cst=self.now
        )
        self.assertEqual(rejected["status"], "rejected")
        self.assertFalse(rejected["is_due"])
        self.assertEqual(rejected["human_review"]["note"], "换更强的封面")
        self.assertEqual(len(get_due_items(self.tmpdir.name, now_cst=self.now)), 0)

        # Edit with reopen restores pending_review
        edited = update_queue_item(
            self.tmpdir.name,
            created["id"],
            {"title": "为什么90%总结看完就忘", "scheduled_at": "2026-12-10 10:30", "reopen": True},
            now_cst=self.now,
        )
        self.assertEqual(edited["status"], "pending_review")
        self.assertEqual(edited["scheduled_at"], "2026-12-10 10:30")
        self.assertFalse(edited["is_due"])

        # Approve transitions to approved
        approved = review_queue_item(self.tmpdir.name, created["id"], decision="approved", now_cst=self.now)
        self.assertEqual(approved["status"], "approved")
        self.assertEqual(load_queue(self.tmpdir.name, now_cst=self.now)["counts"]["approved"], 1)

        # Delete removes unpublished item
        delete_queue_item(self.tmpdir.name, created["id"], now_cst=self.now)
        self.assertEqual(load_queue(self.tmpdir.name, now_cst=self.now)["counts"]["total"], 0)

    def test_xiaohongshu_compliance_linter(self) -> None:
        warnings = lint_queue_item(
            {
                "platform": "xiaohongshu",
                "title": "这是一个故意写得非常非常长超过了二十个字的标题测试",
                "body": "免费注册请访问 rss.morefreeze.top 或 selfh.st，别用微信收藏夹。",
                "images": [],
            }
        )
        self.assertGreaterEqual(len(warnings), 4)

    def test_long_form_x_thread_requires_human_approval_and_lints_segments(self) -> None:
        thread_body = (
            "1/ 都说 AI 总结让人变懒，其实真相是大家把初筛工具当成了精读替代品。\n"
            "---\n"
            "2/ 先看通勤碎片时间，再看收藏夹吃灰率，逻辑上根本站不住。\n"
            "---\n"
            "3/ 拆到底牌才发现，真正变的是信息信噪比，不是人的阅读耐心。\n"
            "---\n"
            "4/ 所以别急着下结论，用 30 秒初筛省下时间去读透 1 篇一手长文才是重点。"
        )
        created = create_queue_item(
            self.tmpdir.name,
            {
                "platform": "x",
                "content_type": "long_form",
                "title": "X 串推长文：为什么 AI 总结不是用来替你读书的",
                "body": thread_body,
                "scheduled_at": "2026-12-09 11:30",
            },
            now_cst=self.now,
        )
        self.assertEqual(created["content_type"], "long_form")
        self.assertTrue(created["require_human_approval"])
        self.assertEqual(created["thread_segment_count"], 4)
        self.assertEqual(created["compliance_warnings"], [])
        # Past scheduled_at but pending_review -> MUST NOT be due until human approves
        self.assertFalse(created["is_due"])
        self.assertTrue(created["awaiting_human_approval"])
        self.assertEqual(get_due_items(self.tmpdir.name, now_cst=self.now), [])

        # Once human approves, it becomes due immediately
        approved = review_queue_item(self.tmpdir.name, created["id"], decision="approved", now_cst=self.now)
        self.assertTrue(approved["is_due"])
        self.assertFalse(approved["awaiting_human_approval"])
        self.assertEqual(len(get_due_items(self.tmpdir.name, now_cst=self.now)), 1)

        # Unsplit overlong X thread emits warning
        overlong = lint_queue_item(
            {
                "platform": "x",
                "content_type": "long_form",
                "title": "未分段长文",
                "body": "这是一段很长的中文内容" * 20,
            }
        )
        self.assertTrue(any("---" in w for w in overlong))

    def test_wechat_defaults_to_long_form_and_requires_human_approval(self) -> None:
        created = create_queue_item(
            self.tmpdir.name,
            {
                "platform": "wechat",
                "title": "深度长文：信息流降噪的本质",
                "body": "正文内容" * 100,
                "scheduled_at": "2026-12-09 11:00",
            },
            now_cst=self.now,
        )
        self.assertEqual(created["content_type"], "long_form")
        self.assertTrue(created["require_human_approval"])
        self.assertFalse(created["is_due"])
        self.assertTrue(created["awaiting_human_approval"])

    def test_x_en_platform_linting_and_thread_support(self) -> None:
        short_en = create_queue_item(
            self.tmpdir.name,
            {
                "platform": "x_en",
                "title": "EN short post",
                "body": "Most RSS readers dump 100 unread links on you. Built RSS Pal to skim 30s faithful summaries first.",
                "scheduled_at": "2026-12-09 22:30",
            },
            now_cst=self.now,
        )
        self.assertEqual(short_en["platform"], "x_en")
        self.assertEqual(short_en["compliance_warnings"], [])

        # CJK characters in x_en emit a warning
        cjk_warn = lint_queue_item(
            {
                "platform": "x_en",
                "title": "误写中文",
                "body": "不小心把中文发到英文号了",
            }
        )
        self.assertTrue(any("@morefreeze" in w for w in cjk_warn))

        # English long_form thread requires human approval and counts segments
        thread_en = create_queue_item(
            self.tmpdir.name,
            {
                "platform": "x_en",
                "content_type": "long_form",
                "title": "EN thread on HTML cleaning",
                "body": "1/ Why AI summaries hallucinate on engineering blogs.\n---\n2/ Half the time it is dirty HTML.\n---\n3/ Clean the DOM first, summarize second.",
                "scheduled_at": "2026-12-09 11:30",
            },
            now_cst=self.now,
        )
        self.assertEqual(thread_en["thread_segment_count"], 3)
        self.assertTrue(thread_en["require_human_approval"])
        self.assertFalse(thread_en["is_due"])
        self.assertTrue(thread_en["awaiting_human_approval"])


class ReopenExpandedStatusesTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmpdir = tempfile.TemporaryDirectory()
        self.now = datetime(2026, 12, 9, 12, 0, tzinfo=CST)

    def tearDown(self) -> None:
        self.tmpdir.cleanup()

    def _item(self) -> str:
        created = create_queue_item(
            self.tmpdir.name,
            {"platform": "x", "title": "标题", "body": "正文",
             "scheduled_at": "2026-12-10 10:00"},
            now_cst=self.now,
        )
        return created["id"]

    def test_reopen_resets_approved_rejected_ai_rejected_failed(self) -> None:
        for status in ("approved", "rejected", "ai_rejected", "failed"):
            item_id = self._item()
            # Drive the item into the target terminal/failed state.
            if status in ("approved", "rejected"):
                review_queue_item(self.tmpdir.name, item_id, decision=status,
                                  now_cst=self.now)
            else:
                # ai_rejected / failed are set directly in the persisted doc.
                path = os.path.join(self.tmpdir.name, "publish-queue.json")
                with open(path, encoding="utf-8") as fh:
                    doc = json.load(fh)
                doc["items"][-1]["status"] = status
                with open(path, "w", encoding="utf-8") as f:
                    json.dump(doc, f, ensure_ascii=False)
            updated = update_queue_item(
                self.tmpdir.name, item_id,
                {"body": "修改后的正文", "reopen": True}, now_cst=self.now,
            )
            self.assertEqual(updated["status"], "pending_review", status)
            self.assertEqual(updated["human_review"],
                             {"decision": None, "note": "", "reviewed_at": None}, status)

    def test_reopen_does_not_unlock_published_or_ai_reviewing(self) -> None:
        from publish_queue import _read_raw_unlocked, _write_raw_unlocked
        item_id = self._item()
        for locked_status in ("published", "ai_reviewing", "awaiting_qr"):
            doc = _read_raw_unlocked(self.tmpdir.name)
            next(i for i in doc["items"] if i["id"] == item_id)["status"] = locked_status
            _write_raw_unlocked(self.tmpdir.name, doc, now=self.now)
            with self.assertRaises(ValueError):
                update_queue_item(self.tmpdir.name, item_id,
                                  {"body": "x", "reopen": True}, now_cst=self.now)


class PublishQueueHTTPTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmpdir = tempfile.TemporaryDirectory()
        with open(os.path.join(self.tmpdir.name, "growth-ops-log.md"), "w", encoding="utf-8") as f:
            f.write("> 目标：0 → 100（从 2026-12-05 基线 `total_users = 12` 起算，目标 `112`）。\n")
        assets_dir = os.path.join(self.tmpdir.name, ASSETS_DIRNAME, "demo")
        os.makedirs(assets_dir, exist_ok=True)
        with open(os.path.join(assets_dir, "card.png"), "wb") as f:
            f.write(b"\x89PNG\r\n\x1a\nfake")

        self.db_client = FakeDBClient()
        handler = create_handler(self.db_client, self.tmpdir.name)
        self.httpd = ThreadingHTTPServer(("127.0.0.1", 0), handler)
        self.port = self.httpd.server_address[1]
        self.thread = threading.Thread(target=self.httpd.serve_forever, daemon=True)
        self.thread.start()

    def tearDown(self) -> None:
        self.httpd.shutdown()
        self.httpd.server_close()
        self.tmpdir.cleanup()

    def _req(self, path: str, method: str = "GET", body: dict | None = None):
        data = json.dumps(body).encode("utf-8") if body is not None else None
        headers = {"Content-Type": "application/json"} if data is not None else {}
        req = urllib.request.Request(f"http://127.0.0.1:{self.port}{path}", data=data, headers=headers, method=method)
        with urllib.request.urlopen(req) as resp:
            return resp.status, json.loads(resp.read().decode("utf-8"))

    def test_review_page_rejects_stale_writes(self):
        _, created = self._req("/api/queue", "POST", {
            "platform": "wechat", "title": "旧稿", "body": "正文", "scheduled_at": "2026-12-09 22:30",
        })
        path = "/api/queue/" + created["item"]["id"]
        revision = created["item"]["revision"]
        _, updated = self._req(path, "PATCH", {"title": "新稿", "expected_revision": revision})
        self.assertNotEqual(updated["item"]["revision"], revision)
        for endpoint, method, payload in (
            (path, "PATCH", {"title": "覆盖"}),
            (path + "/review", "POST", {"decision": "approved"}),
        ):
            with self.assertRaises(urllib.error.HTTPError) as error:
                self._req(endpoint, method, dict(payload, expected_revision=revision))
            self.assertEqual(error.exception.code, 400)
            self.assertIn("稿件已更新", json.load(error.exception)["error"])
        request = urllib.request.Request(f"http://127.0.0.1:{self.port}{path}", method="DELETE",
                                         headers={"X-Review-Revision": revision})
        with self.assertRaises(urllib.error.HTTPError) as error:
            urllib.request.urlopen(request)
        self.assertEqual(error.exception.code, 400)
        _, latest = self._req(path)
        self.assertEqual(latest["item"]["title"], "新稿")
        self.assertEqual(latest["item"]["status"], "pending_review")
        _, decision = self._req(path + "/review", "POST", {
            "decision": "approved", "expected_revision": updated["item"]["revision"],
        })
        self.assertEqual(decision["item"]["status"], "approved")

    def test_queue_endpoints_and_asset_serving(self) -> None:
        status, res = self._req(
            "/api/queue",
            method="POST",
            body={
                "platform": "jike",
                "title": "公测第 5 天复盘",
                "body": "分享最近的阅读工作流迭代。",
                "scheduled_at": "2026-12-09 22:30",
            },
        )
        self.assertEqual(status, 201)
        item_id = res["item"]["id"]

        status, rev = self._req(f"/api/queue/{item_id}/review", method="POST", body={"decision": "approved"})
        self.assertEqual(status, 200)
        self.assertEqual(rev["item"]["status"], "approved")

        status, dash = self._req("/api/dashboard")
        self.assertEqual(status, 200)
        self.assertEqual(dash["publish_queue"]["counts"]["approved"], 1)

        # Single item detail API & dedicated new-tab review page
        status, single = self._req(f"/api/queue/{item_id}")
        self.assertEqual(status, 200)
        self.assertEqual(single["item"]["id"], item_id)

        with self.assertRaises(urllib.error.HTTPError) as ctx_404:
            urllib.request.urlopen(f"http://127.0.0.1:{self.port}/api/queue/nonexistent-id")
        self.assertEqual(ctx_404.exception.code, 404)

        with urllib.request.urlopen(f"http://127.0.0.1:{self.port}/review/{item_id}") as resp:
            self.assertEqual(resp.status, 200)
            review_html = resp.read().decode("utf-8")
            self.assertIn("稿件审批详情", review_html)
            self.assertIn("window.__REVIEW_BOOTSTRAP__", review_html)
            self.assertIn(item_id, review_html)
            self.assertNotIn("fonts.googleapis.com", review_html)

        # CORS preflight and GET responses for Orca Artifact origins and inherited sandbox ("null") tab origin
        for origin in ("https://share.orca.dev", "https://content.orcausercontent.dev", "null"):
            opt_req = urllib.request.Request(
                f"http://127.0.0.1:{self.port}/api/queue/{item_id}",
                method="OPTIONS",
                headers={
                    "Origin": origin,
                    "Access-Control-Request-Method": "PATCH",
                    "Access-Control-Request-Headers": "content-type,x-review-revision",
                    "Access-Control-Request-Private-Network": "true",
                },
            )
            with urllib.request.urlopen(opt_req) as resp:
                self.assertEqual(resp.status, 204)
                self.assertEqual(resp.headers.get("Access-Control-Allow-Origin"), origin)
                allowed = {v.strip().lower() for v in resp.headers["Access-Control-Allow-Headers"].split(",")}
                self.assertTrue({"content-type", "x-review-revision"} <= allowed)
                for method in ("PATCH", "POST", "DELETE"):
                    self.assertIn(method, resp.headers["Access-Control-Allow-Methods"])
                self.assertEqual(resp.headers.get("Access-Control-Allow-Private-Network"), "true")

            get_req = urllib.request.Request(
                f"http://127.0.0.1:{self.port}/api/queue",
                method="GET",
                headers={"Origin": origin},
            )
            with urllib.request.urlopen(get_req) as resp:
                self.assertEqual(resp.status, 200)
                self.assertEqual(resp.headers.get("Access-Control-Allow-Origin"), origin)
                self.assertEqual(resp.headers.get("Access-Control-Allow-Private-Network"), "true")

        # Asset serving works for valid png
        with urllib.request.urlopen(f"http://127.0.0.1:{self.port}/api/queue-assets/demo/card.png") as resp:
            self.assertEqual(resp.status, 200)
            self.assertTrue(resp.read().startswith(b"\x89PNG"))

        # Path traversal is rejected
        with self.assertRaises(urllib.error.HTTPError) as ctx:
            urllib.request.urlopen(f"http://127.0.0.1:{self.port}/api/queue-assets/../../etc/passwd")
        self.assertIn(ctx.exception.code, (403, 404))


if __name__ == "__main__":
    unittest.main()
