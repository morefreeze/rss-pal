"""Parser for Orca growth ops markdown log, channel snapshot JSON, and SOP cooldowns."""

from __future__ import annotations

import json
import os
import re
from datetime import datetime, timedelta, timezone
from typing import Any

CST = timezone(timedelta(hours=8))

ORCA_SLOTS = [(1, 30), (10, 30), (13, 30), (16, 30), (19, 30), (22, 30)]
XHS_GOLDEN_SLOTS = [(10, 30), (19, 30)]
JIKE_ALLOWED_SLOTS = [(10, 30), (13, 30), (16, 30), (19, 30), (22, 30)]


def _parse_cst_datetime(value: str | None, default_year: int | None = None) -> datetime | None:
    if not value:
        return None
    text = value.strip()
    if not text:
        return None
    for fmt in (
        "%Y-%m-%d %H:%M:%S",
        "%Y-%m-%d %H:%M",
        "%Y/%m/%d %H:%M:%S",
        "%Y/%m/%d %H:%M",
        "%Y年%m月%d日 %H:%M",
    ):
        try:
            return datetime.strptime(text, fmt).replace(tzinfo=CST)
        except ValueError:
            pass
    try:
        dt = datetime.fromisoformat(text.replace("Z", "+00:00"))
        return dt.astimezone(CST) if dt.tzinfo else dt.replace(tzinfo=CST)
    except ValueError:
        pass
    m = re.match(r"^(\d{2})-(\d{2})\s+(\d{2}):(\d{2})$", text)
    if m:
        year = default_year or datetime.now(CST).year
        month, day, hour, minute = map(int, m.groups())
        return datetime(year, month, day, hour, minute, tzinfo=CST)
    return None


def _strip_md(text: str) -> str:
    text = re.sub(r"`([^`]+)`", r"\1", text)
    text = re.sub(r"\*\*([^*]+)\*\*", r"\1", text)
    return text.strip()


def _detect_platform_key(platform_text: str) -> str:
    lower = platform_text.lower()
    if "小红书" in platform_text or "xhs" in lower:
        return "xiaohongshu"
    if "博客" in platform_text or "blog" in lower:
        return "blog"
    if "微信" in platform_text or "公众号" in platform_text or "wechat" in lower:
        return "wechat"
    if "即刻" in platform_text or "jike" in lower:
        return "jike"
    if "github" in lower or "阮一峰" in platform_text:
        return "github"
    if "巡检" in platform_text:
        return "patrol"
    if lower.startswith("x ") or lower == "x" or "twitter" in lower or "x（" in lower or "x(" in lower:
        return "x"
    return "other"


def _classify_status(status_text: str) -> str:
    if "❌" in status_text or "未通过" in status_text or "限流" in status_text or "违规" in status_text:
        return "blocked"
    if "⚠" in status_text or "审核中" in status_text or "待" in status_text:
        return "warning"
    if "✅" in status_text or "已发布" in status_text or "已上线" in status_text or "已发送" in status_text or "OPEN" in status_text or "已生效" in status_text or "完成" in status_text:
        return "ok"
    return "neutral"


def _extract_first_url(text: str) -> str | None:
    m = re.search(r"https?://[^\s`|)]+", text)
    return m.group(0) if m else None


def parse_growth_log(md_text: str, now_cst: datetime | None = None) -> dict[str, Any]:
    """Parse growth-ops-log.md for goal metadata, log snapshots, and action timeline."""
    now = now_cst or datetime.now(CST)
    baseline_users = 12
    target_users = 112
    goal_net_new = 100
    log_year = now.year

    m_goal = re.search(
        r"(\d{4})-\d{2}-\d{2}\s*基线\s*`?total_users\s*=\s*(\d+)`?.*?目标\s*`?(\d+)`?",
        md_text,
    )
    if m_goal:
        log_year = int(m_goal.group(1))
        baseline_users = int(m_goal.group(2))
        target_users = int(m_goal.group(3))
        goal_net_new = max(1, target_users - baseline_users)

    m_updated = re.search(r"##\s*1\.\s*实时漏斗追踪（([^）]+)）", md_text)
    log_updated_label = m_updated.group(1).strip() if m_updated else None

    actions: list[dict[str, Any]] = []
    in_actions_section = False
    for raw_line in md_text.splitlines():
        line = raw_line.strip()
        if line.startswith("## 2."):
            in_actions_section = True
            continue
        if in_actions_section and line.startswith("## "):
            break
        if not in_actions_section or not line.startswith("|"):
            continue
        cells = [c.strip() for c in line.strip("|").split("|")]
        if len(cells) < 6:
            continue
        if cells[0] == "时间" or set(cells[0]) <= {"-", ":"}:
            continue

        time_raw = _strip_md(cells[0])
        platform_raw = _strip_md(cells[1])
        title_raw = _strip_md(cells[2])
        link_raw = _strip_md(cells[3])
        status_raw = _strip_md(cells[4])
        notes_raw = _strip_md(cells[5])

        dt = _parse_cst_datetime(time_raw, default_year=log_year)
        platform_key = _detect_platform_key(platform_raw)
        is_x_reply = platform_key == "x" and any(
            kw in (platform_raw + title_raw)
            for kw in ("破冰", "回复", "互动", "热帖", "评论")
        )
        # Count how many replies were batched in a single row (#1/#2 or multiple @handles)
        reply_batch_count = 0
        if is_x_reply:
            handles = re.findall(r"@[A-Za-z0-9_]+", title_raw)
            if handles:
                reply_batch_count = len(handles)
            elif "#1/#2" in platform_raw or "2 回复" in platform_raw:
                reply_batch_count = 2
            else:
                reply_batch_count = 1

        actions.append(
            {
                "time": time_raw,
                "timestamp_iso": dt.isoformat() if dt else None,
                "platform": platform_raw,
                "platform_key": platform_key,
                "title": title_raw,
                "link_text": link_raw,
                "url": _extract_first_url(cells[3]),
                "status": status_raw,
                "status_level": _classify_status(status_raw),
                "notes": notes_raw,
                "is_x_reply": is_x_reply,
                "reply_batch_count": reply_batch_count,
            }
        )

    actions_desc = list(reversed(actions))
    return {
        "goal": {
            "baseline_users": baseline_users,
            "target_users": target_users,
            "goal_net_new": goal_net_new,
        },
        "log_updated_label": log_updated_label,
        "actions": actions_desc,
    }


def next_slot_at_or_after(dt: datetime, slots: list[tuple[int, int]]) -> datetime:
    """Return the earliest scheduled slot >= dt in CST."""
    base = dt.astimezone(CST)
    for day_offset in range(0, 5):
        day = (base + timedelta(days=day_offset)).date()
        for hour, minute in sorted(slots):
            cand = datetime(day.year, day.month, day.day, hour, minute, tzinfo=CST)
            if cand >= base:
                return cand
    return base


def compute_cooldowns(
    now_cst: datetime,
    last_x_reply: datetime | None,
    today_x_replies: int,
    last_xhs_post: datetime | None,
    last_jike_post: datetime | None,
    x_daily_limit: int = 4,
) -> dict[str, Any]:
    """Compute SOP throttling states and next eligible Orca windows."""
    now = now_cst.astimezone(CST)
    next_patrol = next_slot_at_or_after(now + timedelta(seconds=1), ORCA_SLOTS)

    # Allow 15m execution grace when matching discrete Orca cron slots (e.g. 10:30 job finishes posting at 10:35)
    slot_grace = timedelta(minutes=15)

    # X reply rule: >= 6h since last reply AND today_count < 4
    x_cooldown_end = (last_x_reply + timedelta(hours=6)) if last_x_reply else now
    if today_x_replies >= x_daily_limit:
        tomorrow_start = datetime(now.year, now.month, now.day, 0, 0, tzinfo=CST) + timedelta(days=1)
        x_earliest = max(x_cooldown_end - slot_grace, tomorrow_start)
        x_next_slot = next_slot_at_or_after(x_earliest, ORCA_SLOTS)
        x_state = "quota_full"
        x_label = f"今日额度已满 ({today_x_replies}/{x_daily_limit})"
    elif x_cooldown_end > now:
        x_next_slot = next_slot_at_or_after(max(now, x_cooldown_end - slot_grace), ORCA_SLOTS)
        x_state = "cooldown"
        x_label = "6h 冷却中"
    else:
        x_next_slot = now
        x_state = "ready"
        x_label = f"可加码 (今日剩余 {x_daily_limit - today_x_replies}/{x_daily_limit})"

    # Xiaohongshu rule: >= 24h since last post AND golden slots (10:30 / 19:30)
    xhs_cooldown_end = (last_xhs_post + timedelta(hours=24)) if last_xhs_post else now
    xhs_next_slot = next_slot_at_or_after(max(now, xhs_cooldown_end - slot_grace), XHS_GOLDEN_SLOTS)
    in_xhs_window = any(
        abs((now - datetime(now.year, now.month, now.day, h, m, tzinfo=CST)).total_seconds()) <= 1800
        for h, m in XHS_GOLDEN_SLOTS
    )
    if xhs_cooldown_end > now:
        xhs_state = "cooldown"
        xhs_label = "24h 冷却中"
    elif in_xhs_window:
        xhs_state = "ready"
        xhs_label = "处于黄金档，可发布"
    else:
        xhs_state = "waiting_window"
        xhs_label = "冷却完成，等待 10:30 / 19:30 档"

    # Jike rule: >= 48h since last post AND not late night (no 01:30)
    jike_cooldown_end = (last_jike_post + timedelta(hours=48)) if last_jike_post else now
    jike_next_slot = next_slot_at_or_after(max(now, jike_cooldown_end - slot_grace), JIKE_ALLOWED_SLOTS)
    if jike_cooldown_end > now:
        jike_state = "cooldown"
        jike_label = "48h 冷却中"
    elif 0 <= now.hour < 8:
        jike_state = "waiting_window"
        jike_label = "夜间静默，等待日间档"
    else:
        jike_state = "ready"
        jike_label = "可发布动态"

    return {
        "now_iso": now.isoformat(),
        "next_patrol": {
            "at_iso": next_patrol.isoformat(),
            "at_cst": next_patrol.strftime("%m-%d %H:%M"),
            "remaining_seconds": max(0, int((next_patrol - now).total_seconds())),
        },
        "x_reply": {
            "state": x_state,
            "label": x_label,
            "last_at_iso": last_x_reply.isoformat() if last_x_reply else None,
            "last_at_cst": last_x_reply.strftime("%m-%d %H:%M") if last_x_reply else "—",
            "cooldown_end_iso": x_cooldown_end.isoformat(),
            "next_slot_iso": x_next_slot.isoformat(),
            "next_slot_cst": x_next_slot.strftime("%m-%d %H:%M"),
            "remaining_seconds": max(0, int((x_next_slot - now).total_seconds())),
            "today_count": today_x_replies,
            "daily_limit": x_daily_limit,
            "rule": "间隔 ≥ 6h 且单日 < 4 条",
        },
        "xiaohongshu_post": {
            "state": xhs_state,
            "label": xhs_label,
            "last_at_iso": last_xhs_post.isoformat() if last_xhs_post else None,
            "last_at_cst": last_xhs_post.strftime("%m-%d %H:%M") if last_xhs_post else "—",
            "cooldown_end_iso": xhs_cooldown_end.isoformat(),
            "next_slot_iso": xhs_next_slot.isoformat(),
            "next_slot_cst": xhs_next_slot.strftime("%m-%d %H:%M"),
            "remaining_seconds": max(0, int((xhs_next_slot - now).total_seconds())),
            "rule": "间隔 ≥ 24h 且仅 10:30 / 19:30 档",
        },
        "jike_post": {
            "state": jike_state,
            "label": jike_label,
            "last_at_iso": last_jike_post.isoformat() if last_jike_post else None,
            "last_at_cst": last_jike_post.strftime("%m-%d %H:%M") if last_jike_post else "—",
            "cooldown_end_iso": jike_cooldown_end.isoformat(),
            "next_slot_iso": jike_next_slot.isoformat(),
            "next_slot_cst": jike_next_slot.strftime("%m-%d %H:%M"),
            "remaining_seconds": max(0, int((jike_next_slot - now).total_seconds())),
            "rule": "间隔 ≥ 48h 且非深夜 (01:30 不发)",
        },
    }


def load_ops_state(orca_dir: str, now_cst: datetime | None = None) -> dict[str, Any]:
    """Load and merge growth-ops-log.md and growth-ops-snapshot.json from orca_dir."""
    now = (now_cst or datetime.now(CST)).astimezone(CST)
    log_path = os.path.join(orca_dir, "growth-ops-log.md")
    snapshot_path = os.path.join(orca_dir, "growth-ops-snapshot.json")

    parsed_log: dict[str, Any] = {
        "goal": {"baseline_users": 12, "target_users": 112, "goal_net_new": 100},
        "log_updated_label": None,
        "actions": [],
    }
    log_mtime_cst: str | None = None
    if os.path.isfile(log_path):
        with open(log_path, "r", encoding="utf-8") as f:
            parsed_log = parse_growth_log(f.read(), now_cst=now)
        log_mtime_cst = datetime.fromtimestamp(os.path.getmtime(log_path), CST).strftime("%Y-%m-%d %H:%M:%S")

    snapshot: dict[str, Any] = {}
    snapshot_mtime_cst: str | None = None
    if os.path.isfile(snapshot_path):
        with open(snapshot_path, "r", encoding="utf-8") as f:
            snapshot = json.load(f)
        snapshot_mtime_cst = datetime.fromtimestamp(os.path.getmtime(snapshot_path), CST).strftime("%Y-%m-%d %H:%M:%S")

    # Derive latest action timestamps from both log and snapshot (newest wins)
    actions = parsed_log["actions"]

    def _newest_dt(*candidates: datetime | None) -> datetime | None:
        valid = [c for c in candidates if c is not None]
        return max(valid) if valid else None

    log_last_x_reply = None
    log_last_xhs_post = None
    log_last_jike_post = None
    today_date = now.date()
    log_today_x_replies = 0

    for item in actions:
        dt = _parse_cst_datetime(item.get("timestamp_iso"))
        if not dt:
            continue
        if item.get("is_x_reply"):
            if log_last_x_reply is None or dt > log_last_x_reply:
                log_last_x_reply = dt
            if dt.date() == today_date:
                log_today_x_replies += int(item.get("reply_batch_count") or 1)
        if item.get("platform_key") == "xiaohongshu" and item.get("status_level") != "blocked":
            if log_last_xhs_post is None or dt > log_last_xhs_post:
                log_last_xhs_post = dt
        if item.get("platform_key") == "jike":
            if log_last_jike_post is None or dt > log_last_jike_post:
                log_last_jike_post = dt

    channels = snapshot.get("channels", {})
    snap_x = channels.get("x", {})
    snap_xhs = channels.get("xiaohongshu", {})
    snap_jike = channels.get("jike", {})

    last_x_reply = _newest_dt(log_last_x_reply, _parse_cst_datetime(snap_x.get("last_reply_at")))
    last_xhs_post = _newest_dt(log_last_xhs_post, _parse_cst_datetime(snap_xhs.get("last_post_at")))
    last_jike_post = _newest_dt(log_last_jike_post, _parse_cst_datetime(snap_jike.get("last_post_at")))

    # Today's X reply count: only trust snapshot count if snapshot was captured today
    snap_captured = _parse_cst_datetime(snapshot.get("captured_at"))
    snap_today_x = (
        int(snap_x.get("today_reply_count", 0))
        if (snap_captured and snap_captured.date() == today_date)
        else 0
    )
    today_x_replies = max(log_today_x_replies, snap_today_x)

    cooldowns = compute_cooldowns(
        now_cst=now,
        last_x_reply=last_x_reply,
        today_x_replies=today_x_replies,
        last_xhs_post=last_xhs_post,
        last_jike_post=last_jike_post,
    )

    # Compute Xiaohongshu active compliance summary
    xhs_notes = snap_xhs.get("notes", [])
    active_notes = [n for n in xhs_notes if not n.get("deprecated")]
    blocked_active = [n for n in active_notes if n.get("status") != "已发布"]
    total_pending_replies = (
        sum(int(n.get("comments", 0)) for n in active_notes if n.get("unreplied_comments"))
        + int(snap_x.get("pending_replies", 0))
        + int(snap_jike.get("pending_replies", 0))
        + int(channels.get("wechat", {}).get("pending_replies", 0))
        + int(channels.get("github", {}).get("pending_replies", 0))
    )

    return {
        "goal": parsed_log["goal"],
        "captured_at": snapshot.get("captured_at") or parsed_log["log_updated_label"],
        "log_updated_label": parsed_log["log_updated_label"],
        "log_mtime_cst": log_mtime_cst,
        "snapshot_mtime_cst": snapshot_mtime_cst,
        "channels": channels,
        "compliance": {
            "xhs_active_total": len(active_notes),
            "xhs_active_published": len(active_notes) - len(blocked_active),
            "xhs_blocked_active": blocked_active,
            "xhs_checked_at": snap_xhs.get("note_manager_checked_at"),
            "all_healthy": len(blocked_active) == 0,
        },
        "pending_replies_total": total_pending_replies,
        "cooldowns": cooldowns,
        "history": snapshot.get("history", []),
        "fallback_db": snapshot.get("db_snapshot"),
        "actions": actions,
    }
