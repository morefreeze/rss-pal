"""Run on Tencent over SSH. Only return short-lived credentials on demand."""
import json
import sys
import time
import urllib.request
from pathlib import Path


def snapshot(auth, known=-1):
    inbox = Path("review-inbox")
    if not inbox.is_dir():
        raise RuntimeError("missing review inbox")
    # One SSH session per interval. Return early when an atomic decision file appears.
    deadline = time.monotonic() + 20
    while known >= 0 and len(list(inbox.glob("*.json"))) == known and time.monotonic() < deadline:
        time.sleep(0.2)
    out = {"decisions": {p.stem: json.loads(p.read_text()) for p in inbox.glob("*.json")}}
    if auth:
        env = dict(line.strip().split("=", 1) for line in Path(".env").read_text().splitlines()
                   if line.startswith(("OPS_ALERT_FEISHU_", "REVIEW_")) and "=" in line)
        body = {k: env["OPS_ALERT_FEISHU_" + k.upper()].strip('"') for k in ("app_id", "app_secret")}
        req = urllib.request.Request("https://open.feishu.cn/open-apis/auth/v3/tenant_access_token/internal",
                                     json.dumps(body).encode(), {"Content-Type": "application/json"})
        with urllib.request.urlopen(req, timeout=8) as response:
            data = json.load(response)
        out.update(token=data["tenant_access_token"], ttl=data["expire"],
                   chat=env["REVIEW_CHAT_ID"], reviewer=env["REVIEW_OPEN_ID"])
    return out


if __name__ == "__main__":
    print("REVIEW_SYNC " + json.dumps(snapshot("--auth" in sys.argv, int(sys.argv[1]) if len(sys.argv)>1 else -1)))
