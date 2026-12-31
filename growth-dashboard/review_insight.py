"""Beijing-time growth KPIs and the 12-day publish/approval series for /review.

The independent approval page (`/review`, `/review/<id>`) opens with one compact
band of key growth numbers plus a 12-day SVG line chart. This module owns the
numbers only: it never talks to the production database, so the page can render
from the same cached/frozen metrics the dashboard already uses (see
`ProdDBClient.peek_metrics`) and degrade to `growth-ops-snapshot.json` without
changing any existing cache or fallback behaviour.

Window: `today - 6 days` .. `today + 5 days` (12 Beijing calendar days).
Line semantics are deliberately unambiguous:

* ``published`` — actual publish date (`publish_result.published_at` in
  Beijing time; a published item without that timestamp falls back to its
  ``scheduled_at``).
* ``approved`` — human/AI-approved items keyed by their **planned** Beijing
  schedule date, so past days show already-sent-and-approved posts while future
  days show approved-but-not-yet-sent coverage.
* ``pending`` — `pending_review` items keyed by their planned schedule date, so
  gaps in the next five days stand out immediately.
"""

from __future__ import annotations

from datetime import date, datetime, timedelta, timezone
from typing import Any

CST = timezone(timedelta(hours=8))

PAST_DAYS = 7
FUTURE_DAYS = 5
WINDOW_DAYS = PAST_DAYS + FUTURE_DAYS
# Weekday names indexed by date.weekday() (Monday == 0).
WEEKDAY_CN = ("周一", "周二", "周三", "周四", "周五", "周六", "周日")

APPROVED_STATUSES = ("approved", "ai_approved", "published", "awaiting_qr")
APPROVE_DECISIONS = ("approve", "approved")


def parse_cst_datetime(value: Any) -> datetime | None:
    """Parse a stored timestamp into an aware Beijing datetime.

    Queue timestamps are Beijing wall-clock text ("YYYY-MM-DD HH:MM"), publish
    results may add seconds, and some external sources emit ISO-8601 with a
    UTC designator. Naive values are treated as Beijing time so the container's
    UTC locale can never shift the date; aware values are converted to
    `Asia/Shanghai` (``UTC+8``, no DST).
    """
    if not isinstance(value, str):
        return None
    text = value.strip()
    if not text:
        return None
    candidate = text[:-1] + "+00:00" if text.endswith(("Z", "z")) else text
    try:
        parsed = datetime.fromisoformat(candidate)
    except ValueError:
        parsed = None
        for fmt in (
            "%Y-%m-%d %H:%M:%S",
            "%Y-%m-%d %H:%M",
            "%Y/%m/%d %H:%M:%S",
            "%Y/%m/%d %H:%M",
            "%Y-%m-%d",
        ):
            try:
                parsed = datetime.strptime(text, fmt)
                break
            except ValueError:
                continue
        if parsed is None:
            return None
    return parsed.astimezone(CST) if parsed.tzinfo else parsed.replace(tzinfo=CST)


def _cst_now(now_cst: datetime | None) -> datetime:
    if now_cst is None:
        return datetime.now(CST)
    return now_cst.replace(tzinfo=CST) if now_cst.tzinfo is None else now_cst.astimezone(CST)


def cst_date(value: Any) -> date | None:
    parsed = parse_cst_datetime(value)
    return parsed.date() if parsed else None


def _review_dict(item: dict[str, Any], key: str) -> dict[str, Any]:
    value = item.get(key)
    return value if isinstance(value, dict) else {}


def is_approved(item: dict[str, Any]) -> bool:
    """True when the item carries a human/AI approval (even if since published)."""
    if str(item.get("status") or "") in APPROVED_STATUSES:
        return True
    human = _review_dict(item, "human_review")
    if str(human.get("decision") or "").strip().lower() in APPROVE_DECISIONS:
        return True
    ai = _review_dict(item, "ai_review")
    return str(ai.get("decision") or "").strip().lower() in APPROVE_DECISIONS


def publish_date(item: dict[str, Any]) -> date | None:
    """Beijing date an item actually went live."""
    result = _review_dict(item, "publish_result")
    published = cst_date(result.get("published_at"))
    if published:
        return published
    if str(item.get("status") or "") == "published":
        return cst_date(item.get("scheduled_at"))
    return None


def build_window(now_cst: datetime | None) -> tuple[datetime, list[date], dict[str, Any]]:
    now = _cst_now(now_cst)
    today = now.date()
    days = [today - timedelta(days=PAST_DAYS - 1) + timedelta(days=offset) for offset in range(WINDOW_DAYS)]
    window = {
        "start_date": days[0].isoformat(),
        "end_date": days[-1].isoformat(),
        "today_date": today.isoformat(),
        "today_index": PAST_DAYS - 1,
        "past_days": PAST_DAYS,
        "future_days": FUTURE_DAYS,
        "days": WINDOW_DAYS,
    }
    return now, days, window


def build_dates(days: list[date], today: date) -> list[dict[str, Any]]:
    return [
        {
            "date": day.isoformat(),
            "short": day.strftime("%m-%d"),
            "weekday": WEEKDAY_CN[day.weekday()],
            "label": f"{day.strftime('%m-%d')} {WEEKDAY_CN[day.weekday()]}",
            "full_label": f"{day.isoformat()} {WEEKDAY_CN[day.weekday()]}",
            "is_today": day == today,
            "is_future": day > today,
        }
        for day in days
    ]


def build_series(now_cst: datetime, queue: dict[str, Any]) -> dict[str, Any]:
    """Aggregate published/approved/pending counts onto the 12 Beijing days."""
    now, days, window = build_window(now_cst)
    today = now.date()
    index = {day: position for position, day in enumerate(days)}
    published = [0] * WINDOW_DAYS
    approved = [0] * WINDOW_DAYS
    pending = [0] * WINDOW_DAYS
    published_keys: list[list[str]] = [[] for _ in range(WINDOW_DAYS)]
    approved_keys: list[list[str]] = [[] for _ in range(WINDOW_DAYS)]
    pending_keys: list[list[str]] = [[] for _ in range(WINDOW_DAYS)]

    items = [it for it in (queue.get("items") or []) if isinstance(it, dict)]
    for item in items:
        item_id = str(item.get("id") or "")
        status = str(item.get("status") or "")
        sent_on = publish_date(item)
        if sent_on in index:
            slot = index[sent_on]
            published[slot] += 1
            published_keys[slot].append(item_id)

        scheduled_on = cst_date(item.get("scheduled_at"))
        if scheduled_on in index:
            slot = index[scheduled_on]
            if is_approved(item):
                approved[slot] += 1
                approved_keys[slot].append(item_id)
            elif status == "pending_review":
                pending[slot] += 1
                pending_keys[slot].append(item_id)

    past = slice(0, PAST_DAYS)
    future = slice(PAST_DAYS, WINDOW_DAYS)
    return {
        "window": window,
        "dates": build_dates(days, today),
        "series": {
            "published": published,
            "approved": approved,
            "pending": pending,
        },
        "days": [
            {
                "date": days[position].isoformat(),
                "label": f"{days[position].strftime('%m-%d')} {WEEKDAY_CN[days[position].weekday()]}",
                "is_today": days[position] == today,
                "is_future": days[position] > today,
                "published": published[position],
                "approved": approved[position],
                "pending": pending[position],
                "published_items": published_keys[position],
                "approved_items": approved_keys[position],
                "pending_items": pending_keys[position],
            }
            for position in range(WINDOW_DAYS)
        ],
        "counts": {
            "published_past": sum(published[past]),
            "approved_past": sum(approved[past]),
            "pending_past": sum(pending[past]),
            "published_future": sum(published[future]),
            "approved_future": sum(approved[future]),
            "pending_future": sum(pending[future]),
        },
        "definitions": {
            "published": "按实际发布日期（publish_result.published_at，缺失回退 scheduled_at）",
            "approved": "按计划排期日，含已发已审与已批待发",
            "pending": "按计划排期日，仅待审批（pending_review）稿件",
        },
    }


def _int_or_none(value: Any) -> int | None:
    try:
        return int(value)
    except (TypeError, ValueError):
        return None


def _traffic_uv(db_data: dict[str, Any], today: date, key: str) -> tuple[int | None, int | None]:
    """Landing-page UV for today and the last seven Beijing days."""
    rows = db_data.get("daily_traffic_14d")
    if not isinstance(rows, list) or not rows:
        return None, None
    by_day: dict[date, int] = {}
    for row in rows:
        if not isinstance(row, dict):
            continue
        day = cst_date(row.get("day"))
        if day is None:
            continue
        uv = _int_or_none(row.get(key))
        if uv is not None:
            by_day[day] = uv
    today_uv = by_day.get(today)
    week_days = [today - timedelta(days=offset) for offset in range(PAST_DAYS - 1, -1, -1)]
    if not any(day in by_day for day in week_days):
        return today_uv, None
    week_uv = sum(by_day.get(day, 0) for day in week_days)
    return today_uv, week_uv


def build_kpi(
    now_cst: datetime,
    goal: dict[str, Any],
    db_data: dict[str, Any] | None,
    *,
    db_source: str,
    stale: bool,
    fetched_at_cst: str | None = None,
) -> dict[str, Any]:
    """Compact headline numbers, reusing the dashboard's goal and db wording."""
    now = _cst_now(now_cst)
    today = now.date()
    data = db_data or {}
    users = data.get("users") if isinstance(data.get("users"), dict) else {}
    baseline = _int_or_none(goal.get("baseline_users")) or 12
    target = _int_or_none(goal.get("target_users")) or 112
    goal_net_new = _int_or_none(goal.get("goal_net_new")) or max(1, target - baseline)
    total_users = _int_or_none(goal.get("total_users"))
    if total_users is None:
        total_users = _int_or_none(users.get("total_users"))
    if total_users is None:
        total_users = baseline
    net_new = max(0, total_users - baseline)
    progress_pct = round(min(100.0, (net_new / goal_net_new) * 100), 1) if goal_net_new > 0 else 0.0
    landing_uv_today, landing_uv_7d = _traffic_uv(data, today, "landing_uv")

    source_labels = {
        "live": "实时生产库",
        "live_cache": "生产库缓存",
        "live_stale_cache": "生产库旧缓存",
        "snapshot": "运营快照兜底",
        "unavailable": "指标暂不可用",
    }
    source = db_source if db_source in source_labels else "live"
    label = source_labels[source]
    if stale and source.startswith("live"):
        label += "（已过期）"

    return {
        "total_users": total_users,
        "baseline_users": baseline,
        "target_users": target,
        "goal_net_new": goal_net_new,
        "net_new": net_new,
        "remaining": max(0, target - total_users),
        "progress_pct": progress_pct,
        "new_24h": _int_or_none(users.get("new_24h")),
        "new_72h": _int_or_none(users.get("new_72h")),
        "new_7d": _int_or_none(users.get("new_7d")),
        "landing_uv_today": landing_uv_today,
        "landing_uv_7d": landing_uv_7d,
        "db_source": source,
        "source_label": label,
        "data_stale": bool(stale),
        "fetched_at_cst": fetched_at_cst or data.get("fetched_at_cst"),
    }


def build_growth_insight(
    now_cst: datetime | None,
    queue: dict[str, Any],
    goal: dict[str, Any],
    db_data: dict[str, Any] | None,
    *,
    db_source: str = "live",
    stale: bool = False,
    fetched_at_cst: str | None = None,
) -> dict[str, Any]:
    """Assemble the `insight` block injected into the /review bootstrap."""
    now = _cst_now(now_cst)
    series = build_series(now, queue)
    return {
        "generated_at_cst": now.strftime("%Y-%m-%d %H:%M:%S"),
        "today_date": now.date().isoformat(),
        "kpi": build_kpi(
            now,
            goal,
            db_data,
            db_source=db_source,
            stale=stale,
            fetched_at_cst=fetched_at_cst,
        ),
        **series,
    }
