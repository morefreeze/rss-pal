package eink

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/net/html"
)

const (
	summaryHeaderHeight = 22
	summaryNoAINote     = "[No AI summary - Excerpt]"
)

// SummaryScreenData holds all inputs rendered onto the 416x240 1-bit AI summary screen.
type SummaryScreenData struct {
	Now             time.Time
	Index           int // 0-based selected article index
	Total           int // total articles in list (0..5)
	Title           string
	FeedTitle       string
	PublishedAt     time.Time
	SummaryBrief    string
	SummaryDetailed string
	Content         string
	HasArticle      bool
}

var (
	mdImagePattern   = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	mdLinkPattern    = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	mdHeadingPattern = regexp.MustCompile(`(?m)^\s*#{1,6}\s+`)
	mdFencePattern   = regexp.MustCompile("(?m)^\\s*```.*$")
	mdBulletPattern  = regexp.MustCompile(`(?m)^\s*[-*+]\s+`)
	mdQuotePattern   = regexp.MustCompile(`(?m)^\s*>\s?`)
)

// RenderSummaryBitmap paints an article's AI summary (or stripped content excerpt
// fallback) into a 416x240 1-bit monochrome bitmap (12,480 bytes).
func (r *Renderer) RenderSummaryBitmap(data SummaryScreenData) []byte {
	canvas := NewCanvas()

	headerFace, closeHeader := r.newFace(12)
	defer closeHeader()
	titleFace, closeTitle := r.newFace(14)
	defer closeTitle()
	bodyFace, closeBody := r.newFace(12)
	defer closeBody()
	footerFace, closeFooter := r.newFace(11.5)
	defer closeFooter()

	now := data.Now
	if now.IsZero() {
		now = time.Now()
	}
	nowLocal := now.In(shanghaiTZ)

	// 1. Compact inverted header bar: feed name on left + item #N/Total on right.
	canvas.FillRect(0, 0, Width, summaryHeaderHeight, true)

	counterLabel := fmt.Sprintf("#%d/%d", 0, 0)
	if data.HasArticle && data.Total > 0 {
		idx := ClampSelection(data.Index, data.Total)
		counterLabel = fmt.Sprintf("#%d/%d", idx+1, data.Total)
	}
	counterW := font.MeasureString(headerFace, counterLabel).Ceil()
	canvas.DrawText(headerFace, Width-8-counterW, 15, counterLabel, false, 100)

	feedName := cleanSingleLine(data.FeedTitle)
	if !data.HasArticle {
		feedName = "RSS PAL"
	} else if feedName == "" {
		feedName = "RSS"
	}
	maxFeedW := (Width - 8 - counterW - 12) - 8
	if maxFeedW > 20 {
		feedName = TruncateToWidth(headerFace, feedName, maxFeedW)
		canvas.DrawTextBold(headerFace, 8, 15, feedName, false, 100)
	}

	leftFooter := "AI 摘要"
	if !data.HasArticle {
		msg := "暂无文章 · 请先在 RSS Pal 添加订阅"
		msgW := font.MeasureString(titleFace, msg).Ceil()
		canvas.DrawText(titleFace, (Width-msgW)/2, 126, msg, true, 90)
	} else {
		// 2. Title wrapped across 1-2 lines below the header bar.
		title := cleanSingleLine(data.Title)
		if title == "" {
			title = "(无标题)"
		}
		titleLines := WrapText(titleFace, title, Width-16, 2)
		const (
			titleFirstBaseline = 38
			titleLineStep      = 17
		)
		for i, line := range titleLines {
			canvas.DrawText(titleFace, 8, titleFirstBaseline+i*titleLineStep, line, true, 92)
		}

		dividerY := titleFirstBaseline + (len(titleLines)-1)*titleLineStep + 6
		canvas.DrawHLine(8, Width-9, dividerY, true)

		// 3. Body text: AI summary, or stripped content excerpt with fallback note.
		bodyText, isFallback := PrepareSummaryBody(data.SummaryBrief, data.SummaryDetailed, data.Content)
		if isFallback {
			leftFooter = "正文节选"
		}
		if rel := FormatRelativeTime(data.PublishedAt, nowLocal); rel != "" {
			leftFooter = leftFooter + " · " + rel
		}

		const bodyLineStep = 16
		firstBodyBaseline := dividerY + 15
		maxLines := (footerTop - 3 - firstBodyBaseline)/bodyLineStep + 1
		if maxLines < 1 {
			maxLines = 1
		}

		bodyLines := WrapText(bodyFace, bodyText, Width-16, maxLines)
		for i, line := range bodyLines {
			y := firstBodyBaseline + i*bodyLineStep
			if y > footerTop-3 {
				break
			}
			canvas.DrawText(bodyFace, 8, y, line, true, 88)
		}
	}

	// 4. Footer bar
	canvas.DrawHLine(0, Width-1, footerTop, true)
	canvas.DrawText(footerFace, 8, footerTop+13, leftFooter, true, 88)
	canvas.DrawTextRight(footerFace, Width-8, footerTop+13, SummaryFooterHint, true, 88)

	return canvas.Bytes()
}

// PrepareSummaryBody selects the best available AI summary text (preferring
// SummaryBrief, then SummaryDetailed) and falls back to a stripped excerpt of
// Content prefixed with "[No AI summary - Excerpt]".
func PrepareSummaryBody(summaryBrief, summaryDetailed, content string) (string, bool) {
	if cleaned := cleanReadableText(summaryBrief); cleaned != "" {
		return cleaned, false
	}
	if cleaned := cleanReadableText(summaryDetailed); cleaned != "" {
		return cleaned, false
	}
	excerpt := cleanReadableText(content)
	if excerpt == "" {
		return summaryNoAINote + "\n暂无正文内容", true
	}
	return summaryNoAINote + "\n" + excerpt, true
}

func cleanReadableText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Strip HTML if tags or entities appear.
	if strings.ContainsAny(s, "<>&") {
		s = stripHTMLTags(s)
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = mdImagePattern.ReplaceAllString(s, "")
	s = mdLinkPattern.ReplaceAllString(s, "$1")
	s = mdFencePattern.ReplaceAllString(s, "")
	s = mdHeadingPattern.ReplaceAllString(s, "")
	s = mdQuotePattern.ReplaceAllString(s, "")
	s = mdBulletPattern.ReplaceAllString(s, "• ")
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "__", "")
	s = strings.ReplaceAll(s, "`", "")

	rawLines := strings.Split(s, "\n")
	out := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		line = strings.Join(strings.Fields(line), " ")
		if line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func stripHTMLTags(raw string) string {
	z := html.NewTokenizer(strings.NewReader(raw))
	var b strings.Builder
	skipDepth := 0
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			if z.Err() == io.EOF {
				return b.String()
			}
			return raw
		case html.StartTagToken, html.SelfClosingTagToken:
			nameBytes, _ := z.TagName()
			name := strings.ToLower(string(nameBytes))
			if name == "script" || name == "style" {
				if tt == html.StartTagToken {
					skipDepth++
				}
				continue
			}
			if skipDepth == 0 && isBlockTag(name) {
				b.WriteByte('\n')
			}
		case html.EndTagToken:
			nameBytes, _ := z.TagName()
			name := strings.ToLower(string(nameBytes))
			if (name == "script" || name == "style") && skipDepth > 0 {
				skipDepth--
				continue
			}
			if skipDepth == 0 && isBlockTag(name) {
				b.WriteByte('\n')
			}
		case html.TextToken:
			if skipDepth == 0 {
				b.Write(z.Text())
			}
		}
	}
}

func isBlockTag(tag string) bool {
	switch tag {
	case "p", "div", "br", "li", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "pre", "tr", "hr":
		return true
	default:
		return false
	}
}

// WrapText wraps text to fit within maxPx per line and at most maxLines lines,
// preserving explicit line breaks and handling mixed CJK and English word wrapping.
// If truncated, the final line ends with "…".
func WrapText(face font.Face, text string, maxPx int, maxLines int) []string {
	if maxPx <= 0 || maxLines <= 0 || strings.TrimSpace(text) == "" {
		return nil
	}

	paragraphs := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var allLines []string
	for _, para := range paragraphs {
		para = strings.TrimSpace(para)
		if para == "" {
			continue
		}
		allLines = append(allLines, wrapParagraph(face, para, maxPx)...)
	}
	if len(allLines) <= maxLines {
		return allLines
	}

	// Join overflow onto the final visible line and truncate cleanly with "…".
	result := make([]string, maxLines)
	copy(result, allLines[:maxLines-1])
	remainder := strings.Join(allLines[maxLines-1:], " ")
	result[maxLines-1] = TruncateToWidth(face, remainder, maxPx)
	return result
}

func wrapParagraph(face font.Face, para string, maxPx int) []string {
	if font.MeasureString(face, para).Ceil() <= maxPx {
		return []string{para}
	}
	runes := []rune(para)
	var lines []string
	start := 0
	for start < len(runes) {
		for start < len(runes) && runes[start] == ' ' {
			start++
		}
		if start >= len(runes) {
			break
		}

		// Binary search the maximum prefix from start that fits within maxPx.
		lo, hi := 1, len(runes)-start
		for lo < hi {
			mid := (lo + hi + 1) / 2
			if font.MeasureString(face, string(runes[start:start+mid])).Ceil() <= maxPx {
				lo = mid
			} else {
				hi = mid - 1
			}
		}

		end := start + lo
		if end < len(runes) {
			// Avoid splitting inside an ASCII/Latin word when a clean break point exists.
			if isASCIIWordRune(runes[end-1]) && isASCIIWordRune(runes[end]) {
				breakAt := end - 1
				for breakAt > start && isASCIIWordRune(runes[breakAt-1]) {
					breakAt--
				}
				if breakAt > start {
					end = breakAt
				}
			}
		}

		line := strings.TrimSpace(string(runes[start:end]))
		if line != "" {
			lines = append(lines, line)
		}
		start = end
	}
	return lines
}

func isASCIIWordRune(r rune) bool {
	return r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '\'')
}
