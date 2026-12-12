import tempfile
import unittest
from datetime import datetime
from unittest.mock import Mock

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
