# 数据库备份与异地同步

API 的手动/变更触发备份与 worker 每日备份统一执行 `pg_dump --format=custom --no-owner --no-privileges --no-password`。备份包含全库（含所有用户、文章、认证数据），不再把 JSON 快照放入 Go 内存。`pg_dump` 标准输出直接写入备份目录的 0600 临时文件，成功后 fsync、关闭、原子 rename 为 `rss-pal-backup-<UTC提交时间，含9位小数秒>-<随机数>.dump`。失败会清理本次临时文件；进程被 SIGKILL 或机器断电留下的 `.pgdump-*` 不会出现在列表，可在确认没有备份进程运行后由运维删除。

两份 backend 镜像均从 `postgres:15-alpine` 复制 PG15 的 `pg_dump` 和 `pg_restore`，构建时检查版本为 15，使用 Alpine 的 libpq 作为连接库。导出/恢复 SQL 由 PG15 可执行文件产生，避免较新客户端向 PG15 发出不支持的 `SET transaction_timeout`。生产 PG15 应使用这两个 PG15 工具；不要随意替换为最新主版本。`bash scripts/test-backup-pg15.sh` 会构建两份 Dockerfile 的实际 `backup-client` 层，并对隔离 PG15 执行 custom 格式导出与 `--exit-on-error` 恢复及数据校验；这不代表完整运行镜像或生产环境已验收。

手动备份一经管理员授权并进入执行，即使用独立于 HTTP 请求的后台 context；浏览器的超时、取消或断连不会终止 dump 或异地同步。接口仍同步等待结果；若浏览器提前超时，稍后刷新备份列表确认结果，避免连续重试。实际 dump 与同步分别受 `BACKUP_DUMP_TIMEOUT` / `BACKUP_REMOTE_SYNC_TIMEOUT` 限制，定时任务仍遵循调用方的取消信号。

连接使用 `DB_ADMIN_USER` / `DB_ADMIN_PASSWORD`（默认回退 `DB_USER` / `DB_PASSWORD`），经 libpq 环境变量传入，不进入命令行。角色需要全库读取权限及 SUPERUSER/BYPASSRLS；`pg_dump` 默认的 row_security=off 会对无法完整导出的 RLS 表报错，避免静默漏行。stderr 不进入日志，失败仅记录退出码/超时，诊断时在受控终端检查角色、网络、客户端版本，勿把密码或原始连接串贴入日志。

## 配置

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `BACKUP_DIR` | `/backups` | Compose 挂载宿主机 `./backups` |
| `BACKUP_DUMP_TIMEOUT` | `30m` | 每次 dump 的最大运行时间 |
| `BACKUP_RETENTION_DAYS` | `14` | 淘汰达到指定天数的 dump，0 关闭此限制 |
| `BACKUP_RETENTION_COUNT` | `14` | 只保留最新指定份数，0 关闭此限制 |
| `BACKUP_REMOTE_SYNC_CMD` | 空 | 可选可信 shell 命令，空时完全跳过 |
| `BACKUP_REMOTE_SYNC_TIMEOUT` | `10m` | 上传命令及其子进程的最大运行时间 |
| `BACKUP_DOWNLOAD_TIMEOUT` | `30m` | 管理员下载响应的最大传输时间 |

两个保留限制同时生效；无论年龄，至少保留一份。每次成功落盘并尝试上传后清理 `.dump`，为本次刚提交的文件保留一个名额（即使系统时钟回拨也不会误删它），其余按纳秒提交时间排序；旧秒级名称同秒时按文件修改时间排序。随机后缀只用于防止覆盖。清理不改变历史 `.tar.gz`、`.json` 与 `.saved.json.gz`，不删除图片目录或其他文件。旧格式仍可列表、下载和按原逻辑恢复；`.dump` 可列表下载，需离线恢复，管理界面的旧 JSON 恢复接口会明确拒绝它。API 和 worker 可能同时备份；每个进程内部串行执行。

## 可选对象存储钩子

在 `.env` 设置 `BACKUP_REMOTE_SYNC_CMD=/opt/backup/upload.sh`。通过 Compose override 将脚本只读挂载到 **api 和 worker**，并在自定义镜像中安装所用上传 CLI（默认镜像不包含 AWS CLI/COS CLI），提供其所需的远端凭证或只读凭证文件。`BACKUP_REMOTE_SYNC_CMD` 拥有容器进程权限，只允许管理员维护；不要把密钥写入命令文本。脚本接收 `BACKUP_FILE`（原子落盘后的绝对路径）和 `BACKUP_NAME`（文件名）。示例 S3/COS 兼容上传脚本：

```sh
#!/bin/sh
set -eu
: "${BACKUP_FILE:?}" "${BACKUP_NAME:?}" "${REMOTE_S3_ENDPOINT:?}" "${REMOTE_S3_BUCKET:?}"
exec aws --endpoint-url "$REMOTE_S3_ENDPOINT" s3 cp \
  "$BACKUP_FILE" "s3://$REMOTE_S3_BUCKET/rss-pal/$BACKUP_NAME" --only-show-errors
```

通过 Compose override 显式传入 `REMOTE_S3_ENDPOINT`、`REMOTE_S3_BUCKET` 和标准 `AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY` 等远端凭证，或使用挂载的凭证文件。数据库 `PG*`、`DB_*`、`DATABASE_URL` 及继承的 `BACKUP_*` 不传给上传钩子；应用单独注入 `BACKUP_FILE`/`BACKUP_NAME`。Compose 直接内联含 `$` 的脚本时应使用 `$$` 避免提前插值，推荐使用独立脚本。

同步成功日志为 `backup: remote sync succeeded`；失败/超时记录 WARNING，既不删除本地 dump，也不让备份接口返回失败。命令文本、stdout/stderr 都不会写入应用日志。上传失败不自动重试，下一次备份只上传新文件；运维需根据告警补传失败文件，且应在本地保留窗口内处理。远端生命周期需单独配置，本地清理不删除远端副本。对远端启用加密、最小权限及适当生命周期；全库 dump 包含敏感数据。

## 恢复演练

`.dump` 是完整灾难恢复文件，与旧 JSON 的增量合并语义不同。先下载并在隔离 PostgreSQL 实例创建空库，用 `pg_restore --list backup.dump` 检查目录，再恢复（数据库口令通过受控环境/凭证文件提供）：

```sh
createdb --host=127.0.0.1 --username=postgres rsspal_restore_check
pg_restore --host=127.0.0.1 --username=postgres \
  --dbname=rsspal_restore_check --no-owner --no-privileges --exit-on-error backup.dump
```

核对用户、订阅、文章、收藏、阅读进度和 schema migrations，再让隔离应用连接演练库验证用户隔离与阅读行为。`--no-privileges` 不会复制角色授权，切换生产前按当前项目初始化方式重建应用角色/GRANT 并验证 RLS。不得把未知 dump 直接导入在线库。

数据库 dump 不包含 `/backups/article_images`、AI 缓存、`.env` 或部署密钥；PDF/本地图片等资产需另行做目录级异地备份。完整灾难恢复需要数据库和这些持久资产共同验收。
