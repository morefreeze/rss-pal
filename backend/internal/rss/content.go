package rss

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"
	"github.com/bytedance/rss-pal/internal/httpx"

	htmltomd "github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
)

var mdConverter = htmltomd.NewConverter(
	htmltomd.WithPlugins(
		base.NewBasePlugin(),
		commonmark.NewCommonmarkPlugin(),
		table.NewTablePlugin(table.WithSpanCellBehavior(table.SpanBehaviorMirror)),
	),
)

// jinaFallbackMinChars is the threshold below which a successful direct
// extraction is still considered insufficient — likely a JS-rendered page or
// boilerplate-only response — and we try the Jina Reader fallback instead.
// Kept aligned with the worker's "short content" re-fetch threshold so the
// fallback is exercised before an article gets flagged for endless re-fetching.
const jinaFallbackMinChars = 300

// ArticleExtractionVersion identifies cached full-page extractions.
// Version 0 rows predate the article-root and lazy-image fixes.
const ArticleExtractionVersion = 1

const (
	defaultJinaReaderBaseURL = "https://r.jina.ai/"
	jinaReaderBodyLimit      = 200_000
	articleDirectTimeout     = 8 * time.Second
)

type ContentFetcher struct {
	client             *http.Client
	directSourceClient *http.Client
	freshClient        *http.Client // Used only for explicit manual source HTML fetches.
	hnDirectClient     *http.Client // Direct, guarded requests to the fixed HN API.
	hnRecoveryClient   *http.Client // Checked-address recovery when a direct HN connection fails.
	jinaAPIKey         string
	jinaBaseURL        string
	reader             *zaiReader
}

type ContentResult struct {
	Content     string
	Title       string
	PublishedAt *time.Time
}

const articleChromeSelector = `script:not([type^="math/tex"]), style, nav, header, footer, aside, ` +
	"[role='navigation'], [role='contentinfo'], " +
	".sidebar, .comments, .advertisement, .ad, .social-share, .related-posts, .tags, " +
	"[class*=share], [class*=comment], [class*=recommend], [class*=social], " +
	"[class*=footer], [class*=Footer], [id*=footer], " +
	"[class*=related], [id*=related], [class*=recent-articles], [id*=recent-articles], " +
	"[class*=archive], [id*=archive], [class*=pagination], [id*=pagination], " +
	"[class*=newsletter], [id*=newsletter]"

var articleContentSelectors = []string{
	"#js_content",
	".user-html",
	".wp-theme-onenav .panel-body.single",
	"article",
	"[role='main']",
	"main",
	".post-content",
	".article-content",
	".article-body",
	".entry-content",
	".entryPage",
	".entry",
	".story-body",
	".post-body",
	".field-item",
	".article-text",
	".article__body",
	".content-article",
	"[class*=article-detail]",
	"[class*=articleDetail]",
	"[class*=post-detail]",
	"[id*=article-body]",
	"[id*=articleBody]",
	".content",
	".post",
	"#content",
	"#main",
	"body",
}

const articleBodySelector = ".post-content, .article-content, .article-body, .entry-content, .post-body, [itemprop='articleBody']"

// RemoveArticleChrome removes common navigation and promotional containers
// before content-root selection. Top-level document/article containers are
// protected because some publishers attach misleading classes to them.
func RemoveArticleChrome(doc *goquery.Document) {
	chrome := doc.Find(articleChromeSelector).Not("html, body, head, main, article")
	if dujianWeeklyMain(doc) != nil {
		chrome = chrome.Not("header.cp-masthead")
	}
	chrome.Remove()
}

// SelectArticleContent returns the first conventional content root whose
// Markdown clears minChars. If none clears the threshold, the longest
// candidate is returned so callers retain the existing paragraph fallback.
func SelectArticleContent(doc *goquery.Document, minChars int) (*goquery.Selection, string) {
	if selection := dujianWeeklyContent(doc); selection != nil {
		if markdown := ExtractMarkdown(selection); len(markdown) > minChars {
			return selection, markdown
		}
	}
	if selection := bestBlogsNewsletterContent(doc); selection != nil {
		if markdown := ExtractMarkdown(selection); len(markdown) > minChars {
			return selection, markdown
		}
	}
	var best *goquery.Selection
	var bestMarkdown string
	for _, selector := range articleContentSelectors {
		nodes := doc.Find(selector)
		if selector == "article" {
			if main := doc.Find("main, [role='main']").First(); main.Length() > 0 {
				nodes = articlesWithinMain(main)
			}
		}
		if nodes.Length() == 0 {
			continue
		}
		selection := nodes.First()
		markdown := ExtractMarkdown(selection)
		if len(markdown) > len(bestMarkdown) {
			best = selection
			bestMarkdown = markdown
		}
		if len(markdown) > minChars {
			return selection, markdown
		}
	}
	return best, bestMarkdown
}

func articlesWithinMain(main *goquery.Selection) *goquery.Selection {
	if main.Is("article") {
		return main
	}
	articles := main.Find("article").FilterFunction(func(_ int, candidate *goquery.Selection) bool {
		return candidate.ParentsUntilSelection(main).Filter("article").Length() == 0
	})
	if articles.Length() <= 1 {
		return articles
	}
	// An article can be a recommendation card or one of several sections.
	// A uniquely marked article body wins. Otherwise read the whole main landmark.
	marked := articles.Filter(articleBodySelector).AddSelection(articles.Has(articleBodySelector))
	if marked.Length() == 1 {
		return marked
	}
	return articles.Slice(0, 0)
}

func NewContentFetcher() *ContentFetcher {
	client := httpx.NewClient(30 * time.Second)
	reader := newZAIReader(os.Getenv("ZAI_READER_API_KEY"), os.Getenv("ZAI_READER_MCP_URL"), client)
	reader.cooldown = sharedZAIReaderCooldown(reader.endpoint, reader.apiKey)
	return &ContentFetcher{
		client:             client,
		directSourceClient: httpx.NewDirectBufferedGETClient(articleDirectTimeout),
		freshClient:        httpx.NewBufferedGETClient(30 * time.Second),
		hnDirectClient:     httpx.NewDirectClient(30 * time.Second),
		hnRecoveryClient:   httpx.NewDirectBufferedGETClient(30 * time.Second),
		jinaAPIKey:         os.Getenv("JINA_API_KEY"),
		jinaBaseURL:        defaultJinaReaderBaseURL,
		reader:             reader,
	}
}

// FetchContent fetches and extracts main content from a URL. If direct
// extraction is insufficient, it tries Z.ai Web Reader and then Jina Reader.
func (f *ContentFetcher) FetchContent(ctx context.Context, url string) (string, error) {
	result, err := f.FetchContentWithMetadata(ctx, url)
	if err != nil {
		return "", err
	}
	return result.Content, nil
}

// FetchContentFresh follows the same route as FetchContent but tells Z.ai Web
// Reader to bypass its cache. It is reserved for explicit manual re-fetches.
func (f *ContentFetcher) FetchContentFresh(ctx context.Context, url string) (string, error) {
	result, err := f.fetchContentWithMetadata(ctx, url, true)
	if err != nil {
		return "", err
	}
	return result.Content, nil
}

func (f *ContentFetcher) FetchContentFreshWithMetadata(ctx context.Context, url string) (ContentResult, error) {
	return f.fetchContentWithMetadata(ctx, url, true)
}

// FetchContentWithMetadata fetches and extracts main content plus lightweight
// page metadata. The content behavior matches FetchContent; Title is best
// effort and may be empty when only a fallback reader succeeds.
func (f *ContentFetcher) FetchContentWithMetadata(ctx context.Context, url string) (ContentResult, error) {
	return f.fetchContentWithMetadata(ctx, url, false)
}

func (f *ContentFetcher) fetchContentWithMetadata(ctx context.Context, url string, noReaderCache bool) (ContentResult, error) {
	if err := ctx.Err(); err != nil {
		return ContentResult{}, err
	}
	if canonical, ok := HackerNewsItemURL(url); ok {
		return f.fetchHackerNews(ctx, canonical)
	}
	readerAvailable := f.reader != nil && f.reader.isAvailable()
	stagesLeft := 2 // Direct extraction and the always-available anonymous Jina fallback.
	if readerAvailable {
		stagesLeft++
	}
	sourceCtx, sourceCancel := f.fetchStageContext(ctx, stagesLeft)
	proxyClient := f.client
	if noReaderCache && f.freshClient != nil {
		proxyClient = f.freshClient
	}
	result, status, err := f.fetchSource(sourceCtx, url, proxyClient)
	sourceCancel()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ContentResult{}, ctxErr
	}
	if err == nil && status == http.StatusOK && len(result.Content) >= jinaFallbackMinChars {
		return result, nil
	}

	if readerAvailable {
		readerCtx, readerCancel := f.fetchStageContext(ctx, 2)
		readerResult, readerErr := f.reader.fetch(readerCtx, url, noReaderCache)
		readerCancel()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ContentResult{}, ctxErr
		}
		if readerErr == nil {
			readerResult.Content = normalizeReaderMarkdown(readerResult.Content)
			readerResult.PublishedAt = result.PublishedAt
			if readerResult.Title == "" && !IsGenericSiteTitle(result.Title, url) {
				readerResult.Title = result.Title
			}
			return readerResult, nil
		}
		if !errors.Is(readerErr, errZAIReaderCooling) {
			log.Printf("Z.ai Reader fallback failed for %s: %v", url, readerErr)
		}
	}

	// Reader is unavailable or failed — retain Jina as the final fallback.
	jinaResult, jerr := f.fetchViaJina(ctx, url, noReaderCache)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ContentResult{}, ctxErr
	}
	if jerr == nil && jinaResult.Content != "" {
		if jinaResult.Title == "" && !IsGenericSiteTitle(result.Title, url) {
			jinaResult.Title = result.Title
		}
		if result.PublishedAt != nil {
			jinaResult.PublishedAt = result.PublishedAt
		}
		return jinaResult, nil
	} else if jerr != nil {
		log.Printf("Jina fallback failed for %s: %v", url, jerr)
	}

	if err != nil {
		return ContentResult{}, err
	}
	return result, nil
}

// fetchStageContext reserves a share of the remaining deadline for each route.
// A reader may perform multiple HTTP requests, so its whole stage shares one
// budget. Fast failures leave their unused time for subsequent fallbacks.
func (f *ContentFetcher) fetchStageContext(ctx context.Context, stagesLeft int) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok && stagesLeft > 1 {
		budget := time.Until(deadline) / time.Duration(stagesLeft)
		return context.WithTimeout(ctx, budget)
	}
	return ctx, func() {}
}

// FetchHTMLDocument fetches the URL and returns a parsed goquery document.
// Used by callers that need DOM-level access (e.g. transcript discovery)
// rather than a clean markdown extraction. No content cleanup is applied
// — script/style/avatar removal is the caller's responsibility.
//
// Returns (nil, nil) on a non-200 response so callers can treat HTTP errors
// the same way as "no transcript available". Returns a non-nil error only
// for transport-level failures.
func (f *ContentFetcher) FetchHTMLDocument(ctx context.Context, pageURL string) (*goquery.Document, error) {
	doc, _, err := fetchArticleSource(ctx, f, f.client, func(ctx context.Context, client *http.Client) (*goquery.Document, int, error) {
		return fetchArticleDocumentWithClient(ctx, pageURL, client)
	}, func(doc *goquery.Document) bool {
		return doc != nil
	})
	return doc, err
}

func fetchArticleSource[T any](ctx context.Context, f *ContentFetcher, proxyClient *http.Client,
	fetch func(context.Context, *http.Client) (T, int, error), usable func(T) bool,
) (T, int, error) {
	if f.directSourceClient == nil {
		return fetch(ctx, proxyClient)
	}
	// Split the source budget so a stalled direct request leaves time for the proxy.
	directCtx, cancel := f.fetchStageContext(ctx, 2)
	direct, directStatus, directErr := fetch(directCtx, f.directSourceClient)
	cancel()
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, 0, err
	}
	directOK := directErr == nil && directStatus == http.StatusOK
	if directOK && usable(direct) {
		return direct, directStatus, nil
	}
	proxied, proxyStatus, proxyErr := fetch(ctx, proxyClient)
	if directOK && (proxyErr != nil || proxyStatus != http.StatusOK) {
		return direct, directStatus, nil
	}
	return proxied, proxyStatus, proxyErr
}

func fetchArticleDocumentWithClient(ctx context.Context, pageURL string, client *http.Client) (*goquery.Document, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, nil
	}
	body, err := readFetchBody(resp)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if doc != nil && resp.Request != nil {
		doc.Url = resp.Request.URL
	}
	return doc, resp.StatusCode, err
}

// fetchDirect returns the source extraction without invoking either reader service.
func (f *ContentFetcher) fetchDirect(ctx context.Context, pageURL string) (ContentResult, int, error) {
	return f.fetchSource(ctx, pageURL, f.client)
}

func (f *ContentFetcher) fetchSource(ctx context.Context, pageURL string, proxyClient *http.Client) (ContentResult, int, error) {
	return fetchArticleSource(ctx, f, proxyClient, func(ctx context.Context, client *http.Client) (ContentResult, int, error) {
		return extractArticleSource(ctx, pageURL, client)
	}, func(result ContentResult) bool {
		return len(result.Content) >= jinaFallbackMinChars
	})
}

func extractArticleSource(ctx context.Context, url string, client *http.Client) (ContentResult, int, error) {
	doc, status, err := fetchArticleDocumentWithClient(ctx, url, client)
	if err != nil || status != http.StatusOK {
		return ContentResult{}, status, err
	}
	title := extractDocumentTitle(doc)
	publishedAt := ExtractPublishedAt(doc, url)

	// Remove unwanted elements. Exclude top-level containers from the
	// attribute-substring matchers — e.g. WeChat sets
	// <body class="… comment_feature …"> which would otherwise be wiped by
	// [class*=comment], leaving the document empty.
	RemoveArticleChrome(doc)
	StripAvatars(doc)
	PromoteLazyImages(doc)
	RemovePresentationImagePlaceholders(doc)
	baseURL := url
	if doc.Url != nil {
		baseURL = doc.Url.String()
	}
	ResolveURLs(doc, baseURL)

	_, content := SelectArticleContent(doc, 200)

	if content == "" {
		// Fallback: get all paragraph text
		doc.Find("p").Each(func(i int, s *goquery.Selection) {
			text := strings.TrimSpace(s.Text())
			if len(text) > 30 {
				content += text + "\n\n"
			}
		})
	}

	// Clean up content
	content = cleanContent(content)

	return ContentResult{Content: content, Title: title, PublishedAt: publishedAt}, http.StatusOK, nil
}

// fetchViaJina retrieves the article via the Jina Reader proxy
// (https://r.jina.ai/<url>), which executes the page in a real browser and
// returns clean markdown — useful for Cloudflare-protected or JS-rendered
// pages that block direct scraping. If an API key is configured but rejected
// (auth error / out of balance), retries once anonymously so the fallback
// still works on the free tier. Target-side rejections (e.g. CAPTCHA/404) are
// not retried anonymously.
func (f *ContentFetcher) fetchViaJina(ctx context.Context, target string, noCache bool) (ContentResult, error) {
	if err := ctx.Err(); err != nil {
		return ContentResult{}, err
	}
	result, err := f.jinaRequest(ctx, target, f.jinaAPIKey, noCache)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ContentResult{}, ctxErr
	}
	if err == nil || f.jinaAPIKey == "" || errors.Is(err, errJinaTargetRejected) {
		return result, err
	}
	log.Printf("Jina request with API key failed (%v), retrying anonymously", err)
	return f.jinaRequest(ctx, target, "", noCache)
}

func (f *ContentFetcher) jinaRequest(ctx context.Context, target, apiKey string, noCache bool) (ContentResult, error) {
	baseURL := f.jinaBaseURL
	if baseURL == "" {
		baseURL = defaultJinaReaderBaseURL
	}
	endpoint := baseURL + target
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return ContentResult{}, err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	req.Header.Set("Accept", "text/plain")
	if noCache {
		req.Header.Set("X-No-Cache", "true")
	}

	resp, err := f.client.Do(req)
	if err != nil {
		return ContentResult{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return ContentResult{}, fmt.Errorf("jina reader returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, jinaReaderBodyLimit+1))
	if err != nil {
		return ContentResult{}, err
	}
	if len(body) > jinaReaderBodyLimit {
		return ContentResult{}, fmt.Errorf("jina reader response exceeds %d bytes", jinaReaderBodyLimit)
	}

	return adaptJinaResponse(string(body))
}

func normalizeReaderMarkdown(content string) string {
	return escapeAmbiguousMathDollars(flattenImageAltBlankLines(stripJinaMathShadow(strings.TrimSpace(content))))
}

// limitContent enforces a byte ceiling without splitting a UTF-8 code point or
// returning a Markdown image whose destination was cut at the boundary.
func limitContent(content string, maxBytes int) string {
	if maxBytes < 0 || len(content) <= maxBytes {
		return content
	}
	if maxBytes == 0 {
		return "..."
	}

	prefix := content[:maxBytes]
	for !utf8.ValidString(prefix) {
		prefix = prefix[:len(prefix)-1]
	}

	if imageStart := strings.LastIndex(prefix, "!["); imageStart > strings.LastIndex(prefix, ")") {
		prefix = prefix[:imageStart]
	}
	return strings.TrimSpace(prefix) + "..."
}

// imageAltWithBlankLineRE matches an image whose alt text contains a blank
// line, e.g. ![caption\n\n](url). Jina Reader sometimes emits this for
// figures with multi-line captions, and CommonMark treats the blank line as
// a paragraph break — so the image renders as literal text instead of an
// <img>. Alt is constrained to runs without ']' to avoid disturbing
// legitimate prose with bracketed link runs across paragraphs.
var imageAltWithBlankLineRE = regexp.MustCompile(`!\[([^\]]*\n[ \t]*\n[^\]]*)\]\(([^)\s]+)\)`)

// blankLineRunRE matches one or more consecutive blank lines (with optional
// surrounding inline whitespace), used to collapse them into a single space.
var blankLineRunRE = regexp.MustCompile(`[ \t]*\n([ \t]*\n)+[ \t]*`)

// flattenImageAltBlankLines collapses blank lines inside markdown image alt
// text so the image syntax stays on a single logical line. Idempotent.
func flattenImageAltBlankLines(md string) string {
	return imageAltWithBlankLineRE.ReplaceAllStringFunc(md, func(match string) string {
		sub := imageAltWithBlankLineRE.FindStringSubmatch(match)
		if len(sub) != 3 {
			return match
		}
		alt := blankLineRunRE.ReplaceAllString(sub[1], " ")
		alt = strings.TrimSpace(alt)
		return "![" + alt + "](" + sub[2] + ")"
	})
}

// ExtractMarkdown converts the HTML inside the goquery selection into Markdown.
// Falls back to the selection's plain text if conversion fails (which should
// not happen under normal use but keeps the pipeline robust).
func ExtractMarkdown(selection *goquery.Selection) string {
	selection = selection.Clone()
	normalizeCodeBlocks(selection)
	// GFM cells cannot contain line breaks. The table plugin otherwise drops
	// the entire table when publishers use <br> in a header or data cell.
	// Normalize only table breaks; paragraph breaks elsewhere stay intact.
	selection.Find("th br, td br").ReplaceWithHtml(" ")
	// Pre-conversion: rewrite recognized video iframes to placeholder paragraphs
	// so the html-to-markdown converter doesn't drop them.
	RewriteVideoIframes(selection)
	// Pre-conversion: extract LaTeX from KaTeX/MathJax/MathML containers and
	// stash behind sentinel placeholders so html-to-markdown's text-escape pass
	// can't mangle the source (e.g. doubling \ to \\, which KaTeX renders as a
	// line break).
	mathPHs := extractTexAnnotations(selection)

	html, err := selection.Html()
	if err != nil || strings.TrimSpace(html) == "" {
		return strings.TrimSpace(selection.Text())
	}
	md, err := mdConverter.ConvertString(html)
	if err != nil {
		return strings.TrimSpace(selection.Text())
	}
	// Post-conversion: catch bare YouTube/Bilibili URLs; retain labelled links.
	md = RewriteVideoLinks(md)
	md = reinsertMathPlaceholders(md, mathPHs)
	md = escapeAmbiguousMathDollars(md)
	return strings.TrimSpace(md)
}

func cleanContent(content string) string {
	content, restoreCode := protectCodeFences(content)
	// Remove excessive whitespace
	re := regexp.MustCompile(`\n{3,}`)
	content = re.ReplaceAllString(content, "\n\n")

	// Remove multiple spaces
	re = regexp.MustCompile(` {2,}`)
	content = re.ReplaceAllString(content, " ")

	// Remove line-level junk (navigation/social text that snuck through)
	lines := strings.Split(content, "\n")
	var filtered []string
	junkContains := []string{
		"Subscribe to our newsletter", "Sign up for our", "Follow us on",
		"Share this article", "Read more:", "Click here to",
		"All rights reserved", "Terms of Service", "Privacy Policy",
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		isJunk := false
		for _, junk := range junkContains {
			if strings.Contains(trimmed, junk) {
				isJunk = true
				break
			}
		}
		if !isJunk {
			filtered = append(filtered, line)
		}
	}
	content = strings.Join(filtered, "\n")

	return strings.TrimSpace(restoreCode(content))
}

// FetchContentFromReader extracts content from an io.Reader (for testing or reuse)
func (f *ContentFetcher) FetchContentFromReader(r io.Reader) (string, error) {
	result, err := f.FetchContentWithMetadataFromReader(r)
	if err != nil {
		return "", err
	}
	return result.Content, nil
}

// FetchContentWithMetadataFromReader extracts content and page metadata from
// an io.Reader (for testing or reuse).
func (f *ContentFetcher) FetchContentWithMetadataFromReader(r io.Reader) (ContentResult, error) {
	return f.FetchContentWithMetadataFromReaderURL(r, "")
}

// FetchContentWithMetadataFromReaderURL resolves document references against the final public URL.
func (f *ContentFetcher) FetchContentWithMetadataFromReaderURL(r io.Reader, baseURL string) (ContentResult, error) {
	doc, err := goquery.NewDocumentFromReader(r)
	if err != nil {
		return ContentResult{}, err
	}
	title := extractDocumentTitle(doc)
	publishedAt := ExtractPublishedAt(doc, baseURL)

	RemoveArticleChrome(doc)
	StripAvatars(doc)
	PromoteLazyImages(doc)
	RemovePresentationImagePlaceholders(doc)
	ResolveURLs(doc, baseURL)

	_, content := SelectArticleContent(doc, 50)

	if content == "" {
		// Last-resort paragraph fallback (kept for ultra-stripped pages)
		doc.Find("p").Each(func(_ int, s *goquery.Selection) {
			t := strings.TrimSpace(s.Text())
			if len(t) > 30 {
				content += t + "\n\n"
			}
		})
	}

	return ContentResult{Content: cleanContent(content), Title: title, PublishedAt: publishedAt}, nil
}

func extractDocumentTitle(doc *goquery.Document) string {
	selectors := []string{
		`meta[property="og:title"]`,
		`meta[name="og:title"]`,
		`meta[name="twitter:title"]`,
		`meta[property="twitter:title"]`,
	}
	for _, selector := range selectors {
		if title := cleanTitle(doc.Find(selector).First().AttrOr("content", "")); title != "" {
			return title
		}
	}
	return cleanTitle(doc.Find("title").First().Text())
}

func cleanTitle(title string) string {
	title = html.UnescapeString(title)
	title = strings.Join(strings.Fields(title), " ")
	if utf8Len := len([]rune(title)); utf8Len > 500 {
		title = string([]rune(title)[:500])
	}
	return title
}

// StripHTML removes HTML tags from a string, returning plain text.
// Used to sanitize RSS description/content fields that may contain HTML markup.
func StripHTML(html string) string {
	if !strings.Contains(html, "<") {
		return html
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(html))
	if err != nil {
		return html
	}
	text := doc.Text()
	return cleanContent(text)
}

// avatarAttrKeywords are case-insensitive substrings that, when found in an
// <img>'s class/id/alt/rel attributes, mark it as an author/profile avatar.
var avatarAttrKeywords = []string{
	"avatar", "gravatar", "profile", "author",
	"user-pic", "userpic", "headshot",
}

// avatarURLKeywords are case-insensitive substrings that, when found in an
// <img> src URL, mark it as an avatar.
var avatarURLKeywords = []string{
	"gravatar.com", "/avatar/", "/avatars/",
}

// avatarMaxDimension is the upper bound (inclusive) for an <img>'s declared
// width AND height to be treated as an avatar by dimension. Both dimensions
// must be present and parseable; one alone does not qualify.
const avatarMaxDimension = 64

// isAvatarImg reports whether an <img> selection looks like an author/profile
// avatar. Returns true on either signal: keyword/URL match (class/id/alt/rel/src)
// or both width AND height attributes present and ≤ avatarMaxDimension.
func isAvatarImg(s *goquery.Selection) bool {
	for _, attr := range []string{"class", "id", "alt", "rel"} {
		v := strings.ToLower(s.AttrOr(attr, ""))
		if v == "" {
			continue
		}
		for _, kw := range avatarAttrKeywords {
			if strings.Contains(v, kw) {
				return true
			}
		}
	}
	src := strings.ToLower(s.AttrOr("src", ""))
	for _, kw := range avatarURLKeywords {
		if strings.Contains(src, kw) {
			return true
		}
	}
	w, wErr := strconv.Atoi(strings.TrimSpace(s.AttrOr("width", "")))
	h, hErr := strconv.Atoi(strings.TrimSpace(s.AttrOr("height", "")))
	if wErr == nil && hErr == nil && w > 0 && h > 0 && w <= avatarMaxDimension && h <= avatarMaxDimension {
		return true
	}
	return false
}

// IsAvatarImageURL is the markdown-time companion to isAvatarImg: it inspects
// just the src URL and the alt text (the only signals that survive HTML →
// markdown round-trip). Shared keyword lists with the DOM-based detector.
func IsAvatarImageURL(src, alt string) bool {
	srcLower := strings.ToLower(src)
	for _, kw := range avatarURLKeywords {
		if strings.Contains(srcLower, kw) {
			return true
		}
	}
	altLower := strings.ToLower(alt)
	if altLower == "" {
		return false
	}
	for _, kw := range avatarAttrKeywords {
		if strings.Contains(altLower, kw) {
			return true
		}
	}
	return false
}

// StripAvatars removes <img> elements matching avatar heuristics from doc,
// mutating it in place. Called before markdown conversion so avatars never
// enter stored content.
func StripAvatars(doc *goquery.Document) {
	doc.Find("img").Each(func(_ int, s *goquery.Selection) {
		if isAvatarImg(s) {
			s.Remove()
		}
	})
}

// lazyImgAttrs are common lazy-load attributes used by sites like WeChat
// (mp.weixin.qq.com), Medium, Substack, Zhihu — each populates the real image
// URL into a data-* attribute and leaves src empty (or as a transparent
// placeholder) until JS swaps it on scroll. Order matters: first non-empty
// match wins.
var lazyImgAttrs = []string{
	"data-src",
	"data-original",
	"data-actual-src",
	"data-lazy-src",
	"data-original-src",
}

// lazySrcsetAttrs mirrors lazyImgAttrs for srcset.
var lazySrcsetAttrs = []string{
	"data-srcset",
	"data-lazy-srcset",
}

// PromoteLazyImages promotes lazy-load attributes (data-src, etc.) into src
// when src is missing, empty, or a recognized placeholder. Mutates
// doc in place. Called before markdown extraction so lazy-loaded images on
// WeChat/Medium/Substack pages don't disappear from the captured content.
func PromoteLazyImages(doc *goquery.Document) {
	doc.Find("img").Each(func(_ int, s *goquery.Selection) {
		promoteOneImg(s)
	})
}

// RemovePresentationImagePlaceholders drops decorative Base64 images that a
// page explicitly marks as presentation-only placeholders. Unmarked data
// images are preserved because they may be legitimate embedded content.
func RemovePresentationImagePlaceholders(doc *goquery.Document) {
	doc.Find("img[src]").Each(func(_ int, s *goquery.Selection) {
		src := strings.TrimSpace(s.AttrOr("src", ""))
		if !strings.HasPrefix(strings.ToLower(src), "data:image/") {
			return
		}

		_, hasPlaceholderAttr := s.Attr("data-image-placeholder")
		_, hasPlaceholderMediaAttr := s.Attr("data-image-placeholder-media")
		isPlaceholderClass := s.HasClass("pt-image-placeholder")
		isAriaHidden := strings.EqualFold(strings.TrimSpace(s.AttrOr("aria-hidden", "")), "true")
		if hasPlaceholderAttr || hasPlaceholderMediaAttr || isPlaceholderClass || isAriaHidden {
			s.Remove()
		}
	})
}

func promoteOneImg(s *goquery.Selection) {
	if srcNeedsPromotion(s.AttrOr("src", "")) {
		for _, attr := range lazyImgAttrs {
			if v := strings.TrimSpace(s.AttrOr(attr, "")); v != "" {
				s.SetAttr("src", v)
				break
			}
		}
	}
	if _, hasSrcset := s.Attr("srcset"); !hasSrcset {
		for _, attr := range lazySrcsetAttrs {
			if v := strings.TrimSpace(s.AttrOr(attr, "")); v != "" {
				s.SetAttr("srcset", v)
				break
			}
		}
	}
}

// ResolveURLs rewrites relative img[src] and a[href] attributes to absolute
// URLs against baseURL. Without this, a site-relative ("/foo.jpg"),
// protocol-relative ("//cdn/foo.jpg"), or path-relative ("foo.jpg") path
// stored in article content reaches the image proxy bare and gets rejected
// for missing http/https scheme. data: URIs are preserved as-is.
func ResolveURLs(doc *goquery.Document, baseURL string) {
	base, err := url.Parse(baseURL)
	if err != nil || !base.IsAbs() {
		return
	}
	rewrite := func(s *goquery.Selection, attr string) {
		raw, ok := s.Attr(attr)
		if !ok {
			return
		}
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.HasPrefix(raw, "data:") {
			return
		}
		ref, err := url.Parse(raw)
		if err != nil {
			return
		}
		s.SetAttr(attr, base.ResolveReference(ref).String())
	}
	doc.Find("img[src]").Each(func(_ int, s *goquery.Selection) { rewrite(s, "src") })
	doc.Find("a[href]").Each(func(_ int, s *goquery.Selection) { rewrite(s, "href") })
}

func srcNeedsPromotion(src string) bool {
	src = strings.TrimSpace(src)
	// data: URIs in src are usually 1×1 transparent placeholders left by
	// lazy-load libraries; treat them as missing so a real data-src wins.
	if src == "" || strings.HasPrefix(src, "data:") {
		return true
	}
	parsed, err := url.Parse(src)
	if err != nil {
		return false
	}
	imagePath := strings.ToLower(parsed.Path)
	switch path.Base(imagePath) {
	case "loading.svg":
		return true
	case "t.png", "t1.svg":
		return strings.HasSuffix(path.Dir(imagePath), "/onenav/assets/images")
	default:
		return false
	}
}

// AbsolutizeURLs rewrites relative href/src attributes within selection to
// absolute URLs against baseURL. Skips empty, data:, javascript:, mailto: and
// fragment-only values. Called before markdown extraction so the resulting
// markdown carries fully-qualified URLs (otherwise our image proxy receives a
// host-less URL and fails to fetch).
func AbsolutizeURLs(selection *goquery.Selection, baseURL string) {
	base, err := url.Parse(baseURL)
	if err != nil || base.Scheme == "" {
		return
	}
	rewrite := func(s *goquery.Selection, attr string) {
		v := strings.TrimSpace(s.AttrOr(attr, ""))
		if v == "" || strings.HasPrefix(v, "#") ||
			strings.HasPrefix(v, "data:") ||
			strings.HasPrefix(v, "javascript:") ||
			strings.HasPrefix(v, "mailto:") {
			return
		}
		ref, err := url.Parse(v)
		if err != nil {
			return
		}
		if ref.IsAbs() {
			return
		}
		s.SetAttr(attr, base.ResolveReference(ref).String())
	}
	selection.Find("img").Each(func(_ int, s *goquery.Selection) {
		rewrite(s, "src")
	})
	selection.Find("a").Each(func(_ int, s *goquery.Selection) {
		rewrite(s, "href")
	})
}

type mathPlaceholder struct {
	key     string
	latex   string
	display bool
}

// extractTexAnnotations finds KaTeX, MathJax (v2/v3), and MathML containers in
// the selection and replaces each with a sentinel text node. The original
// LaTeX source is captured from the embedded
// <annotation encoding="application/x-tex"> element (or the MathJax v2
// <script type="math/tex"> body) and returned alongside the sentinel key.
// Callers must invoke reinsertMathPlaceholders on the converted markdown to
// substitute the sentinels back to $..$ / $$..$$. Routing the LaTeX around the
// markdown converter is the only reliable way to keep \sqrt etc. from being
// escaped to \\sqrt by html-to-markdown.
func extractTexAnnotations(selection *goquery.Selection) []mathPlaceholder {
	var phs []mathPlaceholder
	add := func(target *goquery.Selection, latex string, display bool) {
		latex = strings.TrimSpace(latex)
		if latex == "" {
			return
		}
		// U+2063 INVISIBLE SEPARATOR — passes through html-to-markdown unescaped
		// and is exceedingly unlikely to appear in real article prose.
		key := fmt.Sprintf("⁣RSSPALMATH%d⁣", len(phs))
		phs = append(phs, mathPlaceholder{key: key, latex: latex, display: display})
		target.ReplaceWithHtml(key)
	}

	// KaTeX display first (.katex-display wraps a .katex), so the inner .katex
	// pass below skips already-replaced subtrees.
	selection.Find(".katex-display").Each(func(_ int, s *goquery.Selection) {
		latex := s.Find(`annotation[encoding="application/x-tex"]`).First().Text()
		add(s, latex, true)
	})
	selection.Find(".katex").Each(func(_ int, s *goquery.Selection) {
		latex := s.Find(`annotation[encoding="application/x-tex"]`).First().Text()
		add(s, latex, false)
	})

	// MathJax v3.
	selection.Find("mjx-container").Each(func(_ int, s *goquery.Selection) {
		latex := s.Find(`annotation[encoding="application/x-tex"]`).First().Text()
		display := s.AttrOr("display", "") == "true"
		add(s, latex, display)
	})

	// MathJax v2: <script type="math/tex"> holds the source; surrounding visible
	// MathJax/MathJax_Preview spans are decorations we drop.
	selection.Find("span.MathJax, span.MathJax_Preview, span.MathJax_SVG, span.MathJax_CHTML").Remove()
	selection.Find(`script[type^="math/tex"]`).Each(func(_ int, s *goquery.Selection) {
		latex := s.Text()
		t, _ := s.Attr("type")
		display := strings.Contains(t, "mode=display")
		add(s, latex, display)
	})

	// Bare MathML with annotation (after MathJax/KaTeX wrappers have already
	// been replaced — any remaining <math> is standalone).
	selection.Find("math").Each(func(_ int, s *goquery.Selection) {
		latex := s.Find(`annotation[encoding="application/x-tex"]`).First().Text()
		display := s.AttrOr("display", "") == "block"
		add(s, latex, display)
	})

	// Raw-text math containers (e.g. elonlit.com's <div class="math">$$...$$</div>
	// and <span class="math">\(...\)</span>). Such pages defer MathJax rendering
	// to runtime JS, so the LaTeX sits as plain text and would otherwise be
	// mangled by html-to-markdown's backslash-doubling pass.
	selection.Find(`[class*="math"], [class*="tex2jax_process"]`).Each(func(_ int, s *goquery.Selection) {
		latex, display, ok := parseRawMathText(s.Text())
		if !ok {
			return
		}
		add(s, latex, display)
	})

	phs = extractRawTextMath(selection, phs)
	return phs
}

// parseRawMathText returns the LaTeX inside MathJax-style delimiters
// (`\(...\)`, `\[...\]`, or `$$...$$`) when the trimmed body of an element
// is exactly such an expression. Conservative on purpose: a container whose
// body is prose-plus-math falls through untouched so we don't grab whole
// paragraphs as math.
func parseRawMathText(body string) (latex string, display bool, ok bool) {
	body = strings.TrimSpace(body)
	if len(body) < 4 {
		return "", false, false
	}
	switch {
	case strings.HasPrefix(body, `\[`) && strings.HasSuffix(body, `\]`):
		return strings.TrimSpace(body[2 : len(body)-2]), true, true
	case strings.HasPrefix(body, "$$") && strings.HasSuffix(body, "$$"):
		return strings.TrimSpace(body[2 : len(body)-2]), true, true
	case strings.HasPrefix(body, `\(`) && strings.HasSuffix(body, `\)`):
		return strings.TrimSpace(body[2 : len(body)-2]), false, true
	}
	return "", false, false
}

func reinsertMathPlaceholders(md string, phs []mathPlaceholder) string {
	if len(phs) == 0 {
		return md
	}
	for _, p := range phs {
		var rep string
		if p.display {
			rep = "\n\n$$\n" + p.latex + "\n$$\n\n"
		} else {
			rep = "$" + p.latex + "$"
		}
		md = strings.ReplaceAll(md, p.key, rep)
	}
	return md
}

// escapeAmbiguousMathDollars escapes pairs of literal `$` whose body is almost
// certainly prose (e.g. "$9 ... $200" — two prices on one line). Without
// escaping, remark-math greedily pairs them into a single inline-math span.
//
// Digit-led prose is escaped unless it is a compact number or algebraic
// expression (e.g. `$2$`, `$6N$`, `$2ND$`, `$5x+3$`), or contains LaTeX
// specials (`\` `{` `}` `_` `^`) or relation operators (`=` `<` `>`).
//
// Idempotent: an already-escaped `\$...\$` is not re-escaped because the
// scanner treats `\$` as an escape and skips it.
func escapeAmbiguousMathDollars(md string) string {
	r := []rune(md)
	var b strings.Builder
	b.Grow(len(md))
	i := 0
	for i < len(r) {
		c := r[i]
		// Pass-through for backslash escapes (in particular `\$`).
		if c == '\\' && i+1 < len(r) {
			b.WriteRune(c)
			b.WriteRune(r[i+1])
			i += 2
			continue
		}
		if c != '$' {
			b.WriteRune(c)
			i++
			continue
		}
		// Look for a closing `$` on the same line, skipping escaped `\$`.
		j := i + 1
		for j < len(r) && r[j] != '\n' {
			if r[j] == '\\' && j+1 < len(r) {
				j += 2
				continue
			}
			if r[j] == '$' {
				break
			}
			j++
		}
		if j >= len(r) || r[j] != '$' {
			b.WriteRune(c)
			i++
			continue
		}
		body := r[i+1 : j]
		if shouldEscapeProseDollarPair(body) {
			if dollarStartsMath(r[j:]) {
				b.WriteString(`\$`)
				i++
				continue
			}
			b.WriteString(`\$`)
			b.WriteString(string(body))
			b.WriteString(`\$`)
			i = j + 1
			continue
		}
		// Real-math pair: emit verbatim, advance past the closing `$`.
		b.WriteString(string(r[i : j+1]))
		i = j + 1
	}
	return b.String()
}

var numericMathBody = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?(?:[A-Za-z][A-Za-z0-9]*)?(?:[+*/-][A-Za-z0-9.]+)*$`)

func shouldEscapeProseDollarPair(body []rune) bool {
	if numericMathBody.MatchString(string(body)) {
		return false
	}
	if len(body) == 0 {
		return false
	}
	if !(body[0] >= '0' && body[0] <= '9') {
		return false
	}
	for _, c := range body {
		switch c {
		case '\\', '{', '}', '_', '^', '=', '<', '>':
			return false
		}
	}
	return true
}

// stripJinaMathShadow removes the Unicode "shadow" that Jina Reader appends
// immediately after each LaTeX math span in scraped markdown. See
// docs/superpowers/specs/2026-05-07-math-formula-rendering-design.md for the
// detection rules. Pure function: idempotent and safe on inputs without math.
func stripJinaMathShadow(md string) string {
	r := []rune(md)
	var b strings.Builder
	b.Grow(len(md))
	i := 0
	for i < len(r) {
		if r[i] != '$' {
			b.WriteRune(r[i])
			i++
			continue
		}
		// Look for a closing $ on the same line.
		j := i + 1
		for j < len(r) && r[j] != '$' && r[j] != '\n' {
			j++
		}
		if j >= len(r) || r[j] == '\n' {
			b.WriteRune(r[i])
			i++
			continue
		}
		body := r[i+1 : j]
		if !mathBodyQualifies(body) {
			b.WriteRune(r[i])
			i++
			continue
		}
		// Emit $body$ verbatim.
		b.WriteString(string(r[i : j+1]))
		i = j + 1
		// Scan and possibly drop the shadow that follows.
		end, hasSignal := scanMathShadow(r, i)
		if hasSignal {
			i = end
		}
	}
	return b.String()
}

func mathBodyQualifies(body []rune) bool {
	if len(body) == 0 {
		return false
	}
	// Body starting with a digit is likely a price like $5, not LaTeX.
	if body[0] >= '0' && body[0] <= '9' {
		return false
	}
	for _, c := range body {
		switch c {
		case '\\', '{', '}', '_', '^':
			return true
		}
	}
	// A body without LaTeX specials may still be math if its shadow carries a
	// Unicode signal (e.g. "$x - 1$x−1"). We accept such bodies here and rely
	// on scanMathShadow's hasSignal to decide whether to actually drop them.
	return true
}

func scanMathShadow(r []rune, start int) (end int, hasSignal bool) {
	end = start
	for end < len(r) {
		c := r[end]
		if c == '\n' {
			break
		}
		// Sentence-level punctuation (comma, period, etc.) terminates the shadow
		// only when followed by whitespace, another $, or end of input — meaning
		// it is sentence punctuation rather than part of a compact notation like
		// "3+7​=10​,3-1=2".
		if c == ',' || c == '.' || c == ';' || c == ':' || c == '!' || c == '?' {
			next := end + 1
			if next >= len(r) || r[next] == ' ' || r[next] == '\t' || r[next] == '\n' || r[next] == '$' {
				break
			}
		}
		if isAsciiLetterRune(c) {
			k := end
			for k < len(r) && isAsciiLetterRune(r[k]) {
				k++
			}
			if k-end >= 3 {
				break
			}
			end = k
			continue
		}
		if isMathSignalRune(c) {
			hasSignal = true
		}
		end++
	}
	for end > start && (r[end-1] == ' ' || r[end-1] == '\t') {
		end--
	}
	return end, hasSignal
}

func isAsciiLetterRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func isMathSignalRune(r rune) bool {
	switch {
	case r == 0x200B,
		r == 0x2212:
		return true
	case r >= 0x00B0 && r <= 0x00FF,
		r >= 0x2200 && r <= 0x23FF,
		r >= 0x2A00 && r <= 0x2AFF,
		r >= 0x2070 && r <= 0x209F,
		r >= 0x0391 && r <= 0x03C9:
		return true
	}
	return false
}

// mediaURLRegex matches absolute and protocol-relative audio/video URLs.
// Captures the full URL including any query string.
var mediaURLRegex = regexp.MustCompile(`(?:https?:)?//[^\s"'<>]*\.(?:mp3|m4a|mp4)(?:\?[^\s"'<>]*)?`)

// mediaExtTypeMap maps lowercase file extensions to MIME types.
var mediaExtTypeMap = map[string]string{
	"mp3": "audio/mpeg",
	"m4a": "audio/mp4",
	"mp4": "video/mp4",
}

// mediaBasenameMinLen is the minimum number of characters required in the
// basename (without extension) of a media URL to avoid trivial UI-sound filenames.
const mediaBasenameMinLen = 6

// mediaDenyList is a set of exact (case-insensitive) basenames that are
// almost certainly UI sounds rather than real media content.
var mediaDenyList = map[string]bool{
	"notification": true,
	"click":        true,
	"bell":         true,
	"intro":        true,
	"outro":        true,
	"loading":      true,
	"error":        true,
	"popup":        true,
	"chime":        true,
	"tick":         true,
	"ding":         true,
	"beep":         true,
}

// mediaTypeFromExt returns the MIME type for the given lowercase extension,
// or empty string if unknown.
func mediaTypeFromExt(ext string) string {
	return mediaExtTypeMap[strings.ToLower(ext)]
}

// mediaBasename extracts the filename base (no extension) from a URL path.
// E.g. "https://cdn/foo/bar.mp3?x=1" → "bar"
func mediaBasename(rawURL string) string {
	// Strip query string for path operations
	u := rawURL
	if i := strings.Index(u, "?"); i >= 0 {
		u = u[:i]
	}
	base := path.Base(u)
	if dot := strings.LastIndex(base, "."); dot >= 0 {
		return base[:dot]
	}
	return base
}

// findMediaInBytes scans body for the first plausible audio/video URL and
// returns its MediaInfo, or nil. baseURL is unused currently but kept for
// future relative-URL resolution.
func findMediaInBytes(body []byte, baseURL string) *MediaInfo {
	matches := mediaURLRegex.FindAll(body, -1)
	for _, m := range matches {
		if mi := mediaInfoFromURL(string(m), "", baseURL); mi != nil {
			return mi
		}
	}
	return nil
}

func mediaInfoFromURL(raw, explicitType, baseURL string) *MediaInfo {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.String() == "" {
		return nil
	}
	if parsed.Scheme == "" && parsed.Host != "" && baseURL == "" {
		parsed.Scheme = "https"
	} else if !parsed.IsAbs() {
		base, err := url.Parse(baseURL)
		if err != nil || !base.IsAbs() {
			return nil
		}
		parsed = base.ResolveReference(parsed)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil
	}

	mimeType := strings.ToLower(strings.TrimSpace(strings.Split(explicitType, ";")[0]))
	if !strings.HasPrefix(mimeType, "audio/") && !strings.HasPrefix(mimeType, "video/") {
		ext := strings.TrimPrefix(strings.ToLower(path.Ext(parsed.Path)), ".")
		mimeType = mediaTypeFromExt(ext)
	}
	if mimeType == "" {
		return nil
	}

	base := mediaBasename(parsed.String())
	if len(base) < mediaBasenameMinLen || mediaDenyList[strings.ToLower(base)] {
		return nil
	}
	return &MediaInfo{URL: parsed.String(), Type: mimeType}
}

// ExtractXiaoyuzhouEpisodeAudio reads the episode's public Open Graph audio
// metadata. The player lives outside the selected show notes.
func ExtractXiaoyuzhouEpisodeAudio(doc *goquery.Document, pageURL string) *MediaInfo {
	page, err := url.Parse(pageURL)
	if err != nil || page.Scheme != "https" || page.User != nil ||
		(!strings.EqualFold(page.Host, "www.xiaoyuzhoufm.com") && !strings.EqualFold(page.Host, "xiaoyuzhoufm.com")) {
		return nil
	}
	episode, ok := strings.CutPrefix(strings.TrimSuffix(page.Path, "/"), "/episode/")
	if !ok || episode == "" || strings.Contains(episode, "/") {
		return nil
	}

	raw := strings.TrimSpace(doc.Find(`head meta[property="og:audio"]`).First().AttrOr("content", ""))
	audio, err := url.Parse(raw)
	if err != nil || audio.Scheme != "https" || audio.Hostname() == "" || audio.User != nil {
		return nil
	}
	media := mediaInfoFromURL(audio.String(), "", pageURL)
	if media == nil || !strings.HasPrefix(media.Type, "audio/") {
		return nil
	}
	return media
}

// FindMediaInHTMLBytes returns the first plausible audio/video URL embedded in
// an already-captured HTML document. Bookmarklet captures use this before the
// HTML-to-Markdown conversion drops native <audio>/<video> elements.
func FindMediaInHTMLBytes(body []byte, baseURL string) *MediaInfo {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err == nil {
		var found *MediaInfo
		doc.Find("audio[src], video[src], audio source[src], video source[src]").EachWithBreak(func(_ int, s *goquery.Selection) bool {
			raw, ok := s.Attr("src")
			if !ok {
				return true
			}
			found = mediaInfoFromURL(raw, s.AttrOr("type", ""), baseURL)
			return found == nil
		})
		if found != nil {
			return found
		}
	}
	return findMediaInBytes(body, baseURL)
}

// FindMediaInHTML fetches pageURL and returns the first plausible audio/video
// URL found in the response body. Returns nil if none found. Used as a
// fallback when the RSS layer didn't yield an <enclosure> for an article —
// e.g., BBC programme pages embed mediaselector mp3 URLs in JSON blobs that
// survive in the raw HTML.
func (f *ContentFetcher) FindMediaInHTML(ctx context.Context, pageURL string) *MediaInfo {
	req, err := http.NewRequestWithContext(ctx, "GET", pageURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

	resp, err := f.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20)) // 1 MB cap
	if err != nil {
		return nil
	}

	return findMediaInBytes(body, pageURL)
}
