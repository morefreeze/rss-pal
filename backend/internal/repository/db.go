package repository

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/bytedance/rss-pal/internal/config"
	_ "github.com/lib/pq"
)

// NewDB opens a *sql.DB that does NOT bypass RLS. HTTP API handlers must use
// this constructor so the per-request RLSTxMiddleware can pin app.user_id via
// SET LOCAL.
func NewDB(cfg *config.DatabaseConfig) (*sql.DB, error) {
	return openPool(dsnFromCfg(cfg), cfg.Pool.WithDefaults(config.DefaultAPIPool()), connectTimeoutSeconds(cfg))
}

// NewBypassDB opens a *sql.DB whose connections all have app.bypass_rls=true
// set as a session default. Use only from worker / migration / one-shot CLIs
// that legitimately need to read or write across user boundaries.
// HTTP API handlers must use NewDB so the per-request RLSTxMiddleware can
// pin app.user_id via SET LOCAL.
func NewBypassDB(cfg *config.DatabaseConfig) (*sql.DB, error) {
	return openPool(DSNWithBypass(dsnFromCfg(cfg)), cfg.WorkerPool.WithDefaults(config.DefaultWorkerPool()), connectTimeoutSeconds(cfg))
}

// NewAdminDB opens a *sql.DB using cfg.AdminUser / cfg.AdminPassword and
// app.bypass_rls=true as a session default. Use for backup snapshot / restore
// which must read and write across user boundaries regardless of which role
// the rest of the app connects as.
func NewAdminDB(cfg *config.DatabaseConfig) (*sql.DB, error) {
	return openPool(DSNWithBypass(dsnFromCfgAs(cfg, cfg.AdminUser, cfg.AdminPassword)), cfg.AdminPool.WithDefaults(config.DefaultAdminPool()), connectTimeoutSeconds(cfg))
}

func dsnFromCfg(cfg *config.DatabaseConfig) string {
	return dsnFromCfgAs(cfg, cfg.User, cfg.Password)
}

func configurePool(db *sql.DB, p config.PoolConfig) {
	db.SetMaxOpenConns(p.MaxOpenConns)
	db.SetMaxIdleConns(p.MaxIdleConns)
	db.SetConnMaxLifetime(p.ConnMaxLifetime)
	db.SetConnMaxIdleTime(p.ConnMaxIdleTime)
}

func openPool(dsn string, p config.PoolConfig, timeoutSeconds int) (*sql.DB, error) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	configurePool(db, p)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSeconds)*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return db, nil
}

func dsnFromCfgAs(cfg *config.DatabaseConfig, user, password string) string {
	return fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=%s connect_timeout=%d",
		cfg.Host, cfg.Port, user, password, cfg.DBName, cfg.SSLMode, connectTimeoutSeconds(cfg),
	)
}

func connectTimeoutSeconds(cfg *config.DatabaseConfig) int {
	if cfg.ConnectTimeoutSeconds < 1 || cfg.ConnectTimeoutSeconds > 300 {
		return 10
	}
	return cfg.ConnectTimeoutSeconds
}

// DSNWithBypass returns dsn with an additional postgres `options` clause
// that sets app.bypass_rls=true as a session default. Every connection
// opened against the returned DSN inherits the setting at backend startup.
// Use for worker, migration, and admin CLIs that legitimately need to read
// or write across user boundaries.
//
// Supports both URL-form ("postgres://...?sslmode=disable") and key-value
// form ("host=... sslmode=disable") DSNs. Best-effort on malformed input:
// if parsing fails, the original DSN is returned unchanged.
func DSNWithBypass(dsn string) string {
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			return dsn
		}
		q := u.Query()
		existing := q.Get("options")
		add := "-c app.bypass_rls=true"
		switch {
		case existing == "":
			q.Set("options", add)
		case !strings.Contains(existing, "app.bypass_rls="):
			q.Set("options", existing+" "+add)
		}
		u.RawQuery = q.Encode()
		return u.String()
	}
	// key-value form: append options='-c app.bypass_rls=true' if not present.
	if strings.Contains(dsn, "app.bypass_rls=") {
		return dsn
	}
	sep := " "
	if dsn == "" {
		sep = ""
	}
	return dsn + sep + "options='-c app.bypass_rls=true'"
}
