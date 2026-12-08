# RSS Pal Growth Dashboard

本地 Docker 运行的 RSS Pal 0 → 100 增长运营驾驶舱，默认监听 `http://127.0.0.1:9987`。

## 数据架构

- **生产库漏斗（实时只读）**：容器通过只读挂载的 SSH 私钥直连生产主机，在只读事务中单次查询 `users`、`funnel_events`、`site_page_views` 并返回 JSON，默认内存缓存 `120s`，页面支持一键强制刷新（`POST /api/refresh`）。
- **全渠道与台账（本机只读挂载）**：只读挂载 `../.orca-workflow` 目录，合并读取 `growth-ops-snapshot.json`（每 3 小时巡检产出的 5 渠道结构化快照）与 `growth-ops-log.md`（目标基线与完整运营动作台账），并自动按 SOP 计算各平台节流冷却倒计时。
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
