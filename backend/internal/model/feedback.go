package model

import "time"

type FeedbackClientContext struct {
	Viewport   string `json:"viewport,omitempty"`
	UserAgent  string `json:"user_agent,omitempty"`
	Language   string `json:"language,omitempty"`
	Platform   string `json:"platform,omitempty"`
	Theme      string `json:"theme,omitempty"`
	AppVersion string `json:"app_version,omitempty"`
}

type FeedbackAttachmentDTO struct {
	ID          int       `json:"id"`
	ContentType string    `json:"content_type"`
	SizeBytes   int       `json:"size_bytes"`
	CreatedAt   time.Time `json:"created_at"`
}

type FeedbackAttachment struct {
	FeedbackAttachmentDTO
	FeedbackID int
	UserID     *int
	StorageKey string
}

type UserFeedbackDTO struct {
	ID          int                     `json:"id"`
	Category    string                  `json:"category"`
	Title       string                  `json:"title"`
	Content     string                  `json:"content"`
	Contact     string                  `json:"contact"`
	PageURL     string                  `json:"page_url"`
	Status      string                  `json:"status"`
	AdminReply  string                  `json:"admin_reply"`
	RepliedAt   *time.Time              `json:"replied_at"`
	ResolvedAt  *time.Time              `json:"resolved_at"`
	CreatedAt   time.Time               `json:"created_at"`
	UpdatedAt   time.Time               `json:"updated_at"`
	Attachments []FeedbackAttachmentDTO `json:"attachments"`
}

type PublicFeedbackReceiptDTO struct {
	ID              int       `json:"id"`
	Category        string    `json:"category"`
	Status          string    `json:"status"`
	AttachmentCount int       `json:"attachment_count"`
	CreatedAt       time.Time `json:"created_at"`
}

type AdminFeedbackDTO struct {
	UserFeedbackDTO
	UserID        *int                  `json:"user_id"`
	Username      string                `json:"username"`
	Nickname      string                `json:"nickname"`
	ClientContext FeedbackClientContext `json:"client_context"`
	AdminNote     string                `json:"admin_note"`
	RepliedBy     *int                  `json:"replied_by"`
}

type FeedbackStatusCounts struct {
	Open       int `json:"open"`
	InProgress int `json:"in_progress"`
	Resolved   int `json:"resolved"`
	Closed     int `json:"closed"`
	Total      int `json:"total"`
}

type FeedbackPatch struct {
	Status     *string `json:"status"`
	AdminReply *string `json:"admin_reply"`
	AdminNote  *string `json:"admin_note"`
}

func ValidFeedbackCategory(s string) bool {
	return s == "bug" || s == "feature" || s == "experience" || s == "other"
}
func ValidFeedbackStatus(s string) bool {
	return s == "open" || s == "in_progress" || s == "resolved" || s == "closed"
}
