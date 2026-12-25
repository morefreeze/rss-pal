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
from urllib.parse import urlsplit

CST = timezone(timedelta(hours=8))
QUEUE_FILENAME = "publish-queue.json"
ASSETS_DIRNAME = "queue-assets"

# Platforms whose drafts are外发评论/回复 by default. Any of them is still a
# safe default: comments always require human approval, so over-gating is fine.
COMMENT_PLATFORMS = {"zhihu", "juejin", "hellogithub", "reddit", "hackernews", "sspai", "v2ex"}
VALID_PLATFORMS = {"xiaohongshu", "x", "x_en", "jike", "wechat", "blog"} | COMMENT_PLATFORMS
BLOG_FIELDS = ("slug", "category", "description")
BLOG_SLUG = re.compile(r"[a-z0-9]+(?:-[a-z0-9]+)*")
BLOG_WECHAT_MARKERS = ("mmbiz.qpic.cn", "阅读原文", "点个在看", "点击关注公众号", "长按扫码")
BLOG_ACTIVE_STATUSES = {"pending_review", "approved", "published"}
VALID_CONTENT_TYPES = {"short", "long_form", "comment"}

# Optional context fields that describe the target thread/comment being replied to.
TARGET_FIELDS = ("target_url", "target_id", "target_title", "target_context", "target_author")
TARGET_TEXT_LIMITS = {
    "target_id": 200,
    "target_title": 300,
    "target_context": 2000,
    "target_author": 100,
}
TARGET_URL_MAX = 2048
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

# AI-flavored filler that reads as a bot in public comment threads.
_COMMENT_CLICHE_PATTERNS: list[tuple[re.Pattern[str], str]] = [
    (re.compile(r"作为一个(?:AI|人工智能)|作为 ?AI|语言模型|我无法|希望对你有帮助|希望这(?:篇|个)回答"),
     "评论含明显 AI 腔套话，建议改成真人口吻"),
    (re.compile(r"(?:首先|其次|总之|综上|总而言之)[，,]|^\s*\d+[.、)]\s*", re.MULTILINE),
     "评论像结构化长文，评论区更适合一两句自然表达"),
    (re.compile(r"(?:点赞|关注|收藏|转发)(?:一下|我)?[，,！!]?\s*$"), "结尾带求赞/求关注话术，容易被判营销"),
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


def parse_blog_time(raw: str | None) -> datetime | None:
    if not isinstance(raw, str) or not re.match(r"^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}", raw.strip()):
        return None
    try:
        return _now_cst(datetime.fromisoformat(raw.strip().replace("Z", "+00:00")))
    except ValueError:
        return None


def _normalize_blog_schedule(raw: str) -> str:
    dt = parse_blog_time(raw)
    if dt is None:
        raise ValueError("scheduled_at 必须为 ISO 时间（默认北京时间）")
    timespec = "microseconds" if dt.microsecond else "seconds" if dt.second else "minutes"
    return dt.replace(tzinfo=None).isoformat(sep=" ", timespec=timespec)


def blog_is_due(item: dict[str, Any], now: datetime) -> bool:
    review = item.get("human_review")
    scheduled = parse_blog_time(item.get("scheduled_at"))
    return bool(item.get("platform") == "blog" and item.get("status") == "approved"
                and isinstance(review, dict) and review.get("decision") == "approved"
                and scheduled is not None and scheduled <= _now_cst(now))


def sanitize_blog_fields(source: dict[str, Any], *, strict: bool = False) -> dict[str, str]:
    result = {}
    for key, limit in (("slug", 120), ("category", 100), ("description", 500)):
        value = source.get(key)
        text = value.strip() if isinstance(value, str) else ""
        if value is not None and (not isinstance(value, str) or len(text) > limit
                                  or (value and value.splitlines() != [value])
                                  or any(ord(c) < 32 or ord(c) == 127 for c in value)
                                  or (key == "slug" and text and not BLOG_SLUG.fullmatch(text))):
            if strict:
                raise ValueError(f"博客 {key} 格式不合法（单行文本，上限 {limit} 字符；slug 仅限小写字母、数字和连字符）")
            text = ""
        result[key] = text or ("projects" if key == "category" else "")
    return result


def blog_wechat_markers(text: str) -> list[str]:
    return [marker for marker in BLOG_WECHAT_MARKERS if marker in text.lower()]


def blog_frequency(items, at: datetime, *, statuses=BLOG_ACTIVE_STATUSES) -> tuple[int, int]:
    day = _now_cst(at).date()
    monday = day - timedelta(days=day.weekday())
    week_count = day_count = 0
    for item in items:
        if not isinstance(item, dict) or item.get("platform") != "blog" or item.get("status") not in statuses:
            continue
        result = item.get("publish_result")
        actual = result.get("published_at") if item["status"] == "published" and isinstance(result, dict) else None
        when = parse_blog_time(actual) or parse_blog_time(item.get("scheduled_at"))
        if when:
            week_count += monday <= when.date() < monday + timedelta(days=7)
            day_count += when.date() == day
    return week_count, day_count


def normalize_scheduled_at(raw: str) -> str:
    dt = parse_cst_time(raw)
    if dt is None:
        raise ValueError("scheduled_at 必须为 YYYY-MM-DD HH:MM 格式（北京时间）")
    return dt.strftime("%Y-%m-%d %H:%M")


# Weekday names indexed by ``datetime.weekday()`` (Monday == 0).
WEEKDAY_CN = ("周一", "周二", "周三", "周四", "周五", "周六", "周日")


def format_cst_with_weekday(raw: str | None, *, with_suffix: bool = False) -> str:
    """Render a Beijing-time timestamp with its Chinese weekday for display.

    Storage/API/edit formats stay ``YYYY-MM-DD HH:MM``; this helper only ever
    shapes text for humans. The weekday is derived from the CST-aware parsed
    datetime, so the container's UTC local timezone cannot shift it across a
    day boundary. Invalid or empty input degrades safely to the original text.
    """
    if raw is None:
        return ""
    text = str(raw).strip()
    if not text:
        return ""
    dt = parse_cst_time(text) or parse_blog_time(text)
    if dt is None:
        return text
    rendered = f"{dt.strftime('%Y-%m-%d')}（{WEEKDAY_CN[dt.weekday()]}）{dt.strftime('%H:%M')}"
    return rendered + " 北京时间" if with_suffix else rendered


def _x_weighted_len(text: str) -> int:
    return sum(2 if "\u4e00" <= ch <= "\u9fff" else 1 for ch in text)


def _split_x_thread(body: str) -> list[str]:
    parts = [seg.strip() for seg in re.split(r"(?m)^\s*---\s*$", body) if seg.strip()]
    return parts if parts else ([body.strip()] if body.strip() else [])


def resolve_content_type(item: dict[str, Any]) -> str:
    raw = str(item.get("content_type") or "").strip().lower()
    if raw in VALID_CONTENT_TYPES:
        return raw
    platform = str(item.get("platform") or "").strip().lower()
    if platform in ("wechat", "blog"):
        return "long_form"
    if platform in COMMENT_PLATFORMS:
        return "comment"
    return "short"


def requires_human_approval(item: dict[str, Any]) -> bool:
    """Blog posts and comments can never be AI-auto-approved."""
    if str(item.get("platform") or "").strip().lower() == "blog" or resolve_content_type(item) == "comment":
        return True
    explicit = item.get("require_human_approval")
    if isinstance(explicit, bool):
        return explicit
    return resolve_content_type(item) == "long_form" or str(item.get("platform") or "").strip().lower() == "wechat"


def _validate_target_url(raw: Any) -> str:
    text = str(raw or "").strip()
    if not text:
        return ""
    if len(text) > TARGET_URL_MAX:
        raise ValueError(f"target_url 过长（上限 {TARGET_URL_MAX} 字符）")
    parsed = urlsplit(text)
    if parsed.scheme.lower() not in ("http", "https") or not parsed.netloc:
        raise ValueError("target_url 必须为 http/https 绝对地址")
    return text


def _clean_target_text(raw: Any, limit: int) -> str:
    text = str(raw or "").strip()
    return text[:limit] if len(text) > limit else text


def sanitize_target_fields(source: dict[str, Any], *, strict: bool = False) -> dict[str, str]:
    """Return the normalized target_* fields (never raises unless ``strict``)."""
    if not isinstance(source, dict):
        source = {}
    try:
        url = _validate_target_url(source.get("target_url"))
    except ValueError:
        if strict:
            raise
        url = ""
    out = {"target_url": url}
    for key in TARGET_FIELDS[1:]:
        out[key] = _clean_target_text(source.get(key), TARGET_TEXT_LIMITS[key])
    return out


def _comment_warnings(item: dict[str, Any]) -> list[str]:
    """Gentle, non-blocking reminders for an outbound comment draft."""
    warnings: list[str] = []
    platform = str(item.get("platform") or "").strip().lower()
    body = str(item.get("body") or "").strip()
    target_url = str(item.get("target_url") or "").strip()
    target_title = str(item.get("target_title") or item.get("title") or "").strip()
    if not target_url:
        warnings.append("评论稿件建议填写 target_url（目标原帖链接），方便审批人核对上下文")
    if not target_title:
        warnings.append("评论稿件建议填写 target_title（原帖标题），审批卡片会展示给审核人")
    if not str(item.get("target_context") or "").strip():
        warnings.append("建议补充 target_context（原帖上下文摘要），减少断章取义的风险")
    if len(body) > 1000:
        warnings.append(f"评论草稿较长（{len(body)} 字），建议精简到更像真人说话的篇幅")
    if platform in ("x", "x_en") and _x_weighted_len(body) > 280:
        warnings.append("X 评论加权长度超过 280 字符上限，建议精简")
    for pat, msg in _COMMENT_CLICHE_PATTERNS:
        if pat.search(body):
            warnings.append(msg)
    return warnings


def lint_queue_item(item: dict[str, Any], items=()) -> list[str]:
    """Return non-fatal compliance warnings for an item (strict for Xiaohongshu)."""
    warnings: list[str] = []
    platform = str(item.get("platform") or "")
    content_type = resolve_content_type(item)
    title = str(item.get("title") or "").strip()
    body = str(item.get("body") or "").strip()

    if platform == "blog":
        for key in ("title", "slug", "description"):
            if not str(item.get(key) or "").strip():
                warnings.append(f"博客稿件缺少 {key}")
        for marker in blog_wechat_markers(body):
            warnings.append(f"博客正文残留公众号专用内容：{marker}")
        if not re.search(r"(?m)^ {0,3}##[ \t]+\S", body):
            warnings.append("博客正文缺少 ## 二级标题，建议用小节组织内容")
        scheduled = parse_blog_time(item.get("scheduled_at"))
        if scheduled and item.get("status") in BLOG_ACTIVE_STATUSES:
            week, day = blog_frequency(items, scheduled)
            if week > 3:
                warnings.append(f"博客北京时间同一自然周（周一–周日）已有 {week} 篇，上限 3 篇，建议每周 2–3 篇")
            if day > 1:
                warnings.append(f"博客北京时间同一天已有 {day} 篇，上限 1 篇，请调整排期")
    elif content_type == "comment":
        warnings.extend(_comment_warnings(item))
    elif platform == "xiaohongshu":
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


def _enrich_item(item: dict[str, Any], now: datetime, items=()) -> dict[str, Any]:
    out = dict(item)
    out["revision"] = _revision(item)
    out.update(sanitize_target_fields(out))
    blog = out.get("platform") == "blog"
    if blog:
        out.update(sanitize_blog_fields(out))
    content_type = resolve_content_type(out)
    req_human = requires_human_approval(out)
    sched_dt = (parse_blog_time if blog else parse_cst_time)(out.get("scheduled_at"))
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
        if blog:
            is_due = blog_is_due(out, now)
            awaiting_human_approval = sched_dt <= now and status == "pending_review"

    images = _sanitize_images(out.get("images"))
    out["content_type"] = content_type
    out["require_human_approval"] = req_human
    out["images"] = images
    out["image_urls"] = [f"/api/queue-assets/{rel}" for rel in images]
    out["topics"] = _sanitize_topics(out.get("topics", out.get("tags") if blog else None))
    out["remaining_seconds"] = remaining_sec
    out["is_due"] = is_due
    out["awaiting_human_approval"] = awaiting_human_approval
    out["within_3d"] = within_3d
    if out.get("platform") in ("x", "x_en") and content_type == "long_form":
        out["thread_segment_count"] = len(_split_x_thread(str(out.get("body") or "")))
    out["compliance_warnings"] = lint_queue_item(out, items)
    out["can_edit"] = status in EDITABLE_STATUSES
    out["next_cycle_at"] = _next_cycle(item, now)
    return out


def load_queue(orca_dir: str, now_cst: datetime | None = None) -> dict[str, Any]:
    now = _now_cst(now_cst)
    with _QUEUE_LOCK:
        doc = _read_raw_unlocked(orca_dir)
    raw_items = doc.get("items", [])
    enriched = [_enrich_item(it, now, raw_items) for it in raw_items if isinstance(it, dict)]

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
    parser = parse_blog_time if item.get("platform") == "blog" else parse_cst_time
    original = parser(item.get("scheduled_at"))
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
    content_type_hint = str(payload.get("content_type") or "").strip().lower()
    if (content_type_hint != "comment" and platform in ("xiaohongshu", "wechat") and not title):
        raise ValueError("小红书和公众号稿件必须填写标题")

    scheduled_at = (_normalize_blog_schedule(payload.get("scheduled_at")) if platform == "blog"
                    else normalize_scheduled_at(str(payload.get("scheduled_at") or "")))
    status = str(payload.get("status") or "pending_review").strip()
    if status not in ("pending_review", "approved"):
        status = "pending_review"

    now_str = now.strftime("%Y-%m-%d %H:%M:%S")
    item_id = str(payload.get("id") or "").strip()
    if not item_id or not re.match(r"^[a-zA-Z0-9_-]{4,64}$", item_id):
        stamp = (parse_blog_time if platform == "blog" else parse_cst_time)(scheduled_at).strftime("%Y%m%d-%H%M")
        item_id = f"post-{stamp}-{platform}-{uuid.uuid4().hex[:6]}"

    content_type = resolve_content_type({"platform": platform, "content_type": payload.get("content_type")})
    req_human = requires_human_approval(
        {
            "platform": platform,
            "content_type": content_type,
            "require_human_approval": payload.get("require_human_approval"),
        }
    )
    # Blog and comment drafts must go through the Feishu/web review path.
    if platform == "blog" or content_type == "comment":
        status = "pending_review"
    targets = sanitize_target_fields(payload, strict=True)
    blog_fields = sanitize_blog_fields(payload, strict=True) if platform == "blog" else {}
    topics = payload.get("topics")
    if platform == "blog" and topics is None:
        topics = payload.get("tags")

    item: dict[str, Any] = {
        "id": item_id,
        "platform": platform,
        "content_type": content_type,
        "require_human_approval": req_human,
        "title": title,
        "body": body,
        "topics": _sanitize_topics(topics),
        "images": _sanitize_images(payload.get("images")),
        **targets,
        **blog_fields,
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

    return _enrich_item(item, now, doc["items"])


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
        original = dict(target)
        was_blog = target.get("platform") == "blog"
        was_comment = resolve_content_type(target) == "comment"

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
                   and (parse_blog_time if was_blog else parse_cst_time)(other.get("scheduled_at")) == parse_cst_time(next_at)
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
        blog = target.get("platform") == "blog"
        if blog:
            fields = {key: payload.get(key, target.get(key)) for key in BLOG_FIELDS}
            target.update(sanitize_blog_fields(fields, strict=True))
        elif was_blog:
            for key in BLOG_FIELDS:
                target.pop(key, None)
        if "topics" in payload or (blog and "tags" in payload):
            target["topics"] = _sanitize_topics(payload.get("topics", payload.get("tags")))
            if blog:
                target.pop("tags", None)
        if "images" in payload:
            target["images"] = _sanitize_images(payload["images"])
        if "scheduled_at" in payload:
            target["scheduled_at"] = (_normalize_blog_schedule(payload["scheduled_at"]) if blog
                                      else normalize_scheduled_at(str(payload["scheduled_at"] or "")))
        if "strategy_note" in payload:
            target["strategy_note"] = str(payload["strategy_note"] or "").strip()
        if "content_type" in payload:
            ct = str(payload["content_type"] or "").strip().lower()
            if ct not in VALID_CONTENT_TYPES:
                raise ValueError(f"不支持的内容类型: {ct}")
            target["content_type"] = ct
        if "require_human_approval" in payload and isinstance(payload["require_human_approval"], bool):
            target["require_human_approval"] = payload["require_human_approval"]
        if any(field in payload for field in TARGET_FIELDS):
            target.update(sanitize_target_fields(
                {**{k: target.get(k) for k in TARGET_FIELDS},
                 **{k: payload[k] for k in TARGET_FIELDS if k in payload}},
                strict=True,
            ))
        # Hard gate: comment drafts always require human approval, including
        # legacy records edited through this path or the dialogue agent.
        if was_comment and resolve_content_type(target) != "comment":
            raise ValueError("评论稿件不能改为普通帖（否则会绕过人工审批），如需改类型请删除后重建")
        if blog or resolve_content_type(target) == "comment":
            target["require_human_approval"] = True

        if (resolve_content_type(target) != "comment"
                and target["platform"] in ("xiaohongshu", "wechat") and not target.get("title")):
            raise ValueError("小红书和公众号稿件必须填写标题")

        # If user edited a previously approved/rejected/failed post and asked to
        # reopen (or the host dialogue guard forces it), restore the review queue.
        # published / ai_reviewing / awaiting_qr remain non-editable via the guard above.
        if (payload.get("reopen") is True or ((blog or was_blog) and target != original)) and target.get("status") in (
            "approved", "rejected", "ai_rejected", "failed"
        ):
            target["status"] = "pending_review"
            target["human_review"] = {"decision": None, "note": "", "reviewed_at": None}

        target["updated_at"] = now_str
        _write_raw_unlocked(orca_dir, doc, now=now)
        updated = dict(target)

    return _enrich_item(updated, now, doc["items"])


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
    # Only comment drafts fold the target thread into the digest so existing
    # non-comment topics keep their stored digests across this upgrade.
    if str(item.get("content_type") or "").strip().lower() == "comment":
        fields = fields + TARGET_FIELDS
    if item.get("platform") == "blog":
        item = {**item, **sanitize_blog_fields(item, strict=True)}
        fields += BLOG_FIELDS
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

    return _enrich_item(updated, now, doc["items"])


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
    return _enrich_item(target, now, doc["items"])


def get_due_items(orca_dir: str, now_cst: datetime | None = None) -> list[dict[str, Any]]:
    data = load_queue(orca_dir, now_cst=now_cst)
    return [it for it in data["items"] if it.get("is_due")]
