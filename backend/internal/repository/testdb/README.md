# Repository TestDB

## Overview
Provides a PostgreSQL test harness that creates isolated, migrated per-test schemas, serializes database-global `pgcrypto` and schema bootstrap across concurrent Go test processes via a session-scoped PostgreSQL advisory lock, supports stopping migrations at a specific file for upgrade-path tests, and opens non-superuser `rsspal_app` connections for Row-Level Security verification.

## Interface
- `New(t *testing.T) (*sql.DB, func())` `[testdb.go:New]`: Wrapper around `NewWithSchema(t)` returning an isolated migrated `*sql.DB` pool and cleanup callback.
- `NewWithSchema(t *testing.T) (*sql.DB, string, func())` `[testdb.go:NewWithSchema]`: Creates and migrates a fresh per-test schema and returns `(db, schema, cleanup)`.
- `NewThroughMigration(t *testing.T, throughFile string) (*sql.DB, func())` `[testdb.go:NewThroughMigration]`: Creates a fresh per-test schema and applies SQL migrations lexicographically up to and including `throughFile`.
- `WithSchemaBootstrapLock(ctx context.Context, db *sql.DB, fn func(*sql.Conn) error) error` `[testdb.go:WithSchemaBootstrapLock]`: Acquires the database-global bootstrap advisory lock on a dedicated `*sql.Conn`, executes `fn`, and joins any release error.
- `ExecuteMigrationFile(db *sql.DB, name string) error` `[testdb.go:ExecuteMigrationFile]`: Reads `<migrationsDir>/<name>`, splits SQL statements, and executes each non-blank statement on `db`.
- `AppRolePlaceholderPassword` `[app_role.go:AppRolePlaceholderPassword]`: Constant `"rsspal_app_placeholder_change_me"` used to connect as the non-superuser `rsspal_app` role.
- `NewAsApp(t *testing.T, schema string) (*sql.DB, func())` `[app_role.go:NewAsApp]`: Opens and pings a `*sql.DB` pool as `rsspal_app` scoped to `search_path=<schema>,public` with `options` stripped, returning `(db, closeCleanup)`.

## Invariants
- Falls back to `"postgres://postgres:postgres@127.0.0.1:5432/rsspal_test?sslmode=disable"` when `TEST_DB_URL` is unset or empty `[testdb.go:newWithSchema]`, `[app_role.go:NewAsApp]`.
- `NewAsApp` deletes the `options` DSN query parameter so `app.bypass_rls=true` is never inherited, sets `search_path=<schema>,public`, skips the test (`t.Skipf`) if `Ping()` fails with `"rsspal_app"` or `"password authentication"`, and its cleanup closes only the `rsspal_app` pool without dropping the schema `[app_role.go:NewAsApp]`.
- `newWithSchema` skips the test if admin DB `Ping()` fails, derives schema names as `"test_" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "_"))` truncated to 60 bytes, sets `search_path=<schema>,public`, and appends `-c app.bypass_rls=true` to `options` unless `app.bypass_rls=` is already set `[testdb.go:newWithSchema]`.
- Bootstrap lock acquisition uses advisory lock key `0x72737370616c` on a dedicated `*sql.Conn` with a 30-second timeout, polling non-blocking `pg_try_advisory_lock($1)` every 10ms to avoid deadlocking `CREATE INDEX CONCURRENTLY`; release uses `pg_advisory_unlock($1)` with a 5-second timeout and errors if the lock was not held `[testdb.go:newWithSchema]`, `[testdb.go:acquireTestSchemaBootstrapLock]`, `[testdb.go:testSchemaBootstrapLock.release]`.
- `ensurePGCrypto` guarantees extension `pgcrypto` is installed in schema `public` (relocating it via `ALTER EXTENSION pgcrypto SET SCHEMA public` if installed elsewhere) `[testdb.go:ensurePGCrypto]`.
- Migration execution runs only `*.sql` files in lexicographical `sort.Strings` order, stopping once `throughFile != "" && name > throughFile`, and `splitSQL`/`findDollarTag` splits top-level `;` statements while ignoring `;` inside `--` comments, `/* ... */` comments, single-quoted strings with `''` escapes, and `$tag$...$tag$` dollar-quoted blocks `[testdb.go:runMigrationsThrough]`, `[testdb.go:splitSQL]`, `[testdb.go:findDollarTag]`.
- `migrationsDir` walks up to 6 parent levels from `os.Getwd()` searching for `migrations` or `backend/migrations`, panicking with `"backend/migrations not found"` if absent `[testdb.go:migrationsDir]`.

## Side Effects
- Registers the global `"postgres"` `database/sql` driver via blank import `_ "github.com/lib/pq"` `[testdb.go:import]`.
- Reads `TEST_DB_URL` environment variable and opens/pings PostgreSQL connection pools (`adminDB`, per-schema `db`, and `rsspal_app` pool) `[testdb.go:newWithSchema]`, `[app_role.go:NewAsApp]`.
- Acquires/releases PostgreSQL session advisory lock `0x72737370616c` and runs a 10ms polling ticker during lock contention `[testdb.go:acquireTestSchemaBootstrapLock]`, `[testdb.go:testSchemaBootstrapLock.release]`, `[testdb.go:WithSchemaBootstrapLock]`.
- Executes database-global extension DDL (`ALTER EXTENSION` / `CREATE EXTENSION pgcrypto`), schema DDL (`DROP SCHEMA IF EXISTS ... CASCADE`, `CREATE SCHEMA`), and migration SQL statements; returned cleanup closes `db`, drops the schema with `CASCADE`, and closes `adminDB` `[testdb.go:ensurePGCrypto]`, `[testdb.go:newWithSchema]`, `[testdb.go:runMigrationsThrough]`, `[testdb.go:ExecuteMigrationFile]`.
- Reads the filesystem via `os.Getwd`, `os.Stat`, `os.ReadDir`, and `os.ReadFile` to locate and load migration SQL files `[testdb.go:migrationsDir]`, `[testdb.go:runMigrationsThrough]`, `[testdb.go:ExecuteMigrationFile]`.

## Verification
- Run: `cd backend && go test ./internal/repository/testdb`
