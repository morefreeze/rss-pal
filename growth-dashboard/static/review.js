(function () {
  "use strict";

  const PLATFORM_LABELS = {
    xiaohongshu: "小红书",
    x: "X (Twitter)",
    jike: "即刻",
    wechat: "微信公众号",
  };

  let currentItem = null;
  let loadedAtMs = Date.now();
  let editMode = false;

  function notifyQueueChanged(itemId) {
    try {
      if (typeof BroadcastChannel !== "undefined") {
        const bc = new BroadcastChannel("rss-pal-queue-sync");
        bc.postMessage({ type: "queue_updated", id: itemId || "", at: Date.now() });
        bc.close();
      }
    } catch (_) {}
    try {
      window.localStorage.setItem("rss_pal_queue_sync", JSON.stringify({ id: itemId || "", at: Date.now() }));
    } catch (_) {}
  }

  function esc(val) {
    return String(val ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#39;");
  }

  function getItemId() {
    const m = window.location.pathname.match(/^\/review\/([^/]+)\/?$/);
    if (m && m[1]) return decodeURIComponent(m[1]);
    const qs = new URLSearchParams(window.location.search);
    return (qs.get("id") || "").trim();
  }

  function formatDuration(seconds) {
    const s = Math.max(0, Math.floor(seconds));
    if (s <= 0) return "已到预设时间";
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    if (h >= 24) {
      return `还剩 ${Math.floor(h / 24)}天 ${h % 24}时 ${m}分`;
    }
    if (h > 0) return `还剩 ${h}时 ${String(m).padStart(2, "0")}分`;
    return `还剩 ${m}分`;
  }

  function statusMeta(item) {
    const st = item.status || "pending_review";
    if (st === "pending_review") {
      if (item.awaiting_human_approval) {
        return { label: "已到点 · 必须人工批准", cls: "state-warn" };
      }
      if (item.require_human_approval) {
        return { label: "长文 · 待人工批准", cls: "state-warn" };
      }
      return item.is_due
        ? { label: "已到点 · 待 Reviewer 盲审", cls: "state-warn" }
        : { label: "待你 Review", cls: "state-warn" };
    }
    if (st === "approved") return { label: "人工已批准", cls: "state-ok" };
    if (st === "ai_reviewing") return { label: "独立 Reviewer 审核中", cls: "state-warn" };
    if (st === "ai_approved") return { label: "Reviewer 批准 · 待发", cls: "state-ok" };
    if (st === "rejected") return { label: "已人工驳回", cls: "state-danger" };
    if (st === "ai_rejected") return { label: "Reviewer 拦截", cls: "state-danger" };
    if (st === "published") return { label: "已发布", cls: "state-ok" };
    if (st === "awaiting_qr") return { label: "已存草稿 · 待扫码", cls: "state-warn" };
    if (st === "failed") return { label: "发布失败", cls: "state-danger" };
    return { label: st, cls: "state-neutral" };
  }

  function showAlert(msg, isWarn) {
    const el = document.getElementById("review-alert");
    if (!msg) {
      el.classList.add("is-hidden");
      el.textContent = "";
      return;
    }
    el.classList.remove("is-hidden");
    el.classList.toggle("is-warn", Boolean(isWarn));
    el.textContent = msg;
  }

  function render() {
    const root = document.getElementById("review-root");
    root.classList.remove("review-loading");
    if (!currentItem) {
      root.innerHTML = `<section class="panel"><div class="empty-cell">未找到该待审批稿件。</div></section>`;
      return;
    }

    const it = currentItem;
    const basePf = PLATFORM_LABELS[it.platform] || it.platform;
    const pf =
      it.content_type === "long_form"
        ? `${basePf} · 长文${it.thread_segment_count ? ` (${it.thread_segment_count}段)` : ""}`
        : basePf;
    const st = statusMeta(it);
    const elapsed = Math.max(0, Math.floor((Date.now() - loadedAtMs) / 1000));
    const remSec =
      it.remaining_seconds !== null && it.remaining_seconds !== undefined
        ? Math.max(0, it.remaining_seconds - elapsed)
        : null;
    const countdown = ["published", "awaiting_qr"].includes(it.status)
      ? ""
      : remSec !== null
        ? formatDuration(remSec)
        : "";

    document.title = `${it.title || it.id} · 稿件审批`;
    document.getElementById("review-breadcrumb").textContent = `${pf} · 预设 ${it.scheduled_at} CST`;

    const warnings = it.compliance_warnings || [];
    const lintHtml = warnings.length
      ? `<div class="q-meta-box is-warn"><strong>合规预检警告：</strong>${esc(warnings.join("；"))}</div>`
      : `<div class="q-meta-box is-ok"><strong>合规预检通过：</strong>无违规外链、域名点号或高危站外导流词</div>`;

    const hr = it.human_review || {};
    const hrHtml = hr.reviewed_at
      ? `<div class="q-meta-box ${hr.decision === "rejected" ? "is-danger" : "is-ok"}"><strong>人工 Review（${esc(
          hr.reviewed_at
        )}）：</strong>${hr.decision === "approved" ? "已批准发布" : "已驳回/暂缓"}${
          hr.note ? ` — ${esc(hr.note)}` : ""
        }</div>`
      : it.require_human_approval
        ? `<div class="q-meta-box is-warn"><strong>人工 Review（必填）：</strong>长文稿件必须由你在看板点击「批准」才会发布；到达 ${esc(
            it.scheduled_at
          )} CST 若仍未批准，发布执行器将暂停等待，不走 AI 自动盲审放行。</div>`
        : `<div class="q-meta-box"><strong>人工 Review：</strong>尚未审核（若到达 ${esc(
            it.scheduled_at
          )} CST 仍未审核，15 分钟计划发布执行器将自动发起独立只读 Reviewer 盲审，仅获 APPROVE 才发布）</div>`;

    const ar = it.ai_review || {};
    const arHtml = ar.reviewed_at
      ? `<div class="q-meta-box ${ar.decision === "APPROVE" ? "is-ok" : "is-danger"}"><strong>独立 Reviewer（${esc(
          ar.reviewer || "readonly-reviewer"
        )} · ${esc(ar.reviewed_at)}）：${esc(ar.decision || "")}</strong>${
          ar.summary ? ` — ${esc(ar.summary)}` : ""
        }${
          (ar.checklist || []).length
            ? `<ul class="review-checklist">${ar.checklist.map((c) => `<li>${esc(c)}</li>`).join("")}</ul>`
            : ""
        }</div>`
      : "";

    const pr = it.publish_result || {};
    const prHtml =
      pr.published_at || pr.error
        ? `<div class="q-meta-box ${pr.error ? "is-danger" : "is-ok"}">${
            pr.error
              ? `<strong>发布失败：</strong>${esc(pr.error)}`
              : `<strong>已于 ${esc(pr.published_at)} 发布</strong>${
                  pr.audit_status ? ` · ${esc(pr.audit_status)}` : ""
                }${
                  pr.url
                    ? ` · <a class="text-link" href="${esc(pr.url)}" target="_blank" rel="noreferrer">查看已发原文 ↗</a>`
                    : ""
                }`
          }</div>`
        : "";

    const galleryHtml = (it.image_urls || []).length
      ? `
        <section class="panel">
          <div class="panel-head">
            <div>
              <h2>配图与卡片全尺寸预览（${it.image_urls.length} 张）</h2>
              <p class="muted">点击任意图片可放大至全屏检查文案与排版细节</p>
            </div>
          </div>
          <div class="review-gallery${it.image_urls.length === 1 ? " is-single" : ""}">
            ${it.image_urls
              .map(
                (u, i) => `
                  <figure class="review-figure">
                    <button type="button" class="review-fig-btn" data-lightbox-src="${esc(u)}" data-lightbox-cap="${esc(
                      `${it.title || pf} · 图 ${i + 1}/${it.image_urls.length}`
                    )}">
                      <img src="${esc(u)}" alt="配图 ${i + 1}" />
                    </button>
                    <figcaption>图 ${i + 1} / ${it.image_urls.length}</figcaption>
                  </figure>
                `
              )
              .join("")}
          </div>
        </section>
      `
      : "";

    const isFinal = ["published", "ai_reviewing"].includes(it.status);
    const titleLenNote =
      it.platform === "xiaohongshu"
        ? `标题 ${(it.title || "").length}/20 字`
        : it.platform === "wechat"
          ? `标题 ${(it.title || "").length}/64 字`
          : "";

    const mainContentHtml = editMode
      ? `
        <section class="panel">
          <div class="panel-head">
            <div>
              <h2>编辑待审批稿件与发布时间</h2>
              <p class="muted">保存后若原为驳回/失败状态将自动恢复为「待你 Review」</p>
            </div>
          </div>
          <form id="inline-edit-form" class="modal-form">
            <div class="form-row-2">
              <label class="form-field">
                <span>发布平台</span>
                <select id="ef-platform">
                  <option value="xiaohongshu"${it.platform === "xiaohongshu" ? " selected" : ""}>小红书</option>
                  <option value="x"${it.platform === "x" ? " selected" : ""}>X (Twitter)</option>
                  <option value="jike"${it.platform === "jike" ? " selected" : ""}>即刻</option>
                  <option value="wechat"${it.platform === "wechat" ? " selected" : ""}>微信公众号</option>
                </select>
              </label>
              <label class="form-field">
                <span>预设发布时间（北京时间）</span>
                <input type="datetime-local" id="ef-scheduled" value="${esc((it.scheduled_at || "").replace(" ", "T").slice(0, 16))}" required />
              </label>
            </div>
            <label class="form-field">
              <span>标题</span>
              <input type="text" id="ef-title" value="${esc(it.title || "")}" />
            </label>
            <label class="form-field">
              <span>正文全文</span>
              <textarea id="ef-body" rows="14" required>${esc(it.body || "")}</textarea>
            </label>
            <div class="form-row-2">
              <label class="form-field">
                <span>话题标签（逗号分隔）</span>
                <input type="text" id="ef-topics" value="${esc((it.topics || []).join(", "))}" />
              </label>
              <label class="form-field">
                <span>运营排期备注</span>
                <input type="text" id="ef-strategy" value="${esc(it.strategy_note || "")}" />
              </label>
            </div>
            <div class="modal-actions">
              <button type="button" class="btn-ghost" id="ef-cancel">取消编辑</button>
              <button type="submit" class="btn-primary" id="ef-save">保存修改</button>
            </div>
          </form>
        </section>
      `
      : `
        <section class="panel review-article-panel">
          <div class="review-article-head">
            <div class="q-badges">
              <span class="q-platform pf-${esc(it.platform)}">${esc(pf)}</span>
              <span class="state-tag ${st.cls}">${esc(st.label)}</span>
              ${titleLenNote ? `<span class="state-tag state-neutral">${esc(titleLenNote)}</span>` : ""}
              <span class="state-tag state-neutral">正文 ${(it.body || "").length} 字</span>
            </div>
            <div class="review-sched-box">
              <strong>预设发送：${esc(it.scheduled_at)} CST</strong>
              ${countdown ? `<span class="muted">（${esc(countdown)}）</span>` : ""}
            </div>
          </div>

          ${it.title ? `<h1 class="review-title">${esc(it.title)}</h1>` : ""}
          ${it.strategy_note ? `<p class="review-strategy">排期策略：${esc(it.strategy_note)}</p>` : ""}

          <div class="review-body-full">${esc(it.body || "")}</div>

          ${
            (it.topics || []).length
              ? `<div class="q-topics" style="margin-top:14px">${it.topics
                  .map((t) => `<span class="q-topic">#${esc(t)}</span>`)
                  .join("")}</div>`
              : ""
          }
        </section>
      `;

    const decisionPanelHtml = isFinal
      ? ""
      : `
        <section class="panel review-decision-panel">
          <div class="panel-head">
            <div>
              <h2>审批决策操作</h2>
              <p class="muted">批准后到点将由 15 分钟计划发布执行器直接发布；驳回后不会发出，并可在备注中留下改写方向</p>
            </div>
          </div>
          <label class="form-field" style="margin-bottom:12px">
            <span>审批备注 / 修改意见（选填）</span>
            <input type="text" id="review-note-input" value="${esc(hr.note || "")}" placeholder="例如：封面标题再直接一点 / 同意按时发出" />
          </label>
          <div class="review-decision-actions">
            <div class="q-actions-left">
              <button type="button" class="btn-approve" id="act-approve"${it.status === "approved" ? " disabled" : ""}>✓ 批准按时发布</button>
              <button type="button" class="btn-reject" id="act-reject"${it.status === "rejected" ? " disabled" : ""}>✕ 驳回 / 暂缓</button>
              ${
                it.status !== "pending_review"
                  ? `<button type="button" class="btn-ghost" id="act-pending">恢复为待 Review</button>`
                  : ""
              }
            </div>
            <div class="q-actions-right">
              <button type="button" class="btn-secondary" id="act-edit">${editMode ? "退出编辑" : "编辑稿件 / 改时间"}</button>
              <button type="button" class="btn-ghost" id="act-delete">删除计划稿</button>
            </div>
          </div>
        </section>
      `;

    root.innerHTML = `
      ${mainContentHtml}
      ${galleryHtml}
      <section class="panel">
        <div class="panel-head">
          <div>
            <h2>合规预检与审核记录</h2>
            <p class="muted">稿件 ID：${esc(it.id)} · 创建于 ${esc(it.created_at || "--")} · 更新于 ${esc(it.updated_at || "--")}</p>
          </div>
        </div>
        <div class="review-records">
          ${lintHtml}
          ${hrHtml}
          ${arHtml}
          ${prHtml}
        </div>
      </section>
      ${decisionPanelHtml}
    `;

    bindActions();
  }

  function bindActions() {
    const root = document.getElementById("review-root");
    root.querySelectorAll("button[data-lightbox-src]").forEach((btn) => {
      btn.addEventListener("click", () => {
        document.getElementById("lightbox-img").src = btn.getAttribute("data-lightbox-src");
        document.getElementById("lightbox-caption").textContent = btn.getAttribute("data-lightbox-cap") || "";
        document.getElementById("lightbox-modal").classList.remove("is-hidden");
      });
    });

    const approveBtn = document.getElementById("act-approve");
    const rejectBtn = document.getElementById("act-reject");
    const pendingBtn = document.getElementById("act-pending");
    const editBtn = document.getElementById("act-edit");
    const deleteBtn = document.getElementById("act-delete");

    if (approveBtn) approveBtn.addEventListener("click", () => doReview("approved"));
    if (rejectBtn) rejectBtn.addEventListener("click", () => doReview("rejected"));
    if (pendingBtn) pendingBtn.addEventListener("click", () => doReview("pending"));
    if (editBtn) {
      editBtn.addEventListener("click", () => {
        editMode = !editMode;
        render();
      });
    }
    if (deleteBtn) {
      deleteBtn.addEventListener("click", async () => {
        if (!window.confirm(`确认删除计划稿「${currentItem.title || currentItem.id}」？`)) return;
        try {
          const resp = await fetch(`/api/queue/${encodeURIComponent(currentItem.id)}`, { method: "DELETE" });
          const data = await resp.json();
          if (!resp.ok || !data.ok) throw new Error(data.error || `HTTP ${resp.status}`);
          notifyQueueChanged(currentItem.id);
          showAlert("已删除该计划稿，正在返回驾驶舱...", true);
          setTimeout(() => {
            window.location.href = "/";
          }, 600);
        } catch (err) {
          showAlert(`删除失败：${err.message}`, false);
        }
      });
    }

    const form = document.getElementById("inline-edit-form");
    if (form) {
      document.getElementById("ef-cancel").addEventListener("click", () => {
        editMode = false;
        render();
      });
      form.addEventListener("submit", async (e) => {
        e.preventDefault();
        const saveBtn = document.getElementById("ef-save");
        saveBtn.disabled = true;
        showAlert("", false);
        try {
          const body = {
            platform: document.getElementById("ef-platform").value,
            scheduled_at: document.getElementById("ef-scheduled").value.replace("T", " "),
            title: document.getElementById("ef-title").value.trim(),
            body: document.getElementById("ef-body").value.trim(),
            topics: document.getElementById("ef-topics").value.trim(),
            strategy_note: document.getElementById("ef-strategy").value.trim(),
            reopen: true,
          };
          const resp = await fetch(`/api/queue/${encodeURIComponent(currentItem.id)}`, {
            method: "PATCH",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify(body),
          });
          const data = await resp.json();
          if (!resp.ok || !data.ok) throw new Error(data.error || `HTTP ${resp.status}`);
          currentItem = data.item;
          loadedAtMs = Date.now();
          editMode = false;
          notifyQueueChanged(currentItem.id);
          showAlert("稿件修改已保存。", true);
          render();
        } catch (err) {
          showAlert(`保存失败：${err.message}`, false);
          saveBtn.disabled = false;
        }
      });
    }
  }

  async function doReview(decision) {
    const noteEl = document.getElementById("review-note-input");
    const note = noteEl ? noteEl.value.trim() : "";
    showAlert("", false);
    try {
      const resp = await fetch(`/api/queue/${encodeURIComponent(currentItem.id)}/review`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ decision, note }),
      });
      const data = await resp.json();
      if (!resp.ok || !data.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      currentItem = data.item;
      loadedAtMs = Date.now();
      notifyQueueChanged(currentItem.id);
      const label = decision === "approved" ? "已批准该稿件按时发布。" : decision === "rejected" ? "已驳回/暂缓该稿件，到点不会发布。" : "已恢复为待 Review 状态。";
      showAlert(label, true);
      render();
    } catch (err) {
      showAlert(`审核提交失败：${err.message}`, false);
    }
  }

  async function loadItem() {
    const itemId = getItemId();
    if (!itemId) {
      showAlert("URL 缺少稿件 ID。", false);
      currentItem = null;
      render();
      return;
    }
    const reloadBtn = document.getElementById("review-reload-btn");
    reloadBtn.disabled = true;
    try {
      const resp = await fetch(`/api/queue/${encodeURIComponent(itemId)}`);
      const data = await resp.json();
      if (!resp.ok || !data.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      currentItem = data.item;
      loadedAtMs = Date.now();
      render();
    } catch (err) {
      showAlert(`加载稿件失败：${err.message}`, false);
      currentItem = null;
      render();
    } finally {
      reloadBtn.disabled = false;
    }
  }

  document.getElementById("review-reload-btn").addEventListener("click", loadItem);
  window.addEventListener("focus", () => {
    if (!editMode && currentItem) loadItem();
  });
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible" && !editMode && currentItem) loadItem();
  });
  document.getElementById("lightbox-close").addEventListener("click", () => {
    document.getElementById("lightbox-modal").classList.add("is-hidden");
  });
  document.getElementById("lightbox-modal").addEventListener("click", (e) => {
    if (e.target.id === "lightbox-modal") {
      document.getElementById("lightbox-modal").classList.add("is-hidden");
    }
  });

  const boot = window.__REVIEW_BOOTSTRAP__;
  if (boot && boot.item) {
    currentItem = boot.item;
    loadedAtMs = Date.now();
    render();
  } else if (boot && boot.error) {
    showAlert(`加载稿件失败：${boot.error}`, false);
    currentItem = null;
    render();
  } else {
    loadItem();
  }
})();
