// Package useranalytics provides read-only, administrator-scoped account analytics.
package useranalytics

import "time"

type Overview struct {
	GeneratedAt       time.Time       `json:"generated_at"`
	Timezone          string          `json:"timezone"`
	Days              int             `json:"days"`
	ExcludeAdmins     bool            `json:"exclude_admins"`
	Summary           Summary         `json:"summary"`
	DailySeries       []DailyPoint    `json:"daily_series"`
	Retention         Retention       `json:"retention"`
	Milestones        []Milestone     `json:"milestones"`
	IdentityBreakdown []IdentityCount `json:"identity_breakdown"`
	Adoption          Adoption        `json:"adoption"`
}
type Summary struct {
	TotalUsers   int `json:"total_users"`
	RegularUsers int `json:"regular_users"`
	AdminUsers   int `json:"admin_users"`
	ScopedUsers  int `json:"scoped_users"`
	NewToday     int `json:"new_today"`
	NewYesterday int `json:"new_yesterday"`
	New7D        int `json:"new_7d"`
	NewPrev7D    int `json:"new_prev_7d"`
	New30D       int `json:"new_30d"`
	DAU          int `json:"dau"`
	WAU          int `json:"wau"`
	MAU          int `json:"mau"`
}
type DailyPoint struct {
	Day             string `json:"day"`
	NewUsers        int    `json:"new_users"`
	CumulativeUsers int    `json:"cumulative_users"`
	ActiveUsers     int    `json:"active_users"`
}
type Retention struct {
	CohortWindowDays int `json:"cohort_window_days"`
	D1Eligible       int `json:"d1_eligible"`
	D1Retained       int `json:"d1_retained"`
	W1Eligible       int `json:"w1_eligible"`
	W1Retained       int `json:"w1_retained"`
	D7Eligible       int `json:"d7_eligible"`
	D7Retained       int `json:"d7_retained"`
}
type Milestone struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Users int    `json:"users"`
}
type IdentityCount struct {
	Provider string `json:"provider"`
	Users    int    `json:"users"`
}
type Adoption struct {
	TotalPersonalFeeds  int `json:"total_personal_feeds"`
	ActivePersonalFeeds int `json:"active_personal_feeds"`
	InviteCodeUsers     int `json:"invite_code_users"`
	ShareUsers          int `json:"share_users"`
	MobilePushUsers     int `json:"mobile_push_users"`
}
type ListParams struct {
	Q, Segment, Sort string
	ExcludeAdmins    bool
	Limit, Offset    int
}
type UserList struct {
	Total  int        `json:"total"`
	Limit  int        `json:"limit"`
	Offset int        `json:"offset"`
	Items  []UserItem `json:"items"`
}
type UserItem struct {
	ID              int        `json:"id"`
	Username        string     `json:"username"`
	DisplayName     string     `json:"display_name"`
	IsAdmin         bool       `json:"is_admin"`
	Providers       []string   `json:"providers"`
	CreatedAt       *time.Time `json:"created_at"`
	LastActiveAt    *time.Time `json:"last_active_at"`
	FeedCount       int        `json:"feed_count"`
	ActiveFeedCount int        `json:"active_feed_count"`
	ReadCount       int        `json:"read_count"`
}
