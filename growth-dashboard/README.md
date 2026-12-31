# RSS Pal Growth Dashboard

## Overview
本地 Docker 运行的 Python 3.12 标准库 HTTP 服务（默认监听 `http://127.0.0.1:9987`），用于 RSS Pal 0 → 100 增长运营驾驶舱。服务由 `server.py` 统一对外提供，聚合通过 SSH 直连生产 PostgreSQL 的实时只读漏斗指标（`db_client.py`）、本机挂载的 `../.orca-workflow` 增长日志与渠道快照（`ops_parser.py`），以及未来 3 天计划发布与人工 Review 队列（`publish_queue.py`）。

### 数据架构
- **生产库漏斗（实时只读）**：容器通过只读挂载的 SSH 私钥直连生产主机，在只读事务中单次查询 `users`、`funnel_events`、`site_page_views` 并返回 JSON，默认内存缓存 `120s`，页面支持一键强制刷新（`POST /api/refresh`）。
- **全渠道与计划发布队列（本机挂载）**：挂载 `../.orca-workflow` 目录，读取 `growth-ops-snapshot.json` 与 `growth-ops-log.md`，并读写 `publish-queue.json`（未来 3 天计划发布与人工 Review 队列）及提供 `queue-assets/` 配图安全预览。到点未人工 Review 的稿件由 15 分钟零消耗 precheck 的 Orca Automation 发起独立只读 Reviewer 盲审，获 `APPROVE` 后自动发布。
- **零公网暴露**：仅绑定 `127.0.0.1:9987`（驾驶舱）与 `127.0.0.1:9988`（线上 Umami 看板隧道），不改动主项目线上生产服务。

### 启动与维护
```bash
cd growth-dashboard
docker compose up -d --build
```

检查健康状态：
```bash
curl -s http://127.0.0.1:9987/api/health
curl -s http://127.0.0.1:9988/api/heartbeat
```

## Interface
- 生产库只读客户端（`db_client.py`）：
  - `[db_client.py:SSHConfig]` / `[db_client.py:SSHConfig.from_env]`：SSH 与 PostgreSQL 连接配置（`PROD_SSH_HOST`、`PROD_SSH_USER`、`PROD_SSH_PORT`、`PROD_SSH_KEY_PATH`、`PROD_SSH_KNOWN_HOSTS_PATH`、`PROD_REMOTE_DIR`、`PROD_PG_USER`、`PROD_PG_DB`、`PROD_SSH_CONNECT_TIMEOUT`、`PROD_SSH_COMMAND_TIMEOUT`）。
  - `[db_client.py:ProdDBClient]`：`is_configured()`、`fetch_live()`、`get_metrics(force_refresh=False)`，内存缓存 TTL 由 `DB_CACHE_TTL_SECONDS` 控制（默认 `120`）。
  - `[db_client.py:READ_ONLY_FUNNEL_SQL]`、`[db_client.py:extract_json_payload]`、`[db_client.py:build_ssh_command]`：在单次只读查询中汇总 `users`、`funnel_events` 与 `site_page_views` 并用起止标记包裹 JSON 输出。
  - `[db_client.py:parse_excluded_visitor_ids]`、`[db_client.py:build_read_only_funnel_sql]`：把管理员指纹（`DEFAULT_EXCLUDED_ADMIN_VISITOR_IDS` / `EXCLUDED_ADMIN_VISITOR_IDS`）与自动检测出的机器脉冲访客合并进 `excluded_traffic_visitors` CTE，再统一过滤所有曝光/漏斗聚合；阈值常量 `[db_client.py:PULSE_LOOKBACK_DAYS]`、`[db_client.py:PULSE_MAX_PAGE_VIEWS]`、`[db_client.py:PULSE_MAX_FOOTPRINT_SECONDS]`、`[db_client.py:PULSE_BURST_WINDOW_SECONDS]`、`[db_client.py:PULSE_BURST_MIN_VISITORS]`、`[db_client.py:PULSE_PAIR_WINDOW_SECONDS]`。
- 运营日志与冷却解析器（`ops_parser.py`）：
  - `[ops_parser.py:parse_growth_log]`、`[ops_parser.py:next_slot_at_or_after]`、`[ops_parser.py:compute_cooldowns]`、`[ops_parser.py:load_ops_state]`：解析 `growth-ops-log.md` 与 `growth-ops-snapshot.json`，并依据 `[ops_parser.py:ORCA_SLOTS]`、`[ops_parser.py:XHS_GOLDEN_SLOTS]`、`[ops_parser.py:JIKE_ALLOWED_SLOTS]` 计算各渠道冷却状态与下一可发档期。
- 计划发布与审核队列（`publish_queue.py`）：
  - `[publish_queue.py:load_queue]`、`[publish_queue.py:create_queue_item]`、`[publish_queue.py:update_queue_item]`、`[publish_queue.py:review_queue_item]`、`[publish_queue.py:delete_queue_item]`、`[publish_queue.py:get_queue_item]`、`[publish_queue.py:get_due_items]`、`[publish_queue.py:lint_queue_item]`、`[publish_queue.py:parse_cst_time]`、`[publish_queue.py:normalize_scheduled_at]`。
  - 常量：`[publish_queue.py:QUEUE_FILENAME]`（`publish-queue.json`）、`[publish_queue.py:ASSETS_DIRNAME]`（`queue-assets`）、`[publish_queue.py:VALID_PLATFORMS]`（`xiaohongshu`、`x`、`jike`、`wechat`）、`[publish_queue.py:VALID_STATUSES]`、`[publish_queue.py:EDITABLE_STATUSES]`、`[publish_queue.py:DUE_ELIGIBLE_STATUSES]`。
- HTTP 服务（`server.py`，环境变量 `DASHBOARD_HOST=0.0.0.0`、`DASHBOARD_PORT=9987`、`ORCA_WORKFLOW_DIR=/data/orca`）：
  - `[server.py:assemble_dashboard_payload]`、`[server.py:create_handler]`、`[server.py:main]`。
  - 路由（`[server.py:DashboardHandler.do_GET]`、`[server.py:DashboardHandler.do_POST]`、`[server.py:DashboardHandler.do_PATCH]`、`[server.py:DashboardHandler.do_DELETE]`、`[server.py:DashboardHandler.do_HEAD]`、`[server.py:DashboardHandler.do_OPTIONS]`）：
    - `GET /api/health`（`200`）、`GET /api/dashboard[?refresh=1|true|yes]`（`200`）、`POST /api/refresh`（`200`）。
    - `GET /api/queue`（`200`）、`POST /api/queue`（`201`/`400`/`500`）、`GET /api/queue/<id>`（`200`/`404`）、`PATCH /api/queue/<id>`（`200`/`400`/`404`/`500`）、`DELETE /api/queue/<id>`（`200`/`400`/`404`/`500`）、`POST /api/queue/<id>/review`（`200`/`400`/`404`/`500`）。
    - `GET /api/queue-assets/<rel_path>`（`200`/`403`/`404`）、`GET /review` 与 `GET /review/<id>`（注入 `window.__REVIEW_BOOTSTRAP__`）、`GET /*`（托管 `static/`）、`GET /favicon.ico`（`204`）、`HEAD /|/api/health|/api/queue|/review/*`（`200`）、`OPTIONS *`（`204`）。
- Docker 打包与配置：`[Dockerfile:FROM]`（`python:3.12-alpine` + `openssh-client`，`EXPOSE 9987`，30s `HEALTHCHECK`）、`[docker-compose.yml:services.growth-dashboard]`（绑定 `127.0.0.1:9987:9987`，挂载 `../.orca-workflow:/data/orca:rw` 及只读 SSH 私钥与 `known_hosts`）、`[docker-compose.yml:services.umami-tunnel]`（常驻 SSH 端口转发容器，绑定 `127.0.0.1:${UMAMI_LOCAL_PORT:-9988}:9988` 转发至线上 `127.0.0.1:3000` Umami 后台，自动保活与断线重连）、`[.env.example:PROD_SSH_HOST]`。
- 子目录：
  - [static](./static/README.md) — 由 `server.py` 托管的原生 HTML/JS 驾驶舱与待审稿件审核前端。

## Invariants
- 流量污染隔离（只读、保守）：`build_read_only_funnel_sql` 在同一个只读事务内计算 `visitor_profile` → `pulse_candidates`，仅当访客是 30 天内首次出现、全部 PV 来源为 `direct`、PV 数 `1..PULSE_MAX_PAGE_VIEWS`、停留时长 `<= PULSE_MAX_FOOTPRINT_SECONDS`、且没有任何 `public_view`/`first_read` 以外的互动步骤（无 CTA、注册、订阅、次日回访）时，才纳入机器脉冲候选；候选满足「`±PULSE_BURST_WINDOW_SECONDS` 窗口内 `>= PULSE_BURST_MIN_VISITORS` 个新 direct 访客」或「未访问任何真实落地页且 `PULSE_PAIR_WINDOW_SECONDS` 内出现同一指纹访客」才被排除。真实投放（`campaign`/`external`）、曾点击 CTA、注册转化与老访客（首次出现早于 30 天）永不被排除（`[db_client.py:build_read_only_funnel_sql]`）。
- 生产 SQL 只读约束与 SSH 安全隔离：`READ_ONLY_FUNNEL_SQL` 强制开启 `SET default_transaction_read_only = on;`（`[db_client.py:READ_ONLY_FUNNEL_SQL]`）；`psql` 以 `-At -q -v ON_ERROR_STOP=1` 执行，标准输出必须同时包含 `JSON_START_MARKER` 与 `JSON_END_MARKER`（`[db_client.py:extract_json_payload]`）；SSH 启用 `BatchMode=yes`、`IdentitiesOnly=yes`，当 `known_hosts` 文件存在时强制 `StrictHostKeyChecking=yes`（`[db_client.py:build_ssh_command]`）；只读挂载的私钥会复制到 `/tmp` 下权限为 `0o600` 的临时文件，并在 `finally` 中删除（`[db_client.py:_prepare_private_key]`、`[db_client.py:ProdDBClient.fetch_live]`）。
- 线程安全缓存与零 I/O 读取：`ProdDBClient.peek_metrics` 在不持锁取网络的前提下返回 `live_cache` / `live_stale_cache` 快照（`/review` 首屏专用，`[db_client.py:ProdDBClient.peek_metrics]`）；`ProdDBClient.get_metrics` 仍是唯一发网络请求的入口，`cache_ttl_seconds` 内返回 `live_cache`，实时查询失败且已有缓存时降级返回 `live_stale_cache`；当实时与缓存数据均不可用时，`assemble_dashboard_payload` 回退至 `growth-ops-snapshot.json` 中的 `db_snapshot`（`status="fallback"`）（`[server.py:assemble_dashboard_payload]`）。
- 审批页 12 天序列口径：`review_insight.build_series` 以 `Asia/Shanghai` 自然日聚合，`published` 取实际发布日、`approved`/`pending` 取计划排期日，窗口固定 `today-6 .. today+5`（`today_index=6`）（`[review_insight.py:build_series]`、`[server.py:DashboardHandler._review_insight]`）。`ProdDBClient.get_metrics` 持有 `self._lock`，在 `cache_ttl_seconds` 内返回 `live_cache`，实时查询失败且已有缓存时降级返回 `live_stale_cache`；当实时与缓存数据均不可用时，`assemble_dashboard_payload` 回退至 `growth-ops-snapshot.json` 中的 `db_snapshot`（`status="fallback"`）（`[db_client.py:ProdDBClient.get_metrics]`、`[server.py:assemble_dashboard_payload]`）。
- 路径穿越、请求体、CORS 与 XSS 防护：静态资源与队列配图处理器会规范化路径并校验根目录包含关系（越界返回 `403`），队列配图仅放行 `.png`/`.jpg`/`.jpeg`/`.webp`/`.gif` 扩展名（`[server.py:DashboardHandler._serve_static]`、`[server.py:DashboardHandler._serve_queue_asset]`）；JSON 请求体上限 2 MiB 且顶层必须为 `dict`（`[server.py:DashboardHandler._read_json_body]`）；CORS 仅允许 `null`、`https://share.orca.dev`、`http://127.0.0.1:9987` 与 `http://localhost:9987`（`[server.py:DashboardHandler._cors_origin]`）；队列项 ID 拒绝包含 `/`（`[server.py:DashboardHandler.do_GET]`）；审稿页 SSR 注入将 `</` 转义为 `<\/`（`[server.py:DashboardHandler._serve_review_page]`）。
- 队列互斥锁、原子落盘与状态机约束：所有队列文件读写均持有 `_QUEUE_LOCK`，并通过同目录临时文件 + `os.replace` 原子替换（`[publish_queue.py:_QUEUE_LOCK]`、`[publish_queue.py:_write_raw_unlocked]`）；缺失或损坏的 JSON 自动恢复为 `_default_doc()`（`[publish_queue.py:_read_raw_unlocked]`）；编辑操作要求状态属于 `EDITABLE_STATUSES`（`reopen=True` 可将 `approved`/`rejected`/`ai_rejected`/`failed` 重置为 `pending_review` 并清空 `human_review`，但 `published`/`ai_reviewing`/`awaiting_qr` 仍不可编辑），人工审核接受 `approved`/`rejected`/`pending`（`published` 与 `ai_reviewing` 状态禁止变更），已发布（`published`）稿件不可删除；`xiaohongshu`/`wechat` 必须填写非空标题，话题数上限 10 个；`_sanitize_images` 在 `rel.split("/")` 包含 `".."` 时直接丢弃整条图片路径条目（而非仅移除 `..` 路径段）（`[publish_queue.py:_sanitize_images]`）；`lint_queue_item` 生成非阻塞的平台合规告警（`[publish_queue.py:create_queue_item]`、`[publish_queue.py:update_queue_item]`、`[publish_queue.py:review_queue_item]`、`[publish_queue.py:delete_queue_item]`、`[publish_queue.py:lint_queue_item]`）。
- 日志解析与 SOP 冷却规则：`parse_growth_log` 默认基线 `12` / 目标 `112`（可被日志头正则覆盖），且仅解析 `## 2.` 至下一个 `## ` 之间的 Markdown 表格（`[ops_parser.py:parse_growth_log]`）；`load_ops_state` 计算小红书最近发布时间时排除已限流/拦截条目，并仅在未废弃笔记范围内统计 `all_healthy`（`[ops_parser.py:load_ops_state]`）；`compute_cooldowns` 执行 X（间隔 `≥ 6h` 且单日 `< 4` 条）、小红书（间隔 `≥ 24h` 且仅 `10:30`/`19:30` ±30 分钟黄金档）与即刻（间隔 `≥ 48h` 且避开 `00:00–08:00` 夜间静默期）冷却约束（`[ops_parser.py:compute_cooldowns]`）。

## Side Effects
- 启动 `ssh` 子进程在生产主机上执行 `docker compose exec -T postgres psql`，并在 `/tmp` 下创建及清理权限为 `0o600` 的临时私钥副本（`[db_client.py:ProdDBClient.fetch_live]`、`[db_client.py:_prepare_private_key]`）。
- 读取 `growth-ops-log.md`、`growth-ops-snapshot.json`、`publish-queue.json`、`queue-assets/*` 与 `static/*`，并原子写入 `<orca_dir>/publish-queue.json`（`[ops_parser.py:load_ops_state]`、`[publish_queue.py:_write_raw_unlocked]`、`[server.py:DashboardHandler._serve_queue_asset]`）。
- 在 `DASHBOARD_HOST:DASHBOARD_PORT`（默认 `0.0.0.0:9987`，Docker 映射至 `127.0.0.1:9987:9987`）启动 `ThreadingHTTPServer` 并将请求日志输出至标准输出（`[server.py:main]`、`[docker-compose.yml:services.growth-dashboard]`）。

## Verification
- 运行单元测试：`cd growth-dashboard && python3 -m unittest discover -s tests -v`

## 审批页关键增长数字

独立审批页（`/review` 与 `/review/<id>`）顶部不再放审批状态看板，改为一条紧凑的「关键增长数字」：当前总用户与距基线净增、近 24h / 近 7 天新增用户与落地页 UV、以及 100 净增目标进度（基线/目标沿用 `growth-ops-log.md` 与 `ops_parser.load_ops_state`，指标沿用 `db_client.ProdDBClient`）。其下是一张原生 SVG 折线图，覆盖「过去 7 天 + 未来 5 天」共 12 个北京时间自然日（今天为第 7 列，带浅色底、虚线分界与「今天」标签，横轴按 `12-31 周四` 标注）。三条线口径固定：`已发布` 按 `publish_result.published_at`（缺失回退 `scheduled_at`）的实际发布日期；`已审批` 按计划排期日，含已发已审与已批待发；`待审批` 按计划排期日且仅 `pending_review`，未来几天的排期缺口一眼可见。图例给出各线近 7 天/未来 5 天合计，悬停或聚焦任意一天会展示当日明细与稿件 ID。

数字与序列由 `review_insight.build_growth_insight` 生成并随 `window.__REVIEW_BOOTSTRAP__.insight` 注入，同时出现在 `GET /api/dashboard` 的 `insight` 字段里。页面渲染只读 `ProdDBClient.peek_metrics()` 的进程内缓存（零网络 I/O），缓存为空时退回 `growth-ops-snapshot.json` 的 `db_snapshot`，随后由前端在后台请求 `/api/dashboard` 刷新为实时数字；因此冷启动不会阻塞页面，也不会改变既有的 TTL、`live_cache`/`live_stale_cache`/`snapshot` 降级逻辑，`/review/<id>` 的编辑与审批提交路径完全不受影响。图表为纯内联 SVG，无第三方库与 CDN 依赖。

## 过期稿件

审批详情页的「恢复待审」保留原排期，已到期的短稿可能在下一次执行时进入自动审核。「进入下个轮回」先展示下一次北京时间，确认后按原排期每次顺延七天，直到时间在未来。同平台同一时刻已有有效排期时会提示冲突。顺延沿用稿件 ID、内容、配图和审批要求，将旧审批与发布结果存入 `review_history`，新一轮从待审开始。已发布、正在 AI 审核、AI 已批准待发和待扫码的稿件不可顺延。

## 飞书话题审核

排期时间只在展示层附带北京时间中文星期（如 `2026-12-22（周二）19:26`），覆盖飞书待审/改稿/终态卡片、催审提醒、`review_dialogue.py` 的对话上下文，以及 `/review` 详情、历史排期、下轮提示和看板队列卡片；`publish-queue.json`、API 与编辑表单仍使用 `YYYY-MM-DD HH:MM`。星期由 `Asia/Shanghai` 时间或纯日期（东八区）计算，不受容器 UTC 与浏览器时区影响，非法或空时间安全降级为原文。

待审卡片的「网页审批」在运行看板的 Mac 上打开对应稿件（`http://127.0.0.1:9987/review/<id>`），打开页面不会提交决定。手机及其他设备可直接使用「通过」「驳回」。

腾讯云在项目 .env 设置 REVIEW_CHAT_ID（话题群）和 REVIEW_OPEN_ID（该应用下的审核人），复用告警机器人及 card.action.trigger 长连接。部署前由 SSH 用户在项目根目录执行 `mkdir -m 700 review-inbox`。API 只接受指定人在指定群的首次版本决定，回执在该目录持久化。无需开放公网端口。

本机 growth-dashboard/.env 设置 `FEISHU_REVIEW_ENABLED=1` 后重建 growth-dashboard。通过已有 SSH 身份等待并读取回执，按需获取短期应用令牌。需保持本机 Docker 运行。点击按钮后以卡片状态更新为准。审核前会在队列锁内校验消息对应稿件的内容、配图和排期版本。原有发布规则保持不变。

首次运行仅补发按创建时间最近的 5 篇待审稿，同时间取队列靠后的记录。保留 .orca-workflow/feishu-review-state.json，避免重复建话题。新稿全平台通知，改稿更新原卡片。北京时间每天 07:00 至 23:00 计时，发布前剩余 12、3、1 小时在原话题提醒。夜间推迟到早上，首次通知覆盖已过档位，断线恢复只补最近一档，过期不催。排查可查看 `docker compose logs growth-dashboard` 中的 Review sync failed。

### 审核反馈和关闭话题

机器人保存决定后在回调中直接返回临时彩色卡片。后台通过 SSH 等待新回执（每 0.2 秒检查，最多等待 20 秒后重连），核对版本并写入队列，再恢复完整卡片、回复原话题。绿色表示通过，红色表示驳回。已结束的审核重新打开时使用新话题。

在 Mac 上运行 `python3 install_review_closer.py` 安装当前用户的 LaunchAgent。它监听状态文件更新，并每两分钟重试运行 `python3 close_review_topics.py`。脚本只使用 OpenCLI 独立后台窗口中的飞书网页版，需要群主的 Chrome 登录态和 OpenCLI 扩展。脚本核对群、机器人、审核编号与结果，执行「关闭话题」，回读「重新打开话题」后在 .orca-workflow/feishu-closed-topics 下记录完成标记。网页版不可用或页面校验失败会推迟关闭，不影响已保存的审核结果。

### 话题内 Orca 对话与多版本审核卡片

审核人可以直接在审核话题里回复机器人：后端（P1-1）把话题回复原子写入腾讯云 `review-inbox/replies/*.json`，并对 @机器人 / 回复机器人卡片的消息立即回一个 `OnIt` 表情确认。`review_bridge.py` 用确定性指纹 `fp:<sha256前16位>`（排序后的 decision + reply 文件名）做最长 20 秒、每 0.2 秒一次的长轮询，单文件 JSON 损坏会被跳过；第二个位置参数兼容旧版空值 / 数字 count / 新指纹。

`review_notify.py`（容器内 `FEISHU_REVIEW_ENABLED=1`）维护双守护线程：

- `feishu-review`：长轮询决策与回复、常规卡片同步与催审；
- `feishu-review-outbox`：每 0.5 秒排空 `.orca-workflow/feishu-dialogue-outbox/pending/`，把宿主机 Orca 的回答即时回写话题，无需等 20 秒 SSH 周期。

回复只会在「@了机器人」或「`parent_id` 命中本话题 `bot_messages`」时入队到 `.orca-workflow/feishu-dialogue-jobs/pending/`，普通群聊回复被拒绝。状态文件 `feishu-review-state.json` 向后兼容：老 `topics` 自动补 `active_message`、`card_history`、`bot_messages`，顶层补 `seen_replies`（最多保留 500 条）。

每个话题由宿主机 `review_dialogue.py` 维护一个**持久化 Orca Chat 会话**（默认 `codex / gpt-6.3-astra / effort=low / --surface chat`，worktree 为当前仓库根 `path:<repo>`），会话句柄记录在宿主机独立的 `.orca-workflow/feishu-dialogue-sessions.json`（不与容器争抢 `feishu-review-state.json`）。同一话题的后续回复复用该会话；会话失效（不存在/关闭/fenced）会自动重建并重试一次。同一话题 2 秒防抖（最长 5 秒）内连发的多条消息会合并成一个有序回合。

Agent 被明确告知：纯提问/讨论只回答、不改稿；修改意见则通过 `PATCH http://127.0.0.1:9987/api/queue/<id>`（或直接改 `.orca-workflow/publish-queue.json`）完成，已驳回或已通过未发布稿件必须带 `"reopen": true`，配图只能写 `.orca-workflow/queue-assets/<id>/`，严禁发布或动其他稿件。回合前后用 `review_digest` + `updated_at` 判定是否改稿；若改了稿却停在 `approved/rejected/ai_rejected/failed`，守护进程自动补一次 `reopen` 转回 `pending_review`。

回合结果原子写入 outbox：

- **纯问答（`revised=false`）**：只在话题内发文本回复，现有审核卡片与按钮完全不变；
- **发生修改（`revised=true`）**：`publish_revised_card` 重新上传配图、计算新 digest 与新 `version`，先在话题内发送一张新的激活卡片（作为话题回复），随即把版本号切到新版（毫秒窗口内旧卡点击也会被版本校验拒绝），再逐张 PATCH 停用 `card_history` 中所有旧卡（灰色「已更新（旧版已停用）」、无按钮）。单张旧卡 PATCH 失败只记录并由 `reconcile_disabled` 下次重试，不阻塞新卡。连续修订 N 次会保留完整 `card_history`，仅最新一张可操作。

在新卡片上点击通过/驳回时，决策校验对比 `active_message`；终态会把最新活动卡 PATCH 成完整终态卡，并在 `active_message != 根消息` 时把**根卡片** PATCH 成 `root_summary` 终态摘要（终态颜色 + `平台 · 已通过/已驳回 标题` + `审核编号 · <version前20位>`，无按钮），保证 `close_review_topics.py` 仍按根卡片标题与审核编号精准定位并关闭话题；同时发送终态文本回复并记录到 `bot_messages`。

对话期间（job 在 `pending/processing` 或 outbox 在 `pending`）`tick()` 会跳过该稿件的常规卡片同步，避免 Agent 改稿中途被后台抢先原地 PATCH。outbox 单条失败按指数式计数保留重试，超过 5 次移入 `failed/`；未知话题或 JSON 损坏直接移入 `failed/`。

多版本终态时只在**根卡片**（`root_summary`）保留 `审核编号 · <version前20位>`，最新活动回复卡只渲染终态正文与颜色标题、不重复编号，避免 `close_review_topics.py` 在话题面板里匹配到 2 张卡而 `stop`；单卡片话题仍在原卡携带编号。`close_review_topics.py` 关闭前会扫描 `feishu-dialogue-jobs/{pending,processing}` 与 `feishu-dialogue-outbox/pending`，若作业的 `item_id`/`root_id` 仍对应本话题（1800 秒内的新鲜作业）则本轮跳过关闭。修订发卡按 outbox `job_id` 持久化 `pending_revision`，飞书超时重跑复用同一 `version`/`uuid`，靠飞书 uuid 去重避免孤儿卡；外部 `message_id`/`job_id` 拼文件名前统一做 `^[A-Za-z0-9_.-]{1,128}$` 且禁止 `..` 校验，宿主机守护进程会把损坏的 pending 作业隔离到 `failed/`。

在 Mac 宿主机安装守护：

```bash
cd growth-dashboard
python3 install_review_dialogue.py
```

它安装 `top.morefreeze.rss-pal.review-dialogue` LaunchAgent：`WatchPaths` 指向 `.orca-workflow/feishu-dialogue-jobs/pending`，并以 `StartInterval=30`、`ThrottleInterval=2`、`RunAtLoad=true` 兜底；每次运行通过 `fcntl.flock` 保证单实例，排空全部待处理 job 后退出。可用环境变量覆盖 `REVIEW_DIALOGUE_ORCA_BIN`、`REVIEW_DIALOGUE_AGENT`、`REVIEW_DIALOGUE_MODEL`、`REVIEW_DIALOGUE_EFFORT`、`REVIEW_DIALOGUE_WORKTREE`、`REVIEW_DIALOGUE_DEBOUNCE_SECONDS`、`REVIEW_DIALOGUE_WAIT_TIMEOUT`、`REVIEW_DIALOGUE_DASHBOARD_URL`。

飞书应用需要在开放平台开启权限：`im:message:readonly`（读取话题回复/消息内容）与 `im:message.reactions:write_only`（即时 `OnIt` 表情确认），并确保事件订阅包含 `im.message.receive_v1` 与 `card.action.trigger`。

单元测试：`python3 -m unittest discover -s tests -v`（覆盖指纹长轮询、回复入队/竞态、多版本发卡与禁用、终态根卡同步、老状态迁移、outbox 重试、会话复用/重建/防抖、改稿 reopen 与错误回写）。

### Orca 分享页内审批

在运行本机看板的电脑上，允许浏览器为 share.orca.dev 访问本地网络，然后点击文章标题或「页内审批」。分享页在当前页面加载 127.0.0.1:9987 的稿件详情，审批、编辑和顺延由详情页直接提交。无法连接时只显示快照，可点「重新连接」。总览自动同步时保留打开的编辑器。

本机的 `.orca-workflow/build_growth_artifact.py` 在输出总览 HTML 前调用 `artifact_review.with_review(doc)`，在输出独立文章前调用 `with_review(doc, qid)`。两处均需将 growth-dashboard 加入 Python 模块路径。分享页只接收就绪、变更和返回事件，不传递审批决定或本机凭据。
