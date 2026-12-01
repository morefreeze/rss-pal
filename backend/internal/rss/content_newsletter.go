package rss

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html/atom"
)

var dujianWeeklyPath = regexp.MustCompile(`^/columns/ai-featured-weekly/issues/[0-9]{4}-W[0-9]{2}/?$`)

func dujianWeeklyMain(doc *goquery.Document) *goquery.Selection {
	canonical := doc.Find(`link[rel="canonical"]`).First().AttrOr("href", "")
	u, err := url.Parse(canonical)
	if err != nil || (u.Hostname() != "dujian.net" && u.Hostname() != "www.dujian.net") || !dujianWeeklyPath.MatchString(u.Path) {
		return nil
	}
	main := doc.Find("main").First()
	if main.Find(".cp-reader-main > .issue-body article .cp-entry-title, .cp-edition-section .cp-edition-body").Length() == 0 {
		return nil
	}
	return main
}

// Dujian renders the illustrated edition and the recommendation cards in
// separate sections. Preserve both without the podcast and navigation UI.
func dujianWeeklyContent(doc *goquery.Document) *goquery.Selection {
	main := dujianWeeklyMain(doc)
	if main == nil {
		return nil
	}
	container, _ := goquery.NewDocumentFromReader(strings.NewReader("<html><body></body></html>"))
	body := container.Find("body")
	for _, selector := range []string{".cp-masthead .cp-issue-title", ".cp-masthead .cp-banner-image", ".cp-masthead .cp-banner-aside"} {
		body.AppendSelection(main.Find(selector).First().Clone())
	}
	body.AppendSelection(main.Find(".cp-reader-main > .cp-edition-section").Has(".cp-edition-body").First().Clone())
	recommendations := main.Find(".cp-reader-main > .issue-body").First().Clone()
	if recommendations.Find("article .cp-entry-title").Length() > 0 {
		body.AppendHtml("<h2>精选推荐</h2>")
		recommendations.Find("h2.cp-entry-title").Each(func(_ int, heading *goquery.Selection) {
			node := heading.Get(0)
			node.Data, node.DataAtom = "h3", atom.H3
		})
		body.AppendSelection(recommendations)
	}
	body.Find(".sr-only, [aria-hidden='true'], .cp-edition-origin, .cp-masthead-actions, button").Remove()
	return body
}

// BestBlogs uses one article element per recommendation, rather than one for
// the whole issue. Selecting the first article loses the introduction and all
// subsequent recommendations. Keep the editorial blocks in document order,
// without the subscription, podcast-player, or table-of-contents controls.
func bestBlogsNewsletterContent(doc *goquery.Document) *goquery.Selection {
	canonical := doc.Find(`link[rel="canonical"]`).First().AttrOr("href", "")
	u, err := url.Parse(canonical)
	if err != nil || (u.Hostname() != "www.bestblogs.dev" && u.Hostname() != "bestblogs.dev") {
		return nil
	}
	path := strings.TrimPrefix(u.Path, "/en")
	path = strings.TrimPrefix(path, "/zh")
	if !strings.HasPrefix(path, "/newsletter/issue") {
		return nil
	}
	main := doc.Find("main").First()
	if main.Find("article h2").Length() == 0 || main.Find(".markdown-content").Length() == 0 {
		return nil
	}
	container, _ := goquery.NewDocumentFromReader(strings.NewReader("<html><body></body></html>"))
	body := container.Find("body")
	main.Find("h1, .markdown-content, article").Each(func(_ int, block *goquery.Selection) {
		// An article already includes its own Markdown description.
		if block.ParentsFiltered("article, .markdown-content").Length() == 0 {
			body.AppendSelection(block.Clone())
		}
	})
	return body
}
