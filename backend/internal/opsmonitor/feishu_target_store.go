package opsmonitor

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// FeishuTarget represents a persisted or fallback Feishu message destination.
type FeishuTarget struct {
	ReceiveIDType string
	ReceiveID     string
	TargetName    string
	UpdatedBy     string
	UpdatedAt     time.Time
}

func (t FeishuTarget) Configured() bool {
	return strings.TrimSpace(t.ReceiveID) != "" && validFeishuReceiveIDType(strings.TrimSpace(t.ReceiveIDType))
}

func validFeishuReceiveIDType(idType string) bool {
	switch idType {
	case "open_id", "user_id", "union_id", "email", "chat_id":
		return true
	default:
		return false
	}
}

// FeishuTargetStore persists the active Feishu alert recipient shared across
// API and worker processes.
type FeishuTargetStore interface {
	Load(ctx context.Context) (FeishuTarget, error)
	Save(ctx context.Context, target FeishuTarget) error
	Clear(ctx context.Context, updatedBy string) error
}

// SQLFeishuTargetStore stores the singleton alert target in PostgreSQL.
// Callers must pass an RLS-bypassing *sql.DB (adminDB in API, bypass DB in worker).
type SQLFeishuTargetStore struct {
	db *sql.DB
}

func NewSQLFeishuTargetStore(db *sql.DB) *SQLFeishuTargetStore {
	if db == nil {
		return nil
	}
	return &SQLFeishuTargetStore{db: db}
}

func (s *SQLFeishuTargetStore) Load(ctx context.Context) (FeishuTarget, error) {
	if s == nil || s.db == nil {
		return FeishuTarget{}, nil
	}
	var target FeishuTarget
	err := s.db.QueryRowContext(ctx, `
		SELECT receive_id_type, receive_id, target_name, updated_by, updated_at
		FROM ops_alert_feishu_target
		WHERE id = TRUE
	`).Scan(&target.ReceiveIDType, &target.ReceiveID, &target.TargetName, &target.UpdatedBy, &target.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return FeishuTarget{}, nil
	}
	if err != nil {
		return FeishuTarget{}, err
	}
	target.ReceiveIDType = strings.TrimSpace(target.ReceiveIDType)
	target.ReceiveID = strings.TrimSpace(target.ReceiveID)
	target.TargetName = strings.TrimSpace(target.TargetName)
	target.UpdatedBy = strings.TrimSpace(target.UpdatedBy)
	return target, nil
}

func (s *SQLFeishuTargetStore) Save(ctx context.Context, target FeishuTarget) error {
	if s == nil || s.db == nil {
		return errors.New("Feishu target store unavailable")
	}
	target.ReceiveIDType = strings.TrimSpace(target.ReceiveIDType)
	target.ReceiveID = strings.TrimSpace(target.ReceiveID)
	target.TargetName = strings.TrimSpace(target.TargetName)
	target.UpdatedBy = strings.TrimSpace(target.UpdatedBy)
	if !target.Configured() {
		return errors.New("invalid Feishu alert target")
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO ops_alert_feishu_target (id, receive_id_type, receive_id, target_name, updated_by, updated_at)
		VALUES (TRUE, $1, $2, $3, $4, clock_timestamp())
		ON CONFLICT (id) DO UPDATE SET
			receive_id_type = EXCLUDED.receive_id_type,
			receive_id = EXCLUDED.receive_id,
			target_name = EXCLUDED.target_name,
			updated_by = EXCLUDED.updated_by,
			updated_at = clock_timestamp()
	`, target.ReceiveIDType, target.ReceiveID, target.TargetName, target.UpdatedBy)
	return err
}

func (s *SQLFeishuTargetStore) Clear(ctx context.Context, updatedBy string) error {
	if s == nil || s.db == nil {
		return errors.New("Feishu target store unavailable")
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO ops_alert_feishu_target (id, receive_id_type, receive_id, target_name, updated_by, updated_at)
		VALUES (TRUE, '', '', '', $1, clock_timestamp())
		ON CONFLICT (id) DO UPDATE SET
			receive_id_type = '',
			receive_id = '',
			target_name = '',
			updated_by = EXCLUDED.updated_by,
			updated_at = clock_timestamp()
	`, strings.TrimSpace(updatedBy))
	return err
}
