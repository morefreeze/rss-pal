package config

import (
	"testing"
	"time"
)

func TestBackupDumpConfiguration(t *testing.T) {
	for _, key := range []string{"BACKUP_DUMP_TIMEOUT", "BACKUP_RETENTION_DAYS", "BACKUP_RETENTION_COUNT", "BACKUP_REMOTE_SYNC_CMD", "BACKUP_REMOTE_SYNC_TIMEOUT"} {
		t.Setenv(key, "")
	}
	b := Load().Backup
	if b.DumpTimeout != 30*time.Minute || b.RetentionDays != 14 || b.RetentionCount != 14 || b.RemoteSyncCmd != "" || b.RemoteSyncTimeout != 10*time.Minute {
		t.Fatalf("defaults: %+v", b)
	}
	t.Setenv("BACKUP_RETENTION_DAYS", "0")
	t.Setenv("BACKUP_RETENTION_COUNT", "3")
	t.Setenv("BACKUP_DUMP_TIMEOUT", "1h")
	t.Setenv("BACKUP_REMOTE_SYNC_TIMEOUT", "2m")
	t.Setenv("BACKUP_REMOTE_SYNC_CMD", "/opt/backup/upload.sh")
	b = Load().Backup
	if b.RetentionDays != 0 || b.RetentionCount != 3 || b.DumpTimeout != time.Hour || b.RemoteSyncTimeout != 2*time.Minute || b.RemoteSyncCmd != "/opt/backup/upload.sh" {
		t.Fatalf("overrides: %+v", b)
	}
	for _, bad := range []string{"invalid", "-1"} {
		t.Setenv("BACKUP_RETENTION_COUNT", bad)
		t.Setenv("BACKUP_RETENTION_DAYS", bad)
		t.Setenv("BACKUP_DUMP_TIMEOUT", bad)
		t.Setenv("BACKUP_REMOTE_SYNC_TIMEOUT", bad)
		b = Load().Backup
		if b.RetentionDays != 14 || b.RetentionCount != 14 || b.DumpTimeout != 30*time.Minute || b.RemoteSyncTimeout != 10*time.Minute {
			t.Fatalf("invalid accepted: %+v", b)
		}
	}
}
