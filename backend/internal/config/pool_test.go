package config

import (
	"testing"
	"time"
)

func TestPoolDefaultsAndOverrides(t *testing.T) {
	for _, prefix := range []string{"DB", "WORKER_DB", "ADMIN_DB"} {
		for _, suffix := range []string{"MAX_OPEN_CONNS", "MAX_IDLE_CONNS", "CONN_MAX_LIFETIME", "CONN_MAX_IDLE_TIME"} {
			t.Setenv(prefix+"_"+suffix, "")
		}
	}
	cfg := Load().Database
	if cfg.Pool != DefaultAPIPool() || cfg.WorkerPool != DefaultWorkerPool() || cfg.AdminPool != DefaultAdminPool() {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	t.Setenv("DB_MAX_OPEN_CONNS", "7")
	t.Setenv("DB_MAX_IDLE_CONNS", "9")
	t.Setenv("DB_CONN_MAX_LIFETIME", "12m")
	t.Setenv("DB_CONN_MAX_IDLE_TIME", "45s")
	t.Setenv("WORKER_DB_MAX_OPEN_CONNS", "3")
	t.Setenv("ADMIN_DB_MAX_IDLE_CONNS", "0")
	cfg = Load().Database
	if cfg.Pool != (PoolConfig{7, 7, 12 * time.Minute, 45 * time.Second}) || cfg.WorkerPool.MaxOpenConns != 3 || cfg.WorkerPool.MaxIdleConns != 3 || cfg.AdminPool.MaxIdleConns != 0 {
		t.Fatalf("unexpected overrides: %+v", cfg)
	}
	for _, invalid := range []string{"garbage", "-1", "0"} {
		t.Setenv("DB_MAX_OPEN_CONNS", invalid)
		t.Setenv("DB_CONN_MAX_LIFETIME", invalid)
		p := Load().Database.Pool
		if p.MaxOpenConns != 40 || p.ConnMaxLifetime != 30*time.Minute {
			t.Fatalf("invalid value accepted: %+v", p)
		}
	}
}

func TestHTTPTimeoutConfiguration(t *testing.T) {
	for _, key := range []string{"HTTP_READ_HEADER_TIMEOUT", "HTTP_READ_TIMEOUT", "HTTP_WRITE_TIMEOUT", "HTTP_IDLE_TIMEOUT"} {
		t.Setenv(key, "")
	}
	s := Load().Server
	if s.ReadHeaderTimeout != 5*time.Second || s.ReadTimeout != time.Minute || s.WriteTimeout != 2*time.Minute || s.IdleTimeout != 90*time.Second {
		t.Fatalf("defaults: %+v", s)
	}
	t.Setenv("HTTP_WRITE_TIMEOUT", "3m")
	if Load().Server.WriteTimeout != 3*time.Minute {
		t.Fatal("override ignored")
	}
	t.Setenv("HTTP_WRITE_TIMEOUT", "-1s")
	if Load().Server.WriteTimeout != 2*time.Minute {
		t.Fatal("invalid timeout accepted")
	}
}

func TestHandshakeAndBackupTimeoutConfiguration(t *testing.T) {
	t.Setenv("DB_CONNECT_TIMEOUT_SECONDS", "")
	t.Setenv("BACKUP_DOWNLOAD_TIMEOUT", "")
	if cfg := Load(); cfg.Database.ConnectTimeoutSeconds != 10 || cfg.Backup.DownloadTimeout != 30*time.Minute {
		t.Fatal("incorrect timeout defaults")
	}
	t.Setenv("DB_CONNECT_TIMEOUT_SECONDS", "2")
	t.Setenv("BACKUP_DOWNLOAD_TIMEOUT", "45m")
	if cfg := Load(); cfg.Database.ConnectTimeoutSeconds != 2 || cfg.Backup.DownloadTimeout != 45*time.Minute {
		t.Fatal("timeout overrides ignored")
	}
	for _, invalid := range []string{"-1", "0", "301", "invalid"} {
		t.Setenv("DB_CONNECT_TIMEOUT_SECONDS", invalid)
		if Load().Database.ConnectTimeoutSeconds != 10 {
			t.Fatalf("invalid timeout accepted: %q", invalid)
		}
	}
	t.Setenv("BACKUP_DOWNLOAD_TIMEOUT", "0s")
	if Load().Backup.DownloadTimeout != 30*time.Minute {
		t.Fatal("unbounded backup timeout accepted")
	}
}
