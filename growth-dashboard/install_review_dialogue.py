"""Install the host-only Orca dialogue daemon LaunchAgent for the current user.

Mirrors install_review_closer.py but watches the dialogue job queue and runs
review_dialogue.py one-shot (it drains all pending jobs and exits).
"""
import os
import plistlib
import shutil
import subprocess
import sys
from pathlib import Path

from review_dialogue import ORCA_DIR, default_orca_bin, JOB_DIRNAME

LABEL = "top.morefreeze.rss-pal.review-dialogue"


def _path_env(orca_bin: str) -> str:
    orca_dir = str(Path(orca_bin).resolve().parent) if orca_bin else ""
    parts = [orca_dir, "/opt/homebrew/bin", "/usr/local/bin",
             "/usr/bin", "/bin", "/usr/sbin", "/sbin"]
    seen = []
    for part in parts:
        if part and part not in seen:
            seen.append(part)
    return ":".join(seen)


def build_plist(*, python_exe: str | None = None, orca_bin: str | None = None,
                script: Path | None = None, log_dir: Path | None = None) -> dict:
    python_exe = python_exe or sys.executable
    orca_bin = orca_bin or default_orca_bin()
    script = script or Path(__file__).resolve().with_name("review_dialogue.py")
    log_dir = log_dir or (Path.home() / "Library" / "Logs")
    log = str(log_dir / (LABEL + ".log"))
    pending_dir = ORCA_DIR / JOB_DIRNAME / "pending"
    return {
        "Label": LABEL,
        "ProgramArguments": [python_exe, str(script)],
        "EnvironmentVariables": {
            "PATH": _path_env(orca_bin),
            "REVIEW_DIALOGUE_ORCA_BIN": orca_bin,
        },
        "WatchPaths": [str(pending_dir)],
        "RunAtLoad": True,
        "StartInterval": 30,
        "ThrottleInterval": 2,
        "StandardOutPath": log,
        "StandardErrorPath": log,
    }


def install(*, target: Path | None = None, plist: dict | None = None) -> Path:
    if sys.platform != "darwin":
        raise SystemExit("review-dialogue LaunchAgent requires macOS")
    orca_bin = default_orca_bin()
    if not Path(orca_bin).exists() and not shutil.which("orca"):
        raise SystemExit("未找到 Orca CLI（/Applications/Orca.app/Contents/Resources/bin/orca）")

    # The daemon watches this directory; make sure it exists before launch.
    (ORCA_DIR / JOB_DIRNAME / "pending").mkdir(parents=True, exist_ok=True)

    plist = plist or build_plist(orca_bin=orca_bin)
    target = target or (Path.home() / "Library" / "LaunchAgents" / (LABEL + ".plist"))
    domain = f"gui/{os.getuid()}"

    if target.exists():
        old = plistlib.loads(target.read_bytes())
        if old.get("ProgramArguments", [None])[-1] != plist["ProgramArguments"][-1]:
            raise SystemExit("Existing service belongs to another checkout")
        subprocess.run(["launchctl", "bootout", domain + "/" + LABEL], check=False)

    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_bytes(plistlib.dumps(plist))
    subprocess.run(["launchctl", "bootstrap", domain, str(target)], check=True)
    return target


if __name__ == "__main__":
    install()
