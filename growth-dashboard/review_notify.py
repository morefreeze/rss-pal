"""Feishu topics for the growth queue. No public callback endpoint.

Two daemon threads share this module:

* ``feishu-review`` long-polls the SSH bridge for card decisions and topic
  replies, syncs cards/reminders and enqueues reviewer replies.
* ``feishu-review-outbox`` drains the host dialogue daemon's outbox every
  0.5s, posting Orca answers back into the thread and publishing revised
  cards (new thread card + disabled old cards).
"""
import json
import re
import secrets
import mimetypes
import os
import shlex
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.request
import uuid
from datetime import datetime, timedelta
from pathlib import Path

from db_client import SSHConfig, _prepare_private_key, build_ssh_command
from publish_queue import (CST, get_queue_item, review_assets, parse_cst_time, review_queue_item,
                           review_digest, QUEUE_FILENAME, format_cst_with_weekday)


JOBS_DIRNAME = "feishu-dialogue-jobs"
OUTBOX_DIRNAME = "feishu-dialogue-outbox"
JOB_SUBDIRS = ("pending", "processing", "done", "failed")
SEEN_REPLIES_MAX = 500
OUTBOX_MAX_ATTEMPTS = 5
REPLY_MAX_CHARS = 3500
DIALOGUE_JOB_MAX_AGE_SECONDS = 1800
SAFE_NAME_RE = re.compile(r"^[A-Za-z0-9_.-]{1,128}$")


def safe_filename_component(value) -> bool:
    """Validate an external id used to build a single path component."""
    text = str(value or "")
    if ".." in text or "/" in text or "\\" in text:
        return False
    return bool(SAFE_NAME_RE.fullmatch(text))


class _OutboxTopicMissing(Exception):
    """Internal signal: an outbox job references an unknown topic."""

PLATFORM_LABELS = {"x": "X", "x_en": "X 英文 (@morefreeze)", "jike": "即刻", "wechat": "公众号",
                   "xiaohongshu": "小红书", "zhihu": "知乎", "juejin": "掘金",
                   "hellogithub": "HelloGitHub", "reddit": "Reddit", "hackernews": "Hacker News",
                   "sspai": "少数派", "v2ex": "V2EX"}
PLATFORM_LABELS["blog"] = "博客 (blog.morefreeze.top)"

CONTENT_TYPE_LABELS = {"short": "短帖", "long_form": "长文", "comment": "评论"}
STATUS_LABELS = {"approved": "已通过", "rejected": "已驳回", "pending_review": "待审核",
                 "published": "已发布", "deleted": "已删除"}
STATUS_COLORS = {"approved": "green", "rejected": "red", "pending_review": "blue"}


def bridge(auth, known=None):
    cfg = SSHConfig.from_env()
    if not Path(cfg.known_hosts_path).is_file():
        raise RuntimeError("missing SSH known hosts")
    key = _prepare_private_key(cfg.key_path)
    try:
        cmd = build_ssh_command(cfg, key)[:-1]
        argv = ["python3", "-"]
        if known is not None and known != "":
            argv.append(str(known))
        if auth:
            argv.append("--auth")
        remote = "cd " + shlex.quote(cfg.remote_dir) + " && " + " ".join(shlex.quote(a) for a in argv)
        cmd.append(remote)
        out = subprocess.run(cmd, input=Path(__file__).with_name("review_bridge.py").read_bytes(),
                             capture_output=True, timeout=40, check=True)
        return json.loads(out.stdout.rsplit(b"REVIEW_SYNC ", 1)[1])
    finally:
        os.unlink(key)


def platform_name(item):
    return PLATFORM_LABELS.get(item.get("platform"), item.get("platform") or "")


def is_comment(item):
    return str(item.get("content_type") or "").strip().lower() == "comment"


def card_title_prefix(item):
    """Distinct banner so reviewers never mistake a comment for a post."""
    return "[评论审批] " if is_comment(item) else ""


def _md_text(text):
    """Neutralize markdown link syntax so user text cannot break the card."""
    return str(text or "").replace("[", "［").replace("]", "］")


def _safe_md_url(url):
    text = str(url or "").strip()
    if not text or any(ch in text for ch in " ()<>\n\t"):
        return None
    return text


def comment_target_elements(item):
    """Target-post context block rendered above the draft comment body."""
    elements = []
    title = str(item.get("target_title") or item.get("title") or "").strip() or "（未填写原帖标题）"
    author = str(item.get("target_author") or "").strip()
    heading = title + (f" · @{author}" if author else "")
    url = _safe_md_url(item.get("target_url"))
    if url:
        elements.append({"tag": "div", "text": {"tag": "lark_md",
                          "content": f"**目标原帖** [{_md_text(heading)}]({url})"}})
    else:
        elements.append({"tag": "div", "text": {"tag": "lark_md",
                          "content": f"**目标原帖** {_md_text(heading)}"}})
    context = str(item.get("target_context") or "").strip()
    if context:
        for index in range(0, len(context), 1800):
            prefix = "原帖上下文：" if index == 0 else ""
            elements.append({"tag": "div", "text": plain_text(prefix + context[index:index+1800])})
    return elements


def plain_text(text):
    return {"tag": "plain_text", "content": text}


def publish_target_fields(item):
    """(title, url) of the destination an outbound post will land on."""
    title = str(item.get("target_title") or "").strip()
    url = _safe_md_url(item.get("target_url"))
    return title, url


def has_publish_target(item):
    title, url = publish_target_fields(item)
    return bool(title or url)


def publish_target_elements(item):
    """Show the destination for non-comment items too.

    A Reddit long_form draft belongs to a specific subreddit (r/rss, r/selfhosted),
    a Zhihu/Juejin post to a question or column. Reviewers must see that target
    before approving, so it can no longer be rendered only for comments.
    """
    title, url = publish_target_fields(item)
    label = title or (url or "未填写发布目标")
    if url:
        content = f"**发布目标** [{_md_text(label)}]({url})"
    else:
        content = f"**发布目标** {_md_text(label)}"
    elements = [{"tag": "div", "text": {"tag": "lark_md", "content": content}}]
    if title and url:
        elements.append({"tag": "div", "text": plain_text("目标链接 · " + url)})
    author = str(item.get("target_author") or "").strip()
    if author:
        elements.append({"tag": "div", "text": plain_text("目标作者 · " + author)})
    return elements


def _coerce_int(value, default=0):
    try:
        return int(value or 0)
    except (TypeError, ValueError):
        return default


class Feishu:
    """Thin Feishu IM client. Token refresh is guarded by ``_lock``."""

    def __init__(self):
        self._lock = threading.RLock()
        self.token = ""
        self.expires = 0
        self.known = -1
        self.fingerprint = None
        self.chat = None
        self.reviewer = None

    def sync(self):
        with self._lock:
            auth = time.monotonic() >= self.expires
            known = None if auth else self.fingerprint
        data = bridge(auth, known)
        with self._lock:
            self.fingerprint = data.get("fingerprint")
            decisions = data.get("decisions") or {}
            replies = data.get("replies") or []
            if "token" in data:
                self.token, self.chat, self.reviewer = data["token"], data["chat"], data["reviewer"]
                self.expires = time.monotonic() + max(30, data["ttl"] - 300)
        return {"decisions": decisions, "replies": replies,
                "fingerprint": data.get("fingerprint")}

    def ensure_auth(self):
        """Fetch a short-lived token on demand for the outbox thread."""
        with self._lock:
            if self.token and time.monotonic() < self.expires:
                return self.token
        data = bridge(True, None)
        with self._lock:
            if "token" in data:
                self.token, self.chat, self.reviewer = data["token"], data["chat"], data["reviewer"]
                self.expires = time.monotonic() + max(30, data["ttl"] - 300)
            self.fingerprint = data.get("fingerprint", self.fingerprint)
        return self.token

    def _token(self):
        with self._lock:
            return self.token

    def request(self, path, body, method="POST", mime="application/json"):
        raw = body if isinstance(body, bytes) else json.dumps(body, ensure_ascii=False).encode()
        req = urllib.request.Request("https://open.feishu.cn/open-apis/im/v1/" + path, raw,
                                     {"Authorization": "Bearer " + self._token(), "Content-Type": mime},
                                     method=method)
        try:
            with urllib.request.urlopen(req, timeout=15) as response:
                data = json.load(response)
        except urllib.error.HTTPError as exc:
            raw = exc.read()
            try:
                data = json.loads(raw)
            except (ValueError, TypeError):
                raise RuntimeError(f"Feishu HTTP {exc.code}") from None
        if data.get("code") != 0:
            with self._lock:
                self.expires = 0
            raise RuntimeError("Feishu " + str(data.get("code")))
        return data.get("data", {})

    def upload(self, path):
        boundary = uuid.uuid4().hex
        mime = mimetypes.guess_type(path)[0]
        if mime not in ("image/png", "image/jpeg", "image/webp", "image/gif"):
            raise ValueError("unsupported image")
        head = (f'--{boundary}\r\nContent-Disposition: form-data; name="image_type"\r\n\r\nmessage\r\n'
                f'--{boundary}\r\nContent-Disposition: form-data; name="image"; filename="image{path.suffix}"\r\n'
                f'Content-Type: {mime}\r\n\r\n')
        body = head.encode() + path.read_bytes() + f"\r\n--{boundary}--\r\n".encode()
        return self.request("images", body, mime="multipart/form-data; boundary=" + boundary)["image_key"]

    def build_card(self, item, state, *, disabled=False, root_summary=False,
                   include_code=True):
        """Build the interactive card payload (without transport metadata)."""
        status = item["status"]
        platform = platform_name(item)
        prefix = card_title_prefix(item)
        title = item.get("title") or ""
        version = str(state.get("version") or "")
        elements = []

        if disabled:
            card = {
                "config": {"wide_screen_mode": True, "update_multi": True, "enable_forward": False},
                "header": {"template": "grey",
                           "title": plain_text(f"{prefix}{platform} · 已更新（旧版已停用）  {title}".strip())},
                "elements": [{"tag": "div",
                              "text": plain_text("稿件已根据最新讨论修改，请查看话题下方最新审核卡片。")}],
            }
            return card

        if root_summary:
            approved = status == "approved"
            label = STATUS_LABELS.get(status, status)
            color = "green" if approved else "red"
            summary = ("已通过最新修订版，完整内容请查看话题内最新卡片。" if approved
                       else "已驳回最新修订版，完整内容请查看话题内最新卡片。")
            elements.append({"tag": "div", "text": plain_text(summary)})
            elements.append({"tag": "div", "text": plain_text("审核编号 · " + version[:20])})
            return {
                "config": {"wide_screen_mode": True, "update_multi": True, "enable_forward": False},
                "header": {"template": color,
                           "title": plain_text(f"{prefix}{platform} · {label}  {title}".strip())},
                "elements": elements,
            }

        pending = status == "pending_review"
        label = STATUS_LABELS.get(status, status)
        if pending:
            elements.append({"tag": "markdown", "content": f"<at id={self.reviewer}></at> 请审核这篇稿件"})
        elements.append({"tag": "div", "text": plain_text(
            "计划发布 · " + format_cst_with_weekday(item.get("scheduled_at"), with_suffix=True))})
        if is_comment(item):
            elements.extend(comment_target_elements(item))
            elements.append({"tag": "div",
                              "text": plain_text("拟发评论草稿 · 通过后才会对外发送")})
        elif has_publish_target(item):
            # reddit / zhihu / juejin long-form drafts carry target_title + target_url
            elements.extend(publish_target_elements(item))
        if item.get("platform") == "blog":
            for key, label in (("slug", "URL 标识"), ("category", "分类"), ("description", "SEO 摘要")):
                value = item.get(key) or ("projects" if key == "category" else "未填写")
                elements.append({"tag": "div", "text": plain_text(f"{label} · {value}")})
            for warning in item.get("compliance_warnings") or []:
                elements.append({"tag": "div", "text": plain_text(f"博客排版预检 · {warning}")})
        body = item["body"]
        if item.get("topics"):
            body += "\n\n" + " ".join("#" + t.lstrip("#") for t in item["topics"])
        for i in range(0, len(body), 1800):
            elements.append({"tag": "div", "text": plain_text(body[i:i+1800])})
        for key in state.get("images") or []:
            elements.append({"tag": "img", "img_key": key, "alt": plain_text("稿件配图"), "mode": "fit_horizontal"})
        if pending:
            actions = [
                {"tag": "button", "type": style, "text": plain_text(text),
                 "value": {"action": "growth_review", "version": version, "decision": decision,
                           "title": (item.get("title") or platform)[:100]}}
                for decision, text, style in [("approved", "通过", "primary"), ("rejected", "驳回", "danger")]]
            actions.append({"tag": "button", "type": "default", "text": plain_text("网页审批"),
                            "url": f"http://127.0.0.1:9987/review/{item['id']}"})
            elements.append({"tag": "action", "actions": actions})
        if include_code and status in ("approved", "rejected"):
            elements.append({"tag": "div", "text": plain_text("审核编号 · " + version[:20])})
        card = {"config": {"wide_screen_mode": True, "update_multi": True, "enable_forward": False},
                "header": {"template": STATUS_COLORS.get(status, "grey"),
                           "title": plain_text(f"{prefix}{platform} · {label}  {title}".strip())},
                "elements": elements}
        return card

    def card(self, item, state, *, target_message=None, reply_in_thread=False,
             disabled=False, root_summary=False, include_code=True):
        card = self.build_card(item, state, disabled=disabled,
                               root_summary=root_summary, include_code=include_code)
        payload = {"content": json.dumps(card, ensure_ascii=False)}

        if target_message:
            self.request("messages/" + target_message, payload, "PATCH")
            return target_message

        if reply_in_thread:
            root = state.get("message")
            if not root:
                raise RuntimeError("missing root message for thread reply")
            payload.update(msg_type="interactive", reply_in_thread=True,
                           uuid=str(state.get("version") or "")[:32])
            return self.request("messages/" + root + "/reply", payload)["message_id"]

        # Backwards-compatible default: PATCH the known root card, otherwise create.
        if state.get("message"):
            self.request("messages/" + state["message"], payload, "PATCH")
            return state["message"]
        payload.update(receive_id=self.chat, msg_type="interactive",
                       uuid=str(state.get("version") or "")[:32])
        return self.request("messages?receive_id_type=chat_id", payload)["message_id"]

    def reply_text(self, root_message, text, uuid_key):
        text = str(text or "")
        if len(text) > REPLY_MAX_CHARS:
            text = text[:REPLY_MAX_CHARS] + "\n…（内容过长，完整内容请查看 Orca 对话窗口）"
        payload = {"msg_type": "text",
                   "content": json.dumps({"text": text}, ensure_ascii=False),
                   "reply_in_thread": True, "uuid": str(uuid_key)[:50]}
        return self.request("messages/" + root_message + "/reply", payload).get("message_id")

    def result(self, state, status):
        label = "✅ 已通过" if status == "approved" else "❌ 已驳回"
        data = self.request("messages/" + state["message"] + "/reply",
                           {"msg_type": "text", "content": json.dumps({"text": label + "，审核已完成。"}, ensure_ascii=False),
                            "reply_in_thread": True, "uuid": "done" + state["version"][:28]})
        return data.get("message_id")

    def remind(self, state, hours, scheduled):
        when = format_cst_with_weekday(scheduled)
        text = f'<at user_id="{self.reviewer}">刘晨星</at> 这篇稿件还未审核，距计划发布（{when}）剩余有效时间不超过 {hours} 小时。'
        data = self.request("messages/" + state["message"] + "/reply",
                            {"msg_type": "text", "content": json.dumps({"text": text}, ensure_ascii=False),
                             "reply_in_thread": True, "uuid": state["version"][:30] + str(hours)})
        return data.get("message_id")


def remaining(now, scheduled):
    """Difference of two positions on a 16-hour workday clock."""
    def position(dt):
        local = dt.astimezone(CST)
        elapsed = local - local.replace(hour=7, minute=0, second=0, microsecond=0)
        return local.toordinal() * 57600 + min(57600, max(0, elapsed.total_seconds()))
    return position(scheduled) - position(now)


def threshold(seconds):
    return next((h for h in (1, 3, 12) if seconds <= h * 3600), None)


class Notifier:
    def __init__(self, directory, client):
        self.directory = Path(directory)
        self.client = client
        self.path = self.directory / "feishu-review-state.json"
        self._lock = threading.RLock()
        self.state = {"skip": [], "topics": {}, "seen_replies": {}}
        self.jobs_dir = self.directory / JOBS_DIRNAME
        self.outbox_dir = self.directory / OUTBOX_DIRNAME
        self.job_dirs = {name: self.jobs_dir / name for name in JOB_SUBDIRS}
        self.outbox_dirs = {name: self.outbox_dir / name for name in JOB_SUBDIRS}

    # ------------------------------------------------------------------ setup
    def ensure_dirs(self):
        for path in list(self.job_dirs.values()) + list(self.outbox_dirs.values()):
            path.mkdir(parents=True, exist_ok=True)

    def save(self):
        with self._lock:
            tmp = self.path.with_suffix(".tmp")
            tmp.write_text(json.dumps(self.state, ensure_ascii=False))
            tmp.replace(self.path)

    def _atomic_write(self, path, data):
        path.parent.mkdir(parents=True, exist_ok=True)
        fd, tmp_name = tempfile.mkstemp(prefix="." + path.name + ".", suffix=".tmp", dir=str(path.parent))
        try:
            # The queue/outbox directories are shared between the container and
            # the macOS host, so publish with readable default permissions.
            os.fchmod(fd, 0o644)
            with os.fdopen(fd, "w", encoding="utf-8") as handle:
                json.dump(data, handle, ensure_ascii=False, indent=2)
                handle.write("\n")
            os.replace(tmp_name, path)
        except Exception:
            try:
                os.unlink(tmp_name)
            except OSError:
                pass
            raise

    @staticmethod
    def _move_file(path, dest_dir):
        dest_dir.mkdir(parents=True, exist_ok=True)
        os.replace(path, dest_dir / path.name)

    # ------------------------------------------------------------- state I/O
    def _default_state(self):
        return {"skip": [], "topics": {}, "seen_replies": {}}

    def _migrate_topic(self, topic):
        if not isinstance(topic, dict):
            return topic
        if not topic.get("active_message"):
            topic["active_message"] = topic.get("message")
        if "card_history" not in topic:
            if topic.get("message"):
                topic["card_history"] = [{
                    "message": topic["message"],
                    "version": topic.get("version", ""),
                    "disabled": False,
                }]
            else:
                topic["card_history"] = []
        if "bot_messages" not in topic:
            topic["bot_messages"] = [topic["message"]] if topic.get("message") else []
        return topic

    def load_state(self):
        with self._lock:
            if self.path.exists():
                try:
                    state = json.loads(self.path.read_text())
                except (OSError, ValueError):
                    state = self._default_state()
            else:
                state = self._default_state()
            if not isinstance(state, dict):
                state = self._default_state()
            state.setdefault("skip", [])
            state.setdefault("topics", {})
            state.setdefault("seen_replies", {})
            if not isinstance(state["topics"], dict):
                state["topics"] = {}
            if not isinstance(state["seen_replies"], dict):
                state["seen_replies"] = {}
            for topic in state["topics"].values():
                self._migrate_topic(topic)
            self.state = state
            return state

    def _trim_seen_replies_locked(self):
        seen = self.state.get("seen_replies") or {}
        if len(seen) > SEEN_REPLIES_MAX:
            self.state["seen_replies"] = dict(list(seen.items())[-SEEN_REPLIES_MAX:])

    # ------------------------------------------------------- dialogue queues
    def _read_json_file(self, path):
        try:
            data = json.loads(path.read_text())
            return data if isinstance(data, dict) else None
        except (OSError, ValueError):
            return None

    def _active_dialogue_ids_locked(self, max_age=DIALOGUE_JOB_MAX_AGE_SECONDS):
        """Item ids with an unfinished host job or a pending outbox result.

        Job files older than ``max_age`` are treated as stale and no longer
        freeze regular card sync (a crashed daemon may leave them behind).
        """
        now = time.time()
        active = set()
        for sub in ("pending", "processing"):
            directory = self.job_dirs[sub]
            if directory.is_dir():
                for path in directory.glob("*.json"):
                    try:
                        age = now - path.stat().st_mtime
                    except OSError:
                        age = 0
                    if age > max_age:
                        continue
                    data = self._read_json_file(path)
                    if data and data.get("item_id"):
                        active.add(str(data["item_id"]))
        pending_outbox = self.outbox_dirs["pending"]
        if pending_outbox.is_dir():
            for path in pending_outbox.glob("*.json"):
                data = self._read_json_file(path)
                if data and data.get("item_id"):
                    active.add(str(data["item_id"]))
        return active

    def _ingest_replies_locked(self, replies):
        topics = self.state["topics"]
        seen = self.state.setdefault("seen_replies", {})
        enqueued = 0
        for reply in replies or []:
            if not isinstance(reply, dict):
                continue
            message_id = str(reply.get("message_id") or reply.get("messageId") or "")
            if not message_id or message_id in seen:
                continue
            # External ids become filename components; reject path traps.
            if not safe_filename_component(message_id):
                seen[message_id] = True
                continue
            root_id = str(reply.get("root_id") or reply.get("rootId")
                          or reply.get("thread_id") or "")
            item_id = None
            for candidate_id, topic in topics.items():
                if root_id and topic.get("message") == root_id:
                    item_id = candidate_id
                    break
            # Mark every examined reply seen so a bad/irrelevant one is not
            # rescanned forever; only bot-addressed replies create jobs.
            seen[message_id] = _coerce_int(reply.get("create_time")) or True
            if item_id is None:
                continue
            topic = self._migrate_topic(topics[item_id])
            bot_messages = set(topic.get("bot_messages") or [])
            if topic.get("message"):
                bot_messages.add(topic["message"])
            parent_id = str(reply.get("parent_id") or reply.get("parentId") or "")
            mentioned = reply.get("mentioned_bot") is True or reply.get("mentionedBot") is True
            if not mentioned:
                raw_mentioned = reply.get("mentioned_bot")
                if isinstance(raw_mentioned, str):
                    mentioned = raw_mentioned.strip().lower() in ("true", "1", "yes")
                elif raw_mentioned is not None:
                    mentioned = bool(raw_mentioned)
            is_bot_thread = bool(parent_id) and parent_id in bot_messages
            if not (mentioned or is_bot_thread):
                continue
            create_time = _coerce_int(reply.get("create_time"))
            text = str(reply.get("text") or reply.get("content") or reply.get("body") or "")
            job_id = f"{create_time}_{message_id}"
            job = {
                "job_id": job_id,
                "item_id": item_id,
                "root_id": root_id or topic.get("message"),
                "message_id": message_id,
                "parent_id": parent_id,
                "text": text,
                "create_time": create_time,
                "received_at": datetime.now(CST).strftime("%Y-%m-%d %H:%M:%S"),
            }
            target = self.job_dirs["pending"] / f"{job_id}.json"
            try:
                self._atomic_write(target, job)
            except OSError as exc:
                report(item_id, exc)
                continue
            enqueued += 1
        self._trim_seen_replies_locked()
        if enqueued or replies:
            self.save()
        return enqueued

    def reconcile_disabled(self):
        """Retry PATCHing old cards whose disable did not persist."""
        state = self.load_state()
        active_ids = self._active_dialogue_ids_locked()
        self._reconcile_disabled_locked(state, active_ids)

    def _reconcile_disabled_locked(self, state, active_ids=None):
        topics = state.get("topics") or {}
        if not topics:
            return
        if active_ids is None:
            active_ids = self._active_dialogue_ids_locked()
        items = {}
        try:
            queue_items = json.loads((self.directory / QUEUE_FILENAME).read_text())["items"]
            items = {i["id"]: i for i in queue_items if isinstance(i, dict)}
        except (OSError, ValueError, KeyError):
            items = {}
        for item_id, topic in list(topics.items()):
            if item_id in active_ids:
                continue
            active = topic.get("active_message") or topic.get("message")
            item = items.get(item_id) or {"status": "pending_review", "platform": "",
                                          "title": "", "body": "", "scheduled_at": ""}
            for entry in topic.get("card_history") or []:
                message = entry.get("message")
                if not message or entry.get("disabled") or message == active:
                    continue
                try:
                    self.client.card(item, topic, target_message=message, disabled=True)
                    entry["disabled"] = True
                    self.save()
                except Exception as exc:
                    report(item_id, exc)

    # ------------------------------------------------------- revised cards
    def publish_revised_card(self, item, state, now=None, stable_key=None):
        """Send a new active card in-thread, then disable every old card.

        ``stable_key`` (the outbox job id) makes a retried send reuse the same
        version/uuid so Feishu's uuid idempotency prevents duplicate orphan
        cards after a timeout.
        """
        with self._lock:
            pending = state.get("pending_revision")
            if not isinstance(pending, dict):
                pending = None
            if stable_key and pending and pending.get("key") == stable_key \
                    and pending.get("version"):
                new_version = str(pending["version"])
            else:
                new_version = secrets.token_hex(32)
                if stable_key:
                    # Persist before the network send so a retry after a timeout
                    # reuses the identical uuid.
                    state["pending_revision"] = {
                        "key": stable_key, "version": new_version,
                        "created_at": datetime.now(CST).strftime("%Y-%m-%d %H:%M:%S"),
                    }
                    self.save()
            images = [str(self.client.upload(path))
                      for path in review_assets(self.directory, item)]
            digest = review_digest(self.directory, get_queue_item(self.directory, item["id"]))

            # Switch the version before sending so a millisecond-window click on
            # an old card is rejected by the version check.
            state["version"] = new_version
            state["digest"] = digest
            state["images"] = images
            state["status"] = "pending_review"
            state["resolved"] = None

            old_entries = [dict(e) for e in (state.get("card_history") or [])]
            new_msg_id = self.client.card(item, state, reply_in_thread=True)
            if not new_msg_id:
                raise RuntimeError("missing new card message id")
            if not isinstance(new_msg_id, str):
                new_msg_id = str(new_msg_id)

            state["active_message"] = new_msg_id
            history = state.setdefault("card_history", [])
            history.append({"message": new_msg_id, "version": new_version, "disabled": False})
            bot_messages = state.setdefault("bot_messages", [])
            if new_msg_id not in bot_messages:
                bot_messages.append(new_msg_id)
            # Card accepted: the revision is no longer pending, so a later job
            # starts a fresh version.
            state.pop("pending_revision", None)
            self.save()

            # Disable all previous cards. Failures are logged and retried by
            # reconcile_disabled(); they never block the new card.
            for entry in old_entries:
                message = entry.get("message")
                if not message or entry.get("disabled"):
                    continue
                try:
                    self.client.card(item, state, target_message=message, disabled=True)
                    for live in history:
                        if live.get("message") == message:
                            live["disabled"] = True
                    self.save()
                except Exception as exc:
                    report(item["id"], exc)
        return new_msg_id

    # ------------------------------------------------------------- outbox
    def drain_outbox(self):
        self.ensure_dirs()
        self.load_state()
        pending_dir = self.outbox_dirs["pending"]
        if not pending_dir.is_dir():
            return 0
        drained = 0
        for path in sorted(pending_dir.glob("*.json")):
            job = self._read_json_file(path)
            if job is None:
                self._move_file(path, self.outbox_dirs["failed"])
                continue
            item_id = job.get("item_id")
            job_id = str(job.get("job_id") or path.stem)
            try:
                self.client.ensure_auth()
                with self._lock:
                    state = self.load_state()
                    topic = state["topics"].get(item_id) if item_id else None
                    if topic is None:
                        raise _OutboxTopicMissing
                    root_id = job.get("root_id") or topic.get("message")
                    reply_text = job.get("reply_text") or ""

                    if reply_text and not job.get("reply_message_id"):
                        mid = self.client.reply_text(root_id, reply_text,
                                                     uuid_key="dlg" + job_id[:40])
                        if isinstance(mid, str) and mid:
                            job["reply_message_id"] = mid
                            topic.setdefault("bot_messages", [])
                            if mid not in topic["bot_messages"]:
                                topic["bot_messages"].append(mid)
                            self.save()
                            self._atomic_write(path, job)

                    if job.get("revised"):
                        item = get_queue_item(self.directory, item_id)
                        if item["status"] not in ("pending_review", "approved", "rejected",
                                                  "ai_rejected", "failed"):
                            raise RuntimeError("item status not revisable: " + item["status"])
                        if item["status"] != "pending_review":
                            # The host daemon normally reopens before writing the
                            # outbox; guard here as well for direct/manual files.
                            from publish_queue import update_queue_item
                            item = update_queue_item(self.directory, item_id, {"reopen": True})
                        self.publish_revised_card(item, topic, datetime.now(CST),
                                                  stable_key=job_id)

                self._move_file(path, self.outbox_dirs["done"])
                drained += 1
            except _OutboxTopicMissing:
                self._move_file(path, self.outbox_dirs["failed"])
            except Exception as exc:
                attempts = _coerce_int(job.get("attempts")) + 1
                job["attempts"] = attempts
                job["last_error"] = type(exc).__name__ + ": " + str(exc)[:300]
                try:
                    self._atomic_write(path, job)
                except OSError:
                    pass
                if attempts >= OUTBOX_MAX_ATTEMPTS:
                    try:
                        self._move_file(path, self.outbox_dirs["failed"])
                    except OSError:
                        pass
                report("outbox:" + str(item_id), exc)
        return drained

    # ---------------------------------------------------------------- tick
    def tick(self, now=None):
        synced = self.client.sync()
        if isinstance(synced, dict) and "decisions" in synced:
            decisions = synced.get("decisions") or {}
            replies = synced.get("replies") or []
        else:
            # Backwards compatibility: FakeClient.sync() returns the decisions dict.
            decisions = synced if isinstance(synced, dict) else {}
            replies = []
        now = now or datetime.now(CST)

        items = json.loads((Path(self.directory) / QUEUE_FILENAME).read_text())["items"]
        ids = {i["id"] for i in items}

        # Keep one canonical state object for the whole pass so save() never
        # writes a detached/reloaded dict. The lock also serializes against the
        # outbox thread.
        with self._lock:
            if not self.path.exists():
                pending = [i for i in items if i["status"] == "pending_review"]
                pending.sort(key=lambda i: i["created_at"])
                self.state = {"skip": [i["id"] for i in pending[:-5]], "topics": {},
                              "seen_replies": {}}
                self.save()
            state = self.load_state()
            self.ensure_dirs()
            self._ingest_replies_locked(replies)
            active_ids = self._active_dialogue_ids_locked()
            topics = state["topics"]
            self._reconcile_disabled_locked(state, active_ids)

            tracked = [i["id"] for i in items if i["status"] == "pending_review" or i["id"] in topics
                       and (topics[i["id"]].get("status") != i["status"] or
                            (i["status"] in ("approved", "rejected") and not topics[i["id"]].get("resolved")))]

            for key in tracked + sorted(topics.keys() - ids):
                try:
                    if key in self.state["skip"]:
                        continue
                    if key in active_ids:
                        # A host dialogue turn is editing this draft; never PATCH
                        # cards out from under it. The outbox publish owns the card.
                        continue
                    if key not in ids:
                        topic = topics[key]
                        if topic.get("message") and topic.get("status") != "deleted":
                            self.client.card(dict(status="deleted", platform="", scheduled_at="", body="稿件已删除"), topic)
                            topic["status"] = "deleted"
                            self.save()
                        continue
                    self.process(get_queue_item(self.directory, key), topics, decisions, now)
                except Exception as exc:
                    report(key, exc)

    def process(self, item, topics, decisions, now):
        key = item["id"]
        with self._lock:
            state = self._migrate_topic(topics.get(key, {}))
            topics[key] = state
            active = 7 <= now.hour < 23
            if item["status"] == "pending_review":
                digest = review_digest(self.directory, item)
                decision = decisions.get(state.get("version"))
                active_message = state.get("active_message") or state.get("message")
                if (decision and active_message == decision["message"] and state.get("digest") == digest
                        and decision["decision"] in ("approved", "rejected")):
                    item = review_queue_item(self.directory, key, decision["decision"], "飞书卡片审核",
                                             expected_digest=digest)
            if item["status"] != "pending_review":
                if not state.get("message"):
                    return
                status = item["status"]
                if status in ("approved", "rejected"):
                    if state.get("resolved") != status:
                        active_message = state.get("active_message") or state.get("message")
                        root_message = state.get("message")
                        multi_version = bool(active_message and root_message
                                             and active_message != root_message)
                        # Full terminal card on the latest active card. In a
                        # multi-version topic the code lives only on the root
                        # summary so close_review_topics sees exactly one match.
                        self.client.card(item, state, target_message=active_message,
                                         include_code=not multi_version)
                        # Sync the root card to a terminal summary so the host
                        # topic closer still matches title + 审核编号.
                        if multi_version:
                            self.client.card(item, state, target_message=root_message, root_summary=True)
                        mid = self.client.result(state, status)
                        if isinstance(mid, str) and mid and mid not in state.setdefault("bot_messages", []):
                            state["bot_messages"].append(mid)
                        state["resolved"] = status
                elif not state.get("resolved"):
                    self.client.card(item, state)
                state["status"] = status
                self.save()
                return
            if not active:
                return
            scheduled = parse_cst_time(item["scheduled_at"])
            hours = threshold(remaining(now, scheduled))
            if state.get("digest") != digest or state.get("status") != "pending_review":
                images = [self.client.upload(path) for path in review_assets(self.directory, item)]
                if review_digest(self.directory, get_queue_item(self.directory, key)) != digest:
                    return
                # Legacy in-place edit path (dashboard / direct queue edits).
                # Rebuild the lineage as a single current card; dialogue-driven
                # revisions go through publish_revised_card instead.
                reopened_after_terminal = bool(state.get("resolved"))
                new_state = dict(message=None if reopened_after_terminal else state.get("message"),
                                 version=secrets.token_hex(32),
                                 digest=digest, images=images, status="pending_review", last=hours)
                if reopened_after_terminal:
                    new_state["active_message"] = None
                    new_state["card_history"] = []
                    new_state["bot_messages"] = []
                else:
                    new_state["active_message"] = new_state["message"]
                    new_state["card_history"] = [{
                        "message": new_state["message"],
                        "version": new_state["version"],
                        "disabled": False,
                    }] if new_state["message"] else []
                    new_state["bot_messages"] = list(state.get("bot_messages") or [])
                new_state["dirty"] = True
                topics[key] = new_state
                state = new_state
                self.save()
            if state.get("dirty") or not state.get("message"):
                message_id = self.client.card(item, state)
                if not state.get("message"):
                    state["message"] = message_id
                state["active_message"] = state["message"]
                history = state.setdefault("card_history", [])
                if not any(e.get("message") == state["message"] for e in history):
                    history.append({"message": state["message"], "version": state["version"], "disabled": False})
                bots = state.setdefault("bot_messages", [])
                if state["message"] and state["message"] not in bots:
                    bots.append(state["message"])
                state.pop("dirty", None)
                state["last"] = hours
                self.save()
                print("Review card synced", key, flush=True)
            elif scheduled > now and hours and hours < (state.get("last") or 99):
                remind_mid = self.client.remind(state, hours, item["scheduled_at"])
                if isinstance(remind_mid, str) and remind_mid \
                        and remind_mid not in state.setdefault("bot_messages", []):
                    state["bot_messages"].append(remind_mid)
                state["last"] = hours
                self.save()


def report(key, exc):
    print("Review sync failed", key, type(exc).__name__, str(exc) if type(exc) is RuntimeError else "", flush=True)


def start(directory):
    notifier = Notifier(directory, Feishu())
    notifier.ensure_dirs()

    def run_review():
        while True:
            try:
                notifier.tick()
            except Exception as exc:
                report("queue", exc)
                time.sleep(5)

    def run_outbox():
        while True:
            try:
                notifier.drain_outbox()
            except Exception as exc:
                report("outbox", exc)
            time.sleep(0.5)

    threading.Thread(target=run_review, name="feishu-review", daemon=True).start()
    threading.Thread(target=run_outbox, name="feishu-review-outbox", daemon=True).start()
