"""Feishu topics for the growth queue. No public callback endpoint."""
import json
import secrets
import mimetypes
import os
import shlex
import subprocess
import threading
import time
import urllib.error
import urllib.request
import uuid
from datetime import datetime, timedelta
from pathlib import Path

from db_client import SSHConfig, _prepare_private_key, build_ssh_command
from publish_queue import CST, get_queue_item, review_assets, parse_cst_time, review_queue_item, review_digest, QUEUE_FILENAME


def bridge(auth, known=-1):
    cfg = SSHConfig.from_env()
    if not Path(cfg.known_hosts_path).is_file():
        raise RuntimeError("missing SSH known hosts")
    key = _prepare_private_key(cfg.key_path)
    try:
        cmd = build_ssh_command(cfg, key)[:-1]
        cmd.append("cd " + shlex.quote(cfg.remote_dir) + f" && python3 - {known}" + (" --auth" if auth else ""))
        out = subprocess.run(cmd, input=Path(__file__).with_name("review_bridge.py").read_bytes(),
                             capture_output=True, timeout=40, check=True)
        return json.loads(out.stdout.rsplit(b"REVIEW_SYNC ", 1)[1])
    finally:
        os.unlink(key)


class Feishu:
    expires = 0
    known = -1

    def sync(self):
        auth = time.monotonic() >= self.expires
        data = bridge(auth, -1 if auth else self.known)
        self.known = len(data["decisions"])
        if "token" in data:
            self.token, self.chat, self.reviewer = data["token"], data["chat"], data["reviewer"]
            self.expires = time.monotonic() + max(30, data["ttl"] - 300)
        return data["decisions"]

    def request(self, path, body, method="POST", mime="application/json"):
        raw = body if isinstance(body, bytes) else json.dumps(body, ensure_ascii=False).encode()
        req = urllib.request.Request("https://open.feishu.cn/open-apis/im/v1/" + path, raw,
                                     {"Authorization": "Bearer " + self.token, "Content-Type": mime},
                                     method=method)
        try:
            with urllib.request.urlopen(req, timeout=15) as response:
                data = json.load(response)
        except urllib.error.HTTPError as exc:
            data = json.loads(exc.read())
        if data.get("code") != 0:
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

    def result(self, state, status):
        label = "✅ 已通过" if status == "approved" else "❌ 已驳回"
        self.request("messages/" + state["message"] + "/reply",
                     {"msg_type": "text", "content": json.dumps({"text": label + "，审核已完成。"}, ensure_ascii=False),
                      "reply_in_thread": True, "uuid": "done" + state["version"][:28]})

    def card(self, item, state):
        status = item["status"]
        pending = status == "pending_review"
        label = {"approved": "已通过", "rejected": "已驳回", "pending_review": "待审核",
                 "published": "已发布", "deleted": "已删除"}.get(status, status)
        platform = {"x": "X", "jike": "即刻", "wechat": "公众号", "xiaohongshu": "小红书"}.get(item["platform"], item["platform"])
        def plain(text):
            return {"tag": "plain_text", "content": text}
        elements = []
        if pending:
            elements.append({"tag": "markdown", "content": f"<at id={self.reviewer}></at> 请审核这篇稿件"})
        elements.append({"tag": "div", "text": plain("计划发布 · " + item["scheduled_at"] + " 北京时间")})
        body = item["body"]
        if item.get("topics"):
            body += "\n\n" + " ".join("#" + t.lstrip("#") for t in item["topics"])
        for i in range(0, len(body), 1800):
            elements.append({"tag": "div", "text": plain(body[i:i+1800])})
        for key in state["images"]:
            elements.append({"tag": "img", "img_key": key, "alt": plain("稿件配图"), "mode": "fit_horizontal"})
        if pending:
            elements.append({"tag": "action", "actions": [
                {"tag": "button", "type": style, "text": plain(text),
                 "value": {"action": "growth_review", "version": state["version"], "decision": decision,
                           "title": (item.get("title") or platform)[:100]}}
                for decision, text, style in [("approved", "通过", "primary"), ("rejected", "驳回", "danger")]]})
        colors = {"approved": "green", "rejected": "red", "pending_review": "blue"}
        if status in ("approved", "rejected"):
            elements.append({"tag": "div", "text": plain("审核编号 · " + state["version"][:20])})
        card = {"config": {"wide_screen_mode": True, "update_multi": True, "enable_forward": False},
                "header": {"template": colors.get(status, "grey"),
                           "title": plain(f"{platform} · {label}  {item.get('title') or ''}".strip())},
                "elements": elements}
        payload = {"content": json.dumps(card, ensure_ascii=False)}
        if state.get("message"):
            self.request("messages/" + state["message"], payload, "PATCH")
            return state["message"]
        payload.update(receive_id=self.chat, msg_type="interactive", uuid=state["version"][:32])
        return self.request("messages?receive_id_type=chat_id", payload)["message_id"]

    def remind(self, state, hours, scheduled):
        text = f'<at user_id="{self.reviewer}">刘晨星</at> 这篇稿件还未审核，距计划发布（{scheduled}）剩余有效时间不超过 {hours} 小时。'
        self.request("messages/" + state["message"] + "/reply",
                     {"msg_type": "text", "content": json.dumps({"text": text}, ensure_ascii=False),
                      "reply_in_thread": True, "uuid": state["version"][:30] + str(hours)})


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
        self.directory = directory
        self.client = client
        self.path = Path(directory) / "feishu-review-state.json"

    def save(self):
        tmp = self.path.with_suffix(".tmp")
        tmp.write_text(json.dumps(self.state, ensure_ascii=False))
        tmp.replace(self.path)

    def tick(self, now=None):
        decisions = self.client.sync()
        now = now or datetime.now(CST)
        # Read the atomically replaced file strictly, in insertion order. A bad
        # snapshot must never mark every topic deleted or reset the baseline.
        items = json.loads((Path(self.directory) / QUEUE_FILENAME).read_text())["items"]
        ids = {i["id"] for i in items}
        if not self.path.exists():
            pending = [i for i in items if i["status"] == "pending_review"]
            pending.sort(key=lambda i: i["created_at"])
            self.state = {"skip": [i["id"] for i in pending[:-5]], "topics": {}}
            self.save()
        self.state = json.loads(self.path.read_text())
        topics = self.state["topics"]
        tracked = [i["id"] for i in items if i["status"] == "pending_review" or i["id"] in topics
                   and (topics[i["id"]].get("status") != i["status"] or
                        (i["status"] in ("approved", "rejected") and not topics[i["id"]].get("resolved")))]
        for key in tracked + sorted(topics.keys() - ids):
            try:
                if key in self.state["skip"]:
                    continue
                if key not in ids:
                    state = topics[key]
                    if state.get("message") and state.get("status") != "deleted":
                        self.client.card(dict(status="deleted", platform="", scheduled_at="", body="稿件已删除"), state)
                        state["status"] = "deleted"
                        self.save()
                    continue
                self.process(get_queue_item(self.directory, key), topics, decisions, now)
            except Exception as exc:
                report(key, exc)

    def process(self, item, topics, decisions, now):
        key = item["id"]
        state = topics.get(key, {})
        active = 7 <= now.hour < 23
        if item["status"] == "pending_review":
            digest = review_digest(self.directory, item)
            decision = decisions.get(state.get("version"))
            if (decision and state.get("message") == decision["message"] and state.get("digest") == digest
                    and decision["decision"] in ("approved", "rejected")):
                item = review_queue_item(self.directory, key, decision["decision"], "飞书卡片审核",
                                         expected_digest=digest)
        if item["status"] != "pending_review":
            if not state.get("message"):
                return
            status = item["status"]
            if status in ("approved", "rejected"):
                if state.get("resolved") != status:
                    self.client.card(item, state)
                    self.client.result(state, status)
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
            # Keep the same topic on edits, but invalidate old button values.
            state = dict(message=None if state.get("resolved") else state.get("message"), version=secrets.token_hex(32),
                         digest=digest, images=images, status="pending_review", last=hours)
            topics[key] = state
            state["dirty"] = True
            self.save()
        if state.get("dirty") or not state.get("message"):
            state["message"] = self.client.card(item, state)
            state.pop("dirty", None)
            state["last"] = hours
            self.save()
            print("Review card synced", key, flush=True)
        elif scheduled > now and hours and hours < (state.get("last") or 99):
            self.client.remind(state, hours, item["scheduled_at"])
            state["last"] = hours
            self.save()


def report(key, exc):
    print("Review sync failed", key, type(exc).__name__, str(exc) if type(exc) is RuntimeError else "", flush=True)


def start(directory):
    notifier = Notifier(directory, Feishu())

    def run():
        while True:
            try:
                notifier.tick()
            except Exception as exc:
                report("queue", exc)
                time.sleep(5)

    threading.Thread(target=run, name="feishu-review", daemon=True).start()
