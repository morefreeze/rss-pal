package model

import "time"

// ArticleSummaryHistory keeps template identity and name after template deletion.
type ArticleSummaryHistory struct {
	ID              int       `json:"id"`
	ArticleID       int       `json:"article_id"`
	TemplateID      *int      `json:"template_id"`
	TemplateKey     string    `json:"template_key"`
	TemplateName    string    `json:"template_name"`
	Version         int       `json:"version"`
	SummaryBrief    string    `json:"summary_brief"`
	SummaryDetailed string    `json:"summary_detailed"`
	EntryPoint      string    `json:"entry_point"`
	CreatedAt       time.Time `json:"created_at"`
}
