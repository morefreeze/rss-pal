package api

import (
	"html"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	nethtml "golang.org/x/net/html"
)

type officialPackFeed struct{ Title, URL string }
type officialPack struct {
	Slug, Title, Tagline, Description string
	Feeds                             []officialPackFeed
}

// Kept in sync with the verified frontend set by TestPackFrontendMetadataSync.
var officialPacks = []officialPack{
	{"chinese", "中文科技与周刊", "从数字生活到科技新知，每天读一点值得关心的事。", "精选中文科技媒体，把效率工具、开源动态与产品趋势放在一处，用 AI 中文摘要先了解重点，再读感兴趣的全文。", []officialPackFeed{
		{"少数派", "https://sspai.com/feed"}, {"Solidot", "https://www.solidot.org/index.rss"}, {"极客公园", "https://www.geekpark.net/rss"},
	}},
	{"engineering", "AI 与工程前沿", "连接 AI 研究、工程实践与开发者工具。", "从 GitHub 工程实践到 Lil’Log 技术长文，再到中文 AI 动态，用 AI 中文摘要跨过语言门槛，找到值得深入研究的内容。", []officialPackFeed{
		{"The GitHub Blog", "https://github.blog/feed/"}, {"Lil’Log", "https://lilianweng.github.io/index.xml"}, {"量子位", "https://www.qbitai.com/feed"},
	}},
	{"product", "独立开发与产品思考", "从一个想法，到一个有人愿意用的产品。", "发现开发者社区的讨论、自托管开源应用和 Web 设计实践，用 AI 中文摘要筛选灵感，把注意力留给产品本身。", []officialPackFeed{
		{"Hacker News", "https://news.ycombinator.com/rss"}, {"selfh.st", "https://selfh.st/rss/"}, {"Smashing Magazine", "https://www.smashingmagazine.com/feed/"},
	}},
}

type PackHTMLHandler struct{ shell *shareHTMLShell }

func NewPackHTMLHandler() *PackHTMLHandler {
	return &PackHTMLHandler{shell: newShareHTMLShell("")}
}

func (h *PackHTMLHandler) GetHTML(c *gin.Context) {
	c.Header("Cache-Control", "no-cache, must-revalidate")
	c.Header("X-Content-Type-Options", "nosniff")
	shell, err := h.shell.get(time.Now())
	if err != nil {
		c.Status(http.StatusBadGateway)
		return
	}
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(injectPackMetadata(shell, c.Param("slug"))))
}

func injectPackMetadata(shell, slug string) string {
	title := "精选订阅合集"
	description := "RSS Pal 官方精选 RSS 订阅合集：中文科技与周刊、AI 与工程前沿、独立开发与产品思考。一键订阅，搭配 AI 中文摘要，开始安静地阅读。"
	canonical := shareMainOrigin + "/packs"
	found := slug == ""
	for _, pack := range officialPacks {
		if slug != pack.Slug {
			continue
		}
		found = true
		title = pack.Title
		names := make([]string, 0, len(pack.Feeds))
		for _, feed := range pack.Feeds {
			names = append(names, feed.Title)
		}
		description = pack.Tagline + " " + pack.Description + " 包含：" + strings.Join(names, "、") + "。"
		canonical += "/" + pack.Slug
		break
	}
	if !found {
		title = "未找到这个订阅合集"
		description = "浏览 RSS Pal 官方精选合集，找到你的下一个阅读起点。"
	}
	var metadata strings.Builder
	metadata.WriteString("<title>" + html.EscapeString(title) + " — RSS Pal</title>\n")
	if found {
		metadata.WriteString(`<link rel="canonical" href="` + html.EscapeString(canonical) + `">` + "\n")
	} else {
		metadata.WriteString(`<meta name="robots" content="noindex">` + "\n")
	}
	for _, tag := range [][3]string{
		{"name", "description", description}, {"property", "og:type", "website"}, {"property", "og:site_name", "RSS Pal"},
		{"property", "og:title", title}, {"property", "og:description", description}, {"property", "og:url", canonical},
		{"property", "og:image", shareMainOrigin + "/app-icon-512.png"}, {"name", "twitter:card", "summary"},
		{"name", "twitter:title", title}, {"name", "twitter:description", description},
	} {
		metadata.WriteString("<meta " + tag[0] + `="` + tag[1] + `" content="` + html.EscapeString(tag[2]) + `">` + "\n")
	}
	// Reuse the share renderer's head-tag classifier, not a second set of HTML
	// regexes. Tokenization preserves asset/script markup and quoted > characters.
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
			if kind == nethtml.StartTagToken || kind == nethtml.SelfClosingTagToken {
				if replaceShareHeadTag(token) || packRobotsTag(token) {
					continue
				}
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

func packRobotsTag(token nethtml.Token) bool {
	if token.Data == "meta" {
		for _, attr := range token.Attr {
			if attr.Key == "name" && strings.EqualFold(strings.TrimSpace(attr.Val), "robots") {
				return true
			}
		}
	}
	return false
}
