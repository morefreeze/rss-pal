# config

## Overview
Loads and validates backend runtime configuration from environment variables (`Server`, `Database` with API/worker/admin pools, `Claude`, `AI` vision/failover, `Auth`, `JWT`, `RSSHub`, `Backup`, `Explore`, `Share`) and defines default thresholds for feed health evaluation and PostgreSQL connection pooling.

## Interface
- Top-level & subsystem config structs: `Config` `[config.go:Config]`, `BackupConfig` `[config.go:BackupConfig]`, `ServerConfig` `[config.go:ServerConfig]`, `PoolConfig` `[config.go:PoolConfig]`, `DatabaseConfig` `[config.go:DatabaseConfig]`, `ClaudeConfig` `[config.go:ClaudeConfig]`, `AIConfig` `[config.go:AIConfig]`, `VisionConfig` `[config.go:VisionConfig]`, `AuthConfig` `[config.go:AuthConfig]`, `JWTConfig` `[config.go:JWTConfig]`, `RSSHubConfig` `[config.go:RSSHubConfig]`, `ExploreConfig` `[config.go:ExploreConfig]`, `ShareConfig` `[config.go:ShareConfig]`, `FailoverConfig` `[ai.go:FailoverConfig]`, `FeedHealthConfig` `[feedhealth.go:FeedHealthConfig]`.
- Loader & validators: `Load() *Config` `[config.go:Load]`, `ValidateShortShareOrigin(raw string) (string, error)` `[config.go:ValidateShortShareOrigin]`, `(FailoverConfig).Enabled() bool` `[ai.go:FailoverConfig.Enabled]`, `(FailoverConfig).Validate() error` `[ai.go:FailoverConfig.Validate]`, `SplitAPIKeys(raw string) []string` `[ai.go:SplitAPIKeys]`.
- Pool & health defaults: `DefaultAPIPool()` `[pool.go:DefaultAPIPool]`, `DefaultWorkerPool()` `[pool.go:DefaultWorkerPool]`, `DefaultAdminPool()` `[pool.go:DefaultAdminPool]`, `(PoolConfig).WithDefaults(d PoolConfig)` `[pool.go:PoolConfig.WithDefaults]`, `DefaultFeedHealth()` `[feedhealth.go:DefaultFeedHealth]`.

## Invariants
- `FailoverConfig.Validate` accepts either all four fields (`Provider`, `BaseURL`, `APIKey`, `Model`) empty or all populated with `Provider` in `{"openai", "openai-compatible", "anthropic"}`, an `http`/`https` `BaseURL` having a non-empty host and no userinfo/query/fragment, at least one key from `SplitAPIKeys`, and a non-empty `Model`; errors never echo supplied values `[ai.go:FailoverConfig.Validate]`, `[ai.go:SplitAPIKeys]`.
- `loadFailover` bounds `FailureThreshold` to `[1, 100]` (default `3`) and requires positive durations for `Cooldown` and `KeyCooldown` (default `30s` each) `[ai.go:loadFailover]`.
- `ValidateShortShareOrigin` requires the origin to equal exactly `"https://r.morefreeze.top"` `[config.go:ValidateShortShareOrigin]`, `[config.go:shortShareOrigin]`.
- `PoolConfig.WithDefaults` fills zero/invalid fields from defaults (`API: 40/10`, `Worker: 20/5`, `Admin: 10/2`, `30m` max lifetime, `5m` max idle) and clamps `MaxIdleConns <= MaxOpenConns`; `loadPool` requires `MAX_OPEN_CONNS >= 1`, `MAX_IDLE_CONNS >= 0`, and positive durations `[pool.go:PoolConfig.WithDefaults]`, `[pool.go:loadPool]`, `[pool.go:DefaultAPIPool]`, `[pool.go:DefaultWorkerPool]`, `[pool.go:DefaultAdminPool]`.
- Bounded integer env vars enforce explicit ranges in `Load`: `DB_CONNECT_TIMEOUT_SECONDS` `[1, 300]` (default `10`), `BACKUP_RETENTION_DAYS` `[0, 36500]` (default `14`), `BACKUP_RETENTION_COUNT` `[0, 100000]` (default `14`), `EXPLORE_FETCH_BATCH_LIMIT` `[1, 500]` (default `500`), `EXPLORE_FETCH_CONCURRENCY` `[1, 5]` (default `5`); `DB_ADMIN_USER`/`DB_ADMIN_PASSWORD` fall back to `DB_USER`/`DB_PASSWORD` `[config.go:Load]`, `[config.go:getEnvIntBounded]`.

## Side Effects
- Reads runtime environment variables via `os.Getenv` across server, database, pool, Claude/AI failover/vision, auth/OAuth/captcha/email, JWT, RSSHub, backup, explore, share, and Englife settings `[config.go:Load]`, `[ai.go:loadFailover]`, `[pool.go:loadPool]`, `[pool.go:positiveDuration]`.

## Verification
- Run: `cd backend && go test ./internal/config`
