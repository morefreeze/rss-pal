package api

import (
	"bytes"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/gin-gonic/gin"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	goldhtml "github.com/yuin/goldmark/renderer/html"
	nethtml "golang.org/x/net/html"
)

const shareMainOrigin = "https://rss.morefreeze.top"
const shareShortOrigin = "https://r.morefreeze.top"
const shareShellMaxBytes = 1 << 20

// Only the deployment-configured URL can be fetched. Redirects are forbidden;
// neither request parameters nor snapshot fields ever select a shell target.
type shareHTMLShell struct {
	mu        sync.Mutex
	url       string
	client    *http.Client
	body      string
	refreshAt time.Time
}

func newShareHTMLShell(shellURL string) *shareHTMLShell {
	if shellURL == "" {
		shellURL = os.Getenv("SHARE_HTML_SHELL_URL")
	}
	if shellURL == "" {
		shellURL = "http://frontend:80/index.html"
	}
	return &shareHTMLShell{url: shellURL, client: &http.Client{
		Timeout:       2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (s *shareHTMLShell) get(now time.Time) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.body != "" && now.Before(s.refreshAt) {
		return s.body, nil
	}
	body, err := s.fetch()
	if err == nil {
		s.body = body
	}
	// Keep the last usable shell during a frontend restart. Only the generic
	// shell is cached; share status and article metadata are resolved each time.
	if s.body != "" {
		s.refreshAt = now.Add(time.Minute)
		return s.body, nil
	}
	return "", err
}

func (s *shareHTMLShell) fetch() (string, error) {
	response, err := s.client.Get(s.url)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", errors.New("share shell unavailable")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, shareShellMaxBytes+1))
	if err != nil {
		return "", err
	}
	if len(body) > shareShellMaxBytes || !strings.Contains(strings.ToLower(string(body)), "</head>") {
		return "", errors.New("invalid share shell")
	}
	return string(body), nil
}

func (h *ShareHandler) GetLongHTML(c *gin.Context) {
	h.writeShareHTML(c, false)
}

func (h *ShareHandler) GetShortHTML(c *gin.Context) {
	h.writeShareHTML(c, true)
}

func (h *ShareHandler) writeShareHTML(c *gin.Context, short bool) {
	setPublicShareHeaders(c)
	c.Header("Content-Type", "text/html; charset=utf-8")
	shell, err := h.htmlShell.get(h.now())
	if err != nil {
		c.Status(http.StatusBadGateway)
		return
	}
	var row *model.ArticleShare
	var ok bool
	var canonical string
	if short {
		row, err = h.resolveShortActive(c.Param("shortCode"))
		ok = err == nil && row != nil
		canonical = shareShortOrigin + "/" + url.PathEscape(c.Param("shortCode"))
	} else {
		row, ok = h.resolveActive(c.Param("token"))
		canonical = shareMainOrigin + "/share/" + url.PathEscape(c.Param("token"))
	}
	if ok {
		shell = injectShareMetadata(shell, row.Snapshot, canonical)
	}
	// Invalid, expired, revoked and DB-failure cases deliberately retain the
	// unmodified shell and status 200. The public JSON API owns the 404 UI state.
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(shell))
}

func injectShareMetadata(shell string, snapshot model.ArticleShareSnapshot, canonical string) string {
	var metadata strings.Builder
	title, excerpt := html.EscapeString(snapshot.Title), html.EscapeString(shareExcerpt(snapshot))
	metadata.WriteString("<title>" + title + " - RSS Pal</title>\n")
	metadata.WriteString(`<link rel="canonical" href="` + html.EscapeString(canonical) + `">` + "\n")
	for _, tag := range [][3]string{
		{"name", "description", excerpt},
		{"property", "og:type", "article"},
		{"property", "og:site_name", "RSS Pal"},
		{"property", "og:title", title},
		{"property", "og:description", excerpt},
		{"property", "og:url", html.EscapeString(canonical)},
		{"property", "og:image", shareMainOrigin + "/app-icon-512.png"},
		{"name", "twitter:card", "summary"},
		{"name", "twitter:title", title},
		{"name", "twitter:description", excerpt},
		{"name", "twitter:image", shareMainOrigin + "/app-icon-512.png"},
	} {
		metadata.WriteString("<meta " + tag[0] + `="` + tag[1] + `" content="` + tag[2] + `">` + "\n")
	}
	// Tokenize rather than matching tags with regex: quoted '>' characters,
	// attribute ordering, single quotes and mixed case all remain valid HTML.
	tokenizer := nethtml.NewTokenizer(strings.NewReader(shell))
	var result strings.Builder
	inHead, inTitle := false, false
	for {
		kind := tokenizer.Next()
		if kind == nethtml.ErrorToken {
			break
		}
		raw := string(tokenizer.Raw())
		token := tokenizer.Token()
		if kind == nethtml.StartTagToken && token.Data == "head" {
			inHead = true
		}
		if inHead {
			if token.Data == "title" && kind == nethtml.StartTagToken {
				inTitle = true
				continue
			}
			if inTitle {
				if token.Data == "title" && kind == nethtml.EndTagToken {
					inTitle = false
				}
				continue
			}
			if (kind == nethtml.StartTagToken || kind == nethtml.SelfClosingTagToken) && replaceShareHeadTag(token) {
				continue
			}
			if token.Data == "head" && kind == nethtml.EndTagToken {
				result.WriteString(metadata.String())
				inHead = false
			}
		}
		result.WriteString(raw)
	}
	return result.String()
}

func replaceShareHeadTag(token nethtml.Token) bool {
	for _, attr := range token.Attr {
		value := strings.ToLower(strings.TrimSpace(attr.Val))
		if token.Data == "meta" && (attr.Key == "name" || attr.Key == "property") &&
			(value == "description" || strings.HasPrefix(value, "og:") || strings.HasPrefix(value, "twitter:")) {
			return true
		}
		if token.Data == "link" && attr.Key == "rel" {
			for _, rel := range strings.Fields(value) {
				if rel == "canonical" {
					return true
				}
			}
		}
	}
	return false
}

var privateShareAssetText = regexp.MustCompile(`(?i)(?:https?://[^\s<>"']+)?/api/articles/[^\s<>"']+`)

func shareExcerpt(snapshot model.ArticleShareSnapshot) string {
	for _, source := range []string{snapshot.SummaryBrief, snapshot.Content} {
		// Render into a private buffer solely to extract text. No rendered markup,
		// destinations, image attributes or unallowlisted snapshot fields escape.
		var rendered bytes.Buffer
		markdown := goldmark.New(goldmark.WithExtensions(extension.Strikethrough), goldmark.WithRendererOptions(goldhtml.WithUnsafe()))
		if err := markdown.Convert([]byte(source), &rendered); err != nil {
			continue
		}
		tokenizer := nethtml.NewTokenizer(&rendered)
		var plain strings.Builder
		hidden := ""
		for {
			kind := tokenizer.Next()
			if kind == nethtml.ErrorToken {
				break
			}
			token := tokenizer.Token()
			if kind == nethtml.StartTagToken && (token.Data == "script" || token.Data == "style") {
				hidden = token.Data
			}
			if hidden != "" {
				if kind == nethtml.EndTagToken && token.Data == hidden {
					hidden = ""
				}
				continue
			}
			if kind == nethtml.TextToken {
				plain.WriteString(token.Data)
			}
			if kind == nethtml.EndTagToken || kind == nethtml.StartTagToken || kind == nethtml.SelfClosingTagToken {
				switch token.Data {
				case "p", "div", "li", "br", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "pre":
					plain.WriteByte(' ')
				}
			}
		}
		text := strings.Join(strings.Fields(privateShareAssetText.ReplaceAllString(plain.String(), "")), " ")
		if text == "" {
			continue
		}
		runes := []rune(text)
		if len(runes) > 140 {
			text = strings.TrimSpace(string(runes[:139])) + "…"
		}
		return text
	}
	return "RSS Pal 分享文章"
}
