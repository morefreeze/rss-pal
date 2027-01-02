package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/bytedance/rss-pal/internal/model"
)

// Reader table of contents. The model never invents structure: it only chooses
// which of the server's own addressable blocks are chapter-worthy, so every
// entry maps to an id the reader already renders. Anchors come from the same
// scan the summary anchor prompt uses (article-section-NNN).
//
// Cost control is two-staged: structural hard rules settle the obvious cases
// without a model call, and only then does one small-model call run. Both
// outcomes are cached on the article, so each article pays at most once.
const (
	// Same normalization as findArticleAnchors/summarySourceCharacters: count
	// non-whitespace runes with image alt kept and link URLs stripped.
	TOCMinSourceChars = 800
	// Fewer addressable blocks than this cannot produce a useful 3-entry TOC.
	TOCMinBlocks = 4
	// Two or more headings, or a genuinely long paragraph run, is the shape a
	// TOC helps navigate. Flat short prose stays without a TOC.
	TOCMinHeadingBlocks   = 2
	TOCMinParagraphBlocks = 6

	TOCMinEntries    = 3
	TOCMaxEntries    = 30
	TOCMaxTitleRunes = 40

	// The prompt sees markers plus headings plus one short sample per block, so
	// a long article fits in a small-model request without losing the outline.
	maxTOCContentRunes = 8000
	tocSampleRunes     = 160

	tocSchemaVersion = 1
	tocPromptVersion = "toc-v1"

	tocMaxOutputTokens = 2000
)

const tocSystemGuardrail = "你是阅读器目录生成助手。只输出 JSON 对象，不输出解释、Markdown 或代码块。"

// TOCDecision is the outcome of the zero-cost structural rules.
type TOCDecision struct {
	NeedsTOC bool
	Reason   string
}

// AnalyzeArticleStructure scans content the same way the reader does and
// reports the addressable block anchors in order plus per-kind counts.
func AnalyzeArticleStructure(content string) (anchors []string, stats ArticleBlockStats) {
	_, anchors, stats = scanArticleBlocks(content)
	return anchors, stats
}

// EvaluateTOCHardRules decides from structure alone whether a TOC is worth a
// model call. Every rejection carries a human-readable reason that is cached
// with the article so operators can audit "no TOC" verdicts.
func EvaluateTOCHardRules(stats ArticleBlockStats, sourceChars int) TOCDecision {
	if sourceChars < TOCMinSourceChars {
		return TOCDecision{Reason: fmt.Sprintf("正文过短（%d 个非空白字符，少于 %d）", sourceChars, TOCMinSourceChars)}
	}
	if stats.Total < TOCMinBlocks {
		return TOCDecision{Reason: fmt.Sprintf("可跳转正文块过少（%d 个，少于 %d）", stats.Total, TOCMinBlocks)}
	}
	if stats.Heading < TOCMinHeadingBlocks && stats.Paragraph < TOCMinParagraphBlocks {
		return TOCDecision{Reason: fmt.Sprintf("结构过于简单（标题 %d 个、段落 %d 个）", stats.Heading, stats.Paragraph)}
	}
	return TOCDecision{NeedsTOC: true}
}

// GenerateArticleTOC derives a TOC for one article. Hard-rule rejections and
// model verdicts both return a fully-populated generation; only transient
// failures (upstream/network) return an error so the caller does not cache a
// bogus "no TOC" verdict.
func (s *Summarizer) GenerateArticleTOC(ctx context.Context, title, content, mediaType string, admit Admission) (model.ArticleTOCGeneration, error) {
	annotated, anchors, stats := scanArticleBlocks(content)
	sourceChars := summarySourceCharacters(content)
	// State stays empty until a verdict is settled, so callers can tell an
	// unsettled (retryable) derivation from a cached "no TOC".
	generation := model.ArticleTOCGeneration{
		Schema:      tocSchemaVersion,
		Source:      model.ArticleTOCSourceHardRule,
		BlockCount:  stats.Total,
		SourceChars: sourceChars,
	}

	decision := EvaluateTOCHardRules(stats, sourceChars)
	if !decision.NeedsTOC {
		generation.State = model.ArticleTOCStateNone
		generation.Reason = decision.Reason
		return generation, nil
	}
	if isUnchaptedMedia(mediaType, stats) {
		generation.State = model.ArticleTOCStateNone
		generation.Reason = "音视频转写没有可导航的章节结构"
		return generation, nil
	}
	if len(anchors) == 0 {
		generation.State = model.ArticleTOCStateNone
		generation.Reason = "正文没有可跳转的块"
		return generation, nil
	}

	s = s.forClassification(ctx).forDefaultSummary()
	if err := s.effectiveRoutingErr(); err != nil {
		return generation, err
	}
	generation.Model = s.effectiveModel()

	prompt := buildTOCPrompt(title, compressTOCContent(splitTOCInputBlocks(annotated), maxTOCContentRunes))
	// Charge the interactive request once, only if a model is needed. The
	// provider's own per-call AI budget still applies separately.
	if admit != nil {
		release, err := admit(ctx)
		if err != nil {
			return generation, err
		}
		defer release()
	}
	raw, err := s.callJSONWithSystem(ctx, tocSystemGuardrail, prompt, tocMaxOutputTokens)
	if err != nil {
		return generation, err
	}
	entries, needsTOC, err := parseTOCResponse(raw, anchors)
	if err != nil {
		// Unparseable output is an upstream quality problem, not an article
		// property: keep the article retryable instead of branding it "no TOC".
		log.Printf("toc: unusable model output (model=%s err=%v raw=%q)", s.model, err, sanitizeClassificationLogSnippet(raw))
		return generation, fmt.Errorf("toc: unusable model output: %w", err)
	}
	generation.Source = model.ArticleTOCSourceModel
	if !needsTOC {
		generation.State = model.ArticleTOCStateNone
		generation.Reason = "模型判断该文不需要目录"
		return generation, nil
	}
	if len(entries) < TOCMinEntries {
		generation.State = model.ArticleTOCStateNone
		generation.Reason = fmt.Sprintf("校验后仅 %d 条有效目录（少于 %d 条）", len(entries), TOCMinEntries)
		return generation, nil
	}
	generation.State = model.ArticleTOCStateReady
	generation.Entries = entries
	return generation, nil
}

// isUnchaptedMedia reports a media transcript without a single heading: a TOC
// over flat speech-only paragraphs navigates nowhere.
func isUnchaptedMedia(mediaType string, stats ArticleBlockStats) bool {
	if stats.Heading > 0 {
		return false
	}
	return strings.HasPrefix(mediaType, "video/") || strings.HasPrefix(mediaType, "audio/")
}

// parseTOCResponse parses and whitelists a model reply. Anchors must exist in
// canonicalAnchors and appear in body order; titles are cleaned and bounded.
// The caller treats verify failures by caching "no TOC" per the product rule.
func parseTOCResponse(raw string, canonicalAnchors []string) ([]model.ArticleTOCEntry, bool, error) {
	snippet := extractJSON(raw)
	if snippet == "" {
		return nil, false, errors.New("no JSON object in reply")
	}
	var reply struct {
		NeedsTOC *bool `json:"needs_toc"`
		Entries  []struct {
			Anchor string          `json:"anchor"`
			Title  string          `json:"title"`
			Level  json.RawMessage `json:"level"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(snippet), &reply); err != nil {
		return nil, false, err
	}
	if reply.NeedsTOC == nil {
		return nil, false, errors.New("missing needs_toc")
	}
	if !*reply.NeedsTOC {
		return nil, false, nil
	}

	order := make(map[string]int, len(canonicalAnchors))
	for i, anchor := range canonicalAnchors {
		order[anchor] = i
	}

	type positioned struct {
		index int
		entry model.ArticleTOCEntry
	}
	seen := make(map[string]struct{}, len(reply.Entries))
	kept := make([]positioned, 0, len(reply.Entries))
	for _, candidate := range reply.Entries {
		anchor := strings.TrimSpace(candidate.Anchor)
		index, ok := order[anchor]
		if !ok {
			continue
		}
		if _, dup := seen[anchor]; dup {
			continue
		}
		title := cleanTOCTitle(candidate.Title)
		if title == "" {
			continue
		}
		seen[anchor] = struct{}{}
		kept = append(kept, positioned{
			index: index,
			entry: model.ArticleTOCEntry{Anchor: anchor, Title: title, Level: tocLevel(candidate.Level)},
		})
	}
	// Body order is what makes the panel and the current-section highlight
	// agree with the reader, so re-sort rather than trusting the reply order.
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].index < kept[j].index })
	if len(kept) > TOCMaxEntries {
		kept = kept[:TOCMaxEntries]
	}
	entries := make([]model.ArticleTOCEntry, 0, len(kept))
	for _, item := range kept {
		entries = append(entries, item.entry)
	}
	return entries, true, nil
}

// tocLevel normalizes level to 1 or 2 without trusting the model's JSON type.
func tocLevel(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 1
	}
	var number float64
	if err := json.Unmarshal(raw, &number); err == nil {
		if number >= 2 {
			return 2
		}
		return 1
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		if strings.TrimSpace(text) == "2" {
			return 2
		}
	}
	return 1
}

var tocTitlePrefixRE = regexp.MustCompile(`^[#\s>•·\-*+0-9.、)（(]+`)
var tocAnchorMarkerRE = regexp.MustCompile(`\[正文锚点: article-section-[0-9]+\]`)
var tocTrailingPunctRE = regexp.MustCompile(`[。．.,，;；:：!！?？\s]+$`)

// cleanTOCTitle strips markdown/heading noise, collapses whitespace and bounds
// the label so one bad title cannot blow up the panel layout.
func cleanTOCTitle(title string) string {
	title = tocAnchorMarkerRE.ReplaceAllString(title, "")
	title = strings.TrimSpace(strings.ReplaceAll(title, "\n", " "))
	title = articleLinkRE.ReplaceAllString(title, "$1")
	title = strings.NewReplacer("**", "", "__", "", "`", "", "*", "", "_", "").Replace(title)
	title = strings.Join(strings.Fields(title), " ")
	title = tocTitlePrefixRE.ReplaceAllString(title, "")
	title = tocTrailingPunctRE.ReplaceAllString(title, "")
	title = strings.TrimSpace(title)
	if utf8.RuneCountInString(title) > TOCMaxTitleRunes {
		runes := []rune(title)
		title = strings.TrimSpace(string(runes[:TOCMaxTitleRunes]))
	}
	return title
}

func buildTOCPrompt(title, body string) string {
	return fmt.Sprintf(`为下面这篇文章生成读者目录（TOC）。目录只用于在正文内部跳转。

只输出一个 JSON 对象，不要输出任何其他内容：
{"needs_toc": true 或 false, "entries": [{"anchor": "article-section-NNN", "title": "目录标题", "level": 1 或 2}]}

规则：
1. anchor 必须取自正文里出现过的 [正文锚点: article-section-NNN] 标记，不得编造、不得重复，并按正文顺序排列。
2. entries 数量 3 到 %d 条。不足 %d 条有效条目时，输出 {"needs_toc": false, "entries": []}。
3. title 用原文语言概括该块内容，最长 %d 个字，不要编号前缀，不要以句号结尾。
4. level 只能是 1 或 2：1 为主要章节，2 为其下的子小节。同一层级的条目层级要一致。
5. 只有当文章确有可导航的章节结构时才输出 needs_toc=true。如果正文只是平铺的长段落、目录会退化成“每段一条”，或目录对定位内容没有帮助，输出 false。
6. 目录要覆盖文章的完整结构，不要只挑开头几段。

文章标题：%s

正文（[正文锚点: article-section-NNN] 是正文块的锚点标记，不是正文内容）：
%s`, TOCMaxEntries, TOCMinEntries, TOCMaxTitleRunes, title, body)
}

// tocInputBlock is one addressable body block lifted out of the annotated text.
type tocInputBlock struct {
	marker  string
	text    string
	heading bool
}

var tocMarkerLineRE = regexp.MustCompile(`^\[正文锚点: (article-section-[0-9]+)\]\s*$`)

// splitTOCInputBlocks groups annotated content by marker. Blocks without a
// marker are dropped: they are not addressable, and code fences / rules /
// image-only blocks only add prompt noise.
func splitTOCInputBlocks(annotated string) []tocInputBlock {
	var blocks []tocInputBlock
	// Index, not a pointer: appending to blocks can reallocate the backing
	// array, and an index always addresses the live element.
	current := -1
	for _, line := range splitArticleAnchorLines(annotated) {
		trimmed := strings.TrimSpace(line.text)
		if match := tocMarkerLineRE.FindStringSubmatch(trimmed); match != nil {
			blocks = append(blocks, tocInputBlock{marker: match[1]})
			current = len(blocks) - 1
			continue
		}
		if current < 0 || trimmed == "" {
			continue
		}
		block := &blocks[current]
		if block.text == "" {
			block.heading = articleATXHeadingRE.MatchString(line.text)
		} else {
			block.text += "\n"
		}
		block.text += strings.TrimSpace(line.text)
	}
	return blocks
}

// compressTOCContent keeps the outline and drops everything else: all markers
// and headings are kept verbatim, then one short leading sample per remaining
// block is added while the budget allows. Over-budget articles degrade to
// markers+headings rather than to a truncated prefix.
func compressTOCContent(blocks []tocInputBlock, budget int) string {
	if len(blocks) == 0 {
		return ""
	}
	outline := make([]string, 0, len(blocks)*2)
	for _, block := range blocks {
		outline = append(outline, "[正文锚点: "+block.marker+"]")
		if block.heading {
			outline = append(outline, block.text)
		}
	}
	body := strings.Join(outline, "\n")
	if utf8.RuneCountInString(body) >= budget {
		return truncateTOCRunes(body, budget)
	}

	rendered := make([]string, 0, len(blocks)*3)
	used := utf8.RuneCountInString(body)
	for _, block := range blocks {
		rendered = append(rendered, "[正文锚点: "+block.marker+"]")
		if block.heading {
			rendered = append(rendered, block.text)
			continue
		}
		sample := tocSample(block.text, tocSampleRunes)
		if sample == "" {
			continue
		}
		cost := utf8.RuneCountInString(sample) + 1
		if used+cost > budget {
			continue
		}
		used += cost
		rendered = append(rendered, sample)
	}
	return strings.Join(rendered, "\n")
}

// tocSample returns the leading sentence-ish fragment of a block, one rune
// budget and no newlines.
func tocSample(text string, limit int) string {
	text = strings.Join(strings.Fields(tocAnchorMarkerRE.ReplaceAllString(text, " ")), " ")
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) > limit {
		cut := limit
		for i := limit - 1; i > limit/2; i-- {
			if strings.ContainsRune("。！？.!?；;", runes[i]) {
				cut = i + 1
				break
			}
		}
		runes = runes[:cut]
	}
	return strings.TrimSpace(string(runes))
}

func truncateTOCRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "\n...(正文已截断)"
}
