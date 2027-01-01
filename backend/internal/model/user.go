package model

import "time"

type User struct {
	QQNickname        string    `json:"qq_nickname,omitempty"`
	QQAvatarURL       string    `json:"qq_avatar_url,omitempty"`
	Nickname          string    `json:"nickname"`
	NeedsNickname     bool      `json:"needs_nickname"`
	NeedsPassword     bool      `json:"needs_password"`
	ID                int       `json:"id"`
	Username          string    `json:"username"`
	PasswordHash      string    `json:"-"`
	IsAdmin           bool      `json:"is_admin"`
	CreatedAt         time.Time `json:"created_at"`
	SharedVisibleFrom time.Time `json:"shared_visible_from"`
}

type InviteCode struct {
	ID        int        `json:"id"`
	Code      string     `json:"code"`
	CreatedBy int        `json:"created_by"`
	UsedBy    *int       `json:"used_by"`
	ExpiresAt *time.Time `json:"expires_at"`
	CreatedAt time.Time  `json:"created_at"`
}

type RegisterRequest struct {
	ShareRef          string `json:"share_ref" binding:"max=256"`
	Username          string `json:"username" binding:"required,max=64"`
	Password          string `json:"password" binding:"required,min=6"`
	Code              string `json:"code" binding:"max=32"`
	CaptchaResponse   string `json:"captcha_response" binding:"max=2048"`
	TurnstileResponse string `json:"cf-turnstile-response" binding:"max=2048"`
}

type LoginRequest struct {
	Username string `json:"username" binding:"max=254"`
	Email    string `json:"email" binding:"max=254"`
	Password string `json:"password" binding:"required"`
	// Remember asks the server to issue a long-lived refresh token so the
	// client can re-mint access JWTs without re-prompting the user.
	Remember bool `json:"remember"`
}

type CreateInviteCodeRequest struct {
	ExpiresInHours int `json:"expires_in_hours"`
}
