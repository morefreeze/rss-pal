(function () {
  "use strict";

  const state = {
    payload: null,
    windowKey: "7d",
    chartTab: "traffic",
    platformFilter: "all",
    queueFilter: "upcoming",
    loadedAtMs: Date.now(),
    queueSyncing: false,
    queueSyncPending: false,
  };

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

  async function syncQueueOnly() {
    if (!state.payload) return;
    if (state.queueSyncing) {
      state.queueSyncPending = true;
      return;
    }
    state.queueSyncing = true;
    try {
      const resp = await fetch("/api/queue", { cache: "no-store" });
      if (!resp.ok) return;
      const queue = await resp.json();
      if (state.payload && queue && Array.isArray(queue.items)) {
        state.payload.publish_queue = queue;
        state.loadedAtMs = Date.now();
        renderPublishQueue(state.payload);
      }
    } catch (_) {
      // Silent fallback on transient network hiccup
    } finally {
      state.queueSyncing = false;
      if (state.queueSyncPending) {
        state.queueSyncPending = false;
        syncQueueOnly();
      }
    }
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

  function formatDuration(seconds) {
    const s = Math.max(0, Math.floor(seconds));
    if (s <= 0) return "已就绪";
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    const sec = s % 60;
    if (h >= 24) {
      const d = Math.floor(h / 24);
      const remH = h % 24;
      return `${d}天 ${remH}时 ${m}分`;
    }
    if (h > 0) {
      return `${h}时 ${String(m).padStart(2, "0")}分`;
    }
    return `${m}分 ${String(sec).padStart(2, "0")}秒`;
  }

  function elapsedSinceLoadSec() {
    return Math.max(0, Math.floor((Date.now() - state.loadedAtMs) / 1000));
  }

  function stateTagClass(level) {
    if (level === "ok" || level === "ready") return "state-ok";
    if (level === "warning" || level === "cooldown" || level === "waiting_window") return "state-warn";
    if (level === "blocked" || level === "quota_full" || level === "danger") return "state-danger";
    return "state-neutral";
  }

  function renderAlerts(payload) {
    const el = document.getElementById("alert-banner");
    const messages = [];
    let isDanger = false;

    const compliance = payload.ops.compliance || {};
    if (compliance.xhs_blocked_active && compliance.xhs_blocked_active.length > 0) {
      isDanger = true;
      const titles = compliance.xhs_blocked_active.map((n) => n.title).join("、");
      messages.push(`小红书审核预警：存在未通过或限流的在架笔记（${titles}），请立刻进入创作者后台查看修改建议。`);
    }

    if (payload.db.status === "error" || payload.db.status === "fallback" || payload.db.status === "degraded") {
      messages.push(
        `生产库实时连接降级（${payload.db.source}）：${payload.db.error || "已回退至最近巡检快照"}`
      );
    }

    if (messages.length === 0) {
      el.classList.add("is-hidden");
      el.textContent = "";
      return;
    }

    el.classList.remove("is-hidden");
    el.classList.toggle("is-warn", !isDanger);
    el.textContent = messages.join(" ");
  }

  function renderGoalAndKPIs(payload) {
    const goal = payload.goal;
    const dbUsers = payload.db.users || {};
    const funnel = state.windowKey === "30d" ? payload.db.funnel_30d : payload.db.funnel_7d;
    const rates = (funnel && funnel.rates) || {};
    const compliance = payload.ops.compliance || {};

    document.getElementById("goal-subtitle").textContent =
      `基线 ${goal.baseline_users} 人，目标 ${goal.target_users} 人（净增 ${goal.goal_net_new} 人），当前剩余 ${goal.remaining} 人`;
    document.getElementById("goal-ratio").textContent =
      `+${goal.net_new} / ${goal.goal_net_new} (${goal.progress_pct}%)`;
    document.getElementById("goal-progress-fill").style.width = `${Math.max(goal.progress_pct, goal.net_new > 0 ? 1.5 : 0)}%`;

    document.getElementById("kpi-total-users").textContent = String(goal.total_users);
    document.getElementById("kpi-total-meta").textContent =
      `较基线 +${goal.net_new} 人，目标 ${goal.target_users} 人`;

    document.getElementById("kpi-new-users").textContent = `+${dbUsers.new_24h ?? 0}`;
    document.getElementById("kpi-new-meta").textContent =
      `24h +${dbUsers.new_24h ?? 0} / 72h +${dbUsers.new_72h ?? 0} / 7d +${dbUsers.new_7d ?? 0}`;

    document.getElementById("kpi-conversion").textContent = `${rates.visitor_to_cta_pct ?? 0}%`;
    document.getElementById("kpi-conversion-meta").textContent =
      `访客到 CTA ${rates.visitor_to_cta_pct ?? 0}% / CTA 到注册 ${rates.cta_to_register_pct ?? 0}%`;

    const pending = payload.ops.pending_replies_total ?? 0;
    const xhsPub = compliance.xhs_active_published ?? 0;
    const xhsTot = compliance.xhs_active_total ?? 0;
    document.getElementById("kpi-health").textContent = pending === 0 ? "0 待回复" : `${pending} 待回复`;
    document.getElementById("kpi-health-meta").textContent =
      `小红书在架 ${xhsPub}/${xhsTot} 已发布，${compliance.all_healthy ? "无新增违规" : "存在审核告警"}`;

    const dbStamp = payload.db.fetched_at_cst || payload.db.db_now || "未知";
    const opsStamp = payload.ops.captured_at || payload.ops.log_updated_label || "未知";
    const queryNote = payload.db.query_ms ? ` (${payload.db.query_ms}ms)` : "";
    document.getElementById("data-freshness").textContent =
      `生产库 ${dbStamp}${queryNote} · 渠道快照 ${opsStamp}`;
  }

  function renderFunnel(payload) {
    const funnel = state.windowKey === "30d" ? payload.db.funnel_30d : payload.db.funnel_7d;
    const labelDays = state.windowKey === "30d" ? "30" : "7";
    document.getElementById("funnel-caption").textContent =
      `过去 ${labelDays} 天去重访客 (UV) 与触发事件数 (PV)`;

    const share = funnel.share_view || { uv: 0, events: 0 };
    const directRead = funnel.direct_first_read || { uv: 0, events: 0 };
    document.getElementById("funnel-share-meta").textContent =
      `分享页访问 ${share.uv} UV / ${share.events} PV · 直接首读 ${directRead.uv} UV`;

    const stages = funnel.stages || [];
    const maxUv = Math.max(1, ...stages.map((s) => s.uv));
    const html = stages
      .map((s, idx) => {
        const widthPct = s.uv > 0 ? Math.max(2.5, (s.uv / maxUv) * 100) : 0;
        const stepRate = s.step_conv_pct !== null && s.step_conv_pct !== undefined ? ` (${s.step_conv_pct}%)` : "";
        const fillClass = idx >= 2 ? "funnel-bar-fill is-deep" : "funnel-bar-fill";
        return `
          <div class="funnel-row">
            <div class="funnel-name">${esc(s.label)}</div>
            <div class="funnel-bar-track">
              <div class="${fillClass}" style="width: ${widthPct.toFixed(1)}%"></div>
            </div>
            <div class="funnel-nums"><strong>${s.uv} UV</strong> / ${s.events}${esc(stepRate)}</div>
          </div>
        `;
      })
      .join("");
    document.getElementById("funnel-list").innerHTML = html;
  }

  function buildLineSvg(seriesList, labels, yLabel) {
    const w = 560;
    const h = 216;
    const padL = 34;
    const padR = 14;
    const padT = 16;
    const padB = 28;
    const plotW = w - padL - padR;
    const plotH = h - padT - padB;
    const allVals = seriesList.flatMap((s) => s.values);
    const maxVal = Math.max(1, ...allVals);
    const count = Math.max(1, labels.length);

    function xAt(i) {
      if (count === 1) return padL + plotW / 2;
      return padL + (i / (count - 1)) * plotW;
    }

    function yAt(v) {
      return padT + plotH - (v / maxVal) * plotH;
    }

    const gridLines = [0, 0.5, 1]
      .map((ratio) => {
        const val = Math.round(maxVal * ratio);
        const y = yAt(val);
        return `
          <line x1="${padL}" y1="${y.toFixed(1)}" x2="${w - padR}" y2="${y.toFixed(1)}" stroke="#e6eaf0" stroke-width="1" />
          <text x="${padL - 8}" y="${(y + 4).toFixed(1)}" text-anchor="end" fill="#6b7280" font-size="11">${val}</text>
        `;
      })
      .join("");

    const xTicks = labels
      .map((lbl, idx) => {
        if (idx !== 0 && idx !== labels.length - 1 && idx % 3 !== 0) return "";
        const x = xAt(idx);
        return `<text x="${x.toFixed(1)}" y="${h - 6}" text-anchor="middle" fill="#6b7280" font-size="11">${esc(lbl.slice(5))}</text>`;
      })
      .join("");

    const paths = seriesList
      .map((s) => {
        const pts = s.values.map((v, i) => `${xAt(i).toFixed(1)},${yAt(v).toFixed(1)}`);
        const dots = s.values
          .map(
            (v, i) =>
              `<circle cx="${xAt(i).toFixed(1)}" cy="${yAt(v).toFixed(1)}" r="2.8" fill="${s.color}"><title>${esc(labels[i])}: ${v} ${esc(s.name)}</title></circle>`
          )
          .join("");
        return `
          <polyline fill="none" stroke="${s.color}" stroke-width="2.2" stroke-linejoin="round" stroke-linecap="round" points="${pts.join(" ")}" />
          ${dots}
        `;
      })
      .join("");

    const legend = seriesList
      .map(
        (s) =>
          `<span class="legend-item"><span class="legend-swatch" style="background:${s.color}"></span>${esc(s.name)}</span>`
      )
      .join("");

    return `
      <div class="chart-legend">${legend}<span class="muted" style="margin-left:auto">${esc(yLabel)}</span></div>
      <svg class="chart-svg" viewBox="0 0 ${w} ${h}" role="img" aria-label="${esc(yLabel)}">
        ${gridLines}
        ${xTicks}
        ${paths}
      </svg>
    `;
  }

  function renderChart(payload) {
    const stage = document.getElementById("chart-stage");
    const tab = state.chartTab;

    if (tab === "traffic") {
      const rows = payload.db.daily_traffic_14d || [];
      if (rows.length === 0) {
        stage.innerHTML = `<div class="empty-cell">暂无 14 日逐日趋势数据（等待生产库实时查询）</div>`;
        return;
      }
      stage.innerHTML = buildLineSvg(
        [
          { name: "总访客 UV", color: "#1447b8", values: rows.map((r) => r.total_uv) },
          { name: "落地页 UV", color: "#0f766e", values: rows.map((r) => r.landing_uv) },
          { name: "站外引流 UV", color: "#b45309", values: rows.map((r) => r.acquisition_uv) },
        ],
        rows.map((r) => r.day),
        "近 14 天 CST"
      );
      return;
    }

    if (tab === "users") {
      const rows = payload.db.daily_users_14d || [];
      if (rows.length === 0) {
        stage.innerHTML = `<div class="empty-cell">暂无 14 日用户增长曲线</div>`;
        return;
      }
      stage.innerHTML = buildLineSvg(
        [
          { name: "累计用户数", color: "#1447b8", values: rows.map((r) => r.cumulative_users) },
          { name: "当日新增", color: "#0f766e", values: rows.map((r) => r.new_users) },
        ],
        rows.map((r) => r.day),
        "累计与日增"
      );
      return;
    }

    // Sources tab
    const sources = payload.db.traffic_sources || [];
    if (sources.length === 0) {
      stage.innerHTML = `<div class="empty-cell">暂无流量来源数据</div>`;
      return;
    }
    const maxPv72 = Math.max(1, ...sources.map((s) => s.pv_72h));
    const colorMap = {
      internal: "#1447b8",
      direct: "#0f766e",
      campaign: "#b45309",
      external: "#6d28d9",
    };
    const labelMap = {
      internal: "站内阅读",
      direct: "直接访问",
      campaign: "活动链接",
      external: "外部来源",
    };
    const rowsHtml = sources
      .map((s) => {
        const pct = Math.max(3, (s.pv_72h / maxPv72) * 100);
        const color = colorMap[s.source] || "#4b5563";
        return `
          <div class="source-row">
            <div class="source-name">${esc(labelMap[s.source] || s.source)}</div>
            <div class="source-track">
              <div class="source-fill" style="width:${pct.toFixed(1)}%;background:${color}"></div>
            </div>
            <div class="source-stat">24h ${s.uv_24h}/${s.pv_24h} · 72h ${s.uv_72h}/${s.pv_72h}</div>
          </div>
        `;
      })
      .join("");
    stage.innerHTML = `<div class="source-bars">${rowsHtml}</div>`;
  }

  function renderCooldowns(payload) {
    const cd = payload.ops.cooldowns || {};
    const elapsed = elapsedSinceLoadSec();
    const nextPatrol = cd.next_patrol || {};
    const patrolRem = Math.max(0, (nextPatrol.remaining_seconds || 0) - elapsed);
    document.getElementById("next-patrol-countdown").textContent =
      `下次自动巡检 ${nextPatrol.at_cst || "--"}（还剩 ${formatDuration(patrolRem)}）`;

    const items = [
      {
        title: "X 同行精准回复",
        data: cd.x_reply || {},
        extra: (d) => `今日配额 ${d.today_count ?? 0}/${d.daily_limit ?? 4} · 上次 ${d.last_at_cst || "--"}`,
      },
      {
        title: "小红书合规新笔记",
        data: cd.xiaohongshu_post || {},
        extra: (d) => `上次发布 ${d.last_at_cst || "--"} · ${d.rule || ""}`,
      },
      {
        title: "即刻产品动态",
        data: cd.jike_post || {},
        extra: (d) => `上次发布 ${d.last_at_cst || "--"} · ${d.rule || ""}`,
      },
    ];

    const html = items
      .map((item) => {
        const d = item.data;
        const rem = Math.max(0, (d.remaining_seconds || 0) - elapsed);
        const timerText = rem > 0 ? formatDuration(rem) : "当前窗口可执行";
        return `
          <div class="cooldown-item">
            <div class="cooldown-head">
              <span class="cooldown-title">${esc(item.title)}</span>
              <span class="state-tag ${stateTagClass(d.state)}">${esc(d.label || "--")}</span>
            </div>
            <div class="cooldown-timer">${esc(timerText)}</div>
            <div class="cooldown-detail">下次窗口 ${esc(d.next_slot_cst || "--")} · ${esc(item.extra(d))}</div>
          </div>
        `;
      })
      .join("");
    document.getElementById("cooldown-grid").innerHTML = html;
  }

  function renderChannels(payload) {
    const ch = payload.ops.channels || {};
    const x = ch.x || {};
    const xEn = ch.x_en || null;
    const jike = ch.jike || {};
    const wechat = ch.wechat || {};
    const gh = ch.github || {};

    const cards = [
      {
        name: `X 中文 (${x.handle || "--"})`,
        metric: `今日回复 ${x.today_reply_count ?? 0}/${x.daily_reply_limit ?? 4}`,
        tag: (x.pending_replies || 0) > 0 ? `${x.pending_replies} 待回` : "0 新互动",
        tagLevel: (x.pending_replies || 0) > 0 ? "warning" : "ok",
        desc: x.summary || "暂无数据",
        url: x.profile_url,
      },
      ...(xEn
        ? [
            {
              name: `X 英文 (${xEn.handle || "@morefreeze"})`,
              metric: `今日回复 ${xEn.today_reply_count ?? 0}/${xEn.daily_reply_limit ?? 4}`,
              tag: (xEn.pending_replies || 0) > 0 ? `${xEn.pending_replies} 待回` : "已接入",
              tagLevel: (xEn.pending_replies || 0) > 0 ? "warning" : "ok",
              desc: xEn.summary || "英文增长主号",
              url: xEn.profile_url || "https://x.com/morefreeze",
            },
          ]
        : []),
      {
        name: `微信公众号 (${wechat.account || "--"})`,
        metric: `${wechat.reads ?? 0} 读 · ${wechat.recommends ?? 0} 推 · ${wechat.comments ?? 0} 评`,
        tag: `${wechat.followers ?? 0} 粉丝`,
        tagLevel: "neutral",
        desc: wechat.summary || "暂无数据",
        url: wechat.article_url,
      },
      {
        name: `即刻 (${jike.handle || "--"})`,
        metric: `+${jike.followers_gained ?? 0} 粉 · ${jike.pending_replies ?? 0} 待回`,
        tag: (jike.pending_replies || 0) > 0 ? `${jike.pending_replies} 待回` : "已同步",
        tagLevel: (jike.pending_replies || 0) > 0 ? "warning" : "ok",
        desc: jike.summary || "暂无数据",
        url: null,
      },
      {
        name: `GitHub 阮一峰周刊 #${gh.issue_number || ""}`,
        metric: `${gh.comments ?? 0} 评 · ${gh.reactions ?? 0} 赞`,
        tag: gh.state || "OPEN",
        tagLevel: "ok",
        desc: gh.summary || "暂无数据",
        url: gh.issue_url,
      },
    ];

    document.getElementById("channel-summary-grid").innerHTML = cards
      .map((c) => {
        const titleNode = c.url
          ? `<a class="note-title" href="${esc(c.url)}" target="_blank" rel="noreferrer">${esc(c.name)}</a>`
          : `<span class="channel-name">${esc(c.name)}</span>`;
        return `
          <div class="channel-col">
            <div class="channel-top">
              ${titleNode}
              <span class="state-tag ${stateTagClass(c.tagLevel)}">${esc(c.tag)}</span>
            </div>
            <div class="channel-metric">${esc(c.metric)}</div>
            <div class="channel-desc">${esc(c.desc)}</div>
          </div>
        `;
      })
      .join("");

    // Xiaohongshu notes table
    const xhs = ch.xiaohongshu || {};
    const notes = xhs.notes || [];
    const activeNotes = notes.filter((n) => !n.deprecated);
    const totalViews = activeNotes.reduce((acc, n) => acc + (n.views || 0), 0);
    const totalCollects = activeNotes.reduce((acc, n) => acc + (n.collects || 0), 0);
    const totalLikes = activeNotes.reduce((acc, n) => acc + (n.likes || 0), 0);
    document.getElementById("xhs-summary-meta").textContent =
      `在架 ${activeNotes.length} 篇合计 ${totalViews} 浏览 · ${totalLikes} 赞 · ${totalCollects} 藏（上次核验 ${xhs.note_manager_checked_at || "--"}）`;

    if (notes.length === 0) {
      document.getElementById("xhs-notes-body").innerHTML =
        `<tr><td colspan="9" class="empty-cell">暂无小红书笔记快照</td></tr>`;
      return;
    }

    document.getElementById("xhs-notes-body").innerHTML = notes
      .map((n) => {
        const views = Number(n.views || 0);
        const interactions = Number(n.likes || 0) + Number(n.collects || 0) + Number(n.comments || 0);
        const rate = views > 0 ? `${((interactions / views) * 100).toFixed(1)}%` : "0.0%";
        const statusLevel = n.status === "已发布" ? "ok" : "blocked";
        const rowClass = n.deprecated ? "is-deprecated" : "";
        const prefix = n.version ? `[${n.version}] ` : "";
        const titleHtml = n.url
          ? `<a class="note-title" href="${esc(n.url)}" target="_blank" rel="noreferrer">${esc(prefix + n.title)}</a>`
          : esc(prefix + n.title);
        return `
          <tr class="${rowClass}">
            <td>${titleHtml}</td>
            <td style="white-space:nowrap">${esc(n.published_at || "--")}</td>
            <td><span class="state-tag ${stateTagClass(statusLevel)}">${esc(n.status || "--")}</span></td>
            <td class="num">${views}</td>
            <td class="num">${n.likes ?? 0}</td>
            <td class="num">${n.collects ?? 0}</td>
            <td class="num">${n.comments ?? 0}</td>
            <td class="num">${rate}</td>
            <td>${esc(n.note || "")}</td>
          </tr>
        `;
      })
      .join("");
  }

  function splitActionStatus(rawStatus) {
    const cleaned = String(rawStatus || "")
      .replace(/^[✅❌⚠️\s]+/, "")
      .trim();
    const m = cleaned.match(/^([^（(]+)[（(](.+)[）)]$/);
    if (m) {
      return { badge: m[1].trim(), detail: m[2].trim() };
    }
    return { badge: cleaned || "--", detail: "" };
  }

  function renderActionsAndUsers(payload) {
    const actions = payload.ops.actions || [];
    const filtered =
      state.platformFilter === "all"
        ? actions
        : actions.filter((a) => a.platform_key === state.platformFilter);

    const actionsBody = document.getElementById("actions-body");
    if (filtered.length === 0) {
      actionsBody.innerHTML = `<tr><td colspan="5" class="empty-cell">当前筛选下暂无运营记录</td></tr>`;
    } else {
      actionsBody.innerHTML = filtered
        .map((a) => {
          const titleHtml = a.url
            ? `<a class="note-title" href="${esc(a.url)}" target="_blank" rel="noreferrer">${esc(a.title)}</a>`
            : esc(a.title);
          const st = splitActionStatus(a.status);
          const mergedNote = [st.detail, a.notes].filter(Boolean).join(" · ");
          return `
            <tr>
              <td style="white-space:nowrap">${esc(a.time)}</td>
              <td style="white-space:nowrap">${esc(a.platform)}</td>
              <td>${titleHtml}</td>
              <td><span class="state-tag ${stateTagClass(a.status_level)}">${esc(st.badge)}</span></td>
              <td>${esc(mergedNote)}</td>
            </tr>
          `;
        })
        .join("");
    }

    const recentUsers = payload.db.recent_users || [];
    const usersBody = document.getElementById("recent-users-body");
    if (recentUsers.length === 0) {
      usersBody.innerHTML = `<tr><td colspan="3" class="empty-cell">暂无用户数据</td></tr>`;
    } else {
      usersBody.innerHTML = recentUsers
        .map(
          (u) => `
            <tr>
              <td>#${esc(u.id)}</td>
              <td>${esc(u.label)}</td>
              <td class="num">${esc(u.created_at_cst || "--")}</td>
            </tr>
          `
        )
        .join("");
    }
  }

  const PLATFORM_LABELS = {
    xiaohongshu: "小红书",
    x: "X 中文",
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

  const BLOG_FIELDS = [["slug", "URL 标识"], ["category", "分类"], ["description", "SEO 摘要"]];

  const COMMENT_TARGET_FIELDS = [
    ["target_url", "目标原帖链接"],
    ["target_title", "目标原帖标题"],
    ["target_author", "原帖作者"],
    ["target_id", "原帖/楼层 ID"],
    ["target_context", "原帖上下文摘要"],
  ];

  function queueStatusMeta(item) {
    const st = item.status || "pending_review";
    if (st === "pending_review") {
      if (item.awaiting_human_approval) {
        return { label: "已到点 · 必须人工批准", cls: "state-warn" };
      }
      if (item.require_human_approval) {
        return { label: "待人工批准", cls: "state-warn" };
      }
      return item.is_due
        ? { label: "已到点 · 待 Reviewer 盲审", cls: "state-warn" }
        : { label: "待你 Review", cls: "state-warn" };
    }
    if (st === "approved") {
      return item.is_due
        ? { label: "已批准 · 等待发帖执行", cls: "state-ok" }
        : { label: "人工已批准", cls: "state-ok" };
    }
    if (st === "ai_reviewing") return { label: "独立 Reviewer 审核中", cls: "state-warn" };
    if (st === "ai_approved") return { label: "Reviewer 批准 · 待发", cls: "state-ok" };
    if (st === "rejected") return { label: "已人工驳回", cls: "state-danger" };
    if (st === "ai_rejected") return { label: "Reviewer 拦截", cls: "state-danger" };
    if (st === "published") return { label: "已发布", cls: "state-ok" };
    if (st === "awaiting_qr") return { label: "已存草稿 · 待扫码", cls: "state-warn" };
    if (st === "failed") return { label: "发布失败", cls: "state-danger" };
    return { label: st, cls: "state-neutral" };
  }

  function renderPublishQueue(payload) {
    const pq = (payload && payload.publish_queue) || { counts: {}, items: [] };
    const counts = pq.counts || {};
    const pill = document.getElementById("queue-summary-pill");
    if (pill) {
      const parts = [`待 Review ${counts.pending_review ?? 0}`, `已批准 ${counts.approved ?? 0}`];
      if ((counts.due_now ?? 0) > 0) parts.push(`已到点 ${counts.due_now}`);
      if ((counts.published ?? 0) > 0) parts.push(`已发 ${counts.published}`);
      pill.textContent = parts.join(" · ");
    }

    const items = pq.items || [];
    const filter = state.queueFilter;
    const filtered = items.filter((it) => {
      const st = it.status || "pending_review";
      if (filter === "all") return true;
      if (filter === "upcoming") return !["published", "awaiting_qr"].includes(st);
      if (filter === "approved") return st === "approved" || st === "ai_approved";
      if (filter === "rejected") return st === "rejected" || st === "ai_rejected";
      if (filter === "published") return st === "published" || st === "awaiting_qr";
      return st === filter;
    });

    const listEl = document.getElementById("queue-list");
    if (!listEl) return;
    if (filtered.length === 0) {
      listEl.innerHTML = `<div class="empty-cell" style="grid-column:1/-1">当前筛选下暂无计划发布稿件，可点击右上角「+ 新建计划稿」或等待下次自动备稿。</div>`;
      return;
    }

    const elapsed = elapsedSinceLoadSec();
    listEl.innerHTML = filtered
      .map((it) => {
        const meta = queueStatusMeta(it);
        const basePfLabel = PLATFORM_LABELS[it.platform] || it.platform;
        const pfLabel =
          it.content_type === "comment"
            ? `${basePfLabel} · 评论`
            : it.content_type === "long_form"
              ? `${basePfLabel} · 长文${it.thread_segment_count ? ` (${it.thread_segment_count}段)` : ""}`
              : basePfLabel;
        const remSec = it.remaining_seconds !== null && it.remaining_seconds !== undefined
          ? Math.max(0, it.remaining_seconds - elapsed)
          : null;
        const countdownText = ["published", "awaiting_qr"].includes(it.status)
          ? ""
          : remSec === 0
            ? "（已到预设时间）"
            : remSec !== null
              ? `（还剩 ${formatDuration(remSec)}）`
              : "";

        const cardCls = [
          "queue-card",
          it.is_due ? "is-due" : "",
          it.status === "approved" || it.status === "ai_approved" ? "is-approved" : "",
          it.status === "rejected" || it.status === "ai_rejected" ? "is-rejected" : "",
        ]
          .filter(Boolean)
          .join(" ");

        const topicsHtml = (it.topics || []).length
          ? `<div class="q-topics">${it.topics.map((t) => `<span class="q-topic">#${esc(t)}</span>`).join("")}</div>`
          : "";

        const thumbsHtml = (it.image_urls || []).length
          ? `<div class="q-thumbs${it.image_urls.length === 1 ? " is-single" : ""}">${it.image_urls
              .map(
                (u, idx) =>
                  `<button type="button" class="q-thumb" data-lightbox-src="${esc(u)}" data-lightbox-cap="${esc(
                    `${it.title || pfLabel} · 配图 ${idx + 1}/${it.image_urls.length}`
                  )}"><img src="${esc(u)}" alt="配图 ${idx + 1}" loading="lazy" /></button>`
              )
              .join("")}</div>`
          : "";

        const warnings = it.compliance_warnings || [];
        const lintHtml = warnings.length
          ? `<div class="q-meta-box is-warn"><strong>合规预检提示：</strong>${esc(warnings.join("；"))}</div>`
          : `<div class="q-meta-box is-ok">合规预检通过</div>`;

        const hr = it.human_review || {};
        const hrHtml = hr.reviewed_at
          ? `<div class="q-meta-box ${hr.decision === "rejected" ? "is-danger" : "is-ok"}"><strong>人工 Review（${esc(
              hr.reviewed_at
            )}）：</strong>${hr.decision === "approved" ? "已批准发布" : "已驳回/暂缓"}${
              hr.note ? ` — ${esc(hr.note)}` : ""
            }</div>`
          : "";

        const ar = it.ai_review || {};
        const arHtml = ar.reviewed_at
          ? `<div class="q-meta-box ${ar.decision === "APPROVE" ? "is-ok" : "is-danger"}"><strong>独立 Reviewer（${esc(
              ar.reviewer || "readonly-reviewer"
            )} · ${esc(ar.reviewed_at)}）：${esc(ar.decision || "")}</strong>${
              ar.summary ? ` — ${esc(ar.summary)}` : ""
            }</div>`
          : "";

        const pr = it.publish_result || {};
        const prHtml = pr.published_at || pr.error
          ? `<div class="q-meta-box ${pr.error ? "is-danger" : "is-ok"}">${
              pr.error
                ? `<strong>发布失败：</strong>${esc(pr.error)}`
                : `<strong>已于 ${esc(pr.published_at)} 发布</strong>${
                    pr.audit_status ? ` · ${esc(pr.audit_status)}` : ""
                  }${
                    pr.url
                      ? ` · <a class="text-link" href="${esc(pr.url)}" target="_blank" rel="noreferrer">查看原文</a>`
                      : ""
                  }`
            }</div>`
          : "";

        const strategyHtml = it.strategy_note
          ? `<div class="muted" style="font-size:12px">排期说明：${esc(it.strategy_note)}</div>`
          : "";

        const reviewHref = `/review/${encodeURIComponent(it.id)}`;
        const isFinal = ["published", "ai_reviewing"].includes(it.status);
        const actionsHtml = isFinal
          ? `
            <div class="q-actions">
              <span class="muted" style="font-size:12px">ID: ${esc(it.id)}</span>
              <a class="btn-open-tab" href="${reviewHref}" target="_blank" rel="noopener">新标签页查看 ↗</a>
            </div>
          `
          : `
            <div class="q-actions">
              <div class="q-actions-left">
                ${
                  it.status !== "approved"
                    ? `<button type="button" class="btn-approve" data-qact="approve" data-qid="${esc(it.id)}">批准发布</button>`
                    : `<button type="button" class="btn-ghost" data-qact="pending" data-qid="${esc(it.id)}">撤回待审</button>`
                }
                ${
                  it.status !== "rejected"
                    ? `<button type="button" class="btn-reject" data-qact="reject" data-qid="${esc(it.id)}">驳回 / 暂缓</button>`
                    : `<button type="button" class="btn-ghost" data-qact="pending" data-qid="${esc(it.id)}">重新待审</button>`
                }
              </div>
              <div class="q-actions-right">
                <a class="btn-open-tab" href="${reviewHref}" target="_blank" rel="noopener">新标签页审阅 ↗</a>
                <button type="button" class="btn-ghost" data-qact="edit" data-qid="${esc(it.id)}">编辑 / 改时间</button>
                <button type="button" class="btn-ghost" data-qact="delete" data-qid="${esc(it.id)}">删除</button>
              </div>
            </div>
          `;

        return `
          <article class="${cardCls}" data-qid="${esc(it.id)}">
            <div class="q-top">
              <div class="q-badges">
                <span class="q-platform pf-${esc(it.platform)}">${esc(pfLabel)}</span>
                <span class="state-tag ${meta.cls}">${esc(meta.label)}</span>
              </div>
              <div class="q-time">${esc(formatCstWithWeekday(it.scheduled_at))} CST<span class="q-countdown">${esc(countdownText)}</span></div>
            </div>
            ${
              it.title || it.target_title
                ? `<div class="q-title"><a class="q-title-link" href="${reviewHref}" target="_blank" rel="noopener">${esc(
                    it.title || it.target_title
                  )} <span class="q-ext-arrow" aria-hidden="true">↗</span></a></div>`
                : ""
            }
            ${
              it.content_type === "comment" && it.target_url
                ? `<div class="muted" style="font-size:12px">目标原帖：<a class="text-link" href="${esc(
                    it.target_url
                  )}" target="_blank" rel="noreferrer">${esc(
                    it.target_title || it.target_url
                  )}</a></div>`
                : ""
            }
            ${it.platform === "blog" ? `<div class="q-meta-box">${BLOG_FIELDS.map(([key, label]) =>
              `<div><strong>${label}：</strong>${esc(it[key] || "未填写")}</div>`).join("")}</div>` : ""}
            <div class="q-body">${esc(it.body)}</div>
            ${topicsHtml}
            ${thumbsHtml}
            ${strategyHtml}
            ${lintHtml}
            ${hrHtml}
            ${arHtml}
            ${prHtml}
            ${actionsHtml}
          </article>
        `;
      })
      .join("");
  }

  function openQueueModal(item) {
    const modal = document.getElementById("queue-modal");
    const errEl = document.getElementById("qf-error");
    errEl.classList.add("is-hidden");
    errEl.textContent = "";
    const isEdit = Boolean(item);
    document.getElementById("queue-modal-title").textContent = isEdit ? "编辑计划发布稿" : "新建计划发布稿（未来 3 天）";
    document.getElementById("qf-id").value = isEdit ? item.id : "";
    document.getElementById("qf-platform").value = isEdit ? item.platform : "xiaohongshu";
    if (isEdit && item.scheduled_at) {
      document.getElementById("qf-scheduled").value = item.scheduled_at.replace(" ", "T").slice(0, 16);
    } else {
      const def = new Date(Date.now() + 24 * 3600 * 1000);
      const pad = (n) => String(n).padStart(2, "0");
      document.getElementById("qf-scheduled").value =
        `${def.getFullYear()}-${pad(def.getMonth() + 1)}-${pad(def.getDate())}T10:30`;
    }
    document.getElementById("qf-title").value = isEdit ? item.title || "" : "";
    document.getElementById("qf-body").value = isEdit ? item.body || "" : "";
    document.getElementById("qf-topics").value = isEdit ? (item.topics || []).join(", ") : "";
    document.getElementById("qf-strategy").value = isEdit ? item.strategy_note || "" : "";
    const qfType = document.getElementById("qf-content-type");
    if (qfType) qfType.value = isEdit ? item.content_type || "short" : "short";
    COMMENT_TARGET_FIELDS.forEach(([key]) => {
      const input = document.getElementById("qf-" + key);
      if (input) input.value = isEdit ? item[key] || "" : "";
    });
    BLOG_FIELDS.forEach(([key]) => {
      document.getElementById("qf-" + key).value = isEdit ? item[key] || "" : "";
    });
    syncQueueCommentFields();
    syncQueueBlogFields();
    modal.classList.remove("is-hidden");
  }

  function syncQueueCommentFields() {
    const qfType = document.getElementById("qf-content-type");
    const wrap = document.getElementById("qf-comment-fields");
    if (!qfType || !wrap) return;
    const isComment = qfType.value === "comment";
    wrap.classList.toggle("is-hidden", !isComment);
    const hint = document.getElementById("qf-comment-hint");
    if (hint) hint.classList.toggle("is-hidden", !isComment);
  }

  function syncQueueBlogFields() {
    const show = document.getElementById("qf-platform").value === "blog";
    document.getElementById("qf-blog-fields").classList.toggle("is-hidden", !show);
    BLOG_FIELDS.forEach(([key]) => { document.getElementById("qf-" + key).disabled = !show; });
  }

  function closeQueueModal() {
    document.getElementById("queue-modal").classList.add("is-hidden");
  }

  async function submitQueueReview(itemId, decision, note, revision) {
    const resp = await fetch(`/api/queue/${encodeURIComponent(itemId)}/review`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ decision, note: note || "", expected_revision: revision }),
    });
    const data = await resp.json();
    if (!resp.ok || !data.ok) {
      throw new Error(data.error || `HTTP ${resp.status}`);
    }
    if (state.payload) {
      state.payload.publish_queue = data.queue;
      state.loadedAtMs = Date.now();
      renderPublishQueue(state.payload);
    }
    notifyQueueChanged(itemId);
  }

  async function submitQueueDelete(itemId) {
    const resp = await fetch(`/api/queue/${encodeURIComponent(itemId)}`, { method: "DELETE" });
    const data = await resp.json();
    if (!resp.ok || !data.ok) {
      throw new Error(data.error || `HTTP ${resp.status}`);
    }
    if (state.payload) {
      state.payload.publish_queue = data.queue;
      state.loadedAtMs = Date.now();
      renderPublishQueue(state.payload);
    }
    notifyQueueChanged(itemId);
  }

  function renderAll() {
    if (!state.payload) return;
    renderAlerts(state.payload);
    renderGoalAndKPIs(state.payload);
    renderPublishQueue(state.payload);
    renderFunnel(state.payload);
    renderChart(state.payload);
    renderCooldowns(state.payload);
    renderChannels(state.payload);
    renderActionsAndUsers(state.payload);
  }

  async function loadDashboard(forceRefresh) {
    const btn = document.getElementById("refresh-btn");
    btn.disabled = true;
    btn.textContent = forceRefresh ? "正在查询生产库..." : "加载中...";
    try {
      const url = forceRefresh ? "/api/refresh" : "/api/dashboard";
      const resp = await fetch(url, { method: forceRefresh ? "POST" : "GET" });
      if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
      state.payload = await resp.json();
      state.loadedAtMs = Date.now();
      renderAll();
    } catch (err) {
      const banner = document.getElementById("alert-banner");
      banner.classList.remove("is-hidden", "is-warn");
      banner.textContent = `拉取看板数据失败：${err.message}`;
    } finally {
      btn.disabled = false;
      btn.textContent = "刷新生产数据";
    }
  }

  function bindSegmented(containerId, attrName, onChange) {
    const root = document.getElementById(containerId);
    root.addEventListener("click", (e) => {
      const btn = e.target.closest("button[data-" + attrName + "]");
      if (!btn) return;
      root.querySelectorAll(".segmented-item").forEach((el) => {
        const active = el === btn;
        el.classList.toggle("is-active", active);
        el.setAttribute("aria-selected", active ? "true" : "false");
      });
      onChange(btn.getAttribute("data-" + attrName));
    });
  }

  bindSegmented("window-switch", "window", (val) => {
    state.windowKey = val;
    renderAll();
  });

  bindSegmented("chart-switch", "chart", (val) => {
    state.chartTab = val;
    if (state.payload) renderChart(state.payload);
  });

  bindSegmented("platform-filter", "platform", (val) => {
    state.platformFilter = val;
    if (state.payload) renderActionsAndUsers(state.payload);
  });

  bindSegmented("queue-filter", "qstatus", (val) => {
    state.queueFilter = val;
    if (state.payload) renderPublishQueue(state.payload);
  });

  document.getElementById("queue-new-btn").addEventListener("click", () => {
    openQueueModal(null);
  });

  document.getElementById("qf-content-type")?.addEventListener("change", syncQueueCommentFields);
  document.getElementById("qf-platform").addEventListener("change", syncQueueBlogFields);

  document.getElementById("queue-modal-close").addEventListener("click", closeQueueModal);
  document.getElementById("queue-modal-cancel").addEventListener("click", closeQueueModal);
  document.getElementById("queue-modal").addEventListener("click", (e) => {
    if (e.target.id === "queue-modal") closeQueueModal();
  });

  document.getElementById("queue-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const errEl = document.getElementById("qf-error");
    const submitBtn = document.getElementById("qf-submit");
    errEl.classList.add("is-hidden");
    const itemId = document.getElementById("qf-id").value.trim();
    const body = {
      platform: document.getElementById("qf-platform").value,
      scheduled_at: document.getElementById("qf-scheduled").value.replace("T", " "),
      title: document.getElementById("qf-title").value.trim(),
      body: document.getElementById("qf-body").value.trim(),
      topics: document.getElementById("qf-topics").value.trim(),
      strategy_note: document.getElementById("qf-strategy").value.trim(),
      reopen: true,
    };
    const qfType = document.getElementById("qf-content-type");
    if (qfType) {
      body.content_type = qfType.value;
      if (qfType.value === "comment") {
        COMMENT_TARGET_FIELDS.forEach(([key]) => {
          const input = document.getElementById("qf-" + key);
          if (input) body[key] = input.value.trim();
        });
      }
    }
    if (body.platform === "blog") {
      BLOG_FIELDS.forEach(([key]) => { body[key] = document.getElementById("qf-" + key).value.trim(); });
    }
    submitBtn.disabled = true;
    try {
      const url = itemId ? `/api/queue/${encodeURIComponent(itemId)}` : "/api/queue";
      const resp = await fetch(url, {
        method: itemId ? "PATCH" : "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      const data = await resp.json();
      if (!resp.ok || !data.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      if (state.payload) {
        state.payload.publish_queue = data.queue;
        state.loadedAtMs = Date.now();
        renderPublishQueue(state.payload);
      }
      notifyQueueChanged((data.item && data.item.id) || itemId);
      closeQueueModal();
    } catch (err) {
      errEl.textContent = err.message;
      errEl.classList.remove("is-hidden");
    } finally {
      submitBtn.disabled = false;
    }
  });

  document.getElementById("queue-list").addEventListener("click", async (e) => {
    const thumb = e.target.closest("button[data-lightbox-src]");
    if (thumb) {
      document.getElementById("lightbox-img").src = thumb.getAttribute("data-lightbox-src");
      document.getElementById("lightbox-caption").textContent = thumb.getAttribute("data-lightbox-cap") || "";
      document.getElementById("lightbox-modal").classList.remove("is-hidden");
      return;
    }
    const btn = e.target.closest("button[data-qact]");
    if (!btn) return;
    const act = btn.getAttribute("data-qact");
    const qid = btn.getAttribute("data-qid");
    const items = (state.payload && state.payload.publish_queue && state.payload.publish_queue.items) || [];
    const item = items.find((x) => x.id === qid);

    try {
      if (act === "edit" && item) {
        openQueueModal(item);
        return;
      }
      if (act === "approve") {
        btn.disabled = true;
        await submitQueueReview(qid, "approved", "", item?.revision);
        return;
      }
      if (act === "pending") {
        btn.disabled = true;
        await submitQueueReview(qid, "pending", "", item?.revision);
        return;
      }
      if (act === "reject") {
        const note = window.prompt("可选：填写驳回/修改意见（留空则直接暂缓不发）", (item && item.human_review && item.human_review.note) || "");
        if (note === null) return;
        btn.disabled = true;
        await submitQueueReview(qid, "rejected", note, item?.revision);
        return;
      }
      if (act === "delete") {
        if (!window.confirm(`确认删除计划稿「${(item && (item.title || item.id)) || qid}」？`)) return;
        btn.disabled = true;
        await submitQueueDelete(qid);
      }
    } catch (err) {
      window.alert(`操作失败：${err.message}`);
    } finally {
      btn.disabled = false;
    }
  });

  document.getElementById("lightbox-close").addEventListener("click", () => {
    document.getElementById("lightbox-modal").classList.add("is-hidden");
  });
  document.getElementById("lightbox-modal").addEventListener("click", (e) => {
    if (e.target.id === "lightbox-modal") {
      document.getElementById("lightbox-modal").classList.add("is-hidden");
    }
  });

  document.getElementById("refresh-btn").addEventListener("click", () => {
    loadDashboard(true);
  });

  // Real-time cross-tab & focus sync so review decisions from /review/:id reflect immediately
  try {
    if (typeof BroadcastChannel !== "undefined") {
      const bc = new BroadcastChannel("rss-pal-queue-sync");
      bc.addEventListener("message", () => {
        syncQueueOnly();
      });
    }
  } catch (_) {}

  window.addEventListener("storage", (e) => {
    if (e.key === "rss_pal_queue_sync") {
      syncQueueOnly();
    }
  });

  window.addEventListener("focus", () => {
    syncQueueOnly();
  });

  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") {
      syncQueueOnly();
    }
  });

  setInterval(() => {
    if (state.payload) {
      renderCooldowns(state.payload);
      if (document.visibilityState === "visible") {
        syncQueueOnly();
      } else {
        renderPublishQueue(state.payload);
      }
    }
  }, 15000);

  loadDashboard(false);
})();
