(function () {
  "use strict";

  const PLATFORM_LABELS = {
    xiaohongshu: "小红书",
    x: "X 中文 (@fred17304866704)",
    x_en: "X 英文 (@morefreeze)",
    jike: "即刻",
    wechat: "微信公众号",
    blog: "博客 (blog.morefreeze.top)",
    zhihu: "知乎",
    juejin: "掘金",
    hellogithub: "HelloGitHub",
    reddit: "Reddit",
    hackernews: "Hacker News",
    sspai: "少数派",
    v2ex: "V2EX",
  };

  const BLOG_FIELDS = [["slug", "URL 标识", 120], ["category", "分类", 100], ["description", "SEO 摘要", 500]];

  const COMMENT_TARGET_FIELDS = [
    ["target_url", "目标原帖链接"],
    ["target_title", "目标原帖标题"],
    ["target_author", "原帖作者"],
    ["target_id", "原帖/楼层 ID"],
    ["target_context", "原帖上下文摘要"],
  ];

  function isComment(it) {
    return String((it && it.content_type) || "").toLowerCase() === "comment";
  }

  function targetBlock(it) {
    const title = String(it.target_title || "").trim();
    const url = String(it.target_url || "").trim();
    if (!title && !url) return "";
    const safeUrl = /^https?:\/\//i.test(url) ? url : "";
    const link = (label) => safeUrl
      ? `<a href="${esc(safeUrl)}" target="_blank" rel="noreferrer noopener">${esc(label)}</a>`
      : esc(label);
    if (!isComment(it)) {
      // Long-form/short posts (Reddit, Zhihu, Juejin, ...) can carry a target too:
      // reviewers must see the destination subreddit/question before approving.
      const label = title || safeUrl;
      const rows = [
        ["目标位置", link(label)],
        ...(title && safeUrl ? [["目标链接", link(safeUrl)]] : []),
      ];
      return `<section class="comment-target" aria-label="发布目标">
        <h2>发布目标</h2>
        <dl>${rows.map(([k, v]) => `<dt>${k}</dt><dd>${v}</dd>`).join("")}</dl>
      </section>`;
    }
    const rows = [
      ["目标原帖", safeUrl ? link(it.target_title || safeUrl) : esc(it.target_title || "未填写原帖标题")],
      ["原帖作者", esc(it.target_author || "-")],
      ["原帖 ID", esc(it.target_id || "-")],
    ];
    return `<section class="comment-target" aria-label="目标原帖信息">
        <h2>目标原帖</h2>
        <dl>${rows.map(([k, v]) => `<dt>${k}</dt><dd>${v}</dd>`).join("")}</dl>
        ${it.target_context ? `<p>${esc(it.target_context)}</p>` : ""}
      </section>
      <h2 class="comment-draft-title">拟发评论草稿</h2>`;
  }

  let currentItem = null;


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

  const WEEKDAY_CN = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"];

  // Render a Beijing-time queue timestamp (YYYY-MM-DD HH:MM) with its Chinese
  // weekday. Queue times are pure Beijing wall-clock strings, so the weekday is
  // derived from the date parts via Date.UTC; the viewer's browser time zone can
  // never shift the result onto a neighbouring day. Invalid/empty input degrades
  // safely to the original text.
  function formatCstWithWeekday(value) {
    const text = String(value ?? "").trim();
    const match = /^(\d{4})-(\d{2})-(\d{2})(?:[ T](\d{2}):(\d{2}))?/.exec(text);
    if (!match) return text;
    const year = Number(match[1]), month = Number(match[2]), day = Number(match[3]);
    const date = new Date(Date.UTC(year, month - 1, day));
    if (date.getUTCFullYear() !== year || date.getUTCMonth() !== month - 1 || date.getUTCDate() !== day) {
      return text;
    }
    const weekday = WEEKDAY_CN[date.getUTCDay()];
    const base = `${match[1]}-${match[2]}-${match[3]}（${weekday}）`;
    return match[4] === undefined ? base : `${base}${match[4]}:${match[5]}`;
  }

  // ---- Key growth numbers + 12-day publish/approval chart ----------------
  // Everything below renders the compact band at the top of /review and
  // /review/<id> from `window.__REVIEW_BOOTSTRAP__.insight` (server-side KPI
  // and 12-day series). The old approval-state board is deliberately gone:
  // there is no `#review-board` / `.review-board` markup left anywhere, only
  // the KPI strip plus the native SVG chart.
  const INSIGHT_FALLBACK = "—";
  let insightState = null;
  let insightCompact = null;
  let insightResizeTimer = 0;

  function fmtNum(value, suffix = "") {
    if (value === null || value === undefined || value === "") return INSIGHT_FALLBACK;
    const num = Number(value);
    if (!Number.isFinite(num)) return INSIGHT_FALLBACK;
    return String(num) + suffix;
  }

  function fmtSigned(value) {
    const num = Number(value);
    if (!Number.isFinite(num)) return INSIGHT_FALLBACK;
    return num > 0 ? "+" + num : String(num);
  }

  function chartCompact() {
    return (window.innerWidth || 1024) < 600;
  }

  function niceMax(value) {
    // multiples of four keep the five gridline labels integers
    const steps = [4, 8, 12, 16, 20, 24, 32, 40, 48, 60, 80, 100];
    for (const step of steps) if (value <= step) return step;
    return Math.ceil(value / 40) * 40;
  }

  function insightKpiMarkup(ins) {
    const k = ins.kpi || {};
    const pct = Math.max(0, Math.min(100, Number(k.progress_pct) || 0));
    const stamp = k.fetched_at_cst ? " · 更新于 " + esc(k.fetched_at_cst) : "";
    return `<div class="insight-head">
        <div>
          <h2>关键增长数字</h2>
          <p class="insight-sub">实时生产库仍在原缓存/降级链路里，审批这一页就能看清进度。</p>
        </div>
        <span class="insight-source" id="kpi-source">${esc(k.source_label || INSIGHT_FALLBACK)}${stamp}</span>
      </div>
      <div class="kpi-row">
        <div class="kpi-cell">
          <span class="kpi-label">当前总用户</span>
          <strong class="kpi-number" id="kpi-total-users">${fmtNum(k.total_users)}</strong>
          <span class="kpi-note">基线 ${fmtNum(k.baseline_users)} · 净增 <b class="is-up" id="kpi-net-new">${fmtSigned(k.net_new)}</b></span>
        </div>
        <div class="kpi-cell">
          <span class="kpi-label">新增用户</span>
          <strong class="kpi-number" id="kpi-new-users">${fmtNum(k.new_24h)}<em>/ ${fmtNum(k.new_7d)}</em></strong>
          <span class="kpi-note">近 24h / 近 7 天 · 落地页 UV 今日 <b id="kpi-landing-today">${fmtNum(k.landing_uv_today)}</b> · 近 7 天 <b id="kpi-landing-week">${fmtNum(k.landing_uv_7d)}</b></span>
        </div>
        <div class="kpi-cell">
          <span class="kpi-label">目标 ${fmtNum(k.target_users)} 总用户</span>
          <strong class="kpi-number" id="kpi-target">${pct.toFixed(1).replace(/\.0$/, "")}<em>%</em></strong>
          <div class="kpi-progress" role="progressbar" aria-label="净增目标进度" aria-valuemin="0" aria-valuemax="100" aria-valuenow="${pct}">
            <div class="kpi-progress-fill" id="kpi-progress-fill" style="width:${pct}%"></div>
          </div>
          <span class="kpi-note">净增目标 ${fmtNum(k.goal_net_new)} · 距目标还差 ${fmtNum(k.remaining)} 位</span>
        </div>
      </div>`;
  }

  function insightLegendMarkup(ins) {
    const counts = ins.counts || {};
    const rows = [
      ["published", "已发布", "近 7 天 " + fmtNum(counts.published_past)],
      ["approved", "已审批", "未来 5 天 " + fmtNum(counts.approved_future)],
      ["pending", "待审批", "未来 5 天 " + fmtNum(counts.pending_future)],
    ];
    return rows.map(([key, label, value]) =>
      `<span class="legend-item" data-series="${key}"><i class="legend-swatch is-${key}"></i>${label}<b>${value}</b></span>`
    ).join("");
  }

  function chartSvgMarkup(ins, compact) {
    const dates = Array.isArray(ins.dates) ? ins.dates : [];
    const series = ins.series || {};
    const published = Array.isArray(series.published) ? series.published : [];
    const approved = Array.isArray(series.approved) ? series.approved : [];
    const pending = Array.isArray(series.pending) ? series.pending : [];
    const n = dates.length || 12;
    const W = compact ? 460 : 760;
    const H = compact ? 228 : 268;
    const padL = compact ? 26 : 38;
    const padR = compact ? 12 : 18;
    const padT = 48;
    const padB = compact ? 38 : 42;
    const plotW = W - padL - padR;
    const plotH = H - padT - padB;
    const top = niceMax(Math.max(1, ...published, ...approved, ...pending));
    const step = plotW / n;
    const cx = i => padL + step * (i + 0.5);
    const cy = v => padT + plotH - (v / top) * plotH;
    const todayIndex = Number.isInteger(ins.window && ins.window.today_index) ? ins.window.today_index : 6;
    const todayBoundary = padL + step * (todayIndex + 1);
    const todayBandX = padL + step * todayIndex;
    const labelEvery = compact ? 2 : 1;

    const grid = [0, 0.25, 0.5, 0.75, 1].map(ratio => {
      const y = padT + plotH - ratio * plotH;
      return `<line class="chart-grid-line" x1="${padL}" y1="${y.toFixed(1)}" x2="${W - padR}" y2="${y.toFixed(1)}" />`
        + `<text class="chart-axis-tick" x="${padL - 6}" y="${(y + 3.5).toFixed(1)}" text-anchor="end">${Math.round(ratio * top)}</text>`;
    }).join("");

    const zones = `<rect class="chart-today-band" x="${todayBandX.toFixed(1)}" y="${padT}" width="${step.toFixed(1)}" height="${plotH}" />`
      + `<line class="chart-today-line" x1="${todayBoundary.toFixed(1)}" y1="${padT - 14}" x2="${todayBoundary.toFixed(1)}" y2="${padT + plotH}" />`
      + `<text class="chart-zone-label" x="${padL + 4}" y="18">过去 7 天</text>`
      + `<text class="chart-zone-label is-future" x="${(todayBoundary + W - padR) / 2}" y="18" text-anchor="middle">未来 5 天</text>`
      + `<rect class="chart-today-pill" x="${(todayBoundary - 21).toFixed(1)}" y="26" width="42" height="17" rx="8.5" />`
      + `<text class="chart-today-badge" x="${todayBoundary.toFixed(1)}" y="38" text-anchor="middle">今天</text>`;

    const linePath = vals => vals.map((v, i) => `${i ? "L" : "M"}${cx(i).toFixed(1)} ${cy(v).toFixed(1)}`).join(" ");
    const markers = (vals, className) => vals.map((v, i) => v > 0
      ? `<circle class="chart-dot ${className}" cx="${cx(i).toFixed(1)}" cy="${cy(v).toFixed(1)}" r="${compact ? 3 : 3.6}" />`
      : "").join("");
    const publishedLabels = compact ? "" : published.map((v, i) => v > 0
      ? `<text class="chart-value is-published" x="${cx(i).toFixed(1)}" y="${(cy(v) - 9).toFixed(1)}" text-anchor="middle">${v}</text>`
      : "").join("");

    const lines = `<path class="chart-line is-approved" d="${linePath(approved)}" />`
      + `<path class="chart-line is-pending" d="${linePath(pending)}" />`
      + `<path class="chart-line is-published" d="${linePath(published)}" />`
      + markers(approved, "is-approved") + markers(pending, "is-pending") + markers(published, "is-published") + publishedLabels;

    const axis = dates.map((day, i) => {
      const x = cx(i);
      const showLabel = i % labelEvery === 0 || day.is_today;
      const dateLabel = showLabel
        ? `<text class="chart-date-label${day.is_today ? " is-today" : ""}" x="${x.toFixed(1)}" y="${padT + plotH + 15}" text-anchor="middle">${esc(day.short || "")}</text>`
        : "";
      const weekday = showLabel && !compact
        ? `<text class="chart-weekday-label${day.is_today ? " is-today" : ""}" x="${x.toFixed(1)}" y="${padT + plotH + 28}" text-anchor="middle">${esc(day.weekday || "")}</text>`
        : "";
      return dateLabel + weekday;
    }).join("");

    const hits = dates.map((day, i) =>
      `<rect class="chart-hit" data-chart-index="${i}" data-x="${cx(i).toFixed(1)}" x="${(padL + step * i).toFixed(1)}" y="${padT}" width="${step.toFixed(1)}" height="${plotH + padB}" tabindex="0" aria-label="${esc(day.label || "")}" />`
    ).join("");

    return `<svg class="chart-svg" viewBox="0 0 ${W} ${H}" preserveAspectRatio="xMidYMid meet" role="img" aria-label="最近 7 天与未来 5 天的发布与审批折线图">`
      + zones + grid + lines + axis + hits + `</svg>`;
  }

  function insightChartMarkup(ins) {
    const compact = chartCompact();
    insightCompact = compact;
    const note = "已发布按实际发布日期；已审批/待审批按计划排期日，已审批含已发已审与已批待发。";
    return `<div class="chart-head">
        <div class="chart-legend" id="review-chart-legend">${insightLegendMarkup(ins)}</div>
        <span class="chart-note">${esc(note)}</span>
      </div>
      <div class="chart-frame" id="review-chart-frame">
        ${chartSvgMarkup(ins, compact)}
        <div class="chart-tooltip" id="review-chart-tooltip" hidden></div>
      </div>`;
  }

  function bindChartInteractions(ins) {
    const frame = byId("review-chart-frame");
    const tip = byId("review-chart-tooltip");
    if (!frame || !tip) return;
    const days = Array.isArray(ins.days) ? ins.days : [];
    const svg = frame.querySelector("svg");

    const position = (hit) => {
      const viewWidth = Number((svg.getAttribute("viewBox") || "").split(/\s+/)[2]) || 1;
      const box = svg.getBoundingClientRect();
      const scale = box.width > 0 ? box.width / viewWidth : 1;
      const frameWidth = frame.clientWidth || box.width || 0;
      const tipWidth = tip.getBoundingClientRect().width || 168;
      let left = Number(hit.dataset.x || 0) * scale;
      left = Math.min(Math.max(left, tipWidth / 2 + 6), Math.max(tipWidth / 2 + 6, frameWidth - tipWidth / 2 - 6));
      tip.style.left = left + "px";
      tip.style.top = "0px";
    };

    const show = (index, hit) => {
      const day = days[index];
      if (!day) return;
      const names = key => {
        const ids = day[key] || [];
        if (!ids.length) return "";
        const more = ids.length > 4 ? " 等 " + ids.length + " 篇" : "";
        return `<div class="tip-ids">${esc(ids.slice(0, 4).join("、"))}${more}</div>`;
      };
      tip.innerHTML = `<div class="tip-date">${esc(day.label || "")}${day.is_today ? " · 今天" : ""}</div>
        <div class="tip-line"><i class="legend-swatch is-published"></i>已发布<b>${fmtNum(day.published)}</b></div>${names("published_items")}
        <div class="tip-line"><i class="legend-swatch is-approved"></i>已审批<b>${fmtNum(day.approved)}</b></div>${names("approved_items")}
        <div class="tip-line"><i class="legend-swatch is-pending"></i>待审批<b>${fmtNum(day.pending)}</b></div>${names("pending_items")}`;
      tip.hidden = false;
      position(hit);
    };
    const hide = () => { tip.hidden = true; };

    frame.querySelectorAll(".chart-hit").forEach(hit => {
      const index = Number(hit.dataset.chartIndex);
      hit.addEventListener("pointerenter", () => show(index, hit));
      hit.addEventListener("click", () => (tip.hidden ? show(index, hit) : hide()));
      hit.addEventListener("focus", () => show(index, hit));
      hit.addEventListener("blur", hide);
      hit.addEventListener("keydown", event => {
        if (event.key === "Escape") hide();
        if (event.key === "Enter" || event.key === " ") show(index, hit);
      });
    });
    frame.addEventListener("pointerleave", hide);
  }

  function renderInsight(ins) {
    const section = byId("review-insight");
    if (!section) return;
    if (!ins || !Array.isArray(ins.dates) || !ins.dates.length) {
      section.hidden = true;
      return;
    }
    insightState = ins;
    byId("review-kpi").innerHTML = insightKpiMarkup(ins);
    byId("review-chart").innerHTML = insightChartMarkup(ins);
    section.hidden = false;
    bindChartInteractions(ins);
  }

  // The bootstrap never blocks on the production DB. If it only had the
  // snapshot (cold cache) the page is already visible, so ask the dashboard's
  // cached endpoint to fill live numbers in the background and leave the
  // approval/edit flow untouched on failure.
  function refreshInsightInBackground(ins) {
    if (embed) return;
    const source = String((ins && ins.kpi && ins.kpi.db_source) || "");
    if (source === "live" || source === "live_cache") return;
    fetch("/api/dashboard", {cache: "no-store"})
      .then(resp => (resp.ok ? resp.json() : null))
      .then(payload => {
        if (payload && payload.insight) renderInsight(payload.insight);
      })
      .catch(() => {});
  }

  function getItemId() {
    const m = window.location.pathname.match(/^\/review\/([^/]+)\/?$/);
    if (m && m[1]) return decodeURIComponent(m[1]);
    const qs = new URLSearchParams(window.location.search);
    return (qs.get("id") || "").trim();
  }

  function statusMeta(item) {
    const st = item.status || "pending_review";
    if (st === "pending_review") {
      if (item.awaiting_human_approval) {
        return { label: "待人工审批", cls: "state-warn" };
      }
      if (item.require_human_approval) {
        return { label: "待人工审批", cls: "state-warn" };
      }
      return item.is_due
        ? { label: "等待 AI 审核", cls: "state-warn" }
        : { label: "待审批", cls: "state-warn" };
    }
    if (st === "approved") return { label: "人工已批准", cls: "state-ok" };
    if (st === "ai_reviewing") return { label: "AI 审核中", cls: "state-warn" };
    if (st === "ai_approved") return { label: "AI 已批准", cls: "state-ok" };
    if (st === "rejected") return { label: "已人工驳回", cls: "state-danger" };
    if (st === "ai_rejected") return { label: "AI 已驳回", cls: "state-danger" };
    if (st === "published") return { label: "已发布", cls: "state-ok" };
    if (st === "awaiting_qr") return { label: "已存草稿 · 待扫码", cls: "state-warn" };
    if (st === "failed") return { label: "发布失败", cls: "state-danger" };
    return { label: st, cls: "state-neutral" };
  }

  const byId = id => document.getElementById(id);
  const root = byId("review-root");
  const reload = byId("review-reload-btn");
  const embed = window.parent !== window && new URLSearchParams(location.search).get("embed");
  // Send lifecycle events only. No draft data or approval commands cross frames.
  function signal(event) {
    if (embed) window.parent.postMessage("rss-review-" + event, "*");
  }
  if (embed) {
    document.querySelector(".home").removeAttribute("href");
    const link = document.querySelector(".console");
    link.remove();
    if (embed === "queue") {
      const back = document.createElement("button");
      back.textContent = "返回总览";
      back.id = "review-back";
      back.onclick = () => {
        if (busy) return;
        if (editing || hasDraftNote()) {
          back.textContent = "放弃修改并返回";
          if (!back.dataset.confirm) {
            back.dataset.confirm = "yes";
            setTimeout(() => {
              delete back.dataset.confirm;
              back.textContent = "返回总览";
            }, 3500);
            return;
          }
        }
        signal("back");
      };
      document.querySelector("nav").prepend(back);
    }
  }
  const api = "/api/queue/" + encodeURIComponent(getItemId());
  let busy = false;
  let editing = false;
  let requestId = 0;
  let toast;

  function message(text, error = false) {
    const el = byId("review-alert");
    clearTimeout(toast);
    el.textContent = text;
    el.hidden = !text;
    el.classList.toggle("error", error);
    if (!error) toast = setTimeout(() => el.hidden = true, 3500);
  }

  function history(it) {
    const h = it.human_review || {}, a = it.ai_review || {}, p = it.publish_result || {};
    const published = /^https?:\/\//i.test(p.url || "");
    return `<details>
      <summary>审批记录与排期备注</summary>
      ${h.reviewed_at ? `<p>人工${h.decision === "approved" ? "通过" : "驳回"} · ${esc(h.reviewed_at)}<br>${esc(h.note)}</p>` : ""}
      ${a.reviewed_at ? `<p>${esc(a.reviewer || "AI")} · ${esc(a.reviewed_at)}<br>${esc(a.decision)} ${esc(a.summary)}</p>
        <ul>${(a.checklist || []).map(v => `<li>${esc(v)}</li>`).join("")}</ul>` : ""}
      ${p.published_at ? `<p>发布于 ${esc(p.published_at)} ${esc(p.audit_status)}</p>` : ""}
      ${published ? `<a href="${esc(p.url)}" target="_blank" rel="noreferrer">查看已发布文章 ↗</a>` : ""}
      ${(it.review_history || []).slice().reverse().map(entry => `<p>原排期 ${esc(formatCstWithWeekday(entry.scheduled_at))} · ${esc(statusMeta(entry).label)}
        ${entry.human_review?.note ? "<br>" + esc(entry.human_review.note) : ""}
        ${entry.ai_review?.decision ? "<br>AI 审核 · " + esc(entry.ai_review.decision) : ""}
        ${entry.publish_result?.error ? "<br>" + esc(entry.publish_result.error) : ""}</p>`).join("")}
      ${it.strategy_note ? `<p>${esc(it.strategy_note)}</p>` : ""}
      <p>创建于 ${esc(it.created_at)}<br>更新于 ${esc(it.updated_at)}<br>${esc(it.id)}</p>
    </details>`;
  }

  function decision(it) {
    const st = statusMeta(it);
    const warnings = it.compliance_warnings || [];
    const overdue = it.remaining_seconds != null && it.remaining_seconds <= 0;
    const actionable = !["published", "ai_reviewing"].includes(it.status);
    const pending = it.status === "pending_review";
    const tip = it.require_human_approval ? "需人工批准后才能发布。" : "到时未处理将转交 AI 审核，通过后可发布。";
    return `<aside id="decision" tabindex="-1">
      <div class="row"><h2>发布审批</h2><strong class="${st.cls}">${esc(st.label)}</strong></div>
      <dl>
        <dt>发布平台</dt><dd>${esc(PLATFORM_LABELS[it.platform] || it.platform)}</dd>
        ${isComment(it) ? `<dt>稿件类型</dt><dd>外发评论/回复 · 必须人工通过</dd>` : ""}
        <dt>北京时间</dt><dd>${esc(formatCstWithWeekday(it.scheduled_at))}</dd>
      </dl>
      ${warnings.length ? `<div class="warning">预检提醒<ul>${warnings.map(w => `<li>${esc(w)}</li>`).join("")}</ul></div>` : '<p class="passed">✓ 合规预检通过</p>'}
      ${it.publish_result?.error ? `<p class="warning">${esc(it.publish_result.error)}</p>` : ""}
      ${pending ? `<p class="hint">${overdue ? "已过排期，批准后可能随即发布。" : ""}${tip}</p>` : ""}
      ${actionable ? `<div id="controls">
        ${it.next_cycle_at ? `<div class="cycle">
          <p>已过排期 · 下轮 ${esc(formatCstWithWeekday(it.next_cycle_at))}</p>
          <button id="act-cycle" aria-expanded="false" aria-controls="cycle-confirm">进入下个轮回</button>
          <div id="cycle-confirm" hidden>
            <p>确认将原稿顺延至上述北京时间并重新待审？上轮审批结果将归档。</p>
            <div class="choices"><button id="cycle-cancel">取消</button><button class="primary" id="cycle-save">确认顺延</button></div>
          </div>
        </div>` : ""}
        <div id="regular-review">
        <label>审批意见（选填）<textarea id="review-note-input" rows="3" placeholder="写下修改建议或通过理由">${esc(it.human_review?.note)}</textarea></label>
        <div class="choices">
          ${it.status !== "rejected" ? '<button id="act-reject">驳回</button>' : ""}
          ${it.status !== "approved" ? `<button class="primary" id="act-approve">${overdue ? "批准发布" : "批准按计划发布"}</button>` : ""}
        </div>
        ${!pending ? '<button id="act-pending">恢复待审</button>' : ""}
        </div>
      </div>
      <p id="pause" hidden>正在编辑，请先保存或取消修改。</p>` : ""}
      ${history(it)}
      ${actionable ? '<details id="more"><summary>更多操作</summary><button id="act-delete">删除计划稿</button></details>' : ""}
    </aside>`;
  }

  function render(it) {
    currentItem = it;
    editing = false;
    const comment = isComment(it);
    const title = it.title || it.target_title || (comment ? "评论草稿" : "无标题稿件");
    document.title = title + " · 稿件审批";
    const limit = {wechat: 64, xiaohongshu: 20}[it.platform];
    const photos = it.image_urls || [];
    root.innerHTML = `
      <article>
        <h1 tabindex="-1">${comment ? `<span class="comment-badge">评论审批</span>` : ""}${esc(title)}</h1>
        <div class="meta">
          ${esc(PLATFORM_LABELS[it.platform] || it.platform)}
          ${comment ? " · 外发评论/回复 · 必须人工通过" : ""}
          ${it.content_type === "long_form" ? " · 长文" : ""}
          ${it.thread_segment_count ? " · " + esc(it.thread_segment_count) + " 段" : ""}
          · 正文 ${Array.from(it.body).length} 字
          ${limit ? " · 标题 " + Array.from(it.title || "").length + "/" + limit + " 字" : ""}
        </div>
        ${targetBlock(it)}
        ${it.platform === "blog" ? `<dl aria-label="博客元数据">${BLOG_FIELDS.map(([key, label]) =>
          `<dt>${label}</dt><dd>${esc(it[key] || "未填写")}</dd>`).join("")}</dl>` : ""}
        <div class="prose">${esc(it.body)}</div>
        ${it.topics?.length ? `<p class="tags">${it.topics.map(t => "#" + esc(t)).join("　")}</p>` : ""}
        <div class="row tools">
          ${it.can_edit ? '<button id="act-edit" aria-expanded="false" aria-controls="inline-edit-form">编辑稿件</button>' : ""}
          <a href="#decision">查看审批</a>
        </div>
        ${it.can_edit ? `
          <form id="inline-edit-form" hidden>
            <div class="form-row-2">
              <label class="form-field">
                <span>发布平台</span>
                <select id="ef-platform">
                  ${Object.entries(PLATFORM_LABELS).map(([value, label]) =>
                    `<option value="${esc(value)}"${it.platform === value ? " selected" : ""}>${esc(label)}</option>`).join("\n                  ")}
                </select>
              </label>
              <label class="form-field">
                <span>发布时间（北京时间）</span>
                <input type="datetime-local" id="ef-scheduled" value="${esc((it.scheduled_at || "").replace(" ", "T").slice(0, 16))}" required />
              </label>
            </div>
            <label class="form-field">
              <span>标题</span>
              <input type="text" id="ef-title" value="${esc(it.title || "")}" />
            </label>
            <label class="form-field">
              <span>正文</span>
              <textarea id="ef-body" rows="14" required>${esc(it.body || "")}</textarea>
            </label>
            <fieldset id="ef-blog-fields"${it.platform === "blog" ? "" : " hidden disabled"}>
              <legend>博客元数据</legend>
              ${BLOG_FIELDS.map(([key, label, limit]) => `<label class="form-field">
                <span>${label}</span>
                <input type="text" id="ef-${key}" maxlength="${limit}" value="${esc(it[key] || "")}"${key === "slug" ? ' pattern="[a-z0-9]+(?:-[a-z0-9]+)*"' : ""} />
              </label>`).join("")}
            </fieldset>
            ${comment ? COMMENT_TARGET_FIELDS.map(([key, label]) => `
              <label class="form-field">
                <span>${label}</span>
                <input type="text" id="ef-${key}" value="${esc(it[key] || "")}" />
              </label>`).join("") : ""}
            <div class="form-row-2">
              <label class="form-field">
                <span>话题标签（逗号分隔）</span>
                <input type="text" id="ef-topics" value="${esc((it.topics || []).join(", "))}" />
              </label>
              <label class="form-field">
                <span>排期备注</span>
                <textarea rows="3" id="ef-strategy">${esc(it.strategy_note || "")}</textarea>
              </label>
            </div>
            <div class="modal-actions">
              <button type="button" class="btn-ghost" id="ef-cancel">取消编辑</button>
              <button type="submit" class="btn-primary" id="ef-save">保存并返回待审</button>
            </div>
          </form>
        ` : ""}
        ${photos.length ? `<section><h2>配图（${photos.length}）</h2>
          <div class="review-gallery${photos.length === 1 ? " is-single" : ""}">
          ${photos.map((u,i) => `<button class="review-fig-btn" data-index="${i}"><img src="${esc(u)}" alt="放大配图 ${i+1}"></button>`).join("")}
          </div></section>` : ""}
      </article>
      ${decision(it)}`;
    bindActions();
  }

  function editingMode(open) {
    editing = open;
    byId("inline-edit-form").hidden = !open;
    byId("act-edit").setAttribute("aria-expanded", String(open));
    byId("act-edit").disabled = open;
    byId("controls").hidden = open;
    byId("more").hidden = open;
    byId("pause").hidden = !open;
    reload.disabled = open;
    if (!open) {
      byId("inline-edit-form").reset();
      syncBlogFields();
      message("");
    }
    const target = byId(open ? "ef-body" : "act-edit");
    target.focus({preventScroll:true});
    byId(open ? "inline-edit-form" : "act-edit").scrollIntoView({block: open ? "start" : "center"});
  }

  function hasDraftNote() {
    const note = byId("review-note-input");
    return note && note.value !== note.defaultValue;
  }

  async function fetchItem(path, options) {
    const resp = await fetch(path, options);
    const data = await resp.json();
    if (!resp.ok || !data.ok) throw new Error(data.error || "HTTP " + resp.status);
    return data.item;
  }

  async function submit(method, payload, success) {
    if (busy) return;
    busy = true;
    requestId++;
    root.inert = reload.disabled = true;
    message("");
    try {
      const revision = currentItem.revision;
      const note = hasDraftNote() ? byId("review-note-input").value : null;
      const item = await fetchItem(api + (method === "POST" ? "/review" : ""), {
        method,
        headers: {"Content-Type":"application/json", "X-Review-Revision": revision},
        body: payload ? JSON.stringify({...payload, expected_revision:revision}) : undefined,
      });
      notifyQueueChanged(currentItem.id);
      signal("changed");
      if (method === "DELETE") {
        currentItem = null;
        if (embed) {
          root.textContent = "计划稿已删除";
          signal("back");
        } else location.assign("/");
        return;
      }
      render(item);
      if (method === "PATCH" && note != null) byId("review-note-input").value = note;
      message(success);
      const target = method === "PATCH" && !payload.next_cycle ? root.querySelector("h1") : byId("decision");
      target.scrollIntoView({block:"start"});
    } catch (err) {
      message(editing && err.message.includes("稿件已更新")
        ? "稿件已更新，请先复制修改内容，再取消编辑并刷新。" : err.message, true);
    } finally {
      root.inert = busy = false;
      reload.disabled = editing;
    }
  }

  function toggleCycle(open) {
    byId("act-cycle").setAttribute("aria-expanded", String(open));
    byId("cycle-confirm").hidden = !open;
    byId("regular-review").hidden = open;
    byId("more").hidden = open;
    byId("act-edit").disabled = open;
    byId(open ? "cycle-cancel" : "act-cycle").focus();
  }

  function syncBlogFields() {
    const fields = byId("ef-blog-fields");
    fields.hidden = fields.disabled = byId("ef-platform").value !== "blog";
  }

  function bindActions() {
    byId("ef-platform")?.addEventListener("change", syncBlogFields);
    byId("act-cycle")?.addEventListener("click", () => toggleCycle(byId("cycle-confirm").hidden));
    byId("cycle-cancel")?.addEventListener("click", () => toggleCycle(false));
    byId("cycle-save")?.addEventListener("click", () => {
      const scheduled = currentItem.next_cycle_at;
      submit("PATCH", {next_cycle:true, scheduled_at:scheduled}, "已顺延至 " + formatCstWithWeekday(scheduled) + "，待重新审批");
    });
    byId("act-edit")?.addEventListener("click", () => editingMode(true));
    byId("ef-cancel")?.addEventListener("click", () => editingMode(false));
    byId("inline-edit-form")?.addEventListener("submit", e => {
      e.preventDefault();
      const payload = {
        platform: byId("ef-platform").value,
        scheduled_at: byId("ef-scheduled").value.replace("T"," "),
        title: byId("ef-title").value.trim(),
        body: byId("ef-body").value.trim(),
        topics: byId("ef-topics").value.trim(),
        strategy_note: byId("ef-strategy").value.trim(),
        reopen:true,
      };
      if (payload.platform === "blog") {
        BLOG_FIELDS.forEach(([key]) => { payload[key] = byId("ef-" + key).value.trim(); });
      }
      if (isComment(currentItem)) {
        COMMENT_TARGET_FIELDS.forEach(([key]) => {
          const input = byId("ef-" + key);
          if (input) payload[key] = input.value.trim();
        });
      }
      submit("PATCH", payload, "修改已保存，请核对后审批");
    });
    const review = (decision, text) => {
      if (!editing) submit("POST", {decision, note:byId("review-note-input").value.trim()}, text);
    };
    byId("act-approve")?.addEventListener("click", () => review("approved", "已批准发布"));
    byId("act-reject")?.addEventListener("click", () => review("rejected", "已驳回，稿件暂停发布"));
    byId("act-pending")?.addEventListener("click", () => review("pending", "已恢复待审"));
    byId("act-delete")?.addEventListener("click", () => {
      if (editing) return;
      if (!embed) {
        if (confirm("确认删除计划稿「" + (currentItem.title || currentItem.id) + "」？")) submit("DELETE");
        return;
      }
      byId("more").innerHTML = `<summary>删除后无法恢复</summary>
        <div class="choices"><button id="cancel-delete">取消</button><button id="confirm-delete">确认删除</button></div>`;
      byId("cancel-delete").onclick = () => {
        const note = byId("review-note-input").value;
        render(currentItem);
        byId("review-note-input").value = note;
      };
      byId("confirm-delete").onclick = () => submit("DELETE");
    });
    root.querySelectorAll("[data-index]").forEach(btn => btn.onclick = () => {
      byId("lightbox-img").src = btn.querySelector("img").src;
      byId("lightbox-caption").textContent = "配图 " + (+btn.dataset.index+1) + " / " + currentItem.image_urls.length;
      byId("lightbox-modal").classList.remove("is-hidden");
      byId("lightbox-close").focus();
    });
  }

  async function loadItem(manual = false) {
    if (busy || editing || (!manual && hasDraftNote())) return;
    if (!getItemId()) {
      root.textContent = "请从增长看板选择稿件。";
      return;
    }
    const id = ++requestId;
    const note = byId("review-note-input")?.value;
    try {
      const item = await fetchItem(api);
      if (id !== requestId || editing || note !== byId("review-note-input")?.value) return;
      if (manual) message("已刷新");
      if (!manual && currentItem?.revision === item.revision &&
          currentItem.is_due === item.is_due && currentItem.next_cycle_at === item.next_cycle_at &&
          currentItem.awaiting_human_approval === item.awaiting_human_approval) return;
      const keepNote = hasDraftNote();
      render(item);
      if (keepNote && byId("review-note-input")) byId("review-note-input").value = note;
    } catch (err) {
      if (id !== requestId) return;
      if (!currentItem) root.textContent = "无法打开稿件";
      message(err.message, true);
    }
  }

  reload.onclick = () => loadItem(true);
  window.addEventListener("focus", () => loadItem());
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") loadItem();
  });
  window.addEventListener("beforeunload", e => {
    if (currentItem && (editing || hasDraftNote())) {
      e.preventDefault();
      e.returnValue = "";
    }
  });
  const modal = byId("lightbox-modal");
  byId("lightbox-close").onclick = () => modal.classList.add("is-hidden");
  modal.onclick = e => { if (e.target === modal) byId("lightbox-close").click(); };
  document.addEventListener("keydown", e => { if (e.key === "Escape") byId("lightbox-close").click(); });
  const boot = window.__REVIEW_BOOTSTRAP__;
  if (!embed && boot?.insight) renderInsight(boot.insight);
  if (!embed) refreshInsightInBackground(boot?.insight);
  window.addEventListener("resize", () => {
    clearTimeout(insightResizeTimer);
    insightResizeTimer = setTimeout(() => {
      const section = byId("review-insight");
      if (!insightState || !section || section.hidden) return;
      if (chartCompact() === insightCompact) return;
      byId("review-chart").innerHTML = insightChartMarkup(insightState);
      bindChartInteractions(insightState);
    }, 160);
  });
  if (boot?.item) {
    render(boot.item);
    signal("ready");
  }
  else loadItem();
})();
