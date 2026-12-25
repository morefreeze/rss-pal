#!/usr/bin/env python3
"""Zero-token precheck: exit 0 only if at least one queued post can run."""
from __future__ import annotations

import json
from pathlib import Path
import sys
from datetime import datetime

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'growth-dashboard'))
from publish_queue import CST, blog_is_due, parse_cst_time

QUEUE_PATH = ROOT / '.orca-workflow' / 'publish-queue.json'
DUE_STATUSES = {'approved', 'pending_review'}


def requires_human_approval(item: dict) -> bool:
    platform = str(item.get('platform') or '').strip().lower()
    content_type = str(item.get('content_type') or '').strip().lower()
    if platform == 'blog' or content_type == 'comment':
        return True
    explicit = item.get('require_human_approval')
    if isinstance(explicit, bool):
        return explicit
    return content_type == 'long_form' or platform == 'wechat'


def is_due(item: dict, now: datetime) -> bool:
    platform = str(item.get('platform') or '').strip().lower()
    if platform == 'blog':
        return blog_is_due({**item, 'platform': platform}, now)
    status = item.get('status')
    if requires_human_approval(item):
        if status != 'approved':
            return False
    elif status not in DUE_STATUSES:
        return False
    scheduled = parse_cst_time(item.get('scheduled_at'))
    return (platform == 'wechat' and status == 'approved') or (scheduled is not None and scheduled <= now)


def main() -> int:
    try:
        doc = json.loads(QUEUE_PATH.read_text(encoding='utf-8'))
    except (OSError, ValueError):
        return 1
    now = datetime.now(CST)
    due = [f"{it.get('id')} ({it.get('platform')} / {it.get('status')} / {it.get('scheduled_at')})"
           for it in doc.get('items', []) if isinstance(it, dict) and is_due(it, now)]
    if not due:
        return 1
    print('DUE POSTS:', '; '.join(due))
    return 0


if __name__ == '__main__':
    sys.exit(main())
