# Stability metrics, alerts and edge limits

The API and worker sample once per minute and emit `ops_stability` JSON to their
existing rotating container logs. The authenticated admin monitoring API and
page show the API sample. Worker resource samples remain in worker logs. The
public `status-monitor` continues its six availability probes; private resource
and AI statistics are deliberately kept in the admin API and container logs.

## Metric definitions

- AI: the last hour's **latest persisted task outcomes**, not every provider
  attempt. Summary uses `article_summary_jobs`; classification uses article
  attempt timestamps and category. Live summary leases and the classification
  five-minute execution grace are excluded. Terminal backlog includes all ages
  with at least three attempts and no successful outcome. Successful retries
  replace earlier failures. These gauges cannot reconstruct historical attempts;
  persisted failed job state can include admission deferrals after prior attempts.
- DB: each process's `sql.DBStats` Open/InUse/Idle/MaxOpen and cumulative
  WaitCount/WaitDuration (seconds). API includes both its application and admin
  pools. Counters reset when the process restarts.
- Disk: `statfs` available blocks / total blocks on `OPS_MONITOR_DISK_PATH`
  (defaults to `BACKUP_DIR`, or `.`; Compose explicitly uses `/backups`). This
  monitors the bind-mounted backup/data filesystem, not an unrelated PostgreSQL
  volume or every host mount. A missing path is unavailable, never healthy zero.
- Memory: Go heap allocation and runtime reserved bytes, plus cgroup v2 or v1
  usage/limit when a finite container limit is discoverable. Go runtime memory
  is not process RSS. Unavailable/unlimited cgroups are reported as null.

Default alerts: recent AI failure ratio >=20% with at least five completed tasks;
terminal failures >=1; pool InUse/MaxOpen >=90%; disk free <=10%; cgroup usage
>=90%. Missing disk/AI observations and failed monitoring snapshots also alert.
Existing captcha, quota, cost and exploration alerts use the same delivery loop.
Collection failures retain previous incident state to avoid false recoveries,
including unavailable disk/cgroup observations on both API and worker. A valid
healthy observation is required to recover a prior disk or memory incident.
Migration `083_ops_alert_indexes.sql` adds concurrent time-window and terminal
partial indexes. Recent outcomes use time-filtered queries; all-age terminal
backlog queries read only terminal candidates, not all successful history.

## Delivery configuration

Configure these in `.env`; Compose passes them to API and worker:

| Variable | Default / meaning |
| --- | --- |
| `OPS_MONITOR_DISK_PATH` | `/backups` in Compose; must exist in both containers |
| `OPS_ALERT_COOLDOWN` | `30m`, minimum `1m` |
| `OPS_ALERT_FEISHU_WEBHOOK_URL` | empty disables the Feishu webhook channel; HTTPS required |
| `OPS_ALERT_FEISHU_SECRET` | optional custom-bot signing secret |
| `OPS_ALERT_FEISHU_APP_ID` | self-built Feishu app ID; empty disables the app channel |
| `OPS_ALERT_FEISHU_APP_SECRET` | app secret; required for the app channel |
| `OPS_ALERT_FEISHU_RECEIVE_ID` | fallback recipient ID, e.g. a user's `open_id`; used when no dynamic `/setting` group is saved |
| `OPS_ALERT_FEISHU_RECEIVE_ID_TYPE` | `open_id` (default), `user_id`, `union_id`, `email`, or `chat_id` |
| `OPS_ALERT_FEISHU_BASE_URL` | `https://open.feishu.cn`; use `https://open.larksuite.com` for Lark; loopback HTTP allowed for test stubs |
| `OPS_ALERT_FEISHU_ADMIN_OPEN_IDS` | optional comma-separated Feishu `open_id` allowlist for `/setting`; leave empty to rely on the Feishu app's visibility scope |
| `OPS_ALERT_FEISHU_BOT_ENABLED` | `true` (default); set `false` to disable the API's Feishu WebSocket `/setting` bot |
| `OPS_ALERT_SMTP_HOST` | empty disables SMTP |
| `OPS_ALERT_SMTP_PORT` | `587`; typically `465` for implicit TLS |
| `OPS_ALERT_SMTP_USER` / `OPS_ALERT_SMTP_PASS` | optional SMTP authentication |
| `OPS_ALERT_SMTP_FROM` | sender mailbox |
| `OPS_ALERT_SMTP_TO` | comma-separated recipient mailboxes |
| `OPS_ALERT_SMTP_TLS_MODE` | `starttls` or `tls`; no plaintext fallback |
| `OPS_ORCA_WEBHOOK_URL` | empty disables Orca forwarding; HTTPS required (loopback HTTP only for test stubs); the URL carries a key and is never logged |
| `OPS_ORCA_WEBHOOK_CHAT_ID` | required group `chat_id`; without it forwarding stays disabled even when the URL is set |

Unconfigured channels are no-op. An invalid channel is logged and disabled
without affecting service startup or the other channels. TLS certificates are
verified. Feishu signs the empty message with HMAC-SHA256 using
`timestamp + "\n" + secret` as key; both HTTP and bot response codes are checked.
SMTP messages use UTF-8 MIME and base64 content, with bounded network deadlines.

The `feishu_app` channel enables when `OPS_ALERT_FEISHU_APP_ID` and
`OPS_ALERT_FEISHU_APP_SECRET` are set (with either a persisted `/setting` target
or a fallback `OPS_ALERT_FEISHU_RECEIVE_ID`). It obtains a tenant access token,
caches it in process memory with concurrent refresh protection, and refreshes
before expiry. It sends JSON-encoded text through `/open-apis/im/v1/messages`,
including both alerts and recoveries. Both API and worker resolve the active
recipient from PostgreSQL (`ops_alert_feishu_target`, migration `085`) on every
send and fall back to `.env` if no override is stored or if the database is
temporarily unavailable.

When `OPS_ALERT_FEISHU_BOT_ENABLED` is true (default), the API process opens a
Feishu WebSocket long connection (`im.message.receive_v1` and
`card.action.trigger`). Users within the Feishu app's visibility scope can DM
`/setting` to the bot to fetch its joined group chats
(`GET /open-apis/im/v1/chats`), pick a target group (or revert to `.env`
default) via an interactive Card JSON 2.0 selector, refresh the group list, and
send a live test alert. Group chat `/setting` messages are ignored, and setting
`OPS_ALERT_FEISHU_ADMIN_OPEN_IDS` optionally narrows access to specific
`open_id`s. Configure the app's bot capability, long-connection event/callback
subscriptions (`im.message.receive_v1`, `card.action.trigger`), and permissions
(`im:message:send_as_bot`, `im:message.p2p_msg:readonly`, `im:chat:readonly`) in
the Feishu/Lark developer console before use.

HTTP status and API `code` must both indicate success. Errors contain only the
request stage, HTTP status or API code, never response bodies or credentials;
redirects are rejected. Base URLs must be HTTPS origins (no credentials, query,
fragment or path prefix), except loopback HTTP for local stubs. Recipient IDs
must belong to that app's tenant and match the configured ID type. Webhook
(`feishu`), app (`feishu_app`) and SMTP (`smtp`) can all operate together with
independent delivery state.

## Orca real-time forwarding (`orca`)

The optional `orca` channel forwards ops alert notices to an Orca webhook
automation so the watched Feishu group can be watched without polling. It is a
separate channel with its own delivery state, 5s request timeout and circuit
breaker (three consecutive failures suspend forwarding for five minutes), so an
Orca outage can never delay or fail Feishu, webhook or SMTP delivery.

Forwarding is fail-closed in two layers. The server only forwards when the
notice belongs to the `feishu_app` channel and its effective recipient resolves
to `chat_id == OPS_ORCA_WEBHOOK_CHAT_ID`; a personal `open_id` target, another
group, an unreadable recipient and the `/setting` `feishu_setting_test` alert are
all declined. Declined notices are skipped through `Dispatcher`'s optional
`ChannelFilter` hook, which records no cooldown and no delivery, so `orca` never
emits a recovery for an alert it never sent. Feedback, `/mihomo` cards, the
Mihomo traffic guard and growth-review messages never pass through this channel
because they do not use the ops alert dispatcher. The second layer lives in the
automation itself: it filters `body.kind = ops_alert`, `body.chat_id`,
`body.event_type` and `body.rule`.

The payload is flat JSON (`Content-Type: application/json`) with
`kind` (`ops_alert`), `chat_id`, `chat_name`, `event_type` (`alert`,
`recovered` or `window_cleared`), `rule`, `rule_family`, `severity`, `process`,
`title`, `message`, `value`, `threshold`, `dedupe_key`, `occurred_at` (RFC3339
UTC) and `text` (the exact Feishu body). `window_cleared` mirrors the Feishu
`WINDOW CLEARED` wording: a 0/0 statistics window is not a verified recovery.
Errors never include the webhook URL or its path key; only the host may appear
in the suspension log line.

Both API and worker run their own dispatcher, so resource alerts (`disk_free`,
`memory_usage`) can be forwarded once per process; the payload's `process` and
`dedupe_key` fields let the automation distinguish them.

Cooldown is per process, channel and alert code, and starts only on successful
delivery. Failed/unattempted notifications retry on the next sampling cycle
without consuming the successful-delivery cooldown. Channels send concurrently;
each notice has an independent 15-second deadline (Feishu also caps HTTP at 10s),
separate from the collection context and from preceding sends in that channel.
Recoveries are sent only for incidents successfully delivered to that channel.
Successful recoveries and flapping incidents respect cooldown; failed recoveries
retry on the next cycle. State is
in memory: process restarts reset it; multiple API replicas would each notify.
This matches the current single API / single worker deployment. Shared AI and
business alerts are sent only by the API; the worker sends its local resource
alerts. This is not an independent off-host outage notifier: a stopped process
cannot send its own failure notification.

## Nginx tiers

Both shipped frontend and Tencent edge configs define HTTP-context zones and
inherit limits at server level, including exact and `^~` locations:

- Browsing: 30 requests/s/IP, burst 120; 60 simultaneous requests/IP.
- Search, preview/content fetch, summary/manual generation and capture:
  2 requests/s/IP, burst 10; 8 simultaneous expensive requests/IP.
- Authentication: 10 requests/minute/IP, burst 10, plus the browsing ceiling.
- Excess returns JSON 429 and `Retry-After: 60`. ACME/bootstrap and redirect
  configs define the same ceilings; Nginx rewrite-phase `return` redirects/404s
  complete before its rate-limit phase and do not incur backend work.

The external edge keys on the TCP peer and overwrites `X-Real-IP`. The container
trusts only loopback and the private `172.16.0.0/12` Docker network for that
header. Align this trusted range with deployment networking; never extend it to
untrusted ingress. Tencent's frontend port must remain bound to loopback as in
the established deployment. Public clients' X-Forwarded-For is not used as a
rate-limit key. Both main and short-share hosts use the same per-IP buckets.

Run `python3 scripts/tests/nginx_rate_limits_test.py` for syntax validation of
all three shipped configs and a real Nginx burst/IP-isolation check. It generates
temporary TLS fixtures and uses a local stub upstream, then removes its Docker
container/network. Go delivery tests use local HTTP/SMTP stubs only; production
credentials and real notification delivery are not exercised.
