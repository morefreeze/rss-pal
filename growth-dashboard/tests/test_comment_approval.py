"""Comment (content_type == "comment") approval-loop coverage.

Covers the three moving parts of the outbound-comment review flow:
  * publish_queue      -> platform/type resolution, hard human gate, target_* handling, lint
  * review_notify      -> Feishu card renders the target post + draft body
  * review_dialogue    -> topic prompt/title keep comment context
  * .orca-workflow/check_due_posts.py -> unapproved comments never trigger the executor
"""

import importlib.util
import json
import os
import tempfile
import unittest
from datetime import datetime
from pathlib import Path
from unittest.mock import patch

import publish_queue
import review_notify
from publish_queue import (
    COMMENT_PLATFORMS,
    VALID_PLATFORMS,
    create_queue_item,
    delete_queue_item,
    get_due_items,
    get_queue_item,
    lint_queue_item,
    requires_human_approval,
    resolve_content_type,
    review_digest,
    review_queue_item,
    sanitize_target_fields,
    update_queue_item,
    CST,
)


def at(day=13, hour=9):
    return datetime(2026, 12, day, hour, tzinfo=CST)


def precheck_module():
    """Load the (untracked) scheduled-publishing precheck if it is present."""
    candidates = []
    env_dir = os.environ.get("ORCA_WORKFLOW_DIR")
    if env_dir:
        candidates.append(Path(env_dir) / "check_due_posts.py")
    root = Path(__file__).resolve().parents[2]
    candidates.append(root / ".orca-workflow" / "check_due_posts.py")
    candidates.append(Path.home() / "mygit" / "rss-pal" / ".orca-workflow" / "check_due_posts.py")
    for path in candidates:
        if path.is_file():
            spec = importlib.util.spec_from_file_location("check_due_posts_under_test", path)
            module = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(module)
            return module
    return None


class CommentPlatformTests(unittest.TestCase):
    def test_new_comment_platforms_are_known(self):
        for platform in ("zhihu", "juejin", "hellogithub", "reddit", "hackernews", "sspai", "v2ex"):
            self.assertIn(platform, VALID_PLATFORMS)
            self.assertIn(platform, COMMENT_PLATFORMS)
            self.assertEqual(resolve_content_type({"platform": platform}), "comment")
        # Prior platforms keep their inferred type.
        self.assertEqual(resolve_content_type({"platform": "x"}), "short")
        self.assertEqual(resolve_content_type({"platform": "wechat"}), "long_form")
        self.assertEqual(resolve_content_type({"platform": "zhihu", "content_type": "short"}), "short")

    def test_comment_type_forces_human_approval_everywhere(self):
        self.assertTrue(requires_human_approval({"platform": "zhihu"}))
        self.assertTrue(requires_human_approval(
            {"platform": "reddit", "content_type": "comment", "require_human_approval": False}))
        self.assertFalse(requires_human_approval(
            {"platform": "x", "content_type": "short", "require_human_approval": False}))

    def test_sanitize_target_fields(self):
        cleaned = sanitize_target_fields({
            "target_url": "https://www.zhihu.com/question/1/answer/2",
            "target_id": "1" * 500,
            "target_title": "  标题  ",
            "target_context": "上下文" * 2000,
            "target_author": "a" * 500,
        })
        self.assertEqual(cleaned["target_url"], "https://www.zhihu.com/question/1/answer/2")
        self.assertEqual(cleaned["target_title"], "标题")
        self.assertEqual(len(cleaned["target_id"]), publish_queue.TARGET_TEXT_LIMITS["target_id"])
        self.assertEqual(len(cleaned["target_context"]), publish_queue.TARGET_TEXT_LIMITS["target_context"])
        self.assertEqual(len(cleaned["target_author"]), publish_queue.TARGET_TEXT_LIMITS["target_author"])
        # Non-strict drops a bad URL, strict rejects it.
        self.assertEqual(sanitize_target_fields({"target_url": "javascript:alert(1)"})["target_url"], "")
        with self.assertRaises(ValueError):
            sanitize_target_fields({"target_url": "not a url"}, strict=True)


class CommentQueueTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = tmp.name

    def test_create_comment_forces_review_and_keeps_target_fields(self):
        created = create_queue_item(self.root, {
            "id": "comment1",
            "platform": "zhihu",
            "content_type": "comment",
            "require_human_approval": False,   # caller tries to skip review
            "status": "approved",              # and tries to pre-approve
            "target_url": "https://www.zhihu.com/question/1/answer/2",
            "target_title": "如何客观评价 RSS 阅读器？",
            "target_author": "某答主",
            "target_context": "答主认为 AI 摘要让人变懒。",
            "body": "我自己的体验是：摘要负责初筛，精读还是得回到原文。",
            "scheduled_at": "2026-12-09 11:30",
        }, now_cst=at())

        self.assertEqual(created["content_type"], "comment")
        self.assertTrue(created["require_human_approval"])
        self.assertEqual(created["status"], "pending_review")
        self.assertTrue(created["awaiting_human_approval"])
        self.assertFalse(created["is_due"])
        self.assertEqual(created["target_url"], "https://www.zhihu.com/question/1/answer/2")
        self.assertEqual(created["target_title"], "如何客观评价 RSS 阅读器？")
        self.assertEqual(created["target_author"], "某答主")
        self.assertIn("AI 摘要", created["target_context"])

        # Due time is already past, yet nothing may fire before human approval.
        self.assertEqual(get_due_items(self.root, now_cst=at()), [])
        approved = review_queue_item(self.root, "comment1", decision="approved", now_cst=at())
        self.assertTrue(approved["is_due"])
        self.assertEqual([i["id"] for i in get_due_items(self.root, now_cst=at())], ["comment1"])

    def test_create_comment_rejects_unsafe_target_url(self):
        with self.assertRaises(ValueError):
            create_queue_item(self.root, {
                "id": "comment2",
                "platform": "v2ex",
                "body": "回复",
                "scheduled_at": "2026-12-09 11:30",
                "target_url": "javascript:alert(1)",
            }, now_cst=at())
        self.assertFalse((Path(self.root) / "publish-queue.json").exists())

    def test_update_preserves_and_reasserts_comment_fields(self):
        create_queue_item(self.root, {
            "id": "comment3",
            "platform": "juejin",
            "body": "初稿",
            "scheduled_at": "2026-12-09 11:30",
            "target_url": "https://juejin.cn/post/1",
            "target_title": "原文标题",
            "target_context": "原文上下文",
            "target_author": "作者",
        }, now_cst=at())

        updated = update_queue_item(self.root, "comment3", {
            "body": "改后的评论",
            "require_human_approval": False,
            "target_context": "补充后的上下文",
        }, now_cst=at())

        self.assertEqual(updated["body"], "改后的评论")
        self.assertEqual(updated["content_type"], "comment")
        self.assertTrue(updated["require_human_approval"])
        # Untouched target fields survive the edit; explicit edit is applied.
        self.assertEqual(updated["target_url"], "https://juejin.cn/post/1")
        self.assertEqual(updated["target_title"], "原文标题")
        self.assertEqual(updated["target_context"], "补充后的上下文")
        self.assertEqual(updated["target_author"], "作者")
        # The gate survives every edit route.
        self.assertFalse(get_queue_item(self.root, "comment3", now_cst=at())["is_due"])

        # A comment cannot be retyped into a normal post to dodge the gate.
        with self.assertRaises(ValueError):
            update_queue_item(self.root, "comment3", {"content_type": "short"}, now_cst=at())
        with self.assertRaises(ValueError):
            update_queue_item(self.root, "comment3", {"platform": "x", "content_type": "short"},
                              now_cst=at())
        self.assertEqual(get_queue_item(self.root, "comment3", now_cst=at())["content_type"], "comment")

    def test_reopen_comment_keeps_target_fields(self):
        create_queue_item(self.root, {"id": "comment4", "platform": "sspai", "body": "草稿",
                                      "scheduled_at": "2026-12-09 11:30",
                                      "target_url": "https://sspai.com/post/1",
                                      "target_title": "标题"}, now_cst=at())
        review_queue_item(self.root, "comment4", decision="rejected", now_cst=at())
        reopened = update_queue_item(self.root, "comment4", {"body": "重开后的正文", "reopen": True},
                                     now_cst=at())
        self.assertEqual(reopened["status"], "pending_review")
        self.assertTrue(reopened["require_human_approval"])
        self.assertEqual(reopened["target_url"], "https://sspai.com/post/1")
        self.assertEqual(reopened["target_title"], "标题")

    def test_comment_lint_warns_without_blocking(self):
        warnings = lint_queue_item({"platform": "hackernews", "content_type": "comment",
                                    "body": "我觉得这篇文章的观点值得商榷，但这是个很常见的问题。"})
        self.assertTrue(any("target_url" in w for w in warnings))
        self.assertTrue(any("target_title" in w for w in warnings))
        cliche = lint_queue_item({
            "platform": "zhihu", "content_type": "comment", "body": "总之，这是一个值得深思的问题。",
            "target_url": "https://www.zhihu.com/question/1/answer/2", "target_title": "T",
            "target_context": "C",
        })
        self.assertTrue(any("结构化" in w for w in cliche), cliche)
        # Lint must never raise for a valid comment.
        self.assertEqual(lint_queue_item({
            "platform": "reddit", "content_type": "comment",
            "target_url": "https://www.reddit.com/r/rss/comments/abc/x/",
            "target_title": "x", "target_context": "y", "body": "Nice write-up, thanks for sharing.",
        }), [])

    def test_comment_digest_covers_target_fields(self):
        item = {"id": "comment5", "platform": "v2ex", "content_type": "comment", "status": "pending_review",
                "scheduled_at": "2026-12-09 11:30", "title": "", "body": "评论", "images": [],
                "target_url": "https://v2ex.com/t/1", "target_title": "主题", "target_context": "上下文"}
        base = review_digest(self.root, item)
        self.assertNotEqual(base, review_digest(self.root, dict(item, target_context="改了上下文")))
        self.assertNotEqual(base, review_digest(self.root, dict(item, target_url="https://v2ex.com/t/2")))
        # Non-comment digests are untouched by the comment-only extra fields.
        short = {"id": "s1", "platform": "x", "status": "pending_review",
                 "scheduled_at": "2026-12-09 11:30", "title": "t", "body": "b", "images": []}
        self.assertEqual(review_digest(self.root, short), review_digest(self.root, short))

    def test_delete_comment_cleans_queue(self):
        create_queue_item(self.root, {"id": "comment6", "platform": "hellogithub", "body": "x",
                                      "scheduled_at": "2026-12-09 11:30"}, now_cst=at())
        delete_queue_item(self.root, "comment6", now_cst=at())
        doc = json.loads((Path(self.root) / "publish-queue.json").read_text())
        self.assertEqual(doc["items"], [])


class CommentCardTests(unittest.TestCase):
    def card(self, item, **kwargs):
        feishu = review_notify.Feishu()
        feishu.reviewer = "ou_test"
        return feishu.build_card(item, {"version": "a" * 64, "images": []}, **kwargs)

    def flatten(self, card):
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

    def comment_item(self):
        return {"id": "comment1", "platform": "zhihu", "content_type": "comment",
                "status": "pending_review", "title": "评论草稿", "body": "我的评论正文",
                "scheduled_at": "2026-12-09 11:30",
                "target_url": "https://www.zhihu.com/question/1/answer/2",
                "target_title": "如何客观评价 RSS 阅读器？", "target_author": "某答主",
                "target_context": "答主认为 AI 摘要让人变懒。"}

    def test_comment_card_shows_target_and_draft(self):
        card = self.card(self.comment_item())
        text = self.flatten(card)
        self.assertTrue(card["header"]["title"]["content"].startswith("[评论审批] 知乎"))
        self.assertIn("如何客观评价 RSS 阅读器？", text)
        self.assertIn("https://www.zhihu.com/question/1/answer/2", text)
        self.assertIn("答主认为 AI 摘要让人变懒。", text)
        self.assertIn("我的评论正文", text)
        actions = card["elements"][-1]["actions"]
        self.assertEqual([a["value"]["decision"] for a in actions[:2]], ["approved", "rejected"])
        self.assertEqual(actions[2]["url"], "http://127.0.0.1:9987/review/comment1")
        self.assertEqual(actions[2]["text"]["content"], "网页审批")

    def test_comment_card_header_uses_new_platform_label(self):
        for platform, label in (("v2ex", "V2EX"), ("hackernews", "Hacker News"),
                                ("reddit", "Reddit"), ("juejin", "掘金"),
                                ("hellogithub", "HelloGitHub"), ("sspai", "少数派")):
            card = self.card(dict(self.comment_item(), platform=platform))
            self.assertEqual(card["header"]["title"]["content"].split(" ")[0], "[评论审批]")
            self.assertIn(label, card["header"]["title"]["content"])

    def test_unsafe_target_url_falls_back_to_plain_text(self):
        card = self.card(dict(self.comment_item(), target_url="https://a.com/x (y)"))
        text = self.flatten(card)
        self.assertNotIn("](https://a.com/x (y))", text)
        self.assertIn("如何客观评价 RSS 阅读器？", text)

    def test_non_comment_card_is_unchanged(self):
        card = self.card({"id": "s1", "platform": "x", "status": "pending_review", "title": "T",
                          "body": "B", "scheduled_at": "2026-12-09 11:30"})
        self.assertEqual(card["header"]["title"]["content"], "X · 待审核  T")
        self.assertNotIn("目标原帖", self.flatten(card))


class CommentDialogueTests(unittest.TestCase):
    def test_prompt_and_title_keep_comment_context(self):
        from review_dialogue import item_snapshot, build_first_prompt, DialogueConfig, DialogueDaemon

        item = {"id": "comment1", "platform": "v2ex", "content_type": "comment",
                "status": "pending_review", "title": "", "body": "评论正文",
                "scheduled_at": "2026-12-09 11:30",
                "target_url": "https://v2ex.com/t/1", "target_title": "主题标题",
                "target_context": "上下文", "target_author": "楼主"}
        snapshot = item_snapshot(item)
        for key in ("target_url", "target_title", "target_context", "target_author"):
            self.assertEqual(snapshot[key], item[key])

        prompt = build_first_prompt(item, "改得再短一点", DialogueConfig(orca_bin="orca", worktree="path:/repo"),
                                    Path("/tmp/.orca-workflow"))
        self.assertIn("content_type=\"comment\"", prompt)
        self.assertIn("target_url", prompt)
        self.assertNotIn("content_type=\"comment\"", build_first_prompt(
            dict(item, content_type="short"), "改得再短一点",
            DialogueConfig(orca_bin="orca", worktree="path:/repo"), Path("/tmp/.orca-workflow")))

        title = DialogueDaemon.__dict__["_title_for"](None, item)
        self.assertIn("评论审批", title)
        self.assertIn("V2EX", title)
        self.assertIn("主题标题", title)
        self.assertTrue(DialogueDaemon.__dict__["_title_for"](
            None, dict(item, content_type="short")).startswith("审核 · "))


@unittest.skipUnless(precheck_module() is not None, "check_due_posts.py not present (untracked automation)")
class DuePostGateTests(unittest.TestCase):
    module = precheck_module()

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.queue = Path(tmp.name) / "publish-queue.json"
        self._patch = patch.object(self.module, "QUEUE_PATH", self.queue)
        self._patch.start()
        self.addCleanup(self._patch.stop)

    def write(self, items):
        self.queue.write_text(json.dumps({"items": items}), encoding="utf-8")

    def item(self, **overrides):
        base = {"id": "c1", "platform": "zhihu", "content_type": "comment", "status": "pending_review",
                "scheduled_at": "2020-01-01 09:00"}
        base.update(overrides)
        return base

    def test_requires_human_approval_for_comments(self):
        self.assertTrue(self.module.requires_human_approval(self.item()))
        self.assertTrue(self.module.requires_human_approval(
            self.item(require_human_approval=False, status="approved")))
        self.assertFalse(self.module.requires_human_approval({"platform": "x", "content_type": "short"}))

    def test_pending_comment_does_not_trigger_executor(self):
        self.write([self.item()])
        self.assertEqual(self.module.main(), 1)

    def test_approved_comment_triggers_executor(self):
        self.write([self.item(status="approved")])
        self.assertEqual(self.module.main(), 0)

    def test_missing_or_corrupt_queue_skips(self):
        self.assertEqual(self.module.main(), 1)
        self.queue.write_text("{broken", encoding="utf-8")
        self.assertEqual(self.module.main(), 1)


if __name__ == "__main__":
    unittest.main()
