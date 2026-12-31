# RSS Pal 100 常用用户稳定性改造看板

> **目标容量假设**：100 名活跃/常用用户，人均 20~50 个订阅源（全站 2,000~5,000 feeds），日均新增 5,000~20,000 篇文章，高峰期数十并发 API 请求。
> **盘点依据**：4 个只读 Pi worker 对 `backend/`、`docker-compose.yml`、`deploy/`、`status-monitor/`、`frontend/` 的代码与配置实测盘点（完整原始报告存放在 `.orca-workflow/reports/pi-{1..4}-*.txt`）。
> **看板状态说明**：`TODO`（待开始）｜`IN_PROGRESS`（改造中）｜`REVIEW`（独立审查中）｜`DONE`（已验证完成）

---

## 总览看板

| 编号 | 优先级 | 模块 | 改造项 | 核心风险 / 现状问题 | 状态 | 负责人 / Worker |
|------|--------|------|--------|----------------------|------|-----------------|
| **P0-1** | P0 | API & DB | DB 连接池与 HTTP Server 超时治理 | 生产代码无 `SetMaxOpenConns` 等连接池上限、无 HTTP 超时，PG 默认 100 连接极易被打满 | `DONE` | Codex-1 (`fe772d7`) |
| **P0-2** | P0 | 基础设施 | 容器资源限制、日志轮转与健康检查 | Compose 8 服务全部无 CPU/内存 limit、无日志轮转、仅 PG 有 healthcheck；RSSHub Chromium 易 OOM | `DONE` | Codex-1 (`fe772d7`) |
| **P0-3** | P0 | 内容抓取 | Worker 响应体上限、无界查询与有界并发池 | Worker 可信 RSS client 无 body 上限；`GetAllActive`/`ListAll` 无 LIMIT；每日简报 goroutine 随用户数线性暴涨 | `DONE` | Codex-2 (`b16dff7`) |
| **P0-4** | P0 | AI 生成 | AI 队列跨用户公平调度与失败重试上限 | 摘要/分类队列按 `fetched_at` 全局排序无 owner 公平性（单用户刷屏饿死全站）；失败作业无最大重试上限 | `DONE` | Codex-2 (`b16dff7`) |
| **P1-1** | P1 | 抓取 & AI | 热门源跨用户抓取共享与默认 AI 摘要复用 | 多用户订阅同一 URL 按 `feed_id` 独立抓取和独立调 AI，100 用户放大 100 倍抓取与 Token 成本 | `DONE` | Codex-3 (`3714cd3`) |
| **P1-2** | P1 | API & DB | 高频列表/搜索性能、缺失索引与事件表清理 | `/articles` 无 `limit` 上限且拉取 `content` 全列；搜索为 6 列 `ILIKE` 全表扫；`user_preferences`/`reading_progress` 缺 `user_id` 前导索引；`article_events` 无清理 | `DONE` | Codex-1 (`fe772d7`) |
| **P1-3** | P1 | 网关 & API | Nginx 与高开销 API 分层限流 | 两层 Nginx 无 `limit_req`/`limit_conn`；业务 GET 仅靠 DB TaskBudget 无 per-IP 限流 | `DONE` | Codex-4 (`a58fb39`) |
| **P2-1** | P2 | 可观测性 | 核心稳定性指标补齐与告警外发 | 缺失 AI 失败率、DB 连接数、磁盘水位、容器资源监控；045 `opsmonitor` 无外发告警通道 | `DONE` | Codex-4 (`a58fb39`) |
| **P2-2** | P2 | AI 生成 | AI 供应商熔断降级与多 Key 容错 | 无供应商级 fallback / 多 Key 轮换，上游抖动时全站 AI 生成中断 | `DONE` | Codex-7 (`c555f1c`) |
| **P2-3** | P2 | 灾备 | 备份升级为 `pg_dump` 与异地同步 | 当前为 Worker 每日 JSON tar.gz 仅存本机 `./backups`，大数据量易 OOM 且无异地容灾 | `DONE` | Codex-8 (`46a9645`) |

---

## 分模块详细诊断与验收标准

### 1. API 与数据库（P0-1, P1-2, P1-3）
- **现状证据**（详见 `.orca-workflow/reports/pi-3-api-db.txt`）：
  - `backend/cmd/server` 与 `backend/cmd/worker` 初始化 DB 未显式设置 `SetMaxOpenConns` / `SetMaxIdleConns` / `SetConnMaxLifetime`。
  - HTTP Server 未配置 `ReadHeaderTimeout` / `ReadTimeout` / `WriteTimeout` / `IdleTimeout`。
  - `/api/articles` 分页 `limit` 无硬上限且返回大字段 `content`；搜索走 6 列 `ILIKE` 顺序扫描；`user_preferences`、`reading_progress` 缺少 `user_id` 前导索引；`article_events` 无限增长。
- **验收标准**：
  - API/Worker 连接池总上限低于 PostgreSQL `max_connections`（留足运维与迁移余量），单测覆盖配置生效。
  - `/api/articles` 强制 `limit <= 100` 且列表不返回全量 `content`；新增索引迁移可幂等执行并通过测试。

### 2. 内容抓取与 Worker 调度（P0-3, P1-1）
- **现状证据**（详见 `.orca-workflow/reports/pi-1-fetch-worker.txt`）：
  - 并发常量为 feed 5 / content 3 / AI 2；多用户订阅同一 URL 按 `feed_id` 独立抓取不共享。
  - Worker 可信 RSS client 缺少响应体硬上限；`GetAllActive`/`GetAll`/`ListAll` 无 LIMIT；每日简报 goroutine 数随用户数线性增长。
- **验收标准**：
  - Worker 抓取 HTTP 响应体强制 `io.LimitReader` 上限；简报/批处理任务改为固定大小 worker pool。
  - 同轮/短窗口内相同规范化 URL 的抓取结果复用，单测验证多用户同源仅发起一次上游请求。

### 3. AI 生成链路（P0-4, P1-1, P2-2）
- **现状证据**（详见 `.orca-workflow/reports/pi-2-ai-pipeline.txt`）：
  - 已有 `ai_auto` / `ai_manual` 双桶 DB 限流（个人并发 2 / 全站 4，日额度 1000 / 20），但无跨用户内容去重。
  - 摘要回填与分类队列按 `fetched_at` 全局排序，无 owner 公平性；失败作业无最大重试上限。
  - 无供应商级 fallback 或多 Key 轮换。
- **验收标准**：
  - 摘要/分类队列按用户公平轮转（单用户大批量导入不阻塞其他用户）；失败任务达到重试上限后进入终态不再反复拉起。
  - 默认模板下相同文章内容支持安全复用 AI 摘要/分类，单测覆盖租户隔离与自定义模板不串用。

### 4. 部署架构、容器资源与可观测性（P0-2, P2-1, P2-3）
- **现状证据**（详见 `.orca-workflow/reports/pi-4-infra-ops.txt`）：
  - Compose 8 个服务全部无 CPU/内存 limit、无 logging 轮转、仅 postgres 有 healthcheck。
  - RSSHub `chromium-bundled` 同容器无内存上限，约 1GB OOM 风险。
  - 两层 Nginx 均无 `limit_req`/`limit_conn`。
  - 监控仅有 `status-monitor` 黑盒探针和 045 `opsmonitor` 快照告警，无任何外发通道，缺 AI 失败率、DB 连接数、磁盘水位、容器资源四类指标。
  - 备份为 Worker 每日 JSON tar.gz 存本机 `./backups`，代码中无 `pg_dump`。
- **验收标准**：
  - `docker-compose.yml` 补齐所有服务 `mem_limit`/日志轮转/健康检查与 PG 调优参数，`docker compose config` 校验通过。
  - Nginx 配置补齐 `limit_req`/`limit_conn`，配置语法校验通过。

---

## 推荐推进节奏

1. **第一批（P0 止血，4 项）**：优先解决连接池/超时（P0-1）、容器资源与日志轮转（P0-2）、Worker 防 OOM（P0-3）、AI 队列公平性与重试上限（P0-4）——可拆分为 2 组独立 Codex worktree 并行改造 + 独立 Codex 审查。
2. **第二批（P1 扩容提效，3 项）**：跨用户抓取与 AI 复用（P1-1）、高频查询与索引优化（P1-2）、Nginx/API 分层限流（P1-3）。
3. **第三批（P2 运维兜底，3 项）**：监控指标与告警外发（P2-1）、AI 多 Key/降级（P2-2）、`pg_dump` 异地备份（P2-3）。
