"""Persistent 3-day scheduled publishing & review queue for RSS Pal Growth Dashboard."""

from __future__ import annotations

import hashlib
import json
import os
import re
import tempfile
import threading
import uuid
from datetime import datetime, timedelta, timezone
from pathlib import Path
from typing import Any

CST = timezone(timedelta(hours=8))
QUEUE_FILENAME = "publish-queue.json"
ASSETS_DIRNAME = "queue-assets"

VALID_PLATFORMS = {"xiaohongshu", "x", "x_en", "jike", "wechat"}
VALID_CONTENT_TYPES = {"short", "long_form"}
VALID_STATUSES = {
    "pending_review",
    "approved",
    "rejected",
    "ai_reviewing",
    "ai_approved",
    "ai_rejected",
    "published",
    "awaiting_qr",
    "failed",
}
EDITABLE_STATUSES = {"pending_review", "approved", "rejected", "ai_rejected", "failed"}
DUE_ELIGIBLE_STATUSES = {"pending_review", "approved"}

_QUEUE_LOCK = threading.Lock()

# Static pre-flight compliance patterns for Xiaohongshu (zero URLs / domain dots / traffic-diversion terms)
_XHS_FORBIDDEN_PATTERNS: list[tuple[re.Pattern[str], str]] = [
    (re.compile(r"https?://|www\.", re.IGNORECASE), "包含网址链接（http/www），小红书极易判推广其他平台"),
    (re.compile(r"\b[a-z0-9-]+\.(?:com|cn|top|io|dev|net|org|me|app|st|ai)\b", re.IGNORECASE), "包含疑似域名点号（如 .top/.com/.st），易触发 OCR/文本限流"),
    (re.compile(r"(?:点击|点开|打开)(?:链接|首页|主页|最后一张图)|访问地址|免费注册|邀请码|微信收藏夹|公众号"), "包含高危站外导流或竞品平台词汇"),
]


def _now_cst(now: datetime | None = None) -> datetime:
    if now is None:
        return datetime.now(CST)
    if now.tzinfo is None:
        return now.replace(tzinfo=CST)
    return now.astimezone(CST)


def parse_cst_time(raw: str | None) -> datetime | None:
    if not raw or not isinstance(raw, str):
        return None
    text = raw.strip().replace("T", " ")
    for fmt in ("%Y-%m-%d %H:%M:%S", "%Y-%m-%d %H:%M"):
        try:
            return datetime.strptime(text, fmt).replace(tzinfo=CST)
        except ValueError:
            continue
    return None


def normalize_scheduled_at(raw: str) -> str:
    dt = parse_cst_time(raw)
    if dt is None:
        raise ValueError("scheduled_at 必须为 YYYY-MM-DD HH:MM 格式（北京时间）")
    return dt.strftime("%Y-%m-%d %H:%M")


def _x_weighted_len(text: str) -> int:
    return sum(2 if "\u4e00" <= ch <= "\u9fff" else 1 for ch in text)


def _split_x_thread(body: str) -> list[str]:
    parts = [seg.strip() for seg in re.split(r"(?m)^\s*---\s*$", body) if seg.strip()]
    return parts if parts else ([body.strip()] if body.strip() else [])


def resolve_content_type(item: dict[str, Any]) -> str:
    raw = str(item.get("content_type") or "").strip().lower()
    if raw in VALID_CONTENT_TYPES:
        return raw
    if str(item.get("platform") or "").strip().lower() == "wechat":
        return "long_form"
    return "short"


def requires_human_approval(item: dict[str, Any]) -> bool:
    explicit = item.get("require_human_approval")
    if isinstance(explicit, bool):
        return explicit
    return resolve_content_type(item) == "long_form" or str(item.get("platform") or "").strip().lower() == "wechat"


def lint_queue_item(item: dict[str, Any]) -> list[str]:
    """Return non-fatal compliance warnings for an item (strict for Xiaohongshu)."""
    warnings: list[str] = []
    platform = str(item.get("platform") or "")
    content_type = resolve_content_type(item)
    title = str(item.get("title") or "").strip()
    body = str(item.get("body") or "").strip()

    if platform == "xiaohongshu":
        if not title:
            warnings.append("小红书笔记必须填写标题")
        elif len(title) > 20:
            warnings.append(f"小红书标题超过 20 字限制（当前 {len(title)} 字）")
        combined = f"{title}\n{body}"
        for pat, msg in _XHS_FORBIDDEN_PATTERNS:
            if pat.search(combined):
                warnings.append(msg)
        images = item.get("images") or []
        if not images:
            warnings.append("尚未挂载小红书配图（建议提前渲染 4 张 900×1200 卡片以便预览）")
    elif platform in ("x", "x_en"):
        if platform == "x_en" and any("\u4e00" <= ch <= "\u9fff" for ch in body):
            warnings.append("X 英文账号 (@morefreeze) 正文包含中文字符，请改为英文或切回中文 X 平台")
        if content_type == "long_form":
            if not title:
                warnings.append("X 串推长文建议填写标题，方便在看板审批与公众号配对")
            segments = _split_x_thread(body)
            if len(segments) == 1 and _x_weighted_len(segments[0]) > 280:
                warnings.append("X 串推长文未用独立一行 --- 分段，单段超过 280 加权字符上限")
            else:
                if len(segments) < 3:
                    warnings.append(f"X 串推长文建议至少 3 段（当前 {len(segments)} 段）")
                for idx, seg in enumerate(segments, start=1):
                    wlen = _x_weighted_len(seg)
                    if wlen > 280:
                        warnings.append(f"X 串推第 {idx} 段加权长度 {wlen} 超过 280 字符上限，建议精简")
        else:
            if len(body) > 280 and not any("\u4e00" <= ch <= "\u9fff" for ch in body):
                warnings.append("英文推文超过 280 字符限制")
            elif len(body) > 140 and _x_weighted_len(body) > 280:
                warnings.append("中文推文加权长度超过 280 字符上限，建议精简")
    elif platform == "wechat":
        if not title:
            warnings.append("公众号文章必须填写标题")
        elif len(title) > 64:
            warnings.append(f"公众号标题超过 64 字限制（当前 {len(title)} 字）")
    return warnings


def _queue_path(orca_dir: str) -> str:
    return os.path.join(orca_dir, QUEUE_FILENAME)


def _default_doc(now: datetime | None = None) -> dict[str, Any]:
    return {
        "schema_version": 1,
        "updated_at": _now_cst(now).strftime("%Y-%m-%d %H:%M:%S"),
        "horizon_days": 3,
        "items": [],
    }


def _read_raw_unlocked(orca_dir: str) -> dict[str, Any]:
    path = _queue_path(orca_dir)
    if not os.path.isfile(path):
        return _default_doc()
    try:
        with open(path, "r", encoding="utf-8") as f:
            data = json.load(f)
        if not isinstance(data, dict):
            return _default_doc()
        items = data.get("items")
        if not isinstance(items, list):
            data["items"] = []
        return data
    except (OSError, json.JSONDecodeError):
        return _default_doc()


def _write_raw_unlocked(orca_dir: str, doc: dict[str, Any], now: datetime | None = None) -> None:
    os.makedirs(orca_dir, exist_ok=True)
    doc["schema_version"] = 1
    doc["horizon_days"] = int(doc.get("horizon_days") or 3)
    doc["updated_at"] = _now_cst(now).strftime("%Y-%m-%d %H:%M:%S")
    path = _queue_path(orca_dir)
    fd, tmp_path = tempfile.mkstemp(prefix=".publish-queue-", suffix=".tmp", dir=orca_dir)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            json.dump(doc, f, ensure_ascii=False, indent=2)
            f.write("\n")
        os.replace(tmp_path, path)
    except Exception:
        try:
            os.unlink(tmp_path)
        except OSError:
            pass
        raise


def _sanitize_images(images: Any) -> list[str]:
    if not isinstance(images, list):
        return []
    cleaned: list[str] = []
    for raw in images:
        if not isinstance(raw, str):
            continue
        rel = raw.strip().replace("\\", "/").lstrip("/")
        if not rel or ".." in rel.split("/"):
            continue
        cleaned.append(rel)
    return cleaned


def _sanitize_topics(topics: Any) -> list[str]:
    if isinstance(topics, str):
        parts = re.split(r"[,，\s#]+", topics)
        return [p.strip() for p in parts if p.strip()][:10]
    if isinstance(topics, list):
        return [str(p).strip().lstrip("#") for p in topics if str(p).strip()][:10]
    return []


def _revision(item):
    return hashlib.sha256(json.dumps(item, sort_keys=True).encode()).hexdigest()


def _check_revision(item, expected):
    if expected is not None and expected != _revision(item):
        raise ValueError("稿件已更新，请刷新后核对最新版本")


def _enrich_item(item: dict[str, Any], now: datetime) -> dict[str, Any]:
    out = dict(item)
    out["revision"] = _revision(item)
    content_type = resolve_content_type(out)
    req_human = requires_human_approval(out)
    sched_dt = parse_cst_time(out.get("scheduled_at"))
    status = str(out.get("status") or "pending_review")
    remaining_sec: int | None = None
    is_due = False
    awaiting_human_approval = False
    within_3d = False
    if sched_dt is not None:
        delta = int((sched_dt - now).total_seconds())
        remaining_sec = max(0, delta)
        if req_human:
            is_due = delta <= 0 and status == "approved"
            awaiting_human_approval = delta <= 0 and status == "pending_review"
        else:
            is_due = delta <= 0 and status in DUE_ELIGIBLE_STATUSES
        within_3d = sched_dt <= (now + timedelta(days=3))

    images = _sanitize_images(out.get("images"))
    out["content_type"] = content_type
    out["require_human_approval"] = req_human
    out["images"] = images
    out["image_urls"] = [f"/api/queue-assets/{rel}" for rel in images]
    out["topics"] = _sanitize_topics(out.get("topics"))
    out["remaining_seconds"] = remaining_sec
    out["is_due"] = is_due
    out["awaiting_human_approval"] = awaiting_human_approval
    out["within_3d"] = within_3d
    if out.get("platform") in ("x", "x_en") and content_type == "long_form":
        out["thread_segment_count"] = len(_split_x_thread(str(out.get("body") or "")))
    out["compliance_warnings"] = lint_queue_item(out)
    out["can_edit"] = status in EDITABLE_STATUSES
    out["next_cycle_at"] = _next_cycle(item, now)
    return out


def load_queue(orca_dir: str, now_cst: datetime | None = None) -> dict[str, Any]:
    now = _now_cst(now_cst)
    with _QUEUE_LOCK:
        doc = _read_raw_unlocked(orca_dir)
    raw_items = doc.get("items", [])
    enriched = [_enrich_item(it, now) for it in raw_items if isinstance(it, dict)]

    # Sort: unpublished items by scheduled_at asc first, then published/finalized by scheduled_at desc
    def sort_key(it: dict[str, Any]):
        is_done = it.get("status") in ("published", "awaiting_qr")
        ts = it.get("scheduled_at") or "9999-99-99 99:99"
        return (1 if is_done else 0, ts)

    enriched.sort(key=sort_key)

    counts = {
        "total": len(enriched),
        "pending_review": sum(1 for i in enriched if i.get("status") == "pending_review"),
        "approved": sum(1 for i in enriched if i.get("status") in ("approved", "ai_approved")),
        "rejected": sum(1 for i in enriched if i.get("status") in ("rejected", "ai_rejected")),
        "published": sum(1 for i in enriched if i.get("status") == "published"),
        "awaiting_qr": sum(1 for i in enriched if i.get("status") == "awaiting_qr"),
        "due_now": sum(1 for i in enriched if i.get("is_due")),
        "upcoming_3d": sum(
            1
            for i in enriched
            if i.get("status") in ("pending_review", "approved") and i.get("within_3d")
        ),
    }

    return {
        "schema_version": doc.get("schema_version", 1),
        "updated_at": doc.get("updated_at"),
        "horizon_days": int(doc.get("horizon_days") or 3),
        "server_time_cst": now.strftime("%Y-%m-%d %H:%M:%S"),
        "counts": counts,
        "items": enriched,
    }


def _empty_results():
    return {
        "ai_review": {
            "reviewer": None,
            "decision": None,
            "summary": "",
            "checklist": [],
            "reviewed_at": None,
        },
        "publish_result": {
            "published_at": None,
            "external_id": None,
            "url": None,
            "audit_status": None,
            "error": None,
        },
    }


def _next_cycle(item, now):
    original = parse_cst_time(item.get("scheduled_at"))
    if (not original or original > now or item.get("status") not in EDITABLE_STATUSES
            or (item.get("publish_result") or {}).get("published_at")):
        return None
    start = original.replace(second=0)
    weeks = (now - start).days // 7 + 1
    return (start + timedelta(weeks=weeks)).strftime("%Y-%m-%d %H:%M")


def _restart_review(item, now):
    item.setdefault("review_history", []).append({
        "ended_at": now.strftime("%Y-%m-%d %H:%M:%S"),
        **{key: item.get(key) for key in (
            "scheduled_at", "status", "human_review", "ai_review", "publish_result"
        )},
    })
    item.update(_empty_results())
    item["status"] = "pending_review"
    item["human_review"] = {"decision": None, "note": "", "reviewed_at": None}


def create_queue_item(orca_dir: str, payload: dict[str, Any], now_cst: datetime | None = None) -> dict[str, Any]:
    now = _now_cst(now_cst)
    platform = str(payload.get("platform") or "").strip().lower()
    if platform not in VALID_PLATFORMS:
        raise ValueError(f"不支持的平台: {platform}（仅支持 {', '.join(sorted(VALID_PLATFORMS))}）")

    title = str(payload.get("title") or "").strip()
    body = str(payload.get("body") or "").strip()
    if not body:
        raise ValueError("正文内容不能为空")
    if platform in ("xiaohongshu", "wechat") and not title:
        raise ValueError("小红书和公众号稿件必须填写标题")

    scheduled_at = normalize_scheduled_at(str(payload.get("scheduled_at") or ""))
    status = str(payload.get("status") or "pending_review").strip()
    if status not in ("pending_review", "approved"):
        status = "pending_review"

    now_str = now.strftime("%Y-%m-%d %H:%M:%S")
    item_id = str(payload.get("id") or "").strip()
    if not item_id or not re.match(r"^[a-zA-Z0-9_-]{4,64}$", item_id):
        stamp = parse_cst_time(scheduled_at).strftime("%Y%m%d-%H%M")
        item_id = f"post-{stamp}-{platform}-{uuid.uuid4().hex[:6]}"

    content_type = resolve_content_type({"platform": platform, "content_type": payload.get("content_type")})
    req_human = requires_human_approval(
        {
            "platform": platform,
            "content_type": content_type,
            "require_human_approval": payload.get("require_human_approval"),
        }
    )

    item: dict[str, Any] = {
        "id": item_id,
        "platform": platform,
        "content_type": content_type,
        "require_human_approval": req_human,
        "title": title,
        "body": body,
        "topics": _sanitize_topics(payload.get("topics")),
        "images": _sanitize_images(payload.get("images")),
        "scheduled_at": scheduled_at,
        "status": status,
        "created_at": now_str,
        "updated_at": now_str,
        "author": str(payload.get("author") or "human").strip() or "human",
        "strategy_note": str(payload.get("strategy_note") or "").strip(),
        "human_review": {
            "decision": "approved" if status == "approved" else None,
            "note": "",
            "reviewed_at": now_str if status == "approved" else None,
        },
        **_empty_results(),
    }

    with _QUEUE_LOCK:
        doc = _read_raw_unlocked(orca_dir)
        if any(it.get("id") == item_id for it in doc["items"]):
            raise ValueError(f"计划稿 ID 已存在: {item_id}")
        doc["items"].append(item)
        _write_raw_unlocked(orca_dir, doc, now=now)

    return _enrich_item(item, now)


def update_queue_item(
    orca_dir: str,
    item_id: str,
    payload: dict[str, Any],
    now_cst: datetime | None = None,
) -> dict[str, Any]:
    now = _now_cst(now_cst)
    now_str = now.strftime("%Y-%m-%d %H:%M:%S")
    with _QUEUE_LOCK:
        doc = _read_raw_unlocked(orca_dir)
        target = next((it for it in doc["items"] if it.get("id") == item_id), None)
        if target is None:
            raise KeyError(f"未找到计划稿: {item_id}")
        _check_revision(target, payload.get("expected_revision"))
        if target.get("status") not in EDITABLE_STATUSES:
            raise ValueError(f"当前状态 {target.get('status')} 不允许编辑")

        if payload.get("next_cycle") is True:
            if not payload.get("expected_revision"):
                raise ValueError("请刷新稿件后重新排期")
            if payload.keys() - {"expected_revision", "scheduled_at", "next_cycle"}:
                raise ValueError("重新排期时不能同时修改稿件")
            next_at = _next_cycle(target, now)
            if not next_at or next_at != payload.get("scheduled_at"):
                raise ValueError("下轮排期已变化或稿件尚未过期，请刷新后重试")
            if any(other.get("platform") == target["platform"]
                   and other.get("status") not in ("failed", "rejected", "ai_rejected")
                   and parse_cst_time(other.get("scheduled_at")) == parse_cst_time(next_at)
                   for other in doc["items"]):
                raise ValueError("同平台该时间已有排期，请通过编辑稿件调整时间")
            _restart_review(target, now)

        if "platform" in payload:
            platform = str(payload["platform"] or "").strip().lower()
            if platform not in VALID_PLATFORMS:
                raise ValueError(f"不支持的平台: {platform}")
            target["platform"] = platform
        if "title" in payload:
            target["title"] = str(payload["title"] or "").strip()
        if "body" in payload:
            body = str(payload["body"] or "").strip()
            if not body:
                raise ValueError("正文内容不能为空")
            target["body"] = body
        if "topics" in payload:
            target["topics"] = _sanitize_topics(payload["topics"])
        if "images" in payload:
            target["images"] = _sanitize_images(payload["images"])
        if "scheduled_at" in payload:
            target["scheduled_at"] = normalize_scheduled_at(str(payload["scheduled_at"] or ""))
        if "strategy_note" in payload:
            target["strategy_note"] = str(payload["strategy_note"] or "").strip()
        if "content_type" in payload:
            ct = str(payload["content_type"] or "").strip().lower()
            if ct not in VALID_CONTENT_TYPES:
                raise ValueError(f"不支持的内容类型: {ct}")
            target["content_type"] = ct
        if "require_human_approval" in payload and isinstance(payload["require_human_approval"], bool):
            target["require_human_approval"] = payload["require_human_approval"]

        if target["platform"] in ("xiaohongshu", "wechat") and not target.get("title"):
            raise ValueError("小红书和公众号稿件必须填写标题")

        # If user edited a previously approved/rejected/failed post and asked to
        # reopen (or the host dialogue guard forces it), restore the review queue.
        # published / ai_reviewing / awaiting_qr remain non-editable via the guard above.
        if payload.get("reopen") is True and target.get("status") in (
            "approved", "rejected", "ai_rejected", "failed"
        ):
            target["status"] = "pending_review"
            target["human_review"] = {"decision": None, "note": "", "reviewed_at": None}

        target["updated_at"] = now_str
        _write_raw_unlocked(orca_dir, doc, now=now)
        updated = dict(target)

    return _enrich_item(updated, now)


def review_assets(orca_dir, item):
    root = (Path(orca_dir) / ASSETS_DIRNAME).resolve()
    for image in item["images"]:
        path = (root / image).resolve()
        if not path.is_relative_to(root):
            raise ValueError("配图路径越界")
        yield path


def review_digest(orca_dir, item):
    fields = ("id", "created_at", "updated_at", "platform", "content_type", "require_human_approval",
              "title", "body", "topics", "images", "scheduled_at", "status")
    digest = hashlib.sha256(json.dumps([item.get(k) for k in fields]).encode())
    for path in review_assets(orca_dir, item):
        digest.update(hashlib.sha256(path.read_bytes()).digest())
    return digest.hexdigest()


def review_queue_item(
    orca_dir: str,
    item_id: str,
    decision: str,
    note: str = "",
    now_cst: datetime | None = None,
    *, expected_digest: str | None = None, expected_revision: str | None = None,
) -> dict[str, Any]:
    now = _now_cst(now_cst)
    now_str = now.strftime("%Y-%m-%d %H:%M:%S")
    norm = str(decision or "").strip().lower()
    if norm not in ("approved", "rejected", "pending"):
        raise ValueError("decision 必须为 approved、rejected 或 pending")

    with _QUEUE_LOCK:
        doc = _read_raw_unlocked(orca_dir)
        target = next((it for it in doc["items"] if it.get("id") == item_id), None)
        if target is None:
            raise KeyError(f"未找到计划稿: {item_id}")
        _check_revision(target, expected_revision)
        if expected_digest is not None and (
            target.get("status") != "pending_review"
            or review_digest(orca_dir, _enrich_item(target, now)) != expected_digest
        ):
            raise ValueError("稿件已发生变化，请重新审核")
        if target.get("status") in ("published", "ai_reviewing"):
            raise ValueError(f"当前状态 {target.get('status')} 无法变更审核状态")

        if norm == "approved":
            target["status"] = "approved"
            target["human_review"] = {"decision": "approved", "note": note.strip(), "reviewed_at": now_str}
        elif norm == "rejected":
            target["status"] = "rejected"
            target["human_review"] = {"decision": "rejected", "note": note.strip(), "reviewed_at": now_str}
        else:
            if target["status"] in ("failed", "ai_rejected"):
                _restart_review(target, now)
            target["status"] = "pending_review"
            target["human_review"] = {"decision": None, "note": note.strip(), "reviewed_at": None}

        target["updated_at"] = now_str
        _write_raw_unlocked(orca_dir, doc, now=now)
        updated = dict(target)

    return _enrich_item(updated, now)


def delete_queue_item(orca_dir: str, item_id: str, now_cst: datetime | None = None,
                      *, expected_revision: str | None = None) -> dict[str, Any]:
    now = _now_cst(now_cst)
    with _QUEUE_LOCK:
        doc = _read_raw_unlocked(orca_dir)
        idx = next((i for i, it in enumerate(doc["items"]) if it.get("id") == item_id), None)
        if idx is None:
            raise KeyError(f"未找到计划稿: {item_id}")
        _check_revision(doc["items"][idx], expected_revision)
        if doc["items"][idx].get("status") == "published":
            raise ValueError("已发布的稿件不可删除，以保留审计台账")
        removed = doc["items"].pop(idx)
        _write_raw_unlocked(orca_dir, doc, now=now)
    return removed


def get_queue_item(orca_dir: str, item_id: str, now_cst: datetime | None = None) -> dict[str, Any]:
    now = _now_cst(now_cst)
    with _QUEUE_LOCK:
        doc = _read_raw_unlocked(orca_dir)
    target = next((it for it in doc.get("items", []) if isinstance(it, dict) and it.get("id") == item_id), None)
    if target is None:
        raise KeyError(f"未找到计划稿: {item_id}")
    return _enrich_item(target, now)


def get_due_items(orca_dir: str, now_cst: datetime | None = None) -> list[dict[str, Any]]:
    data = load_queue(orca_dir, now_cst=now_cst)
    return [it for it in data["items"] if it.get("is_due")]
