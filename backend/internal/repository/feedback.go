package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository/ctxkey"
)

type FeedbackRepository struct{ db Querier }

func NewFeedbackRepository(db Querier) *FeedbackRepository { return &FeedbackRepository{db: db} }
func (r *FeedbackRepository) WithCtx(c ctxkey.CtxGetter) *FeedbackRepository {
	if tx, ok := c.Get(ctxkey.Tx); ok {
		if q, ok := tx.(*sql.Tx); ok {
			clone := *r
			clone.db = q
			return &clone
		}
	}
	return r
}

func (r *FeedbackRepository) Create(ctx context.Context, item *model.AdminFeedbackDTO, files []model.FeedbackAttachment) error {
	data, err := json.Marshal(item.ClientContext)
	if err != nil {
		return err
	}
	err = r.db.QueryRowContext(ctx, `INSERT INTO user_feedback(user_id,category,title,content,contact,page_url,client_context)
 VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id,status,created_at,updated_at`, item.UserID, item.Category, item.Title, item.Content, item.Contact, item.PageURL, string(data)).Scan(&item.ID, &item.Status, &item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		return err
	}
	item.Attachments = make([]model.FeedbackAttachmentDTO, 0, len(files))
	for _, file := range files {
		err = r.db.QueryRowContext(ctx, `INSERT INTO user_feedback_attachments(feedback_id,user_id,storage_key,content_type,size_bytes)
 VALUES($1,$2,$3,$4,$5) RETURNING id,created_at`, item.ID, item.UserID, file.StorageKey, file.ContentType, file.SizeBytes).Scan(&file.ID, &file.CreatedAt)
		if err != nil {
			return err
		}
		item.Attachments = append(item.Attachments, file.FeedbackAttachmentDTO)
	}
	return nil
}

const feedbackColumns = `f.id,f.user_id,COALESCE(u.username,''),COALESCE(u.nickname,''),f.category,f.title,f.content,f.contact,f.page_url,f.client_context,f.status,f.admin_reply,f.admin_note,f.replied_by,f.replied_at,f.resolved_at,f.created_at,f.updated_at`
const feedbackFrom = ` FROM user_feedback f LEFT JOIN users u ON u.id=f.user_id `

type feedbackScanner interface{ Scan(...any) error }

func scanFeedback(row feedbackScanner) (model.AdminFeedbackDTO, error) {
	var f model.AdminFeedbackDTO
	var data []byte
	err := row.Scan(&f.ID, &f.UserID, &f.Username, &f.Nickname, &f.Category, &f.Title, &f.Content, &f.Contact, &f.PageURL, &data, &f.Status, &f.AdminReply, &f.AdminNote, &f.RepliedBy, &f.RepliedAt, &f.ResolvedAt, &f.CreatedAt, &f.UpdatedAt)
	f.Attachments = []model.FeedbackAttachmentDTO{}
	if err == nil {
		err = json.Unmarshal(data, &f.ClientContext)
	}
	return f, err
}
func (r *FeedbackRepository) attachments(ctx context.Context, id int) ([]model.FeedbackAttachmentDTO, error) {
	items := []model.FeedbackAttachmentDTO{}
	rows, err := r.db.QueryContext(ctx, `SELECT id,content_type,size_bytes,created_at FROM user_feedback_attachments WHERE feedback_id=$1 ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a model.FeedbackAttachmentDTO
		if err := rows.Scan(&a.ID, &a.ContentType, &a.SizeBytes, &a.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, a)
	}
	return items, rows.Err()
}

func (r *FeedbackRepository) Get(ctx context.Context, id int) (model.AdminFeedbackDTO, error) {
	f, err := scanFeedback(r.db.QueryRowContext(ctx, `SELECT `+feedbackColumns+feedbackFrom+`WHERE f.id=$1`, id))
	if err == nil {
		f.Attachments, err = r.attachments(ctx, id)
	}
	return f, err
}

type FeedbackFilter struct {
	UserID                          *int
	Status, Category, Source, Query string
	Limit, Offset                   int
}

func feedbackWhere(f FeedbackFilter) (string, []any) {
	args := []any{}
	clauses := []string{"TRUE"}
	add := func(column string, value any) {
		args = append(args, value)
		clauses = append(clauses, fmt.Sprintf("%s=$%d", column, len(args)))
	}
	if f.UserID != nil {
		add("f.user_id", *f.UserID)
	}
	if f.Status != "" {
		add("f.status", f.Status)
	}
	if f.Category != "" {
		add("f.category", f.Category)
	}
	if f.Source == "user" {
		clauses = append(clauses, "f.user_id IS NOT NULL")
	}
	if f.Source == "anonymous" {
		clauses = append(clauses, "f.user_id IS NULL")
	}
	if f.Query != "" {
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(f.Query)
		args = append(args, "%"+escaped+"%")
		p := len(args)
		search := fmt.Sprintf(`(f.title ILIKE $%d OR f.content ILIKE $%d OR f.contact ILIKE $%d OR u.username ILIKE $%d OR u.nickname ILIKE $%d`, p, p, p, p, p)
		digits := strings.TrimPrefix(f.Query, "#")
		numeric := digits != ""
		for _, c := range digits {
			if c < '0' || c > '9' {
				numeric = false
			}
		}
		if id, err := strconv.ParseInt(digits, 10, 32); numeric && err == nil && id > 0 {
			args = append(args, id)
			search += fmt.Sprintf(" OR f.id=$%d", len(args))
		}
		clauses = append(clauses, search+")")
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}
func (r *FeedbackRepository) List(ctx context.Context, f FeedbackFilter) ([]model.AdminFeedbackDTO, int, error) {
	where, args := feedbackWhere(f)
	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*)`+feedbackFrom+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, f.Limit, f.Offset)
	rows, err := r.db.QueryContext(ctx, `SELECT `+feedbackColumns+feedbackFrom+where+fmt.Sprintf(` ORDER BY f.created_at DESC,f.id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	items := []model.AdminFeedbackDTO{}
	for rows.Next() {
		item, err := scanFeedback(rows)
		if err != nil {
			_ = rows.Close()
			return nil, 0, err
		}
		items = append(items, item)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, 0, err
	}
	// Close the cursor before using the same request transaction for attachments.
	for i := range items {
		items[i].Attachments, err = r.attachments(ctx, items[i].ID)
		if err != nil {
			return nil, 0, err
		}
	}
	return items, total, nil
}
func (r *FeedbackRepository) Counts(ctx context.Context) (model.FeedbackStatusCounts, error) {
	var counts model.FeedbackStatusCounts
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FILTER(WHERE status='open'),COUNT(*) FILTER(WHERE status='in_progress'),COUNT(*) FILTER(WHERE status='resolved'),COUNT(*) FILTER(WHERE status='closed'),COUNT(*) FROM user_feedback`).Scan(&counts.Open, &counts.InProgress, &counts.Resolved, &counts.Closed, &counts.Total)
	return counts, err
}
func (r *FeedbackRepository) Attachment(ctx context.Context, feedbackID, attachmentID int, userID *int) (model.FeedbackAttachment, error) {
	var a model.FeedbackAttachment
	err := r.db.QueryRowContext(ctx, `SELECT a.id,a.feedback_id,a.user_id,a.storage_key,a.content_type,a.size_bytes,a.created_at
 FROM user_feedback_attachments a JOIN user_feedback f ON f.id=a.feedback_id
 WHERE a.feedback_id=$1 AND a.id=$2 AND ($3::int IS NULL OR (a.user_id=$3 AND f.user_id=$3))`, feedbackID, attachmentID, userID).Scan(&a.ID, &a.FeedbackID, &a.UserID, &a.StorageKey, &a.ContentType, &a.SizeBytes, &a.CreatedAt)
	return a, err
}
func (r *FeedbackRepository) Update(ctx context.Context, id, adminID int, p model.FeedbackPatch) (model.AdminFeedbackDTO, error) {
	// All expressions read the old row in one UPDATE, preserving timestamps even
	// for concurrent administrative edits and no-op replies.
	var updated int
	err := r.db.QueryRowContext(ctx, `UPDATE user_feedback SET
 status=COALESCE($2,status),
 admin_reply=COALESCE($3,admin_reply), admin_note=COALESCE($4,admin_note),
 replied_by=CASE WHEN $3::text IS NULL OR $3=admin_reply THEN replied_by WHEN $3='' THEN NULL ELSE $5 END,
 replied_at=CASE WHEN $3::text IS NULL OR $3=admin_reply THEN replied_at WHEN $3='' THEN NULL ELSE NOW() END,
 resolved_at=CASE WHEN $2::text IS NULL THEN resolved_at WHEN $2 IN ('open','in_progress') THEN NULL ELSE COALESCE(resolved_at,NOW()) END,
 updated_at=NOW() WHERE id=$1 RETURNING id`, id, p.Status, p.AdminReply, p.AdminNote, adminID).Scan(&updated)
	if err != nil {
		return model.AdminFeedbackDTO{}, err
	}
	return r.Get(ctx, updated)
}
func (r *FeedbackRepository) Delete(ctx context.Context, id int) error {
	result, err := r.db.ExecContext(ctx, `DELETE FROM user_feedback WHERE id=$1`, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}
