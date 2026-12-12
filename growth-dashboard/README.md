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
- 生产 SQL 只读约束与 SSH 安全隔离：`READ_ONLY_FUNNEL_SQL` 强制开启 `SET default_transaction_read_only = on;`（`[db_client.py:READ_ONLY_FUNNEL_SQL]`）；`psql` 以 `-At -q -v ON_ERROR_STOP=1` 执行，标准输出必须同时包含 `JSON_START_MARKER` 与 `JSON_END_MARKER`（`[db_client.py:extract_json_payload]`）；SSH 启用 `BatchMode=yes`、`IdentitiesOnly=yes`，当 `known_hosts` 文件存在时强制 `StrictHostKeyChecking=yes`（`[db_client.py:build_ssh_command]`）；只读挂载的私钥会复制到 `/tmp` 下权限为 `0o600` 的临时文件，并在 `finally` 中删除（`[db_client.py:_prepare_private_key]`、`[db_client.py:ProdDBClient.fetch_live]`）。
- 线程安全缓存与三级降级：`ProdDBClient.get_metrics` 持有 `self._lock`，在 `cache_ttl_seconds` 内返回 `live_cache`，实时查询失败且已有缓存时降级返回 `live_stale_cache`；当实时与缓存数据均不可用时，`assemble_dashboard_payload` 回退至 `growth-ops-snapshot.json` 中的 `db_snapshot`（`status="fallback"`）（`[db_client.py:ProdDBClient.get_metrics]`、`[server.py:assemble_dashboard_payload]`）。
- 路径穿越、请求体、CORS 与 XSS 防护：静态资源与队列配图处理器会规范化路径并校验根目录包含关系（越界返回 `403`），队列配图仅放行 `.png`/`.jpg`/`.jpeg`/`.webp`/`.gif` 扩展名（`[server.py:DashboardHandler._serve_static]`、`[server.py:DashboardHandler._serve_queue_asset]`）；JSON 请求体上限 2 MiB 且顶层必须为 `dict`（`[server.py:DashboardHandler._read_json_body]`）；CORS 仅允许 `null`、`https://share.orca.dev`、`http://127.0.0.1:9987` 与 `http://localhost:9987`（`[server.py:DashboardHandler._cors_origin]`）；队列项 ID 拒绝包含 `/`（`[server.py:DashboardHandler.do_GET]`）；审稿页 SSR 注入将 `</` 转义为 `<\/`（`[server.py:DashboardHandler._serve_review_page]`）。
- 队列互斥锁、原子落盘与状态机约束：所有队列文件读写均持有 `_QUEUE_LOCK`，并通过同目录临时文件 + `os.replace` 原子替换（`[publish_queue.py:_QUEUE_LOCK]`、`[publish_queue.py:_write_raw_unlocked]`）；缺失或损坏的 JSON 自动恢复为 `_default_doc()`（`[publish_queue.py:_read_raw_unlocked]`）；编辑操作要求状态属于 `EDITABLE_STATUSES`（`reopen=True` 可将 `rejected`/`ai_rejected`/`failed` 重置为 `pending_review`），人工审核接受 `approved`/`rejected`/`pending`（`published` 与 `ai_reviewing` 状态禁止变更），已发布（`published`）稿件不可删除；`xiaohongshu`/`wechat` 必须填写非空标题，话题数上限 10 个；`_sanitize_images` 在 `rel.split("/")` 包含 `".."` 时直接丢弃整条图片路径条目（而非仅移除 `..` 路径段）（`[publish_queue.py:_sanitize_images]`）；`lint_queue_item` 生成非阻塞的平台合规告警（`[publish_queue.py:create_queue_item]`、`[publish_queue.py:update_queue_item]`、`[publish_queue.py:review_queue_item]`、`[publish_queue.py:delete_queue_item]`、`[publish_queue.py:lint_queue_item]`）。
- 日志解析与 SOP 冷却规则：`parse_growth_log` 默认基线 `12` / 目标 `112`（可被日志头正则覆盖），且仅解析 `## 2.` 至下一个 `## ` 之间的 Markdown 表格（`[ops_parser.py:parse_growth_log]`）；`load_ops_state` 计算小红书最近发布时间时排除已限流/拦截条目，并仅在未废弃笔记范围内统计 `all_healthy`（`[ops_parser.py:load_ops_state]`）；`compute_cooldowns` 执行 X（间隔 `≥ 6h` 且单日 `< 4` 条）、小红书（间隔 `≥ 24h` 且仅 `10:30`/`19:30` ±30 分钟黄金档）与即刻（间隔 `≥ 48h` 且避开 `00:00–08:00` 夜间静默期）冷却约束（`[ops_parser.py:compute_cooldowns]`）。

## Side Effects
- 启动 `ssh` 子进程在生产主机上执行 `docker compose exec -T postgres psql`，并在 `/tmp` 下创建及清理权限为 `0o600` 的临时私钥副本（`[db_client.py:ProdDBClient.fetch_live]`、`[db_client.py:_prepare_private_key]`）。
- 读取 `growth-ops-log.md`、`growth-ops-snapshot.json`、`publish-queue.json`、`queue-assets/*` 与 `static/*`，并原子写入 `<orca_dir>/publish-queue.json`（`[ops_parser.py:load_ops_state]`、`[publish_queue.py:_write_raw_unlocked]`、`[server.py:DashboardHandler._serve_queue_asset]`）。
- 在 `DASHBOARD_HOST:DASHBOARD_PORT`（默认 `0.0.0.0:9987`，Docker 映射至 `127.0.0.1:9987:9987`）启动 `ThreadingHTTPServer` 并将请求日志输出至标准输出（`[server.py:main]`、`[docker-compose.yml:services.growth-dashboard]`）。

## Verification
- 运行单元测试：`cd growth-dashboard && python3 -m unittest discover -s tests -v`

## 飞书话题审核

腾讯云在项目 .env 设置 REVIEW_CHAT_ID（话题群）和 REVIEW_OPEN_ID（该应用下的审核人），复用告警机器人及 card.action.trigger 长连接。部署前由 SSH 用户在项目根目录执行 `mkdir -m 700 review-inbox`。API 只接受指定人在指定群的首次版本决定，回执在该目录持久化。无需开放公网端口。

本机 growth-dashboard/.env 设置 `FEISHU_REVIEW_ENABLED=1` 后重建 growth-dashboard。通过已有 SSH 身份等待并读取回执，按需获取短期应用令牌。需保持本机 Docker 运行。点击按钮后以卡片状态更新为准。审核前会在队列锁内校验消息对应稿件的内容、配图和排期版本。原有发布规则保持不变。

首次运行仅补发按创建时间最近的 5 篇待审稿，同时间取队列靠后的记录。保留 .orca-workflow/feishu-review-state.json，避免重复建话题。新稿全平台通知，改稿更新原卡片。北京时间每天 07:00 至 23:00 计时，发布前剩余 12、3、1 小时在原话题提醒。夜间推迟到早上，首次通知覆盖已过档位，断线恢复只补最近一档，过期不催。排查可查看 `docker compose logs growth-dashboard` 中的 Review sync failed。

### 审核反馈和关闭话题

机器人保存决定后在回调中直接返回临时彩色卡片。后台通过 SSH 等待新回执（每 0.2 秒检查，最多等待 20 秒后重连），核对版本并写入队列，再恢复完整卡片、回复原话题。绿色表示通过，红色表示驳回。已结束的审核重新打开时使用新话题。

在 Mac 上运行 `python3 install_review_closer.py` 安装当前用户的 LaunchAgent。它监听状态文件更新，并每两分钟重试运行 `python3 close_review_topics.py`。脚本只使用 OpenCLI 独立后台窗口中的飞书网页版，需要群主的 Chrome 登录态和 OpenCLI 扩展。脚本核对群、机器人、审核编号与结果，执行「关闭话题」，回读「重新打开话题」后在 .orca-workflow/feishu-closed-topics 下记录完成标记。网页版不可用或页面校验失败会推迟关闭，不影响已保存的审核结果。
