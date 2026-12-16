package newsletter

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
)

var Invalid = errors.New("参数无效或当前期次状态不允许此操作")

func Valid(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Hostname() != "" && u.User == nil && (u.Scheme == "https" || u.Scheme == "http") && !strings.ContainsAny(raw, "\\ \t\r\n")
}

type Section struct {
	Key         string `json:"key"`
	Title       string `json:"title"`
	Description string `json:"description"`
	SortOrder   int    `json:"sort_order"`
}
type Issue struct {
	ID          int        `json:"id"`
	IssueNumber int        `json:"issue_number"`
	Slug        string     `json:"slug"`
	Title       string     `json:"title"`
	Subtitle    string     `json:"subtitle"`
	Editorial   string     `json:"editorial"`
	Sections    []Section  `json:"sections"`
	PeriodStart time.Time  `json:"period_start"`
	PeriodEnd   time.Time  `json:"period_end"`
	Status      string     `json:"status"`
	PublishedAt *time.Time `json:"published_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ItemCount   int        `json:"item_count"`
	Items       []Item     `json:"items"`
}
type Item struct {
	ID             int        `json:"id"`
	IssueID        int        `json:"issue_id"`
	SectionKey     string     `json:"section_key"`
	SortOrder      int        `json:"sort_order"`
	NormalizedURL  string     `json:"normalized_url,omitempty"`
	URL            string     `json:"url"`
	Title          string     `json:"title"`
	SourceName     string     `json:"source_name"`
	Author         string     `json:"author"`
	PublishedAt    *time.Time `json:"published_at"`
	Summary        string     `json:"summary"`
	EditorComment  string     `json:"editor_comment"`
	Tags           []string   `json:"tags"`
	AIScore        int        `json:"ai_score"`
	CommunityScore float64    `json:"community_score"`
	LikeCount      int        `json:"like_count"`
	SaveCount      int        `json:"save_count"`
	ReaderCount    int        `json:"reader_count"`
	SourceOrigin   string     `json:"source_origin"`
	ArticleID      *int       `json:"article_id,omitempty"`
}
type Candidate struct {
	URL                  string          `json:"url"`
	NormalizedURL        string          `json:"normalized_url,omitempty"`
	Title                string          `json:"title"`
	SourceName           string          `json:"source_name"`
	Author               string          `json:"author"`
	Summary              string          `json:"summary"`
	PublishedAt          time.Time       `json:"published_at"`
	SourceOrigin         string          `json:"source_origin"`
	ArticleID            *int            `json:"article_id,omitempty"`
	Category             string          `json:"category"`
	HealthScore          float64         `json:"health_score"`
	SubscriberCount      int             `json:"subscriber_count"`
	LikeCount            int             `json:"like_count"`
	SaveCount            int             `json:"save_count"`
	DislikeCount         int             `json:"dislike_count"`
	CompletedListenUsers int             `json:"completed_listen_users"`
	DeepReadUsers        int             `json:"deep_read_users"`
	ClickUsers           int             `json:"click_users"`
	ReaderCount          int             `json:"reader_count"`
	CommunityScore       float64         `json:"community_score"`
	HeuristicScore       int             `json:"heuristic_score"`
	CombinedScore        int             `json:"combined_score"`
	SuggestedSection     string          `json:"suggested_section"`
	Status               string          `json:"status"`
	ManualNote           string          `json:"manual_note"`
	AIScore              *int            `json:"ai_score"`
	AIDimensions         json.RawMessage `json:"ai_dimensions"`
	AISection            string          `json:"ai_section"`
	AISummary            string          `json:"ai_summary"`
	AIReason             string          `json:"ai_reason"`
	AIScoredAt           *time.Time      `json:"ai_scored_at"`
	InIssue              bool            `json:"in_issue"`
	excerpt              string
}

const Defaults = `[
  {"key": "deep_dive", "title": "深度精讲", "description": "本期最值得精读的 3–5 篇标杆长文与访谈", "sort_order": 0},
  {"key": "ai", "title": "AI 前沿", "description": "大模型、Agent 工程、AI 产品与应用实践", "sort_order": 1},
  {"key": "tech", "title": "科技与工程", "description": "软件架构、开发体验、商业科技与行业观察", "sort_order": 2},
  {"key": "reading", "title": "阅读与思考", "description": "深度长文、书评、思维方法与高密度播客", "sort_order": 3},
  {"key": "tools", "title": "开源与工具速览", "description": "值得试用的开源项目、效率工具与简讯", "sort_order": 4}
]
`
