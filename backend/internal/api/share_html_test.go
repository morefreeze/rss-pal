package api_test

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/api"
	"github.com/bytedance/rss-pal/internal/sharetoken"
	"github.com/gin-gonic/gin"
	nethtml "golang.org/x/net/html"
)

const shareHTMLShell = `<!doctype html><html><head><meta charset="UTF-8"><title>RSS Pal</title><script type="module" src="/assets/app.js"></script></head><body><div id="root"></div></body></html>`

func assertShareHTMLHeaders(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	for name, value := range map[string]string{"Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff"} {
		if w.Header().Get(name) != value {
			t.Errorf("%s = %q, want %q", name, w.Header().Get(name), value)
		}
	}
}

func htmlTestServer(t *testing.T, shell string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, shell) }))
	t.Cleanup(server.Close)
	return server
}

func headValues(t *testing.T, body string) map[string][]string {
	t.Helper()
	values := map[string][]string{}
	document, err := nethtml.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var visit func(*nethtml.Node)
	visit = func(n *nethtml.Node) {
		if n.Type == nethtml.ElementNode {
			attrs := map[string]string{}
			for _, a := range n.Attr {
				attrs[a.Key] = a.Val
			}
			switch n.Data {
			case "title":
				if n.FirstChild != nil {
					values["title"] = append(values["title"], n.FirstChild.Data)
				}
			case "meta":
				key := attrs["name"]
				if key == "" {
					key = attrs["property"]
				}
				values[key] = append(values[key], attrs["content"])
			case "link":
				if attrs["rel"] == "canonical" {
					values["canonical"] = append(values["canonical"], attrs["href"])
				}
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(document)
	return values
}

func TestShareHTMLActiveMetadata(t *testing.T) {
	current, err := os.ReadFile("../../../frontend/index.html")
	if err != nil {
		t.Fatal(err)
	}
	future := strings.Replace(shareHTMLShell, "</head>", `<META content='old > title' PROPERTY='og:title'><meta name="description" content="old"><meta property="og:description" content="old"><meta property="og:image" content="old"><meta name="twitter:card" content="old"><meta name="twitter:title" content="old"><meta name="twitter:description" content="old"><meta name="twitter:image" content="old"><link href="https://old.example/" rel="canonical"></head>`, 1)
	for name, shell := range map[string]string{"current": string(current), "future": future} {
		t.Run(name, func(t *testing.T) {
			server := htmlTestServer(t, shell)
			f := newShareAPIFixtureWithOptions(t, api.ShareHandlerOptions{HTMLShellURL: server.URL})
			title := `中文 "title" & </title><script>alert(1)</script>`
			summary := `**中文要点** [阅读](https://safe.example) & "quoted" <img src=x onerror=alert(1)> ![private](/api/articles/123/images/0.png)`
			_, err := f.privDB.Exec(`UPDATE articles SET title=$1, summary_brief=$2, content=$3, media_url=$4 WHERE id=$5`, title, summary, "![private](/api/articles/123/images/0.png)\nPublic content", "https://private.example/private-media", f.article)
			if err != nil {
				t.Fatal(err)
			}
			share := f.createShare(t, f.userA, `{"expires_at":null}`)
			for _, entry := range []struct{ path, canonical string }{
				{"/internal/share-page/long/" + f.longToken(share), "https://rss.morefreeze.top/share/" + f.longToken(share)},
				{"/internal/share-page/short/" + f.shortCode(t, share), "https://r.morefreeze.top/" + f.shortCode(t, share)},
			} {
				w := f.publicRequest(http.MethodGet, entry.path)
				if w.Code != 200 {
					t.Fatalf("status = %d: %s", w.Code, w.Body.String())
				}
				assertShareHTMLHeaders(t, w)
				body := w.Body.String()
				if !strings.Contains(body, html.EscapeString(title)) {
					t.Error("title not HTML escaped")
				}
				for _, forbidden := range []string{"<script>alert(1)", "<img src=x", "onerror=", "feed_url", "owner_id", "created_by", "editor-note-secret", "feed-secret", "/api/articles/", "private-media", "old > title"} {
					if strings.Contains(body, forbidden) {
						t.Errorf("HTML leaked %q", forbidden)
					}
				}
				values := headValues(t, body)
				expected := map[string]string{"title": title + " - RSS Pal", "canonical": entry.canonical, "og:type": "article", "og:site_name": "RSS Pal", "og:title": title, "og:url": entry.canonical, "og:image": "https://rss.morefreeze.top/app-icon-512.png", "twitter:card": "summary", "twitter:title": title, "twitter:image": "https://rss.morefreeze.top/app-icon-512.png"}
				for _, key := range []string{"description", "og:description", "twitter:description"} {
					expected[key] = `中文要点 阅读 & "quoted"`
				}
				for key, want := range expected {
					if got := values[key]; len(got) != 1 || got[0] != want {
						t.Errorf("%s = %q, want single %q", key, got, want)
					}
				}
				if body[strings.Index(body, "<body>"):] != shell[strings.Index(shell, "<body>"):] {
					t.Error("changed SPA body")
				}
			}
		})
	}
}

func TestShareHTMLUnavailableUsesUnmodifiedShell(t *testing.T) {
	server := htmlTestServer(t, shareHTMLShell)
	f := newShareAPIFixtureWithOptions(t, api.ShareHandlerOptions{HTMLShellURL: server.URL})
	expired := f.createShare(t, f.userA, `{"expires_at":"2026-09-08T12:01:00Z"}`)
	revoked := f.createShare(t, f.userA, `{"expires_at":null}`)
	if _, err := f.privDB.Exec(`UPDATE article_shares SET revoked_at=$1 WHERE public_id=$2`, f.now, revoked.ID); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(2 * time.Minute)
	paths := []string{
		"/internal/share-page/long/invalid", "/internal/share-page/long/" + f.signer.Sign(strings.Repeat("a", 32)),
		"/internal/share-page/short/invalid", "/internal/share-page/short/Aa0000000000",
		"/internal/share-page/long/" + f.longToken(expired), "/internal/share-page/short/" + f.shortCode(t, expired),
		"/internal/share-page/long/" + f.longToken(revoked), "/internal/share-page/short/" + f.shortCode(t, revoked),
	}
	for _, path := range paths {
		w := f.publicRequest(http.MethodGet, path)
		if w.Code != 200 || w.Body.String() != shareHTMLShell {
			t.Errorf("%s: status=%d body=%s", path, w.Code, w.Body.String())
		}
		assertShareHTMLHeaders(t, w)
	}
	active := f.createShare(t, f.userA, `{"expires_at":null}`)
	// A cached shell must not cache active article metadata after revocation.
	_ = f.publicRequest(http.MethodGet, "/internal/share-page/short/"+f.shortCode(t, active))
	if _, err := f.privDB.Exec(`UPDATE article_shares SET revoked_at=$1 WHERE public_id=$2`, f.now, active.ID); err != nil {
		t.Fatal(err)
	}
	w := f.publicRequest(http.MethodGet, "/internal/share-page/short/"+f.shortCode(t, active))
	if w.Body.String() != shareHTMLShell {
		t.Error("cached revoked share metadata")
	}
	if err := f.appDB.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/internal/share-page/long/" + f.longToken(active), "/internal/share-page/short/" + f.shortCode(t, active)} {
		w := f.publicRequest(http.MethodGet, path)
		if w.Code != 200 || w.Body.String() != shareHTMLShell {
			t.Error("DB failure must retain default 200 shell")
		}
		assertShareHTMLHeaders(t, w)
	}
}

// Shell behavior needs no database: malformed tokens fail before repository access.
func shellOnlyRouter(t *testing.T, shellURL string, now func() time.Time) *gin.Engine {
	t.Helper()
	signer, err := sharetoken.NewSigner("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	h := api.NewShareHandler(nil, nil, signer, nil, &api.ShareHandlerOptions{HTMLShellURL: shellURL, Now: now})
	router := gin.New()
	router.GET("/invalid", func(c *gin.Context) { c.Params = gin.Params{{Key: "token", Value: "invalid"}}; h.GetLongHTML(c) })
	return router
}

func shellRequest(router *gin.Engine) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/invalid", nil))
	return w
}

func TestShareHTMLShellCache(t *testing.T) {
	var calls atomic.Int32
	var failing atomic.Bool
	var updated atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if failing.Load() {
			w.WriteHeader(503)
			return
		}
		if updated.Load() {
			fmt.Fprint(w, strings.Replace(shareHTMLShell, "app.js", "new-build.js", 1))
			return
		}
		fmt.Fprint(w, shareHTMLShell)
	}))
	defer server.Close()
	now := shareAPINow
	router := shellOnlyRouter(t, server.URL, func() time.Time { return now })
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := shellRequest(router)
			if w.Code != 200 || w.Body.String() != shareHTMLShell {
				t.Error("concurrent shell request failed")
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Errorf("cache miss stampede: %d requests", calls.Load())
	}
	now = now.Add(61 * time.Second)
	failing.Store(true)
	w := shellRequest(router)
	if calls.Load() != 2 || w.Code != 200 || w.Body.String() != shareHTMLShell {
		t.Error("expired cache should refresh, retaining old shell on error")
	}
	now = now.Add(61 * time.Second)
	failing.Store(false)
	updated.Store(true)
	w = shellRequest(router)
	if !strings.Contains(w.Body.String(), "new-build.js") {
		t.Error("expired shell did not pick up a new build")
	}
	if calls.Load() != 3 {
		t.Error("cache did not retry after expiry")
	}
}

func TestShareHTMLShellURLConfiguration(t *testing.T) {
	server := htmlTestServer(t, shareHTMLShell)
	t.Setenv("SHARE_HTML_SHELL_URL", server.URL)
	w := shellRequest(shellOnlyRouter(t, "", time.Now))
	if w.Code != 200 || w.Body.String() != shareHTMLShell {
		t.Error("configured environment shell URL was not used")
	}
	override := strings.Replace(shareHTMLShell, "RSS Pal</title>", "Override</title>", 1)
	overrideServer := htmlTestServer(t, override)
	w = shellRequest(shellOnlyRouter(t, overrideServer.URL, time.Now))
	if w.Code != 200 || w.Body.String() != override {
		t.Error("options must override the environment")
	}
}

func TestShareHTMLShellFailure(t *testing.T) {
	for _, kind := range []string{"status", "redirect", "invalid", "oversize", "timeout"} {
		t.Run(kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch kind {
				case "status":
					w.WriteHeader(503)
				case "redirect":
					if r.URL.Path == "/redirect-target" {
						t.Error("shell fetch followed a redirect")
					}
					http.Redirect(w, r, "/redirect-target", 302)
				case "invalid":
					fmt.Fprint(w, "not an HTML shell")
				case "oversize":
					fmt.Fprint(w, strings.Repeat("x", 1<<20)+shareHTMLShell)
				case "timeout":
					<-r.Context().Done()
				}
			}))
			defer server.Close()
			router := shellOnlyRouter(t, server.URL, time.Now)
			start := time.Now()
			w := shellRequest(router)
			if w.Code != 502 {
				t.Errorf("status=%d, want 502", w.Code)
			}
			if time.Since(start) > 3*time.Second {
				t.Error("shell timeout exceeds bounded deadline")
			}
			assertShareHTMLHeaders(t, w)
		})
	}
}

func TestShareHTMLExcerptFallbackAndTruncation(t *testing.T) {
	server := htmlTestServer(t, shareHTMLShell)
	f := newShareAPIFixtureWithOptions(t, api.ShareHandlerOptions{HTMLShellURL: server.URL})
	for _, tc := range []struct{ name, summary, content, want string }{
		{"content", "", "# 正文\n\n**内容** [链接](https://example.com) ![private](/api/articles/123/images/0.png)", "正文 内容 链接"},
		{"default", "", "![private](/api/articles/123/images/0.png)", "RSS Pal 分享文章"},
		{"unicode", strings.Repeat("中文", 100), "body", strings.Repeat("中文", 69) + "中…"},
		{"encoded XSS", `&lt;script&gt;alert("x")&lt;/script&gt;`, "body", `<script>alert("x")</script>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.privDB.Exec(`UPDATE articles SET summary_brief=$1, content=$2 WHERE id=$3`, tc.summary, tc.content, f.article); err != nil {
				t.Fatal(err)
			}
			share := f.createShare(t, f.userA, `{"expires_at":null}`)
			w := f.publicRequest(http.MethodGet, "/internal/share-page/short/"+f.shortCode(t, share))
			values := headValues(t, w.Body.String())
			if got := values["description"]; len(got) != 1 || got[0] != tc.want {
				t.Errorf("excerpt=%q want=%q", got, tc.want)
			}
			if strings.Contains(w.Body.String(), `<script>alert("x")`) {
				t.Error("unescaped summary")
			}
		})
	}
}
