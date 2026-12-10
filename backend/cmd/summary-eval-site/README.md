# summary-eval-site

## Overview
Privilege-separating launcher that resolves the active article summarization model route from PostgreSQL over a strictly read-only connection, emits non-sensitive route metadata as JSON, and (unless `--inspect` is set) invokes the database-free `summary-eval` binary with a scrubbed environment containing only the resolved provider's credentials.

## Interface
- CLI flags: `--source-runes` (`int`, default `1`, source length used to resolve the route) `[main.go:--source-runes]`, `--binary` (`string`, default `"summary-eval"`, evaluator executable path) `[main.go:--binary]`, `--inspect` (`bool`, default `false`, print route metadata and exit `0` without invoking `--binary`) `[main.go:--inspect]`, plus trailing positional arguments forwarded verbatim to `--binary` `[main.go:run]`.
- Environment variables: loads DB, share secret, and fallback AI settings via `config.Load()` `[main.go:run]`; allowlists `PATH`, `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`, `http_proxy`, `https_proxy`, `no_proxy`, and `TZ` into the child process alongside resolved `AI_API_KEY`, `AI_BASE_URL`, and `AI_MODEL` `[main.go:providerEnv]`.
- Stdout JSON schema: single JSON object line `{"provider", "model", "protocol", "large", "source_runes", "threshold", "configuration_revision"}` `[main.go:run]`.
- Entrypoint and helpers: `main`, `run`, `readOnlyDSN`, `providerEnv`, and `fail` `[main.go:main]`, `[main.go:run]`, `[main.go:readOnlyDSN]`, `[main.go:providerEnv]`, `[main.go:fail]`.

## Invariants
- Validates flags and rejects `--source-runes < 1` with exit status `1` `[main.go:--source-runes]`, `[main.go:run]`.
- Enforces read-only PostgreSQL access in `readOnlyDSN` via `options=-c default_transaction_read_only=on` and `connect_timeout=10` (preferring `AdminUser`/`AdminPassword` when configured), caps the connection pool with `db.SetMaxOpenConns(1)`, and bounds resolution with a 15-second context timeout `[main.go:readOnlyDSN]`, `[main.go:run]`.
- Revision consistency guard: calls `store.View(ctx)` both before and after `store.Resolve(ctx, *runes)` and aborts if `before.Revision != view.Revision` `[main.go:run]`.
- Error sanitization: emits fixed messages through `fail()`, surfacing only `pg.Code` when an error matches `*pq.Error` `[main.go:run]`, `[main.go:fail]`.
- Protocol guard: refuses to launch the evaluator unless `target.Protocol == "openai" || target.Protocol == ""` `[main.go:run]`.
- Secret isolation: passes ONLY `providerEnv(target)` to the child process, stripping database passwords, `Share.Secret`, and unrelated credentials `[main.go:run]`, `[main.go:providerEnv]`.

## Side Effects
- Opens a read-only PostgreSQL connection via `sql.Open("postgres", readOnlyDSN(cfg.Database))` and queries routing state via `airouting.NewStore` (`View` twice, `Resolve` once) `[main.go:run]`, `[main.go:readOnlyDSN]`.
- Writes one JSON route-metadata line to `os.Stdout` and sanitized errors to `os.Stderr` `[main.go:run]`, `[main.go:fail]`.
- Unless `--inspect` is set, spawns `--binary` attached to `os.Stdin`, `os.Stdout`, and `os.Stderr` with scrubbed `command.Env`, propagating any `*exec.ExitError` exit code `[main.go:main]`, `[main.go:run]`, `[main.go:providerEnv]`.

## Verification
- Run: `cd backend && go test ./cmd/summary-eval-site`
