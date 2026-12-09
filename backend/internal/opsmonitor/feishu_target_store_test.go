package opsmonitor

import (
	"context"
	"testing"

	"github.com/bytedance/rss-pal/internal/repository/testdb"
)

func TestSQLFeishuTargetStoreLifecycleAndRLS(t *testing.T) {
	privDB, schema, cleanupSchema := testdb.NewWithSchema(t)
	defer cleanupSchema()
	appDB, cleanupApp := testdb.NewAsApp(t, schema)
	defer cleanupApp()

	store := NewSQLFeishuTargetStore(privDB)
	ctx := context.Background()

	initial, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("load initial: %v", err)
	}
	if initial.Configured() {
		t.Fatalf("expected unconfigured initial target, got %+v", initial)
	}

	if err := store.Save(ctx, FeishuTarget{
		ReceiveIDType: "chat_id",
		ReceiveID:     "oc_group_123",
		TargetName:    "告警联动群",
		UpdatedBy:     "ou_admin_1",
	}); err != nil {
		t.Fatalf("save target: %v", err)
	}

	loaded, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("load saved: %v", err)
	}
	if loaded.ReceiveIDType != "chat_id" || loaded.ReceiveID != "oc_group_123" || loaded.TargetName != "告警联动群" || loaded.UpdatedBy != "ou_admin_1" || loaded.UpdatedAt.IsZero() {
		t.Fatalf("unexpected loaded target: %+v", loaded)
	}

	// Verify non-bypass rsspal_app cannot read or overwrite the singleton config.
	tx, err := appDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin app tx: %v", err)
	}
	defer tx.Rollback()
	var visible int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM ops_alert_feishu_target`).Scan(&visible); err != nil {
		t.Fatalf("app select: %v", err)
	}
	if visible != 0 {
		t.Fatalf("rsspal_app saw %d rows, want 0", visible)
	}
	res, err := tx.ExecContext(ctx, `UPDATE ops_alert_feishu_target SET receive_id = 'oc_hijacked'`)
	if err != nil {
		t.Fatalf("app update: %v", err)
	}
	if affected, _ := res.RowsAffected(); affected != 0 {
		t.Fatalf("rsspal_app modified %d rows, want 0", affected)
	}

	if err := store.Clear(ctx, "ou_admin_2"); err != nil {
		t.Fatalf("clear target: %v", err)
	}
	cleared, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("load cleared: %v", err)
	}
	if cleared.Configured() || cleared.UpdatedBy != "ou_admin_2" {
		t.Fatalf("expected cleared target, got %+v", cleared)
	}

	if err := store.Save(ctx, FeishuTarget{ReceiveIDType: "invalid", ReceiveID: "oc_1"}); err == nil {
		t.Fatal("expected invalid target to be rejected")
	}
}
