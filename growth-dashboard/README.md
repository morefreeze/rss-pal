# RSS Pal Growth Dashboard

本地 Docker 运行的 RSS Pal 0 → 100 增长运营驾驶舱，默认监听 `http://127.0.0.1:9987`。

## 数据架构

- **生产库漏斗（实时只读）**：容器通过只读挂载的 SSH 私钥直连生产主机，在只读事务中单次查询 `users`、`funnel_events`、`site_page_views` 并返回 JSON，默认内存缓存 `120s`，页面支持一键强制刷新（`POST /api/refresh`）。
- **全渠道与计划发布队列（本机挂载）**：挂载 `../.orca-workflow` 目录，读取 `growth-ops-snapshot.json` 与 `growth-ops-log.md`，并读写 `publish-queue.json`（未来 3 天计划发布与人工 Review 队列）及提供 `queue-assets/` 配图安全预览。到点未人工 Review 的稿件由 15 分钟零消耗 precheck 的 Orca Automation 发起独立只读 Reviewer 盲审，获 `APPROVE` 后自动发布。
- **零公网暴露**：仅绑定 `127.0.0.1:9987`，不改动主项目线上生产服务。

## 启动与维护

```bash
cd growth-dashboard
docker compose up -d --build
```

检查健康状态：

```bash
curl -s http://127.0.0.1:9987/api/health
```

运行单元测试：

```bash
cd growth-dashboard
python3 -m unittest discover -s tests -v
```
