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
	{"chinese", "中文科技与周刊", "从每周科技周刊到一手译介，把高质量中文信源收进一处。", "精选阮一峰周刊、宝玉译介、少数派与 Solidot，用 AI 中文摘要先抓重点，再读感兴趣的全文。", []officialPackFeed{
		{"阮一峰的网络日志", "https://www.ruanyifeng.com/blog/atom.xml"}, {"宝玉的分享", "https://baoyu.io/feed.xml"}, {"少数派", "https://sspai.com/feed"}, {"Solidot", "https://www.solidot.org/index.rss"},
	}},
	{"engineering", "AI 与工程前沿", "直连 OpenAI 官方、AI 研究博客与一线工程实践。", "把 OpenAI 官方发布、Lil’Log 硬核长文、GitHub 工程实践与中文 AI 动向放在一处，用 30 秒中文要点跨过英文长文门槛。", []officialPackFeed{
		{"OpenAI News", "https://openai.com/news/rss.xml"}, {"Lil’Log", "https://lilianweng.github.io/index.xml"}, {"The GitHub Blog", "https://github.blog/feed/"}, {"量子位", "https://www.qbitai.com/feed"},
	}},
	{"product", "独立开发与产品思考", "从一个想法，到一个有人愿意天天打开的产品。", "聚合 Hacker News、Lenny 产品增长专栏、selfh.st 自托管清单与 Smashing Magazine 设计实践，把注意力留给产品打磨。", []officialPackFeed{
		{"Hacker News", "https://news.ycombinator.com/rss"}, {"Lenny’s Newsletter", "https://www.lennysnewsletter.com/feed"}, {"selfh.st", "https://selfh.st/rss/"}, {"Smashing Magazine", "https://www.smashingmagazine.com/feed/"},
	}},
	{"ai-deep", "硅谷 AI 深度洞察", "告别二手惊叹体快讯，直接读懂一线学者与产业观察。", "覆盖 Ethan Mollick 实用 AI 研究、Last Week in AI 周报、Platformer 硅谷深度报道与极客公园商业趋势，每天 5 分钟对齐前沿认知。", []officialPackFeed{
		{"One Useful Thing", "https://www.oneusefulthing.org/feed"}, {"Last Week in AI", "https://lastweekin.ai/feed"}, {"Platformer", "https://www.platformer.news/feed"}, {"极客公园", "https://www.geekpark.net/rss"},
	}},
	{"science-ideas", "科学前沿与深度思辨", "跳出短期热点，读点能沉淀五年的科学与人文长文。", "汇聚 Nature、Science 权威科学动态与 Aeon、The Honest Broker 深度专栏，用结构化中文要点轻松初筛英文长篇。", []officialPackFeed{
		{"Nature 最新研究", "https://www.nature.com/nature.rss"}, {"Science", "https://www.science.org/rss/news_current.xml"}, {"Aeon", "https://aeon.co/feed.rss"}, {"The Honest Broker", "https://www.honest-broker.com/feed"},
	}},
	{"geek-life", "极客与数字生活", "苹果生态、电子阅读、游戏文化与极客幽默一次收齐。", "把 MacRumors、书伴、机核与 xkcd 装进安静的订阅流，周末翻一翻也能收获轻松有趣的好内容。", []officialPackFeed{
		{"MacRumors", "https://www.macrumors.com/macrumors.xml"}, {"书伴", "https://bookfere.com/feed"}, {"机核", "https://www.gcores.com/rss"}, {"xkcd", "https://xkcd.com/rss.xml"},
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
	description := "RSS Pal 官方精选 6 组共 24 个高质量 RSS 订阅合集：中文科技与周刊、AI 与工程前沿、独立开发与产品思考、硅谷 AI 深度洞察、科学前沿与深度思辨、极客与数字生活。支持免登录导出 OPML 与一键订阅。"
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
