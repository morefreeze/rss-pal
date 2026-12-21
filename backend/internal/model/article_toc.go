package model

import "time"

// Article TOC cache states. "" (NULL in the column) means "not derived yet" and
// keeps the row eligible for a later attempt.
const (
	ArticleTOCStateReady = "ready"
	ArticleTOCStateNone  = "none"
)

// Article TOC derivation sources, stored so an operator can tell a zero-cost
// hard-rule decision apart from a paid model decision.
const (
	ArticleTOCSourceHardRule = "hard_rule"
	ArticleTOCSourceModel    = "model"
)

// ArticleTOCEntry is one jump link. Anchor always refers to an
// article-section-NNN id assigned by the same normalization the reader renders.
type ArticleTOCEntry struct {
	Anchor string `json:"anchor"`
	Title  string `json:"title"`
	Level  int    `json:"level"`
}

// ArticleTOCGeneration is the cached derivation stored in articles.toc_generation.
// Entries are ordered exactly as they appear in the body.
type ArticleTOCGeneration struct {
	GeneratedAt time.Time         `json:"generated_at"`
	State       string            `json:"state"`
	Source      string            `json:"source,omitempty"`
	Reason      string            `json:"reason,omitempty"`
	Model       string            `json:"model,omitempty"`
	Entries     []ArticleTOCEntry `json:"entries,omitempty"`
	Schema      int               `json:"schema_version"`
	BlockCount  int               `json:"block_count,omitempty"`
	SourceChars int               `json:"source_chars,omitempty"`
}
