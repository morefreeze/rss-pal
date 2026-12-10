package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	nethtml "golang.org/x/net/html"
)

func TestPackFrontendMetadataSync(t *testing.T) {
	data, err := os.ReadFile("../../../frontend/src/data/starterPacks.ts")
	if err != nil {
		t.Fatal(err)
	}
	// Read each pack independently: a URL moved to the wrong pack must fail too.
	blocks := regexp.MustCompile(`(?s)\{ id: '([^']+)', title: '([^']+)',(.*?)feeds: \[(.*?)\] \}`).FindAllStringSubmatch(string(data), -1)
	if len(blocks) != len(officialPacks) {
		t.Fatalf("frontend has %d packs, backend has %d", len(blocks), len(officialPacks))
	}
	for i, pack := range officialPacks {
		block := blocks[i]
		if block[1] != pack.Slug || block[2] != pack.Title {
			t.Fatalf("pack %d identity drift: %v", i, block[:3])
		}
		for field, value := range map[string]string{"tagline": pack.Tagline, "description": pack.Description} {
			if !strings.Contains(block[3], field+": '"+value+"'") {
				t.Errorf("%s %s drift", pack.Slug, field)
			}
		}
		feeds := regexp.MustCompile(`\{ title: '([^']+)', url: '([^']+)'`).FindAllStringSubmatch(block[4], -1)
		if len(feeds) != len(pack.Feeds) {
			t.Fatalf("%s feed count drift", pack.Slug)
		}
		for j, feed := range pack.Feeds {
			if feeds[j][1] != feed.Title || feeds[j][2] != feed.URL {
				t.Errorf("%s feed %d drift: %v", pack.Slug, j, feeds[j])
			}
		}
	}
}

const packTestShell = `<!doctype html><html><HEAD><meta charset="utf-8"><TITLE>Old title</TITLE><meta content='old > text' name='description'><meta property='og:title' content='old'><meta name='twitter:card' content='old'><link href='https://old.example' rel='canonical'><meta name="robots" content="index"><script type="module" src="/assets/app.js"></script></HEAD><body><div id="root"></div></body></html>`

func packHeadValues(t *testing.T, body string) map[string][]string {
	t.Helper()
	values := map[string][]string{}
	z := nethtml.NewTokenizer(strings.NewReader(body))
	for {
		kind := z.Next()
		if kind == nethtml.ErrorToken {
			break
		}
		token := z.Token()
		attrs := map[string]string{}
		for _, attr := range token.Attr {
			attrs[attr.Key] = attr.Val
		}
		if token.Data == "title" && kind == nethtml.StartTagToken {
			z.Next()
			values["title"] = append(values["title"], z.Token().Data)
		}
		if token.Data == "meta" {
			key := attrs["name"]
			if key == "" {
				key = attrs["property"]
			}
			values[key] = append(values[key], attrs["content"])
		}
		if token.Data == "link" && attrs["rel"] == "canonical" {
			values["canonical"] = append(values["canonical"], attrs["href"])
		}
	}
	return values
}

func TestPackHTMLMetadata(t *testing.T) {
	for _, slug := range []string{"", "chinese", "engineering", "product", "ai-deep", "science-ideas", "geek-life"} {
		t.Run(slug, func(t *testing.T) {
			body := injectPackMetadata(packTestShell, slug)
			values := packHeadValues(t, body)
			canonical, title := shareMainOrigin+"/packs", "精选订阅合集"
			if slug != "" {
				canonical += "/" + slug
				for _, pack := range officialPacks {
					if pack.Slug == slug {
						title = pack.Title
						for _, text := range append([]string{pack.Tagline, pack.Description}, pack.Feeds[0].Title, pack.Feeds[1].Title, pack.Feeds[2].Title) {
							if !strings.Contains(values["description"][0], text) {
								t.Errorf("missing %q", text)
							}
						}
					}
				}
			}
			for key, want := range map[string]string{"title": title + " — RSS Pal", "canonical": canonical, "og:type": "website", "og:site_name": "RSS Pal", "og:title": title, "og:url": canonical, "og:image": shareMainOrigin + "/app-icon-512.png", "twitter:card": "summary", "twitter:title": title} {
				if got := values[key]; len(got) != 1 || got[0] != want {
					t.Errorf("%s = %v, want %s", key, got, want)
				}
			}
			for _, key := range []string{"description", "og:description", "twitter:description"} {
				if len(values[key]) != 1 || values[key][0] != values["description"][0] {
					t.Errorf("duplicate or stale %s", key)
				}
			}
			if len(values["robots"]) != 0 || !strings.Contains(body, `<script type="module" src="/assets/app.js"></script>`) {
				t.Fatal("shell assets or robots metadata damaged")
			}
		})
	}
}

func TestPackUnknownNoindexAndEscaping(t *testing.T) {
	for _, slug := range []string{"unknown", `"><script>alert(1)</script>`, "a/b", "../share-page"} {
		body := injectPackMetadata(packTestShell, slug)
		values := packHeadValues(t, body)
		if len(values["robots"]) != 1 || values["robots"][0] != "noindex" || len(values["canonical"]) != 0 || strings.Contains(body, "alert(1)") {
			t.Fatalf("unsafe unknown slug response: %s", body)
		}
	}
	original := officialPacks[0]
	t.Cleanup(func() { officialPacks[0] = original })
	officialPacks[0].Title = `<script>"&'</script>`
	values := packHeadValues(t, injectPackMetadata(packTestShell, "chinese"))
	if values["og:title"][0] != officialPacks[0].Title || values["title"][0] != officialPacks[0].Title+" — RSS Pal" {
		t.Fatal("escaped text did not round-trip")
	}
}

func TestPackHTMLHandlerAndCachedShell(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests++; fmt.Fprint(w, packTestShell) }))
	defer server.Close()
	h := &PackHTMLHandler{shell: newShareHTMLShell(server.URL)}
	router := gin.New()
	router.GET("/internal/pack-page", h.GetHTML)
	router.GET("/internal/pack-page/:slug", h.GetHTML)
	for _, path := range []string{"", "/chinese", "/engineering", "/product", "/unknown"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/internal/pack-page"+path, nil))
		if w.Code != 200 || w.Header().Get("Content-Type") != "text/html; charset=utf-8" || w.Header().Get("Cache-Control") != "no-cache, must-revalidate" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("response: %d %v", w.Code, w.Header())
		}
	}
	if requests != 1 {
		t.Fatalf("shell fetched %d times", requests)
	}
	server.Close()
	h.shell.refreshAt = time.Now().Add(-time.Minute)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/internal/pack-page", nil))
	if w.Code != 200 {
		t.Fatal("cached shell lost during frontend outage")
	}
}

func TestPackHTMLShellFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer server.Close()
	router := gin.New()
	h := &PackHTMLHandler{shell: newShareHTMLShell(server.URL)}
	router.GET("/internal/pack-page", h.GetHTML)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/internal/pack-page", nil))
	if w.Code != 502 {
		t.Fatalf("got %d, want nginx fallback-triggering 502", w.Code)
	}
}
