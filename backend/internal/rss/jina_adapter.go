package rss

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// errJinaTargetRejected indicates Jina Reader itself responded HTTP 200, but
// the fetched target page was an empty shell, bot challenge, or upstream HTTP
// error. Callers should not retry anonymously with the same URL.
var errJinaTargetRejected = errors.New("jina reader rejected target page")

type jinaDocument struct {
	hasEnvelope bool
	title       string
	urlSource   string
	finalURL    string
	publishedAt *time.Time
	warnings    []string
	body        string
}

var (
	jinaSkipLinkLineRE   = regexp.MustCompile(`(?i)^\[(?:skip\s+to\s+(?:main\s+)?content|skip\s+navigation|jump\s+to\s+(?:main\s+)?content)\]\([^)\s]+\)$`)
	jinaEmptyAnchorRE    = regexp.MustCompile(`^\[\]\(https?://[^)\s]+\)$`)
	jinaFaviconLineRE    = regexp.MustCompile(`(?i)^!\[Image\s+\d+:\s*Icon\s+for\s+[^\]]*\]\([^)\s]+\)$`)
	jinaExcessiveBlankRE = regexp.MustCompile(`\n{3,}`)
)

// adaptJinaResponse parses Jina Reader's text/plain response envelope, rejects
// bot-challenge or uncached upstream error pages, strips leading boilerplate,
// and returns normalized Markdown with extracted Title and PublishedAt metadata.
func adaptJinaResponse(raw string) (ContentResult, error) {
	doc := parseJinaEnvelope(raw)
	if err := validateJinaDocument(doc); err != nil {
		return ContentResult{}, err
	}
	cleaned := cleanJinaMarkdown(doc.body)
	if cleaned == "" {
		return ContentResult{}, fmt.Errorf("%w: empty content", errJinaTargetRejected)
	}
	title := doc.title
	sourceURL := doc.finalURL
	if sourceURL == "" {
		sourceURL = doc.urlSource
	}
	if doc.hasEnvelope && (title == "" || IsGenericSiteTitle(title, sourceURL)) {
		if heading := extractLeadingMarkdownHeading(cleaned); heading != "" && !IsGenericSiteTitle(heading, sourceURL) {
			title = heading
		} else if IsGenericSiteTitle(title, sourceURL) {
			title = ""
		}
	}
	return ContentResult{
		Content:     cleaned,
		Title:       title,
		PublishedAt: doc.publishedAt,
	}, nil
}

// parseJinaEnvelope extracts Jina Reader's leading metadata block when present:
//
//	Title: ...
//	URL Source: ...
//	Final URL: ...        (optional)
//	Published Time: ...   (optional)
//	Warning: ...          (optional, repeatable)
//	Markdown Content:
//	<body>
//
// If the input does not start with a valid Jina envelope terminated by
// "Markdown Content:", the entire normalized input is returned as plain body
// so raw Markdown responses and prose mentioning "Markdown Content:" are never
// truncated.
func parseJinaEnvelope(raw string) jinaDocument {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	normalized = strings.TrimPrefix(normalized, "\ufeff")

	lines := strings.Split(normalized, "\n")
	var doc jinaDocument
	headerCount := 0
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if trimmed == "Markdown Content:" || strings.HasPrefix(trimmed, "Markdown Content:") {
			if headerCount == 0 {
				break
			}
			inline := strings.TrimSpace(strings.TrimPrefix(trimmed, "Markdown Content:"))
			rest := strings.Join(lines[i+1:], "\n")
			if inline != "" {
				if rest != "" {
					doc.body = inline + "\n" + rest
				} else {
					doc.body = inline
				}
			} else {
				doc.body = rest
			}
			doc.hasEnvelope = true
			return doc
		}
		key, val, ok := splitJinaHeaderLine(trimmed)
		if !ok {
			break
		}
		headerCount++
		switch key {
		case "Title":
			if doc.title == "" {
				doc.title = val
			}
		case "URL Source":
			doc.urlSource = val
		case "Final URL":
			doc.finalURL = val
		case "Published Time":
			if doc.publishedAt == nil && val != "" {
				doc.publishedAt = parsePublicationDate(val, time.UTC)
			}
		case "Warning":
			if val != "" {
				doc.warnings = append(doc.warnings, val)
			}
		}
	}

	return jinaDocument{body: normalized}
}

func splitJinaHeaderLine(line string) (string, string, bool) {
	for _, key := range []string{
		"Title",
		"URL Source",
		"Final URL",
		"Published Time",
		"Warning",
		"Description",
		"Image",
		"Author",
		"Site Name",
	} {
		prefix := key + ":"
		if strings.HasPrefix(line, prefix) {
			return key, strings.TrimSpace(strings.TrimPrefix(line, prefix)), true
		}
	}
	return "", "", false
}

func validateJinaDocument(doc jinaDocument) error {
	if !doc.hasEnvelope {
		return nil
	}

	hasCachedSnapshot := false
	var upstreamErrorWarning string
	for _, warning := range doc.warnings {
		lower := strings.ToLower(warning)
		if strings.Contains(lower, "requiring captcha") {
			return fmt.Errorf("%w: captcha required", errJinaTargetRejected)
		}
		if strings.Contains(lower, "cached snapshot") {
			hasCachedSnapshot = true
		}
		if strings.Contains(lower, "target url returned error") {
			upstreamErrorWarning = warning
		}
	}

	if isJinaChallengePage(doc.title, doc.body) {
		return fmt.Errorf("%w: bot verification challenge", errJinaTargetRejected)
	}
	if upstreamErrorWarning != "" && !hasCachedSnapshot {
		return fmt.Errorf("%w: %s", errJinaTargetRejected, upstreamErrorWarning)
	}
	return nil
}

func isJinaChallengePage(title, body string) bool {
	lowerTitle := strings.ToLower(strings.TrimSpace(title))
	challengeTitle := false
	for _, candidate := range []string{
		"just a moment...",
		"just a moment",
		"attention required! | cloudflare",
		"verify you are human",
		"access denied",
		"security check",
		"ddos-guard",
	} {
		if lowerTitle == candidate {
			challengeTitle = true
			break
		}
	}

	lowerBody := strings.ToLower(body)
	challengePhrase := false
	for _, phrase := range []string{
		"performing security verification",
		"enable javascript and cookies to continue",
		"checking your browser before accessing",
		"this website uses a security service to protect against malicious bots",
		"verify you are human by completing the action below",
	} {
		if strings.Contains(lowerBody, phrase) {
			challengePhrase = true
			break
		}
	}

	if challengeTitle && (challengePhrase || len(strings.TrimSpace(body)) < 1500) {
		return true
	}
	return challengePhrase && len(strings.TrimSpace(body)) < 1500
}

func cleanJinaMarkdown(body string) string {
	protected, restoreCode := protectCodeFences(body)

	lines := strings.Split(protected, "\n")
	start := 0
	for start < len(lines) {
		trimmed := strings.TrimSpace(lines[start])
		if trimmed == "" || isJinaLeadingNoiseLine(trimmed) {
			start++
			continue
		}
		break
	}
	cleaned := strings.Join(lines[start:], "\n")
	cleaned = jinaExcessiveBlankRE.ReplaceAllString(cleaned, "\n\n")
	cleaned = restoreCode(cleaned)
	return normalizeReaderMarkdown(cleaned)
}

func isJinaLeadingNoiseLine(trimmed string) bool {
	return jinaSkipLinkLineRE.MatchString(trimmed) ||
		jinaEmptyAnchorRE.MatchString(trimmed) ||
		jinaFaviconLineRE.MatchString(trimmed)
}

// IsGenericSiteTitle reports whether title is merely the bare hostname or
// primary domain brand of rawURL (for example, "Socialhome" on
// "https://socialhome.network/content/31594834"), as commonly emitted by SPA
// shells whose static <title> is never updated per article.
func IsGenericSiteTitle(title, rawURL string) bool {
	normTitle := normalizeTitleToken(title)
	if normTitle == "" {
		return false
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimPrefix(parsed.Hostname(), "www."))
	if host == "" {
		return false
	}
	if normTitle == normalizeTitleToken(host) {
		return true
	}
	parts := strings.Split(host, ".")
	if len(parts) >= 2 {
		// Compare against the registrable domain label (e.g. "socialhome" for
		// "socialhome.network", or "bbc" for "bbc.co.uk").
		label := parts[len(parts)-2]
		if len(parts) >= 3 && len(label) <= 3 && len(parts[len(parts)-1]) == 2 {
			label = parts[len(parts)-3]
		}
		if len(label) >= 2 && normTitle == normalizeTitleToken(label) {
			return true
		}
	}
	return false
}

func normalizeTitleToken(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var jinaATXHeadingRE = regexp.MustCompile(`^#{1,6}\s+(.+?)\s*#*$`)

func extractLeadingMarkdownHeading(md string) string {
	lines := strings.Split(md, "\n")
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" {
			continue
		}
		if sub := jinaATXHeadingRE.FindStringSubmatch(trimmed); len(sub) == 2 {
			return cleanHeadingInline(sub[1])
		}
		// Setext heading: non-empty line immediately followed by === or ---.
		if i+1 < len(lines) {
			next := strings.TrimSpace(lines[i+1])
			if len(next) >= 3 && (strings.Trim(next, "=") == "" || strings.Trim(next, "-") == "") {
				return cleanHeadingInline(trimmed)
			}
		}
		break
	}
	return ""
}

func cleanHeadingInline(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "*_`")
	return strings.TrimSpace(s)
}
