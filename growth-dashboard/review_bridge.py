"""Run on Tencent over SSH. Only return short-lived credentials on demand.

The bridge is piped to ``python3 -`` over SSH so the host always executes the
version shipped with the local checkout. It scans:

* ``review-inbox/*.json``            -> card action decisions, keyed by version
* ``review-inbox/replies/*.json``    -> in-topic reviewer replies

A deterministic fingerprint (``fp:<16hex>`` over the sorted file lists) lets
the dashboard long-poll for changes without re-reading everything every tick.
The second positional argument accepts the legacy numeric decision count, an
empty value, or a new ``fp:<hex>`` fingerprint.
"""
import hashlib
import json
import sys
import time
import urllib.request
from pathlib import Path

POLL_INTERVAL = 0.2
POLL_TIMEOUT = 20.0


def _safe_json(path):
    """Return parsed JSON or None for a single unreadable/bad file."""
    try:
        value = json.loads(path.read_text())
    except (OSError, ValueError):
        return None
    return value


def _list_files(inbox):
    """Return sorted (decision files, reply files)."""
    decision_files = sorted(p for p in inbox.glob("*.json") if p.is_file())
    replies_dir = inbox / "replies"
    if replies_dir.is_dir():
        reply_files = sorted(p for p in replies_dir.glob("*.json") if p.is_file())
    else:
        reply_files = []
    return decision_files, reply_files


def compute_fingerprint(decision_files, reply_files):
    digest = hashlib.sha256()
    digest.update(json.dumps(
        [sorted(p.name for p in decision_files),
         sorted(p.name for p in reply_files)],
        ensure_ascii=False,
    ).encode("utf-8"))
    return "fp:" + digest.hexdigest()[:16]


def _safe_create_time(value):
    try:
        return int(value or 0)
    except (TypeError, ValueError):
        return 0


def load_decisions(decision_files):
    decisions = {}
    for path in decision_files:
        data = _safe_json(path)
        if isinstance(data, dict):
            decisions[path.stem] = data
    return decisions


def load_replies(reply_files):
    replies = []
    for path in reply_files:
        data = _safe_json(path)
        if isinstance(data, dict):
            replies.append(data)
        elif isinstance(data, list):
            replies.extend(item for item in data if isinstance(item, dict))
    replies.sort(key=lambda r: (_safe_create_time(r.get("create_time")),
                                str(r.get("message_id") or r.get("messageId") or "")))
    return replies


def _known_is_current(known, fingerprint, decision_count):
    """Whether the caller's baseline already matches the current inbox."""
    if known is None or known == "":
        return False
    if isinstance(known, str) and known.startswith("fp:"):
        return known == fingerprint
    try:
        return int(known) == decision_count
    except (TypeError, ValueError):
        # Unknown baseline format: never block on it.
        return False


def _fetch_credentials():
    env = dict(line.strip().split("=", 1) for line in Path(".env").read_text().splitlines()
               if line.startswith(("OPS_ALERT_FEISHU_", "REVIEW_")) and "=" in line)
    body = {k: env["OPS_ALERT_FEISHU_" + k.upper()].strip('"') for k in ("app_id", "app_secret")}
    req = urllib.request.Request("https://open.feishu.cn/open-apis/auth/v3/tenant_access_token/internal",
                                 json.dumps(body).encode(), {"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=8) as response:
        data = json.load(response)
    return {"token": data["tenant_access_token"], "ttl": data["expire"],
            "chat": env["REVIEW_CHAT_ID"], "reviewer": env["REVIEW_OPEN_ID"]}


def snapshot(auth, known=None):
    inbox = Path("review-inbox")
    if not inbox.is_dir():
        raise RuntimeError("missing review inbox")

    decision_files, reply_files = _list_files(inbox)
    fingerprint = compute_fingerprint(decision_files, reply_files)

    # Long poll: keep waiting while the caller's baseline is unchanged. Auth
    # calls are short and always return immediately so a fresh token is fetched.
    if not auth and known not in (None, ""):
        deadline = time.monotonic() + POLL_TIMEOUT
        while (_known_is_current(known, fingerprint, len(decision_files))
               and time.monotonic() < deadline):
            time.sleep(POLL_INTERVAL)
            decision_files, reply_files = _list_files(inbox)
            fingerprint = compute_fingerprint(decision_files, reply_files)

    out = {
        "fingerprint": fingerprint,
        "decisions": load_decisions(decision_files),
        "replies": load_replies(reply_files),
    }
    if auth:
        out.update(_fetch_credentials())
    return out


def _parse_argv(argv):
    auth = "--auth" in argv
    positional = [a for a in argv[1:] if not a.startswith("--")]
    known = positional[0] if positional else None
    if known is not None:
        # Preserve the historical numeric-count calling convention internally;
        # anything that is not a fingerprint is passed through untouched.
        known = known.strip()
    return auth, known


if __name__ == "__main__":
    auth, known = _parse_argv(sys.argv)
    print("REVIEW_SYNC " + json.dumps(snapshot(auth, known), ensure_ascii=False))
