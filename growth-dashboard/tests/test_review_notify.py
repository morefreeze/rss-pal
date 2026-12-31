import io
import json
import os
import tempfile
import time
import unittest
import urllib.error
from datetime import datetime
from pathlib import Path
from unittest.mock import Mock, patch

import review_bridge
from publish_queue import CST, create_queue_item, get_queue_item, update_queue_item, review_queue_item
from review_notify import Feishu, Notifier, remaining


def at(day, hour, minute=0):
    return datetime(2026, 12, day, hour, minute, tzinfo=CST)


class ReviewTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = tmp.name
        self.api = Mock()
        self.api.sync.return_value = {}
        self.api.card.return_value = "om_test"
        self.worker = Notifier(self.root, self.api)

    def add(self, n, platform="x"):
        return create_queue_item(self.root, dict(id=f"item{n}", title="标题", platform=platform,
                                 body="正文", scheduled_at="2026-12-15 10:00"), at(13, 9))

    def test_backfill_restart_new_and_night(self):
        for n in range(10):
            self.add(n)
        self.worker.tick(at(13, 23))
        self.api.card.assert_not_called()
        self.worker.tick(at(14, 7))
        self.assertEqual([c.args[0]["id"] for c in self.api.card.call_args_list],
                         [f"item{i}" for i in range(5, 10)])
        for n, platform in enumerate(["x", "wechat", "xiaohongshu", "jike"]):
            self.add(n+10, platform)
        Notifier(self.root, self.api).tick(at(14, 8))
        self.assertEqual(self.api.card.call_count, 9)

    def test_reddit_long_form_card_shows_subreddit_target(self):
        api = Feishu()
        api.reviewer = "ou_test"
        state = dict(version="a" * 64, images=[])
        item = create_queue_item(self.root, dict(
            id="item-reddit-rss", platform="reddit", content_type="long_form",
            title="把 RSS 阅读器搬到自建服务器", body="正文",
            target_title="r/rss",
            target_url="https://www.reddit.com/r/rss/submit",
            scheduled_at="2026-12-15 10:00"), at(13, 9))
        self.assertEqual(item["content_type"], "long_form")
        self.assertEqual(item["target_title"], "r/rss")
        card = api.build_card(item, state)
        rendered = json.dumps(card["elements"], ensure_ascii=False)
        # Reviewers must see the destination even when the item is not a comment.
        self.assertIn("发布目标", rendered)
        self.assertIn("r/rss", rendered)
        self.assertIn("https://www.reddit.com/r/rss/submit", rendered)
        self.assertNotIn("目标原帖", rendered)
        self.assertNotIn("拟发评论草稿", rendered)
        target = [e for e in card["elements"] if "发布目标" in json.dumps(e, ensure_ascii=False)]
        self.assertEqual(target[0]["text"]["tag"], "lark_md")
        self.assertIn("**发布目标** [r/rss]", target[0]["text"]["content"])

    def test_comment_card_still_labels_the_target_thread(self):
        api = Feishu()
        api.reviewer = "ou_test"
        state = dict(version="a" * 64, images=[])
        item = self.add(2, platform="reddit")
        item["content_type"] = "comment"
        item["target_title"] = "求推荐支持全文的 RSS 阅读器"
        item["target_url"] = "https://www.reddit.com/r/rss/comments/abc"
        rendered = json.dumps(api.build_card(item, state)["elements"], ensure_ascii=False)
        self.assertIn("目标原帖", rendered)
        self.assertIn("拟发评论草稿", rendered)
        self.assertNotIn("发布目标", rendered)

    def test_web_review_link_only_on_active_pending_card(self):
        api = Feishu()
        api.reviewer = "ou_test"
        state = dict(version="a" * 64, images=[])
        item = self.add(1)
        card = api.build_card(item, state)
        approve, reject, web = card["elements"][-1]["actions"]
        self.assertEqual([b["value"]["decision"] for b in (approve, reject)],
                         ["approved", "rejected"])
        self.assertEqual(web["text"]["content"], "网页审批")
        self.assertEqual(web["url"], "http://127.0.0.1:9987/review/item1")
        self.assertNotIn("value", web)
        for inactive in (api.build_card(item, state, disabled=True),
                         api.build_card(dict(item, status="approved"), state),
                         api.build_card(dict(item, status="rejected"), state)):
            self.assertFalse(any(e["tag"] == "action" for e in inactive["elements"]))

    def test_working_clock(self):
        self.assertEqual(remaining(at(13, 23), at(14, 7)), 0)
        self.assertEqual(remaining(at(13, 22), at(15, 10)), 20*3600)
        self.add(1)
        for now in (at(14, 9), at(14, 13, 59), at(14, 14), at(14, 14, 1),
                    at(14, 23), at(15, 6, 59), at(15, 7), at(15, 9), at(15, 10)):
            self.worker.tick(now)
        self.assertEqual([c.args[1] for c in self.api.remind.call_args_list], [12, 3, 1])

    def test_callback_and_edit(self):
        self.add(1)
        self.worker.tick(at(14, 9))
        state = self.worker.state["topics"]["item1"]
        self.api.sync.return_value[state["version"]] = dict(message="om_test", decision="approved")
        update_queue_item(self.root, "item1", {"body": "改稿"})
        with self.assertRaises(ValueError):
            review_queue_item(self.root, "item1", "approved", expected_digest=state["digest"])
        self.worker.tick(at(14, 10))
        self.assertEqual(get_queue_item(self.root, "item1")["status"], "pending_review")
        version = self.worker.state["topics"]["item1"]["version"]
        self.api.sync.return_value[version] = dict(message="om_test", decision="rejected")
        self.worker.tick(at(14, 11))
        self.worker.tick(at(15, 9))
        self.assertEqual(get_queue_item(self.root, "item1")["status"], "rejected")
        self.api.remind.assert_not_called()
        self.assertEqual(self.api.card.call_count, 3)

    def test_recovery_and_web_review(self):
        self.add(1)
        self.worker.tick(at(14, 9))
        self.worker.tick(at(15, 7))
        review_queue_item(self.root, "item1", "approved")
        self.worker.tick(at(15, 9))
        self.assertEqual(self.api.remind.call_count, 1)
        self.assertEqual(self.api.remind.call_args.args[1], 3)

    def test_topic_reply(self):
        api = Feishu()
        api.request = Mock()
        api.reviewer = "ou_test"
        api.remind(dict(message="om_root", version="a"*64), 3, "2026-12-15 10:00")
        path, data = api.request.call_args.args
        self.assertEqual(path, "messages/om_root/reply")
        self.assertTrue(data["reply_in_thread"])
        self.assertIn("ou_test", data["content"])

    def test_result_colors_reply_and_reopen(self):
        import json
        for status, color in (("approved", "green"), ("rejected", "red")):
            api = Feishu()
            api.request = Mock()
            state = dict(message="om_root", version="a"*64, images=[])
            api.card(dict(status=status, platform="x", body="正文", scheduled_at="2026-12-15 10:00"), state)
            card = json.loads(api.request.call_args.args[1]["content"])
            self.assertEqual(card["header"]["template"], color)
            self.assertIn("a"*20, str(card))
            self.assertNotIn("button", str(card))
            api.result(state, status)
            self.assertEqual(api.request.call_args.args[0], "messages/om_root/reply")
            self.assertTrue(api.request.call_args.args[1]["reply_in_thread"])
        self.add(1)
        self.worker.tick(at(14, 8))
        review_queue_item(self.root, "item1", "rejected")
        self.worker.tick(at(14, 9))
        self.worker.tick(at(14, 10))
        self.api.result.assert_called_once()
        version = self.worker.state["topics"]["item1"]["version"]
        review_queue_item(self.root, "item1", "pending")
        self.worker.tick(at(14, 11))
        self.assertNotEqual(version, self.worker.state["topics"]["item1"]["version"])
        self.assertNotIn("resolved", self.worker.state["topics"]["item1"])


class RecordingClient:
    """Deterministic Feishu stand-in that records every transport call."""

    def __init__(self):
        self.sync_value = {}
        self.calls = []
        self.text_replies = []
        self.result_calls = []
        self.remind_calls = []
        self.remind_ids = []
        self.ensure_auth_count = 0
        self._root_n = 0
        self._thread_n = 0
        self.fail_disable_target = None

    def sync(self):
        return self.sync_value

    def ensure_auth(self):
        self.ensure_auth_count += 1
        return "token"

    def upload(self, path):
        return "img_" + os.path.basename(str(path))

    def card(self, item, state, *, target_message=None, reply_in_thread=False,
             disabled=False, root_summary=False, include_code=True):
        rec = {"item_id": item.get("id"), "target": target_message,
               "reply_in_thread": reply_in_thread, "disabled": disabled,
               "root_summary": root_summary, "include_code": include_code,
               "version": state.get("version"),
               "active": state.get("active_message"), "message": state.get("message")}
        self.calls.append(rec)
        if target_message:
            if disabled and self.fail_disable_target == target_message:
                self.fail_disable_target = None
                raise RuntimeError("feishu disable transient failure")
            return target_message
        if reply_in_thread:
            self._thread_n += 1
            mid = f"om_thread_{self._thread_n}"
            rec["returned"] = mid
            return mid
        if state.get("message"):
            return state["message"]
        self._root_n += 1
        mid = f"om_root_{self._root_n}"
        rec["returned"] = mid
        return mid

    def reply_text(self, root, text, uuid_key):
        self.text_replies.append({"root": root, "text": text, "uuid": uuid_key})
        return f"om_text_{len(self.text_replies)}"

    def result(self, state, status):
        self.result_calls.append((state.get("message"), status))
        return f"om_result_{len(self.result_calls)}"

    def remind(self, state, hours, scheduled):
        self.remind_calls.append((hours, scheduled))
        mid = f"om_remind_{len(self.remind_ids) + 1}"
        self.remind_ids.append(mid)
        return mid


def seed_topic(testcase, client=None, platform="x", title="测试标题"):
    tmp = tempfile.TemporaryDirectory()
    testcase.addCleanup(tmp.cleanup)
    root = tmp.name
    client = client or RecordingClient()
    notifier = Notifier(root, client)
    create_queue_item(root, dict(id="item1", title=title, platform=platform,
                                 body="正文内容", scheduled_at="2026-12-15 10:00"), at(14, 9))
    notifier.tick(at(14, 9))
    return root, client, notifier


def write_json(path, data):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(data, ensure_ascii=False), encoding="utf-8")


class ReplyQueueTests(unittest.TestCase):
    def test_bot_addressed_replies_enqueued_and_irrelevant_rejected(self):
        root, client, n = seed_topic(self)
        replies = [
            {"message_id": "om_r1", "root_id": "om_root_1", "parent_id": "om_root_1",
             "create_time": "1734000000001", "text": "改下标题"},
            {"message_id": "om_r2", "root_id": "om_root_1", "parent_id": "om_user_9",
             "create_time": "1734000000002", "text": "随便聊聊"},
            {"message_id": "om_r3", "root_id": "om_root_1", "parent_id": "om_other",
             "create_time": 1734000000003, "text": "@机器人", "mentioned_bot": True},
        ]
        client.sync_value = {"decisions": {}, "replies": replies}
        n.tick(at(14, 10))
        pending = list((Path(root) / "feishu-dialogue-jobs/pending").glob("*.json"))
        names = [p.name for p in pending]
        self.assertEqual(len(pending), 2)
        self.assertTrue(any("om_r1" in name for name in names))
        self.assertTrue(any("om_r3" in name for name in names))
        self.assertFalse(any("om_r2" in name for name in names))
        job = json.loads((Path(root) / "feishu-dialogue-jobs/pending/1734000000001_om_r1.json").read_text())
        self.assertEqual(job["item_id"], "item1")
        self.assertEqual(job["root_id"], "om_root_1")
        self.assertEqual(job["text"], "改下标题")
        # Re-scanning the same replies must not enqueue duplicates.
        n.tick(at(14, 11))
        self.assertEqual(len(list((Path(root) / "feishu-dialogue-jobs/pending").glob("*.json"))), 2)

    def test_race_guard_skips_regular_sync_while_job_active(self):
        root, client, n = seed_topic(self)
        self.assertEqual(len(client.calls), 1)
        write_json(Path(root) / "feishu-dialogue-jobs/pending/1_j1.json",
                   {"job_id": "j1", "item_id": "item1", "root_id": "om_root_1", "text": "x"})
        update_queue_item(root, "item1", {"body": "Agent 正在改稿"})
        n.tick(at(14, 10))
        self.assertEqual(len(client.calls), 1)

    def test_race_guard_outbox_pending_also_blocks(self):
        root, client, n = seed_topic(self)
        write_json(Path(root) / "feishu-dialogue-outbox/pending/o1.json",
                   {"job_id": "o1", "item_id": "item1", "reply_text": "x", "revised": True})
        update_queue_item(root, "item1", {"body": "又改了"})
        n.tick(at(14, 10))
        self.assertEqual(len(client.calls), 1)


class OutboxTests(unittest.TestCase):
    def _drain_job(self, root, job):
        client = RecordingClient()
        n = Notifier(root, client)
        return client, n

    def test_plain_reply_keeps_card_untouched(self):
        root, client, n = seed_topic(self)
        version_before = n.state["topics"]["item1"]["version"]
        write_json(Path(root) / "feishu-dialogue-outbox/pending/turn1.json",
                   {"job_id": "turn1", "item_id": "item1", "root_id": "om_root_1",
                    "reply_text": "这是回答", "revised": False})
        n.drain_outbox()
        self.assertEqual(len(client.text_replies), 1)
        self.assertEqual(client.text_replies[0]["root"], "om_root_1")
        self.assertEqual(client.text_replies[0]["uuid"], "dlgturn1")
        self.assertEqual(len(client.calls), 1)
        self.assertEqual(n.state["topics"]["item1"]["version"], version_before)
        self.assertTrue((Path(root) / "feishu-dialogue-outbox/done/turn1.json").exists())

    def test_revised_publishes_thread_card_and_disables_root(self):
        root, client, n = seed_topic(self)
        write_json(Path(root) / "feishu-dialogue-outbox/pending/turn2.json",
                   {"job_id": "turn2", "item_id": "item1", "root_id": "om_root_1",
                    "reply_text": "改好了", "revised": True})
        n.drain_outbox()
        topic = n.state["topics"]["item1"]
        self.assertEqual(topic["active_message"], "om_thread_1")
        self.assertEqual(topic["message"], "om_root_1")
        self.assertEqual(topic["status"], "pending_review")
        self.assertIsNone(topic["resolved"])
        self.assertEqual([c["target"] for c in client.calls if c["disabled"]], ["om_root_1"])
        thread_cards = [c for c in client.calls if c["reply_in_thread"]]
        self.assertEqual(len(thread_cards), 1)
        self.assertEqual(thread_cards[0]["returned"], "om_thread_1")
        self.assertEqual([(e["message"], e["disabled"]) for e in topic["card_history"]],
                         [("om_root_1", True), ("om_thread_1", False)])
        self.assertIn("om_thread_1", topic["bot_messages"])

    def test_two_revisions_disable_first_two_cards(self):
        root, client, n = seed_topic(self)
        for jid in ("t1", "t2"):
            write_json(Path(root) / f"feishu-dialogue-outbox/pending/{jid}.json",
                       {"job_id": jid, "item_id": "item1", "root_id": "om_root_1",
                        "reply_text": "ok", "revised": True})
            n.drain_outbox()
        topic = n.state["topics"]["item1"]
        self.assertEqual(topic["active_message"], "om_thread_2")
        self.assertEqual([c["target"] for c in client.calls if c["disabled"]],
                         ["om_root_1", "om_thread_1"])
        self.assertEqual([(e["message"], e["disabled"]) for e in topic["card_history"]],
                         [("om_root_1", True), ("om_thread_1", True), ("om_thread_2", False)])

    def test_failed_disable_retried_by_reconcile(self):
        root, client, n = seed_topic(self)
        client.fail_disable_target = "om_root_1"
        write_json(Path(root) / "feishu-dialogue-outbox/pending/t1.json",
                   {"job_id": "t1", "item_id": "item1", "root_id": "om_root_1",
                    "reply_text": "ok", "revised": True})
        n.drain_outbox()  # disable fails once, stays False
        topic = n.state["topics"]["item1"]
        self.assertFalse(topic["card_history"][0]["disabled"])
        n.reconcile_disabled()  # retry succeeds
        self.assertTrue(n.state["topics"]["item1"]["card_history"][0]["disabled"])

    def test_unknown_topic_and_corrupt_json_go_failed(self):
        root, client, n = seed_topic(self)
        write_json(Path(root) / "feishu-dialogue-outbox/pending/ghost.json",
                   {"job_id": "g", "item_id": "ghost", "reply_text": "x"})
        (Path(root) / "feishu-dialogue-outbox/pending/bad.json").write_text("{not json", encoding="utf-8")
        n.drain_outbox()
        self.assertTrue((Path(root) / "feishu-dialogue-outbox/failed/ghost.json").exists())
        self.assertTrue((Path(root) / "feishu-dialogue-outbox/failed/bad.json").exists())

    def test_transient_error_retries_then_fails_after_budget(self):
        root, client, n = seed_topic(self)

        def boom(*args, **kwargs):
            raise RuntimeError("network down")

        client.reply_text = boom
        pending = Path(root) / "feishu-dialogue-outbox/pending/jr.json"
        write_json(pending, {"job_id": "jr", "item_id": "item1",
                             "root_id": "om_root_1", "reply_text": "x"})
        for _ in range(5):
            n.drain_outbox()
        self.assertTrue((Path(root) / "feishu-dialogue-outbox/failed/jr.json").exists())
        self.assertFalse(pending.exists())


class TerminalSyncTests(unittest.TestCase):
    def test_new_card_decision_updates_active_and_root_summary(self):
        for decision, color, label in (("approved", "green", "已通过"),
                                        ("rejected", "red", "已驳回")):
            with self.subTest(decision=decision):
                root, client, n = seed_topic(self)
                write_json(Path(root) / "feishu-dialogue-outbox/pending/r.json",
                           {"job_id": "r", "item_id": "item1", "root_id": "om_root_1",
                            "reply_text": "改好", "revised": True})
                n.drain_outbox()
                topic = n.state["topics"]["item1"]
                version = topic["version"]
                active = topic["active_message"]
                client.sync_value = {version: {"message": active, "decision": decision}}
                n.tick(at(14, 12))
                topic = n.state["topics"]["item1"]
                self.assertEqual(topic["resolved"], decision)
                root_calls = [c for c in client.calls if c["target"] == "om_root_1" and c["root_summary"]]
                self.assertEqual(len(root_calls), 1)
                active_calls = [c for c in client.calls if c["target"] == active
                                and not c["root_summary"] and not c["disabled"]]
                self.assertEqual(len(active_calls), 1)
                # P1-2: the multi-version active card must not repeat the code.
                self.assertFalse(active_calls[0]["include_code"])
                root_call = [c for c in client.calls if c["target"] == "om_root_1"
                             and c["root_summary"]][0]
                self.assertTrue(root_call["include_code"])
                item = get_queue_item(root, "item1")
                feishu = Feishu()
                card = feishu.build_card(item, topic, root_summary=True)
                self.assertEqual(card["header"]["template"], color)
                header_title = card["header"]["title"]["content"]
                self.assertIn(label, header_title)
                self.assertIn("测试标题", header_title)
                body_text = json.dumps(card, ensure_ascii=False)
                self.assertIn("审核编号 · " + version[:20], body_text)
                self.assertNotIn("action", body_text)
                # Active reply card renders the terminal colour/title but no code.
                active_card = feishu.build_card(item, topic, include_code=False)
                self.assertEqual(active_card["header"]["template"], color)
                active_text = json.dumps(active_card, ensure_ascii=False)
                self.assertNotIn("审核编号 ·", active_text)
                self.assertNotIn("action", active_text)
                # Single-card topics still carry the code by default.
                single = feishu.build_card(item, topic)
                self.assertIn("审核编号 · " + version[:20], json.dumps(single, ensure_ascii=False))
                self.assertEqual(client.result_calls[-1][1], decision)


class MigrationTests(unittest.TestCase):
    def test_legacy_state_backfills_dialogue_fields(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = tmp.name
        legacy = {"skip": [], "topics": {"item1": {
            "message": "om_old", "version": "a" * 64, "digest": "d",
            "images": [], "status": "pending_review", "last": 3, "resolved": None}}}
        Path(root, "feishu-review-state.json").write_text(json.dumps(legacy), encoding="utf-8")
        n = Notifier(root, RecordingClient())
        state = n.load_state()
        topic = state["topics"]["item1"]
        self.assertEqual(topic["active_message"], "om_old")
        self.assertEqual(topic["card_history"],
                         [{"message": "om_old", "version": "a" * 64, "disabled": False}])
        self.assertEqual(topic["bot_messages"], ["om_old"])
        self.assertEqual(state["seen_replies"], {})

    def test_topic_without_message_gets_empty_history(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = tmp.name
        Path(root, "feishu-review-state.json").write_text(json.dumps(
            {"skip": [], "topics": {"item1": {"version": "b" * 64, "status": "pending_review"}}}),
            encoding="utf-8")
        topic = Notifier(root, RecordingClient()).load_state()["topics"]["item1"]
        self.assertIsNone(topic["active_message"])
        self.assertEqual(topic["card_history"], [])
        self.assertEqual(topic["bot_messages"], [])


class BridgeTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        (self.root / "review-inbox" / "replies").mkdir(parents=True)
        self._cwd = os.getcwd()
        os.chdir(self.root)
        self.addCleanup(os.chdir, self._cwd)

    def _decision(self, name, payload):
        (self.root / "review-inbox" / name).write_text(json.dumps(payload), encoding="utf-8")

    def _reply(self, name, payload):
        (self.root / "review-inbox" / "replies" / name).write_text(
            json.dumps(payload), encoding="utf-8")

    def test_fingerprint_decisions_replies_sorted_and_bad_files_skipped(self):
        self._decision("v1.json", {"message": "om_1", "decision": "approved"})
        self._decision("v2.json", {"message": "om_2", "decision": "rejected"})
        (self.root / "review-inbox" / "broken.json").write_text("{bad", encoding="utf-8")
        self._reply("r2.json", {"message_id": "om_r2", "root_id": "om_1",
                                 "create_time": "200"})
        self._reply("r1.json", {"message_id": "om_r1", "root_id": "om_1",
                                 "create_time": "100"})
        (self.root / "review-inbox" / "replies" / "bad.json").write_text("nope", encoding="utf-8")
        out = review_bridge.snapshot(False, None)
        self.assertTrue(out["fingerprint"].startswith("fp:"))
        self.assertEqual(len(out["fingerprint"]), 19)
        self.assertEqual(set(out["decisions"].keys()), {"v1", "v2"})
        self.assertEqual([r["message_id"] for r in out["replies"]], ["om_r1", "om_r2"])

    def test_missing_replies_directory_is_empty(self):
        (self.root / "review-inbox" / "replies").rmdir()
        out = review_bridge.snapshot(False, None)
        self.assertEqual(out["replies"], [])

    def test_legacy_int_known_compatibility(self):
        for i in range(3):
            self._decision(f"v{i}.json", {"decision": "approved"})
        fp = review_bridge.snapshot(False, None)["fingerprint"]
        self.assertTrue(review_bridge._known_is_current("3", fp, 3))
        self.assertFalse(review_bridge._known_is_current(2, fp, 3))
        self.assertFalse(review_bridge._known_is_current(None, fp, 3))
        self.assertFalse(review_bridge._known_is_current("", fp, 3))
        # An old numeric baseline of 2 with 3 files returns immediately.
        out = review_bridge.snapshot(False, 2)
        self.assertEqual(len(out["decisions"]), 3)

    def test_fingerprint_poll_returns_early_on_change(self):
        self._decision("v1.json", {"decision": "approved"})
        before = review_bridge.snapshot(False, None)["fingerprint"]
        review_bridge.POLL_TIMEOUT = 2.0
        review_bridge.POLL_INTERVAL = 0.05

        def add_reply():
            time.sleep(0.15)
            self._reply("r9.json", {"message_id": "om_new", "create_time": 999})

        import threading
        threading.Thread(target=add_reply, daemon=True).start()
        started = time.monotonic()
        out = review_bridge.snapshot(False, before)
        elapsed = time.monotonic() - started
        self.assertNotEqual(out["fingerprint"], before)
        self.assertEqual([r["message_id"] for r in out["replies"]], ["om_new"])
        self.assertLess(elapsed, 1.5)

    def test_unchanged_fingerprint_waits_until_deadline(self):
        self._decision("v1.json", {"decision": "approved"})
        fp = review_bridge.snapshot(False, None)["fingerprint"]
        review_bridge.POLL_TIMEOUT = 0.3
        review_bridge.POLL_INTERVAL = 0.05
        started = time.monotonic()
        out = review_bridge.snapshot(False, fp)
        elapsed = time.monotonic() - started
        self.assertGreaterEqual(elapsed, 0.25)
        self.assertEqual(out["fingerprint"], fp)


class RemindReplyTests(unittest.TestCase):
    def test_reply_directly_to_remind_message_is_enqueued(self):
        root, client, n = seed_topic(self)
        # Dec 14 14:00 is exactly the 12-work-hour remind threshold.
        n.tick(at(14, 14))
        self.assertTrue(client.remind_ids, "expected a remind to be sent")
        remind_id = client.remind_ids[0]
        topic = n.state["topics"]["item1"]
        self.assertIn(remind_id, topic["bot_messages"])

        # Reviewer replies to the remind card without @-mentioning the bot.
        client.sync_value = {"decisions": {}, "replies": [{
            "message_id": "om_after_remind", "root_id": "om_root_1",
            "parent_id": remind_id, "create_time": "1734000000100",
            "text": "收到，我看下"}]}
        n.tick(at(14, 15))
        pending = list((Path(root) / "feishu-dialogue-jobs/pending").glob("*.json"))
        self.assertTrue(any("om_after_remind" in p.name for p in pending))


class RevisionIdempotencyTests(unittest.TestCase):
    class FlakyRevisionClient(RecordingClient):
        def __init__(self):
            super().__init__()
            self.fail_next_thread_card = True
            self.attempted_versions = []

        def card(self, item, state, **kwargs):
            if kwargs.get("reply_in_thread"):
                self.attempted_versions.append(state.get("version"))
                if self.fail_next_thread_card:
                    self.fail_next_thread_card = False
                    raise RuntimeError("simulated feishu timeout")
            return super().card(item, state, **kwargs)

    def test_retry_reuses_version_and_uuid(self):
        root, client, n = seed_topic(self, self.FlakyRevisionClient())
        write_json(Path(root) / "feishu-dialogue-outbox/pending/rev1.json",
                   {"job_id": "rev1", "item_id": "item1", "root_id": "om_root_1",
                    "reply_text": "改好", "revised": True})
        n.drain_outbox()  # first send times out after pending_revision persisted
        state = n.state["topics"]["item1"]
        self.assertIn("pending_revision", state)
        version = state["pending_revision"]["version"]
        self.assertTrue(list((Path(root) / "feishu-dialogue-outbox/pending").glob("rev1*.json")))

        n.drain_outbox()  # retry with the same job_id
        state = n.state["topics"]["item1"]
        self.assertNotIn("pending_revision", state)
        # Both the failed attempt and the successful retry reused one version.
        self.assertEqual(client.attempted_versions, [version, version])
        self.assertTrue(list((Path(root) / "feishu-dialogue-outbox/done").glob("rev1*.json")))


class DialogueActiveAgeAndNameTests(unittest.TestCase):
    def test_stale_job_over_age_does_not_freeze_sync(self):
        root, client, n = seed_topic(self)
        job_path = Path(root) / "feishu-dialogue-jobs/pending/stale.json"
        write_json(job_path, {"job_id": "stale", "item_id": "item1", "root_id": "om_root_1"})
        old = time.time() - 2000
        os.utime(job_path, (old, old))
        calls_before = len(client.calls)
        update_queue_item(root, "item1", {"body": "迟到的修改"})
        n.tick(at(14, 10))
        self.assertGreater(len(client.calls), calls_before)

    def test_fresh_job_still_freezes_sync(self):
        root, client, n = seed_topic(self)
        write_json(Path(root) / "feishu-dialogue-jobs/pending/fresh.json",
                   {"job_id": "fresh", "item_id": "item1", "root_id": "om_root_1"})
        calls_before = len(client.calls)
        update_queue_item(root, "item1", {"body": "正在改"})
        n.tick(at(14, 10))
        self.assertEqual(len(client.calls), calls_before)

    def test_unsafe_message_id_is_not_written(self):
        root, client, n = seed_topic(self)
        client.sync_value = {"decisions": {}, "replies": [{
            "message_id": "../../etc/passwd", "root_id": "om_root_1",
            "parent_id": "om_root_1", "mentioned_bot": True}]}
        n.tick(at(14, 10))
        self.assertEqual(list((Path(root) / "feishu-dialogue-jobs/pending").glob("*.json")), [])


class FeishuHttpErrorTests(unittest.TestCase):
    def test_non_json_http_error_raises_runtime_error(self):
        api = Feishu()
        api.token = "tok"
        error = urllib.error.HTTPError(
            "https://open.feishu.cn/x", 502, "Bad Gateway", {},
            io.BytesIO(b"<html>bad gateway</html>"))
        with patch("urllib.request.urlopen", side_effect=error):
            with self.assertRaises(RuntimeError) as ctx:
                api.request("messages/x", {})
        self.assertIn("Feishu HTTP 502", str(ctx.exception))


if __name__ == "__main__":
    unittest.main()
