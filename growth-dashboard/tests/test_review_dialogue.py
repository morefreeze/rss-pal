import json
import os
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

from publish_queue import CST, create_queue_item, get_queue_item, review_queue_item, update_queue_item
from datetime import datetime

import install_review_dialogue as installer
from review_dialogue import (
    DialogueConfig,
    DialogueDaemon,
    OrcaClient,
    extract_session_id,
    build_first_prompt,
    build_followup_prompt,
    combine_messages,
)


def at(day=14, hour=9):
    return datetime(2026, 12, day, hour, tzinfo=CST)


class FakeOrca:
    def __init__(self, reply="这是简洁回答。", on_send=None, fail=False):
        self.reply = reply
        self.on_send = on_send
        self.fail = fail
        self.launches = []
        self.sent = []
        self._n = 0

    def launch_session(self, worktree, title):
        self._n += 1
        sid = f"orca_session_id:00000000-0000-4000-8000-{self._n:012d}"
        self.launches.append({"worktree": worktree, "title": title})
        return sid

    def send_and_wait(self, session_id, prompt, relaunch=None):
        self.sent.append({"session": session_id, "prompt": prompt})
        if self.on_send:
            self.on_send(session_id, prompt)
        if self.fail:
            return {"ok": False, "session_id": session_id, "text": "",
                    "error": "Orca 回复超时（300s），请稍后重试。"}
        return {"ok": True, "session_id": session_id, "text": self.reply, "error": None}


class DialogueTestBase(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = self.tmp.name
        create_queue_item(self.root, dict(id="item1", title="测试标题", platform="x",
                                         body="原始正文", scheduled_at="2026-12-15 10:00"), at())

    def daemon(self, fake=None, **cfg):
        config = DialogueConfig(debounce_seconds=0.0, max_debounce_seconds=0.01, **cfg)
        return DialogueDaemon(self.root, client=fake or FakeOrca(), config=config,
                              sleep=lambda _s: None)

    def add_job(self, mid="om_m1", text="请问标题能改吗？", ct=1734000000001,
                root_id="om_root_1", item_id="item1"):
        pending = Path(self.root) / "feishu-dialogue-jobs/pending"
        pending.mkdir(parents=True, exist_ok=True)
        job = {"job_id": f"{ct}_{mid}", "item_id": item_id, "root_id": root_id,
               "message_id": mid, "parent_id": root_id, "text": text,
               "create_time": ct}
        (pending / f"{ct}_{mid}.json").write_text(json.dumps(job, ensure_ascii=False), encoding="utf-8")
        return job

    def outbox_files(self):
        return list((Path(self.root) / "feishu-dialogue-outbox/pending").glob("*.json"))

    def latest_outbox(self):
        files = self.outbox_files()
        self.assertTrue(files)
        return json.loads(sorted(files)[-1].read_text(encoding="utf-8"))


class FirstTurnTests(DialogueTestBase):
    def test_first_turn_launches_chat_persists_session_and_writes_outbox(self):
        fake = FakeOrca()
        daemon = self.daemon(fake)
        self.add_job()
        handled = daemon.drain()
        self.assertEqual(handled, 1)
        self.assertEqual(len(fake.launches), 1)
        self.assertIn("path:", fake.launches[0]["worktree"])
        self.assertIn("审核", fake.launches[0]["title"])
        sessions = json.loads((Path(self.root) / "feishu-dialogue-sessions.json").read_text())
        self.assertIn("om_root_1", sessions)
        self.assertTrue(sessions["om_root_1"]["orca_session_id"].startswith("orca_session_id:"))
        self.assertEqual(sessions["om_root_1"]["item_id"], "item1")
        out = self.latest_outbox()
        self.assertEqual(out["reply_text"], fake.reply)
        self.assertFalse(out["revised"])
        self.assertIsNone(out["error"])
        self.assertEqual(out["root_id"], "om_root_1")
        self.assertTrue(list((Path(self.root) / "feishu-dialogue-jobs/done").glob("*.json")))
        prompt = fake.sent[0]["prompt"]
        for token in ("item1", "刘晨星", "PATCH", "/api/queue/item1", "reopen",
                      "原始正文", "测试标题", "publish-queue.json"):
            self.assertIn(token, prompt)

    def test_followup_reuses_persistent_session(self):
        fake = FakeOrca()
        daemon = self.daemon(fake)
        self.add_job(mid="om_m1", ct=1001, text="第一个问题")
        daemon.drain()
        first_session = fake.sent[0]["session"]
        self.add_job(mid="om_m2", ct=1002, text="第二个问题")
        daemon.drain()
        self.assertEqual(len(fake.launches), 1)
        self.assertEqual(fake.sent[1]["session"], first_session)
        self.assertIn("后续消息", fake.sent[1]["prompt"])
        self.assertIn("第二个问题", fake.sent[1]["prompt"])

    def test_burst_messages_merged_into_one_ordered_turn(self):
        fake = FakeOrca()
        daemon = self.daemon(fake)
        self.add_job(mid="om_a", ct=1001, text="第一条")
        self.add_job(mid="om_b", ct=1002, text="第二条")
        daemon.drain()
        self.assertEqual(len(fake.sent), 1)
        prompt = fake.sent[0]["prompt"]
        self.assertLess(prompt.index("第一条"), prompt.index("第二条"))
        self.assertEqual(len(list((Path(self.root) / "feishu-dialogue-jobs/done").glob("*.json"))), 2)

    def test_pure_question_does_not_mark_revised(self):
        daemon = self.daemon(FakeOrca(reply="背景是这样的……"))
        self.add_job(text="只是问问")
        daemon.drain()
        self.assertFalse(self.latest_outbox()["revised"])
        self.assertEqual(get_queue_item(self.root, "item1")["body"], "原始正文")


class RevisionTests(DialogueTestBase):
    def test_agent_edit_marks_revised_true(self):
        def edit(_sid, _prompt):
            update_queue_item(self.root, "item1", {"body": "Agent 重写后的正文"})

        daemon = self.daemon(FakeOrca(on_send=edit))
        self.add_job(text="帮我重写正文")
        daemon.drain()
        out = self.latest_outbox()
        self.assertTrue(out["revised"])
        self.assertEqual(get_queue_item(self.root, "item1")["body"], "Agent 重写后的正文")

    def test_rejected_draft_edit_auto_reopens_to_pending(self):
        review_queue_item(self.root, "item1", "rejected", note="换标题")

        def edit(_sid, _prompt):
            # Agent edits the body but forgets reopen:true.
            update_queue_item(self.root, "item1", {"body": "改好的正文"})

        daemon = self.daemon(FakeOrca(on_send=edit))
        self.add_job(text="按意见修改")
        daemon.drain()
        item = get_queue_item(self.root, "item1")
        self.assertEqual(item["status"], "pending_review")
        self.assertEqual(item["human_review"]["decision"], None)
        self.assertEqual(item["human_review"]["note"], "")
        out = self.latest_outbox()
        self.assertTrue(out["revised"])
        self.assertTrue(out["reopened"])

    def test_approved_unpublished_draft_edit_auto_reopens(self):
        review_queue_item(self.root, "item1", "approved")

        def edit(_sid, _prompt):
            update_queue_item(self.root, "item1", {"title": "新标题"})

        daemon = self.daemon(FakeOrca(on_send=edit))
        self.add_job(text="改标题")
        daemon.drain()
        self.assertEqual(get_queue_item(self.root, "item1")["status"], "pending_review")
        self.assertTrue(self.latest_outbox()["reopened"])


class FailureAndLockTests(DialogueTestBase):
    def test_timeout_writes_readable_error_to_outbox(self):
        daemon = self.daemon(FakeOrca(fail=True))
        self.add_job()
        daemon.drain()
        out = self.latest_outbox()
        self.assertFalse(out["revised"])
        self.assertIn("超时", out["reply_text"])
        self.assertTrue(out["error"])

    def test_unexpected_exception_moves_job_failed_and_writes_outbox(self):
        class Boom(FakeOrca):
            def send_and_wait(self, *args, **kwargs):
                raise RuntimeError("kaboom")

        daemon = self.daemon(Boom())
        self.add_job()
        daemon.drain()
        failed = list((Path(self.root) / "feishu-dialogue-jobs/failed").glob("*.json"))
        self.assertEqual(len(failed), 1)
        out = self.latest_outbox()
        self.assertIn("kaboom", out["error"])
        self.assertIn("请在飞书话题中重试", out["reply_text"])

    def test_single_instance_flock(self):
        d1 = DialogueDaemon(self.root)
        d2 = DialogueDaemon(self.root)
        with d1.single_instance() as first:
            self.assertTrue(first)
            with d2.single_instance() as second:
                self.assertFalse(second)

    def test_drain_without_jobs_is_noop(self):
        daemon = self.daemon()
        self.assertEqual(daemon.drain(), 0)

    def test_orphaned_processing_job_is_recovered(self):
        fake = FakeOrca()
        daemon = self.daemon(fake)
        processing = Path(self.root) / "feishu-dialogue-jobs/processing"
        processing.mkdir(parents=True, exist_ok=True)
        job = {"job_id": "1_om_stuck", "item_id": "item1", "root_id": "om_root_1",
               "message_id": "om_stuck", "parent_id": "om_root_1", "text": "卡住的消息",
               "create_time": 1}
        (processing / "1_om_stuck.json").write_text(json.dumps(job), encoding="utf-8")
        daemon.drain()
        self.assertEqual(len(fake.sent), 1)
        self.assertTrue(list((Path(self.root) / "feishu-dialogue-jobs/done").glob("*.json")))
        self.assertTrue(self.outbox_files())

    def test_corrupt_pending_job_is_quarantined(self):
        pending = Path(self.root) / "feishu-dialogue-jobs/pending"
        pending.mkdir(parents=True, exist_ok=True)
        (pending / "not-json.json").write_text("{broken", encoding="utf-8")
        daemon = self.daemon(FakeOrca())
        daemon.drain()
        self.assertTrue((Path(self.root) / "feishu-dialogue-jobs/failed/not-json.json").exists())
        self.assertFalse((pending / "not-json.json").exists())


class PromptTests(unittest.TestCase):
    def test_first_and_followup_prompts_contain_guardrails(self):
        item = {"id": "item1", "platform": "x", "status": "rejected", "title": "T",
                "body": "B", "topics": [], "images": []}
        cfg = DialogueConfig(orca_bin="orca", worktree="path:/repo")
        orca_dir = Path("/tmp/.orca-workflow")
        first = build_first_prompt(item, "改一下", cfg, orca_dir)
        self.assertIn("\"reopen\": true", first)
        self.assertIn("published", first)
        follow = build_followup_prompt(item, "再改", cfg, orca_dir)
        self.assertIn("后续消息", follow)
        self.assertEqual(combine_messages([{"text": "a"}, {"text": "b"}]), "1. a\n2. b")


class OrcaClientTests(unittest.TestCase):
    def test_extract_session_id_variants(self):
        uuid = "11111111-1111-4111-8111-111111111111"
        self.assertEqual(extract_session_id({"result": {"launch": {"outcome": {"handle": uuid}}}}),
                         "orca_session_id:" + uuid)
        self.assertEqual(extract_session_id({"result": {"outcome": {"handle": "orca_session_id:" + uuid}}}),
                         "orca_session_id:" + uuid)
        self.assertEqual(extract_session_id({"orcaSessionId": uuid}), "orca_session_id:" + uuid)
        self.assertIsNone(extract_session_id({"nothing": True}))

    def _scripted_runner(self):
        state = {"send_count": 0, "read_count": 0}

        def runner(argv, timeout=None):
            sub = argv[1] if len(argv) > 1 else ""
            if sub == "agent" and len(argv) > 2 and argv[2] == "read":
                state["read_count"] += 1
                text = "旧回复" if state["read_count"] == 1 else "这是本轮新回复"
                entries = [{"kind": "message", "role": "assistant", "text": text}]
                return SimpleNamespace(returncode=0, stdout=json.dumps({"result": {"entries": entries}}), stderr="")
            if sub == "agent" and len(argv) > 2 and argv[2] == "launch":
                return SimpleNamespace(returncode=0, stdout=json.dumps(
                    {"result": {"launch": {"outcome": {"handle": "22222222-2222-4222-8222-222222222222"}}}}), stderr="")
            if sub == "chat":
                return SimpleNamespace(returncode=0, stdout=json.dumps({"ok": True}), stderr="")
            if sub == "agent" and len(argv) > 2 and argv[2] == "send":
                state["send_count"] += 1
                if state["send_count"] == 1:
                    return SimpleNamespace(returncode=1, stdout="", stderr="session not found orca_session_id:old")
                return SimpleNamespace(returncode=0, stdout=json.dumps({"result": {"requestId": "req-2"}}), stderr="")
            if sub == "agent" and len(argv) > 2 and argv[2] == "wait":
                return SimpleNamespace(returncode=0, stdout=json.dumps({"result": {"status": "done"}}), stderr="")
            return SimpleNamespace(returncode=0, stdout=json.dumps({"ok": True}), stderr="")

        return runner, state

    def test_send_and_wait_rebuilds_invalid_session_once(self):
        runner, state = self._scripted_runner()
        client = OrcaClient(DialogueConfig(orca_bin="/bin/orca", wait_timeout=5), runner=runner)
        launched = {}

        def relaunch():
            sid = client.launch_session("path:/repo", "审核 · T")
            launched["sid"] = sid
            return sid

        result = client.send_and_wait("orca_session_id:old", "继续", relaunch=relaunch)
        self.assertTrue(result["ok"], result.get("error"))
        self.assertEqual(result["text"], "这是本轮新回复")
        self.assertEqual(result["session_id"], "orca_session_id:22222222-2222-4222-8222-222222222222")
        self.assertIn("sid", launched)
        self.assertEqual(state["send_count"], 2)

    def test_launch_session_uses_chat_surface_and_renames(self):
        argv_log = []

        def runner(argv, timeout=None):
            argv_log.append(argv)
            if argv[1] == "agent" and argv[2] == "launch":
                return SimpleNamespace(returncode=0, stdout=json.dumps(
                    {"result": {"outcome": {"handle": "33333333-3333-4333-8333-333333333333"}}}), stderr="")
            return SimpleNamespace(returncode=0, stdout=json.dumps({"ok": True}), stderr="")

        client = OrcaClient(DialogueConfig(orca_bin="/Applications/Orca.app/Contents/Resources/bin/orca",
                                          agent="codex", model="gpt-6.3-astra", effort="low"),
                           runner=runner)
        sid = client.launch_session("path:/repo", "审核 · X 标题")
        self.assertEqual(sid, "orca_session_id:33333333-3333-4333-8333-333333333333")
        launch_argv = argv_log[0]
        for expected in ("agent", "launch", "--agent", "codex", "--model", "gpt-6.3-astra",
                         "--effort", "low", "--surface", "chat", "--worktree", "path:/repo"):
            self.assertIn(expected, launch_argv)
        rename_argv = argv_log[1]
        self.assertEqual(rename_argv[1], "chat")
        self.assertEqual(rename_argv[2], "rename")
        self.assertIn("33333333-3333-4333-8333-333333333333", rename_argv)
        self.assertIn("审核 · X 标题", rename_argv)
        self.assertIn("--json", rename_argv)

    def test_wait_timeout_clamped_to_orca_limits(self):
        self.assertEqual(DialogueConfig(wait_timeout=99999).wait_timeout, 600)
        self.assertEqual(DialogueConfig(wait_timeout=1).wait_timeout, 10)
        self.assertEqual(DialogueConfig(wait_timeout=120).wait_timeout, 120)

    def test_preread_agent_unknown_triggers_single_relaunch(self):
        unknown = json.dumps({"ok": False,
                              "error": {"code": "agent_unknown",
                                        "message": "No agent orca_session_id:old on this Orca."}})
        fresh_read = json.dumps({"result": {"entries": [
            {"kind": "message", "role": "assistant", "text": "新回复"}]}})
        launched = json.dumps({"result": {"outcome": {
            "handle": "44444444-4444-4444-8444-444444444444"}}})
        sent = json.dumps({"result": {"requestId": "req-9"}})
        waited = json.dumps({"result": {"status": "done"}})
        ok = json.dumps({"ok": True})

        def runner(argv, timeout=None):
            if argv[1] == "agent" and argv[2] == "read":
                if argv[3] == "orca_session_id:old":
                    return SimpleNamespace(returncode=1, stdout=unknown, stderr="")
                return SimpleNamespace(returncode=0, stdout=fresh_read, stderr="")
            if argv[1] == "agent" and argv[2] == "launch":
                return SimpleNamespace(returncode=0, stdout=launched, stderr="")
            if argv[1] == "chat":
                return SimpleNamespace(returncode=0, stdout=ok, stderr="")
            if argv[1] == "agent" and argv[2] == "send":
                return SimpleNamespace(returncode=0, stdout=sent, stderr="")
            if argv[1] == "agent" and argv[2] == "wait":
                return SimpleNamespace(returncode=0, stdout=waited, stderr="")
            return SimpleNamespace(returncode=0, stdout="{}", stderr="")

        client = OrcaClient(DialogueConfig(orca_bin="/bin/orca", wait_timeout=5), runner=runner)
        launches = []

        def relaunch():
            sid = client.launch_session("path:/repo", "审核 · T")
            launches.append(sid)
            return sid

        result = client.send_and_wait("orca_session_id:old", "hi", relaunch=relaunch)
        self.assertTrue(result["ok"], result.get("error"))
        self.assertEqual(result["session_id"], "orca_session_id:44444444-4444-4444-8444-444444444444")
        self.assertEqual(len(launches), 1)
        self.assertIn("新回复", result["text"])

    def test_wait_timeout_returns_readable_error(self):
        def runner(argv, timeout=None):
            if argv[2] == "read":
                return SimpleNamespace(returncode=0, stdout=json.dumps({"result": {"entries": []}}), stderr="")
            if argv[2] == "send":
                return SimpleNamespace(returncode=0, stdout=json.dumps({"result": {"requestId": "r1"}}), stderr="")
            if argv[2] == "wait":
                return SimpleNamespace(returncode=2, stdout=json.dumps({"result": {"status": "timed_out"}}), stderr="")
            return SimpleNamespace(returncode=0, stdout="{}", stderr="")

        client = OrcaClient(DialogueConfig(orca_bin="/bin/orca", wait_timeout=3), runner=runner)
        result = client.send_and_wait("orca_session_id:abc", "hi")
        self.assertFalse(result["ok"])
        self.assertIn("超时", result["error"])


class InstallerTests(unittest.TestCase):
    def test_build_plist_matches_dialogue_agent(self):
        with tempfile.TemporaryDirectory() as tmp:
            plist = installer.build_plist(python_exe="/usr/bin/python3",
                                          orca_bin="/Applications/Orca.app/Contents/Resources/bin/orca",
                                          log_dir=Path(tmp))
        self.assertEqual(plist["Label"], "top.morefreeze.rss-pal.review-dialogue")
        self.assertEqual(plist["StartInterval"], 30)
        self.assertEqual(plist["ThrottleInterval"], 2)
        self.assertTrue(plist["RunAtLoad"])
        self.assertTrue(plist["WatchPaths"][0].endswith("feishu-dialogue-jobs/pending"))
        self.assertIn("/Applications/Orca.app/Contents/Resources/bin", plist["EnvironmentVariables"]["PATH"])
        self.assertEqual(plist["ProgramArguments"][0], "/usr/bin/python3")
        self.assertIn("review_dialogue.py", plist["ProgramArguments"][1])

    def test_install_writes_plist_and_bootstraps(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            target = tmp_path / "com.test.plist"
            fake_orca = tmp_path / "orca"
            fake_orca.write_text("#!/bin/sh\n")
            with patch.object(installer.subprocess, "run") as run_mock, \
                    patch.object(installer, "default_orca_bin", return_value=str(fake_orca)), \
                    patch.object(installer, "ORCA_DIR", tmp_path / ".orca-workflow"):
                installer.install(target=target)
            self.assertTrue(target.exists())
            self.assertIn("bootstrap", [c.args[0][1] for c in run_mock.call_args_list])
            self.assertTrue((tmp_path / ".orca-workflow/feishu-dialogue-jobs/pending").is_dir())


if __name__ == "__main__":
    unittest.main()
