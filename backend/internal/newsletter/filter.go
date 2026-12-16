package newsletter

import (
	"net/url"
	"regexp"
	"strings"
)

var (
	newspaperName = regexp.MustCompile(`(华尔街|人民|中国|经济|光明|南方|科技|证券)日报`)
	digestSource  = regexp.MustCompile(`周刊|周报|月刊|精选文章期刊|早报|日报|hacker\s+newsletter|\b(weekly|digest|roundup|tl;?\s*dr)\b`)
	digestPath    = regexp.MustCompile(`/(weekly(/|$|-issue\b|-vol\b|-no[._-]?|-edition\b|-ep[._-]?|-20\d\d|-\d{1,4})|newsletter/(issue|vol-)|rss/newsletter(/|$))`)
	namedDigest   = regexp.MustCompile(`科技爱好者周刊|潮流周刊|学习周刊|小白周刊|变现周刊|精选周刊|\bhacker\s+newsletter\b`)
	chinesePrefix = regexp.MustCompile(`^([^\s：:]{0,8}(早报|日报|周报|周刊)\s*[：:|｜–—#（(-]|\[[^\]]*(周刊|周报|日报|早报)\]|第\s*\d+\s*期\s*[-–—:：|·])`)
	chineseSeries = regexp.MustCompile(`周刊|周报|月刊|期刊`)
	issueNumber   = regexp.MustCompile(`第\s*\d+\s*期|\bissue\s*#?\s*\d+`)
	chineseMarker = regexp.MustCompile(`vol\.?\s*\d+|#\d+|（第|\d{4}年\d+月|\d{1,2}\.\d{1,2}`)
	englishSeries = regexp.MustCompile(`\b(weekly\s+(edition|express|recap|links|reads)|express\s+weekly|(daily|weekly|monthly)\s+(digest|briefing|brief|roundup|newsletter))\b|^this\s+week\s+in\b`)
	roundup       = regexp.MustCompile(`\broundup\b(\s*[:–—|-]|.*(20\d{2}|#\d+|week\s+\d+))`)
	weeklyWord    = regexp.MustCompile(`\bweekly\b`)
	weeklyMarker  = regexp.MustCompile(`#\d+|\bvol\.?\s*\d+|\b20\d\d[-/]\d{1,2}[-/]\d{1,2}|\b(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*\s+\d{1,4}\b`)
)

func digestURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	path := strings.ToLower(u.Path)
	switch host {
	case "ezindie.com":
		if path == "/feed/rss.xml" {
			return true
		}
	case "shudao.wang":
		if path == "/feed.xml" {
			return true
		}
	case "weekly.tw93.fun":
		return true
	case "buttondown.com":
		if path == "/hacker-newsletter" || strings.HasPrefix(path, "/hacker-newsletter/") {
			return true
		}
	case "dujian.net":
		if strings.HasPrefix(path, "/columns/ai-featured-weekly") {
			return true
		}
	case "bestblogs.dev", "rss.morefreeze.top":
		if path == "/newsletter" || strings.HasPrefix(path, "/newsletter/") {
			return true
		}
	}
	return path == "/newsletter/rss.xml" || digestPath.MatchString(path)
}

// IsPeriodicalDigest identifies roundup sources and individual issues on mixed feeds.
func IsPeriodicalDigest(title, articleURL, sourceName, feedURL string) bool {
	source := strings.ToLower(strings.TrimSpace(sourceName))
	if digestSource.MatchString(newspaperName.ReplaceAllString(source, " ")) || (strings.Contains(source, "bestblogs") && strings.Contains(source, "newsletter")) || digestURL(feedURL) || digestURL(articleURL) {
		return true
	}
	t := strings.ToLower(strings.TrimSpace(title))
	numbered := issueNumber.MatchString(t)
	return namedDigest.MatchString(t) || chinesePrefix.MatchString(t) ||
		chineseSeries.MatchString(t) && (numbered || chineseMarker.MatchString(t)) ||
		strings.Contains(t, "bestblogs") && numbered ||
		englishSeries.MatchString(t) || roundup.MatchString(t) ||
		weeklyWord.MatchString(t) && (numbered || weeklyMarker.MatchString(t))
}
