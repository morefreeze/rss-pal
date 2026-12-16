"""Add live, local approval to self-contained Orca dashboard and article snapshots."""
import json
import re
from pathlib import Path


def with_review(html: str, item_id: str | None = None) -> str:
    if "function attachReview(" in html:
        return html
    script = Path(__file__).with_suffix(".js").read_text(encoding="utf-8")
    if item_id is not None:
        if not re.fullmatch(r"[a-zA-Z0-9_-]+", item_id):
            raise ValueError("Invalid review ID")
        script += f"\nattachReview({json.dumps(item_id)});"
    else:
        start = "function showArticle(qid, preserveScroll) {"
        end = 'document.getElementById("rv-back-btn").addEventListener'
        if html.count(start) != 1 or html.count(end) != 1:
            raise ValueError("Review template changed")
        html = html.replace(start, """let detachReview;
  function showArticle(qid, preserveScroll) {
    if (preserveScroll && detachReview && qid === currentArticleId) return;
    detachReview?.();
    detachReview = null;""")
        html = html.replace(end, """detachReview = attachReview(qid, () => {
      detachReview = null;
      showArticle(null);
      syncFromLocalConsole();
    }, syncFromLocalConsole);
    """ + end)
        html = html.replace('history.replaceState(null, "", "#");', '')
        html = html.replace('if (currentArticleId) {', 'if (currentArticleId && !detachReview) {')
        html = html.replace('点击标题或「页内预览」即时展开全文；点击「新标签页审批 ↗」在新标签页直接打开本机审批详情（支持全文阅读、配图放大、编辑与批准/驳回）。',
                            '点击标题或「页内审批」即可审稿。连接本机服务后可直接编辑、审批和顺延。')
        html = html.replace('本机驾驶舱（127.0.0.1:9987）审批后切回本页即自动同步最新状态', '审批后自动同步本机队列')
        html = html.replace('>页内预览</a>', '>页内审批</a>').replace('>新标签页审批 ↗</a>', '>本机打开 ↗</a>')
    html = html.replace('>在本机驾驶舱审批 / 编辑 ↗</a>', '>本机打开 ↗</a>')
    if '<body>' not in html:
        raise ValueError("Missing artifact body")
    if item_id is None:
        return html.replace('<body>', '<body>\n<script>\n' + script + '\n</script>', 1)
    return html.replace('</body>', '<script>\n' + script + '\n</script>\n</body>', 1)
