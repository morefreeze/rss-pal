"""Install the host-only topic closer for the current macOS GUI login."""
import os
import plistlib
import shutil
import subprocess
import sys
from pathlib import Path

from close_review_topics import ROOT


def install():
    cli = shutil.which("opencli")
    if not cli or not shutil.which("node") or sys.platform != "darwin":
        raise SystemExit("Requires macOS, Node and OpenCLI")
    label = "top.morefreeze.rss-pal.review-closer"
    target = Path.home() / "Library/LaunchAgents" / (label + ".plist")
    domain = f"gui/{os.getuid()}"
    log = str(Path.home() / "Library/Logs" / (label + ".log"))
    script = Path(__file__).resolve().with_name("close_review_topics.py")
    cfg = {
        "Label": label, "ProgramArguments": [sys.executable, str(script)],
        "EnvironmentVariables": {"PATH": f"{Path(cli).parent}:{Path(shutil.which('node')).parent}:/usr/bin:/bin:/usr/sbin:/sbin"},
        "WatchPaths": [str(ROOT / "feishu-review-state.json")],
        "RunAtLoad": True, "StartInterval": 120, "ThrottleInterval": 5,
        "StandardOutPath": log, "StandardErrorPath": log,
    }
    if target.exists():
        old = plistlib.loads(target.read_bytes())
        if old["ProgramArguments"][-1] != str(script):
            raise SystemExit("Existing service belongs to another checkout")
        subprocess.run(["launchctl", "bootout", domain + "/" + label], check=False)
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_bytes(plistlib.dumps(cfg))
    subprocess.run(["launchctl", "bootstrap", domain, str(target)], check=True)


if __name__ == "__main__":
    install()
