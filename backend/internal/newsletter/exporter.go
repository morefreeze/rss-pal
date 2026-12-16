package newsletter

import (
	"context"
	"encoding/xml"
	"fmt"
	"html"
	"strings"
	"time"
)

var markdownLabel = strings.NewReplacer("[", "\\[", "]", "\\]", "\r\n", " ", "\n", " ", "\r", " ")

func Export(i Issue, format string) (map[string]string, error) {
	var b strings.Builder
	esc := html.EscapeString
	ext, mime := "html", "text/html"
	switch format {
	case "html", "wechat":
		if format == "html" {
			b.WriteString(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"></head><body>`)
		}
		b.WriteString(`<section style="max-width:680px;margin:auto;line-height:1.75;color:#182c29;font-family:sans-serif">`)
		fmt.Fprintf(&b, "<h1>%s</h1><p>%s</p><p>%s</p>", esc(i.Title), esc(i.Subtitle), strings.ReplaceAll(esc(i.Editorial), "\n", "<br>"))
	case "markdown":
		ext, mime = "md", "text/markdown"
		fmt.Fprintf(&b, "# %s\n\n%s\n\n%s\n", i.Title, i.Subtitle, i.Editorial)
	case "social":
		ext, mime = "txt", "text/plain"
		fmt.Fprintf(&b, "%s\n%s\n", i.Title, i.Subtitle)
	default:
		return nil, Invalid
	}
	sections := append([]Section{}, i.Sections...)
	seen := map[string]bool{}
	for _, s := range sections {
		seen[s.Key] = true
	}
	for _, t := range i.Items {
		if !seen[t.SectionKey] {
			sections = append(sections, Section{Key: t.SectionKey, Title: "其他推荐"})
			seen[t.SectionKey] = true
		}
	}
	for _, s := range sections {
		first := true
		for _, t := range i.Items {
			if t.SectionKey != s.Key || !Valid(t.URL) {
				continue
			}
			if first {
				switch format {
				case "markdown":
					fmt.Fprintf(&b, "\n## %s\n\n%s\n", s.Title, s.Description)
				case "html", "wechat":
					fmt.Fprintf(&b, "<h2>%s</h2><p>%s</p>", esc(s.Title), esc(s.Description))
				}
				first = false
			}
			switch format {
			case "markdown":
				fmt.Fprintf(&b, "\n### [%s](<%s>)\n\n%s · %s\n\n%s\n\n%s\n", markdownLabel.Replace(t.Title), t.URL, t.SourceName, t.Author, t.Summary, t.EditorComment)
			case "social":
				fmt.Fprintf(&b, "• %s %s\n", t.Title, t.URL)
			default:
				fmt.Fprintf(&b, `<h3><a style="color:#086553" href="%s">%s</a></h3><small>%s · %s</small><p>%s</p><blockquote>%s</blockquote>`, esc(t.URL), esc(t.Title), esc(t.SourceName), esc(t.Author), esc(t.Summary), esc(t.EditorComment))
			}
		}
	}
	if ext == "html" {
		b.WriteString("</section>")
		if format == "html" {
			b.WriteString("</body></html>")
		}
	}
	return map[string]string{"format": format, "filename": i.Slug + "-" + format + "." + ext, "content_type": mime, "content": b.String()}, nil
}

type rssEntry struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	Date        string `xml:"pubDate"`
	Description string `xml:"description"`
}
type channel struct {
	Title       string     `xml:"title"`
	Link        string     `xml:"link"`
	Description string     `xml:"description"`
	Items       []rssEntry `xml:"item"`
}

func (s Store) RSS(ctx context.Context, origin string) ([]byte, error) {
	rows, e := s.DB.QueryContext(ctx, issueDetail+` where i.status='published' order by i.published_at desc nulls last,i.issue_number desc limit 20`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	feed := struct {
		XMLName xml.Name `xml:"rss"`
		Version string   `xml:"version,attr"`
		Channel channel  `xml:"channel"`
	}{Version: "2.0", Channel: channel{Title: "RSS Pal 周刊", Description: "AI、科技与阅读", Link: strings.TrimRight(origin, "/") + "/newsletter"}}
	for rows.Next() {
		i, e := scanIssue(rows, true)
		if e != nil {
			return nil, e
		}
		body, _ := Export(i, "wechat")
		date := i.CreatedAt
		if i.PublishedAt != nil {
			date = *i.PublishedAt
		}
		feed.Channel.Items = append(feed.Channel.Items, rssEntry{i.Title, feed.Channel.Link + "/" + i.Slug, date.Format(time.RFC1123Z), body["content"]})
	}
	if e := rows.Err(); e != nil {
		return nil, e
	}
	b, e := xml.Marshal(feed)
	return append([]byte(xml.Header), b...), e
}
