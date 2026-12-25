"""Host-side Orca Chat dialogue daemon for Feishu review topics.

Runs on the macOS host (the same machine that owns the Orca GUI login). The
containerised ``review_notify`` writes one job file per bot-addressed reviewer
reply into ``.orca-workflow/feishu-dialogue-jobs/pending/``. This daemon:

1. coalesces burst replies for one topic into a single ordered turn;
2. opens (or reuses) one persistent Orca Chat per Feishu thread;
3. lets the agent answer questions or edit the draft (with a reopen guard for
   rejected / approved-but-unpublished posts);
4. writes an outbox file that ``review_notify.drain_outbox`` posts back to
   Feishu and uses to publish a new revision card.

It is intentionally one-shot per launch: process every pending group and exit.
LaunchAgent's ``WatchPaths`` + ``StartInterval`` drive it. A ``flock`` keeps
concurrent launches single-instance.
"""
from __future__ import annotations

import fcntl
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
import uuid
from contextlib import contextmanager
from datetime import datetime
from pathlib import Path
from typing import Any, Callable

from publish_queue import CST, get_queue_item, review_digest, update_queue_item, format_cst_with_weekday

REPO_ROOT = Path(__file__).resolve().parents[1]
ORCA_DIR = REPO_ROOT / ".orca-workflow"
SESSIONS_FILENAME = "feishu-dialogue-sessions.json"
LOCK_FILENAME = "feishu-dialogue.lock"

JOB_DIRNAME = "feishu-dialogue-jobs"
OUTBOX_DIRNAME = "feishu-dialogue-outbox"
TERMINAL_REOPEN_STATUSES = ("approved", "rejected", "ai_rejected", "failed")
NON_EDITABLE_STATUSES = ("published", "ai_reviewing", "awaiting_qr")

UUID_RE = re.compile(r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}", re.I)
SAFE_NAME_RE = re.compile(r"^[A-Za-z0-9_.-]{1,128}$")


def safe_filename_component(value: Any) -> bool:
    """A single path component derived from an external id."""
    text = str(value or "")
    if ".." in text or "/" in text or "\\" in text:
        return False
    return bool(SAFE_NAME_RE.fullmatch(text))


# ---------------------------------------------------------------------------
# Configuration
# ---------------------------------------------------------------------------
def env_str(name: str, default: str) -> str:
    value = os.environ.get(name)
    return value if value else default


def default_orca_bin() -> str:
    configured = os.environ.get("REVIEW_DIALOGUE_ORCA_BIN", "").strip()
    if configured:
        return configured
    found = shutil.which("orca")
    if found:
        return found
    candidate = "/Applications/Orca.app/Contents/Resources/bin/orca"
    return candidate if Path(candidate).exists() else "orca"


def default_worktree() -> str:
    return "path:" + str(REPO_ROOT)


class DialogueConfig:
    def __init__(self, **overrides: Any) -> None:
        self.orca_bin = overrides.get("orca_bin") or env_str(
            "REVIEW_DIALOGUE_ORCA_BIN", default_orca_bin())
        self.agent = overrides.get("agent") or env_str("REVIEW_DIALOGUE_AGENT", "codex")
        self.model = overrides.get("model") or env_str("REVIEW_DIALOGUE_MODEL", "gpt-6.3-astra")
        self.effort = overrides.get("effort") or env_str("REVIEW_DIALOGUE_EFFORT", "low")
        self.worktree = overrides.get("worktree") or env_str(
            "REVIEW_DIALOGUE_WORKTREE", default_worktree())
        self.debounce_seconds = float(overrides.get("debounce_seconds")
                                      if overrides.get("debounce_seconds") is not None
                                      else env_str("REVIEW_DIALOGUE_DEBOUNCE_SECONDS", "2.0"))
        self.max_debounce_seconds = float(overrides.get("max_debounce_seconds")
                                          if overrides.get("max_debounce_seconds") is not None
                                          else "5.0")
        raw_wait_timeout = int(overrides.get("wait_timeout")
                               if overrides.get("wait_timeout") is not None
                               else env_str("REVIEW_DIALOGUE_WAIT_TIMEOUT", "300"))
        # ``orca agent wait`` accepts at most 600 seconds; keep a sane floor.
        self.wait_timeout = max(10, min(600, raw_wait_timeout))
        self.dashboard_url = overrides.get("dashboard_url") or env_str(
            "REVIEW_DIALOGUE_DASHBOARD_URL", "http://127.0.0.1:9987")
        self.environment = overrides.get("environment") or "local"


# ---------------------------------------------------------------------------
# Orca CLI interaction (thin, mockable)
# ---------------------------------------------------------------------------
class OrcaError(RuntimeError):
    pass


class SessionInvalidError(OrcaError):
    """The chat session is missing / closed / fenced."""


def run_orca(argv: list[str], timeout: int | None = None) -> subprocess.CompletedProcess:
    return subprocess.run(argv, capture_output=True, text=True, timeout=timeout, check=False)


def _loads_json(text: str) -> dict[str, Any]:
    try:
        data = json.loads(text)
    except (ValueError, TypeError) as exc:
        raise OrcaError("orca returned non-JSON output: " + (text or "")[:300]) from exc
    return data if isinstance(data, dict) else {}


def _maybe_json(text: str) -> dict[str, Any]:
    try:
        data = json.loads(text or "")
    except (ValueError, TypeError):
        return {}
    return data if isinstance(data, dict) else {}


def normalize_session_id(value: str | None) -> str | None:
    if not value or not isinstance(value, str):
        return None
    value = value.strip()
    if value.startswith("orca_session_id:"):
        return value
    if UUID_RE.fullmatch(value):
        return "orca_session_id:" + value
    match = UUID_RE.search(value)
    if match:
        return "orca_session_id:" + match.group(0)
    return value


def _walk_find(data: Any, keys: set[str]) -> Any:
    if isinstance(data, dict):
        for key in keys:
            if key in data and isinstance(data[key], str) and data[key]:
                return data[key]
        for value in data.values():
            found = _walk_find(value, keys)
            if found:
                return found
    elif isinstance(data, list):
        for item in data:
            found = _walk_find(item, keys)
            if found:
                return found
    return None


def extract_session_id(data: dict[str, Any]) -> str | None:
    if not isinstance(data, dict):
        return None
    for key in ("orcaSessionId", "orca_session_id", "sessionId", "session_id"):
        direct = data.get(key)
        if isinstance(direct, str) and direct:
            return normalize_session_id(direct)
    result = data.get("result") if isinstance(data.get("result"), dict) else data
    for path in (("launch", "outcome", "handle"), ("outcome", "handle"),
                 ("launch", "handle"), ("handle",)):
        cur: Any = result
        for key in path:
            cur = cur.get(key) if isinstance(cur, dict) else None
            if cur is None:
                break
        if isinstance(cur, str) and cur:
            normalized = normalize_session_id(cur)
            if normalized:
                return normalized
    found = _walk_find(result, {"orcaSessionId", "orca_session_id"})
    if found:
        return normalize_session_id(found)
    handle = _walk_find(result, {"handle"})
    if handle and UUID_RE.search(handle):
        return normalize_session_id(handle)
    return None


def extract_request_id(data: dict[str, Any]) -> str | None:
    if not isinstance(data, dict):
        return None
    for key in ("requestId", "request_id", "requestID"):
        value = data.get(key)
        if isinstance(value, str) and value:
            return value
    result = data.get("result") if isinstance(data.get("result"), dict) else {}
    for key in ("requestId", "request_id"):
        value = result.get(key)
        if isinstance(value, str) and value:
            return value
    return _walk_find(data, {"requestId", "request_id"})


def extract_wait_status(data: dict[str, Any], returncode: int = 0) -> str:
    if isinstance(data, dict):
        for candidate in (data.get("status"),
                          (data.get("result") or {}).get("status") if isinstance(data.get("result"), dict) else None):
            if isinstance(candidate, str) and candidate:
                return candidate.lower()
    return "done" if returncode == 0 else "failed"


def assistant_entries(data: dict[str, Any]) -> list[dict[str, Any]]:
    result = data.get("result") if isinstance(data.get("result"), dict) else data
    entries = result.get("entries") if isinstance(result, dict) else None
    if not isinstance(entries, list):
        return []
    return [e for e in entries if isinstance(e, dict)
            and e.get("kind") == "message" and e.get("role") == "assistant"
            and isinstance(e.get("text"), str)]


def latest_assistant_text(data: dict[str, Any]) -> str:
    entries = assistant_entries(data)
    return entries[-1]["text"] if entries else ""


_SESSION_GONE_RE = re.compile(
    r"(not\s+found|no\s+such|no\s+agent|unknown\s+(?:agent|session)|agent_unknown|"
    r"session\s+(?:is\s+)?(?:closed|gone|missing)|fenced|conversation was replaced|"
    r"does not exist|404)", re.I)


class OrcaClient:
    """Subprocess wrapper around the Orca CLI. ``runner`` is injectable."""

    def __init__(self, config: DialogueConfig | None = None,
                 runner: Callable[..., subprocess.CompletedProcess] | None = None) -> None:
        self.config = config or DialogueConfig()
        self.runner = runner or run_orca

    def _run(self, args: list[str], timeout: int | None = None) -> subprocess.CompletedProcess:
        argv = [self.config.orca_bin] + args
        try:
            return self.runner(argv, timeout)
        except subprocess.TimeoutExpired as exc:
            raise OrcaError("orca command timed out: " + " ".join(args[:2])) from exc

    def _json(self, args: list[str], timeout: int | None = None) -> dict[str, Any]:
        proc = self._run(args + ["--json"], timeout=timeout)
        stdout = getattr(proc, "stdout", "") or ""
        stderr = getattr(proc, "stderr", "") or ""
        data = _maybe_json(stdout)
        returncode = getattr(proc, "returncode", 0)
        # Orca emits structured errors on stdout even with exit code 1, e.g.
        # {"ok":false,"error":{"code":"agent_unknown","message":"No agent ..."}}.
        error = data.get("error") if isinstance(data.get("error"), dict) else {}
        code = str(error.get("code") or data.get("code") or "")
        message = str(error.get("message") or data.get("message") or "")
        combined = " ".join([code, message, stderr, stdout])
        if returncode != 0 or data.get("ok") is False:
            if code == "agent_unknown" or _SESSION_GONE_RE.search(combined):
                raise SessionInvalidError(combined[:500])
            raise OrcaError("orca failed (%s): %s" % (returncode, combined[:500]))
        if not data:
            # Successful exit but unparseable/empty JSON: surface a clear error.
            raise OrcaError("orca returned non-JSON output: " + stdout[:300])
        return data

    def launch_session(self, worktree: str, title: str) -> str:
        data = self._json([
            "agent", "launch", "--environment", self.config.environment,
            "--agent", self.config.agent, "--model", self.config.model,
            "--effort", self.config.effort, "--surface", "chat",
            "--worktree", worktree,
        ], timeout=60)
        session_id = extract_session_id(data)
        if not session_id:
            raise OrcaError("could not extract orca_session_id from launch response")
        bare = session_id.split(":", 1)[1] if session_id.startswith("orca_session_id:") else session_id
        try:
            self._json(["chat", "rename", "--environment", self.config.environment,
                        "--session", bare, "--name", title], timeout=15)
        except OrcaError:
            # Renaming is best-effort; the session is still usable.
            pass
        return session_id

    def read(self, session_id: str, limit: int = 100) -> dict[str, Any]:
        return self._json(["agent", "read", session_id, "--environment", self.config.environment,
                           "--limit", str(limit)], timeout=30)

    def send(self, session_id: str, prompt: str) -> str:
        data = self._json(["agent", "send", session_id, prompt,
                           "--environment", self.config.environment], timeout=30)
        request_id = extract_request_id(data)
        if not request_id:
            raise OrcaError("could not extract requestId from send response")
        return request_id

    def wait(self, request_id: str, timeout: int | None = None) -> str:
        timeout = self.config.wait_timeout if timeout is None else timeout
        proc = self._run(["agent", "wait", request_id, "--environment", self.config.environment,
                          "--timeout", str(timeout), "--json"], timeout=timeout + 30)
        data = _loads_json(getattr(proc, "stdout", "") or "{}")
        return extract_wait_status(data, getattr(proc, "returncode", 0))

    def send_and_wait(self, session_id: str, prompt: str,
                      relaunch: Callable[[], str] | None = None) -> dict[str, Any]:
        """Send one turn and return ``{ok, session_id, text, error}``.

        If the session is gone (detected either on the pre-read or the send)
        and ``relaunch`` is supplied, rebuild once and retry the same prompt
        against the fresh session.
        """
        active_session = session_id
        try:
            before_texts = {e.get("text", "") for e in assistant_entries(self.read(active_session, 100))}
            request_id = self.send(active_session, prompt)
        except SessionInvalidError:
            if relaunch is None:
                return {"ok": False, "session_id": session_id, "text": "",
                        "error": "Orca 会话已失效且无法自动重建。"}
            active_session = relaunch()
            try:
                before_texts = {e.get("text", "") for e in assistant_entries(self.read(active_session, 100))}
            except OrcaError:
                before_texts = set()
            request_id = self.send(active_session, prompt)

        status = self.wait(request_id)
        if status in ("done", "shared"):
            data = self.read(active_session, 30)
            texts = assistant_entries(data)
            new_texts = [e["text"] for e in texts if e.get("text", "") not in before_texts]
            text = (new_texts[-1] if new_texts else (texts[-1]["text"] if texts else ""))
            if text and text.strip():
                return {"ok": True, "session_id": active_session, "text": text.strip(), "error": None}
            return {"ok": False, "session_id": active_session, "text": "",
                    "error": "Orca 本轮没有返回有效回复，请在飞书话题中重试，或直接前往 Orca 对话窗口查看。"}
        if status == "timed_out":
            hint = "Orca 回复超时（%ss），请在飞书话题中稍后重试，或直接前往 Orca 对话窗口查看进度。" % self.config.wait_timeout
        elif status == "fenced":
            hint = "Orca 会话已被重建（fenced），请在飞书话题中重试以开启新会话。"
        else:
            hint = "Orca 本轮执行失败（%s），请在飞书话题中重试，或直接前往 Orca 对话窗口查看。" % status
        try:
            data = self.read(active_session, 30)
            partial = latest_assistant_text(data)
        except OrcaError:
            partial = ""
        return {"ok": False, "session_id": active_session, "text": partial, "error": hint}


# Module-level convenience wrappers (mirror the documented function names).
_default_client: OrcaClient | None = None


def get_default_client() -> OrcaClient:
    global _default_client
    if _default_client is None:
        _default_client = OrcaClient()
    return _default_client


def launch_session(worktree: str | None = None, title: str = "审核对话",
                   client: OrcaClient | None = None) -> str:
    cli = client or get_default_client()
    return cli.launch_session(worktree or cli.config.worktree, title)


def send_and_wait(session_id: str, prompt: str, client: OrcaClient | None = None,
                  relaunch: Callable[[], str] | None = None) -> dict[str, Any]:
    cli = client or get_default_client()
    return cli.send_and_wait(session_id, prompt, relaunch=relaunch)


# ---------------------------------------------------------------------------
# Prompt construction
# ---------------------------------------------------------------------------
ITEM_SNAPSHOT_FIELDS = (
    "id", "platform", "content_type", "status", "scheduled_at", "title", "body",
    "topics", "images", "strategy_note", "human_review", "updated_at",
    "target_url", "target_id", "target_title", "target_context", "target_author",
    "slug", "category", "description", "compliance_warnings",
)


def item_snapshot(item: dict[str, Any]) -> dict[str, Any]:
    return {key: item.get(key) for key in ITEM_SNAPSHOT_FIELDS if key in item}


def _comment_prompt_note(item: dict[str, Any]) -> str:
    """Extra guardrails for comment drafts; empty for normal posts."""
    if str(item.get("content_type") or "").strip().lower() != "comment":
        return ""
    return (
        "\n- 这是对外评论/回复草稿（`content_type=\"comment\"`），任何外部发送都必须先经审核人在卡片上点「通过」。"
        "\n- 只修改 `body`（拟发评论正文）；`target_url`/`target_title`/`target_context` 等原帖事实信息除非审核人明确要求，否则保持不变。"
        "\n- 严禁自行把 `status` 改为 `approved`：评论通过只能由审核人在卡片或网页上点「通过」。"
    )


def _blog_prompt_note(item: dict[str, Any]) -> str:
    if item.get("platform") != "blog":
        return ""
    return (
        "\n- 这是博客 (blog.morefreeze.top) 稿件。只用看板 PATCH 改稿，不直接写队列文件。"
        "可按审核意见修改 `slug`（小写字母/数字/连字符）、`category` 和单行 `description`。"
        "结合 `compliance_warnings` 检查排版及公众号残留。只能由人工审核通过，且绝不提前发布。"
    )


def _queue_path(orca_dir: Path) -> str:
    return str(orca_dir / "publish-queue.json")


def build_first_prompt(item: dict[str, Any], reviewer_text: str, config: DialogueConfig,
                       orca_dir: Path) -> str:
    item_id = item["id"]
    snapshot = json.dumps(item_snapshot(item), ensure_ascii=False, indent=2)
    return f"""你正在飞书审核话题中与审核人（刘晨星）对话，当前稿件 ID 为 `{item_id}`。

【当前稿件 JSON】
```json
{snapshot}
```

【计划发布时间】{format_cst_with_weekday(item.get("scheduled_at"))}（北京时间）

【如何修改稿件】
- 优先调用看板接口：`PATCH {config.dashboard_url}/api/queue/{item_id}`，`Content-Type: application/json`，请求体只包含需要修改的字段。
- 非博客稿件也可以直接更新队列文件：`{_queue_path(orca_dir)}`。
- 如果稿件当前状态是 `approved`、`rejected`、`ai_rejected` 或 `failed`（包括已驳回、或已通过但尚未发布的稿件），修改时务必在请求体中带上 `"reopen": true`，系统会自动把状态转回 `pending_review` 并重新发送审核卡片、停用旧卡片。
- 如需重绘小红书配图，只能写入 `{orca_dir / 'queue-assets' / item_id}` 目录。
- 严禁发布稿件，严禁修改其他稿件或与本任务无关的代码/文件。{_comment_prompt_note(item)}{_blog_prompt_note(item)}

【如何回应审核人】
- 如果对方只是提问、讨论或确认背景：直接用简洁中文回答，**不要修改** `publish-queue.json`。
- 如果对方提出修改意见、重写要求或排期调整：完成修改后，用简洁中文总结你改了哪些点（系统会自动重发新审核卡片并停用话题中的旧卡片）。
- 如果稿件状态已经是 `published`、`ai_reviewing` 或 `awaiting_qr`：不要修改，直接说明当前状态无法修改。

【审核人的第一条消息】
{reviewer_text.strip() or "（无文本内容，可能是表情或提及）"}"""


def build_followup_prompt(item: dict[str, Any], reviewer_text: str, config: DialogueConfig,
                          orca_dir: Path) -> str:
    item_id = item["id"]
    snapshot = json.dumps(item_snapshot(item), ensure_ascii=False, indent=2)
    return f"""这是飞书审核话题中审核人（刘晨星）的后续消息（已合并同一话题短时间内连发的多条消息，按时间顺序排列）：

{reviewer_text.strip()}

【稿件最新快照】
```json
{snapshot}
```

【计划发布时间】{format_cst_with_weekday(item.get("scheduled_at"))}（北京时间）

规则与首轮一致：
- 纯提问/讨论/确认：简洁中文回答，不要改稿。
- 需要修改/重写/调排期：用 `PATCH {config.dashboard_url}/api/queue/{item_id}`（仅非博客稿件也可更新 `{_queue_path(orca_dir)}`）；若稿件处于 `approved`/`rejected`/`ai_rejected`/`failed`，务必带 `"reopen": true`。
- 配图仅可写入 `{orca_dir / 'queue-assets' / item_id}`；严禁发布、严禁动其他稿件或无关代码。{_comment_prompt_note(item)}{_blog_prompt_note(item)}
- 若状态为 `published`/`ai_reviewing`/`awaiting_qr`，不要修改并说明原因。
修改完成后用简洁中文总结改动点。"""


def combine_messages(jobs: list[dict[str, Any]]) -> str:
    texts = []
    for idx, job in enumerate(jobs, start=1):
        text = str(job.get("text") or "").strip()
        if text:
            texts.append(f"{idx}. {text}")
    return "\n".join(texts)


# ---------------------------------------------------------------------------
# Session persistence
# ---------------------------------------------------------------------------
class SessionStore:
    def __init__(self, path: Path) -> None:
        self.path = Path(path)

    def load(self) -> dict[str, Any]:
        if not self.path.exists():
            return {}
        try:
            data = json.loads(self.path.read_text())
        except (OSError, ValueError):
            return {}
        return data if isinstance(data, dict) else {}

    def save(self, data: dict[str, Any]) -> None:
        self.path.parent.mkdir(parents=True, exist_ok=True)
        fd, tmp = tempfile.mkstemp(prefix=".sessions-", suffix=".tmp", dir=str(self.path.parent))
        try:
            with os.fdopen(fd, "w", encoding="utf-8") as handle:
                json.dump(data, handle, ensure_ascii=False, indent=2)
                handle.write("\n")
            os.replace(tmp, self.path)
        except Exception:
            try:
                os.unlink(tmp)
            except OSError:
                pass
            raise

    def get(self, root_id: str) -> dict[str, Any] | None:
        return self.load().get(root_id)

    def upsert(self, root_id: str, record: dict[str, Any]) -> None:
        data = self.load()
        data[root_id] = record
        self.save(data)


# ---------------------------------------------------------------------------
# Daemon
# ---------------------------------------------------------------------------
class DialogueDaemon:
    def __init__(self, orca_dir: Path | str | None = None, client: OrcaClient | None = None,
                 config: DialogueConfig | None = None, *,
                 sessions_path: Path | str | None = None,
                 clock: Callable[[], float] = time.monotonic,
                 sleep: Callable[[float], None] = time.sleep) -> None:
        self.orca_dir = Path(orca_dir) if orca_dir else ORCA_DIR
        self.config = config or DialogueConfig()
        self.client = client or OrcaClient(self.config)
        self.clock = clock
        self.sleep = sleep
        self.jobs_root = self.orca_dir / JOB_DIRNAME
        self.jobs_pending = self.jobs_root / "pending"
        self.jobs_processing = self.jobs_root / "processing"
        self.jobs_done = self.jobs_root / "done"
        self.jobs_failed = self.jobs_root / "failed"
        self.outbox_pending = self.orca_dir / OUTBOX_DIRNAME / "pending"
        self.outbox_done = self.orca_dir / OUTBOX_DIRNAME / "done"
        self.outbox_failed = self.orca_dir / OUTBOX_DIRNAME / "failed"
        self.lock_path = self.orca_dir / LOCK_FILENAME
        self.sessions = SessionStore(Path(sessions_path) if sessions_path
                                     else self.orca_dir / SESSIONS_FILENAME)

    def ensure_dirs(self) -> None:
        for path in (self.jobs_pending, self.jobs_processing, self.jobs_done, self.jobs_failed,
                     self.outbox_pending, self.outbox_done, self.outbox_failed):
            path.mkdir(parents=True, exist_ok=True)

    @contextmanager
    def single_instance(self):
        self.orca_dir.mkdir(parents=True, exist_ok=True)
        handle = open(self.lock_path, "w")
        try:
            try:
                fcntl.flock(handle.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                yield False
                return
            yield True
        finally:
            try:
                fcntl.flock(handle.fileno(), fcntl.LOCK_UN)
            finally:
                handle.close()

    # ------------------------------------------------------------- job I/O
    def _read_job(self, path: Path) -> dict[str, Any] | None:
        try:
            data = json.loads(path.read_text())
        except (OSError, ValueError):
            return None
        return data if isinstance(data, dict) else None

    def _atomic_write_json(self, path: Path, data: dict[str, Any]) -> None:
        path.parent.mkdir(parents=True, exist_ok=True)
        fd, tmp = tempfile.mkstemp(prefix="." + path.name + ".", suffix=".tmp", dir=str(path.parent))
        try:
            os.fchmod(fd, 0o644)
            with os.fdopen(fd, "w", encoding="utf-8") as handle:
                json.dump(data, handle, ensure_ascii=False, indent=2)
                handle.write("\n")
            os.replace(tmp, path)
        except Exception:
            try:
                os.unlink(tmp)
            except OSError:
                pass
            raise

    def _move(self, path: Path, dest_dir: Path) -> Path:
        dest_dir.mkdir(parents=True, exist_ok=True)
        target = dest_dir / path.name
        os.replace(path, target)
        return target

    def _group_pending(self) -> dict[str, list[Path]]:
        groups: dict[str, list[Path]] = {}
        if not self.jobs_pending.is_dir():
            return groups
        for path in sorted(self.jobs_pending.glob("*.json")):
            job = self._read_job(path)
            if job is None:
                continue
            key = str(job.get("root_id") or job.get("item_id") or path.stem)
            groups.setdefault(key, []).append(path)
        return groups

    def _coalesce(self, root_id: str) -> list[Path]:
        """Wait for a quiet debounce window so bursts become one turn."""
        start = self.clock()
        last_change = start
        seen = set(self._group_pending().get(root_id, []))
        while self.clock() - start < self.config.max_debounce_seconds:
            self.sleep(0.2)
            current = set(self._group_pending().get(root_id, []))
            if current != seen:
                seen = current
                last_change = self.clock()
            elif self.clock() - last_change >= self.config.debounce_seconds:
                break
        return sorted(self._group_pending().get(root_id, []))

    # ------------------------------------------------------------- sessions
    def _title_for(self, item: dict[str, Any] | None) -> str:
        if not item:
            return "审核对话"
        platform = {"x": "X", "x_en": "X 英文 (@morefreeze)", "jike": "即刻", "wechat": "公众号",
                    "xiaohongshu": "小红书", "zhihu": "知乎", "juejin": "掘金",
                    "hellogithub": "HelloGitHub", "reddit": "Reddit", "hackernews": "Hacker News",
                    "sspai": "少数派", "v2ex": "V2EX"}.get(item.get("platform"), item.get("platform") or "")
        title = str(item.get("title") or item.get("target_title") or "").strip()[:24]
        prefix = "评论审批 · " if str(item.get("content_type") or "").lower() == "comment" else "审核 · "
        return f"{prefix}{platform} {title}".strip()

    def _resolve_session(self, root_id: str, item: dict[str, Any],
                         jobs: list[dict[str, Any]]) -> tuple[str, bool]:
        record = self.sessions.get(root_id)
        session_id = (record or {}).get("orca_session_id")
        if session_id:
            return session_id, False

        def relaunch() -> str:
            new_id = self.client.launch_session(self.config.worktree, self._title_for(item))
            self._store_session(root_id, new_id, item["id"])
            return new_id

        new_id = relaunch()
        return new_id, True

    def _store_session(self, root_id: str, session_id: str, item_id: str) -> None:
        now = datetime.now(CST).strftime("%Y-%m-%d %H:%M:%S")
        existing = self.sessions.get(root_id) or {}
        record = {
            "orca_session_id": session_id,
            "item_id": item_id,
            "created_at": existing.get("created_at") or now,
            "updated_at": now,
        }
        self.sessions.upsert(root_id, record)

    # ------------------------------------------------------------- one turn
    def _write_outbox(self, *, job_id: str, item_id: str, root_id: str, session_id: str,
                      reply_text: str, revised: bool, error: str | None,
                      extra: dict[str, Any] | None = None) -> Path:
        record = {
            "job_id": job_id,
            "item_id": item_id,
            "root_id": root_id,
            "orca_session_id": session_id,
            "reply_text": reply_text,
            "revised": bool(revised),
            "error": error,
            "created_at": datetime.now(CST).strftime("%Y-%m-%d %H:%M:%S"),
        }
        if extra:
            record.update(extra)
        file_key = job_id if safe_filename_component(job_id) else uuid.uuid4().hex
        path = self.outbox_pending / f"{int(time.time()*1000)}_{file_key}_{uuid.uuid4().hex[:8]}.json"
        self._atomic_write_json(path, record)
        return path

    def _process_group(self, root_id: str, paths: list[Path]) -> None:
        jobs: list[dict[str, Any]] = []
        valid_paths: list[Path] = []
        for path in paths:
            job = self._read_job(path)
            if job is None:
                self._move(path, self.jobs_failed)
                continue
            jobs.append(job)
            valid_paths.append(path)
        if not jobs:
            return

        jobs.sort(key=lambda j: (int(j.get("create_time") or 0) if str(j.get("create_time") or "0").isdigit() else 0,
                                 str(j.get("message_id") or "")))
        item_id = str(jobs[0].get("item_id") or "")
        job_id = str(jobs[0].get("job_id") or jobs[0].get("message_id") or uuid.uuid4().hex)

        # Move to processing before any work so the dashboard race guard sees it.
        for path in valid_paths:
            self._move(path, self.jobs_processing)
        processing_paths = [self.jobs_processing / path.name for path in valid_paths]

        session_id = ""
        try:
            item = get_queue_item(str(self.orca_dir), item_id)
            session_id, is_first = self._resolve_session(root_id, item, jobs)
            self._store_session(root_id, session_id, item_id)

            before = get_queue_item(str(self.orca_dir), item_id)
            before_digest = review_digest(str(self.orca_dir), before)
            before_updated = before.get("updated_at")
            before_status = before.get("status")

            reviewer_text = combine_messages(jobs)
            if is_first:
                prompt = build_first_prompt(item, reviewer_text, self.config, self.orca_dir)
            else:
                prompt = build_followup_prompt(item, reviewer_text, self.config, self.orca_dir)

            def relaunch() -> str:
                new_id = self.client.launch_session(self.config.worktree, self._title_for(item))
                self._store_session(root_id, new_id, item_id)
                return new_id

            result = self.client.send_and_wait(session_id, prompt, relaunch=relaunch)
            session_id = result.get("session_id") or session_id

            after = get_queue_item(str(self.orca_dir), item_id)
            after_digest = review_digest(str(self.orca_dir), after)
            after_updated = after.get("updated_at")
            revised = (after_digest != before_digest) or (after_updated != before_updated)
            reopened = False
            if revised and after.get("status") in TERMINAL_REOPEN_STATUSES:
                # Agent edited a terminal draft but forgot reopen:true.
                update_queue_item(str(self.orca_dir), item_id, {"reopen": True})
                after = get_queue_item(str(self.orca_dir), item_id)
                reopened = True

            if result.get("ok") and str(result.get("text") or "").strip():
                reply_text = result["text"]
                error = None
            else:
                # Prefer any partial agent text, otherwise the readable hint.
                reply_text = str(result.get("text") or "").strip() or result.get("error") \
                    or "Orca 对话未返回有效回复，请在飞书话题中重试。"
                error = result.get("error")
                if not error:
                    error = "empty reply"

            self._write_outbox(
                job_id=job_id, item_id=item_id, root_id=root_id, session_id=session_id,
                reply_text=reply_text, revised=revised, error=error,
                extra={"reopened": reopened, "before_status": before_status,
                       "after_status": after.get("status")},
            )
            for path in processing_paths:
                if path.exists():
                    self._move(path, self.jobs_done)
        except Exception as exc:
            # Never lose the reviewer's thread: write a readable error outbox and
            # park the jobs in failed/ for inspection.
            hint = f"对话守护进程处理失败（{type(exc).__name__}）：{str(exc)[:200]}。请在飞书话题中重试。"
            try:
                self._write_outbox(
                    job_id=job_id, item_id=item_id, root_id=root_id, session_id=session_id,
                    reply_text=hint, revised=False, error=type(exc).__name__ + ": " + str(exc)[:300],
                )
            except Exception:
                pass
            for path in processing_paths:
                try:
                    if path.exists():
                        self._move(path, self.jobs_failed)
                except OSError:
                    pass

    def _quarantine_unreadable_pending(self) -> int:
        """Move corrupt/non-dict pending job files to failed/ so they don't stick."""
        moved = 0
        if not self.jobs_pending.is_dir():
            return 0
        for path in sorted(self.jobs_pending.glob("*.json")):
            if self._read_job(path) is None:
                try:
                    self._move(path, self.jobs_failed)
                    moved += 1
                except OSError:
                    pass
        return moved

    def _recover_processing(self) -> None:
        """Requeue jobs left in processing by a previous killed run.

        The flock guarantees no other daemon is active when this runs, so every
        processing file here is an orphan from a crashed/timed-out invocation.
        """
        if not self.jobs_processing.is_dir():
            return
        for path in self.jobs_processing.glob("*.json"):
            try:
                self._move(path, self.jobs_pending)
            except OSError:
                pass

    # ------------------------------------------------------------- run loop
    def drain(self) -> int:
        """Process every pending group once; return number of groups handled."""
        self.ensure_dirs()
        self._quarantine_unreadable_pending()
        self._recover_processing()
        handled = 0
        for _ in range(1000):  # safety bound; files are drained until empty
            groups = self._group_pending()
            if not groups:
                break
            for root_id in list(groups.keys()):
                paths = self._coalesce(root_id)
                if not paths:
                    continue
                self._process_group(root_id, paths)
                handled += 1
        return handled

    def run_once(self) -> bool:
        """Acquire the lock, drain, release. Returns False if another run holds it."""
        with self.single_instance() as acquired:
            if not acquired:
                return False
            self.drain()
            return True


def main(argv: list[str] | None = None) -> int:
    daemon = DialogueDaemon()
    acquired = daemon.run_once()
    if not acquired:
        print("review-dialogue already running; exiting", flush=True)
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
