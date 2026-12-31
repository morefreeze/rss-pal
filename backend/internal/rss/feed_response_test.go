package rss

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPublisherFeedResponses(t *testing.T) {
	const atom = `<feed xmlns="http://www.w3.org/2005/Atom"><title>Business Insider</title><link rel="next" href="https://feeds.businessinsider.com, feeds.businessinsider.com/pull/bi/all?after=20&amp;limit=20"/><entry><title>Story</title><id>story</id><link href="https://www.businessinsider.com/story"/></entry></feed>`
	for _, tc := range []struct {
		name, contentType, body string
		status                  int
		challenge               bool
	}{
		{"The Register", "text/html", `<!DOCTYPE html><html><head><title>Are we human?</title><script src="/_labrador/pow/slow.js"></script></head></html>`, 200, true},
		{"Farnam Street", "text/html", `<html><head><title>Just a moment...</title></head></html>`, 403, true},
		{"SaaStr", "text/html", `<!DOCTYPE html><title>Checking your browser...</title><script src="/__challenge/probes.js"></script>`, 403, true},
		{"Generic 403", "text/html", `<html><title>Access Denied</title></html>`, 403, false},
		{"Gcores WAF", "text/html", `<!doctype html><meta name="aliyun_waf_aa"><meta name="aliyun_waf_bb">`, 200, true},
		{"Business Insider", "application/atom+xml", atom, 200, false},
		{"Gcores", "text/html", `<rss version="2.0"><channel><title>机核</title><item><title>Story</title><link>https://www.gcores.com/story</link></item></channel></rss>`, 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if !strings.Contains(r.Header.Get("Accept"), "application/atom+xml") {
					t.Error("missing feed content negotiation")
				}
				resp := httptest.NewRecorder()
				resp.Header().Set("Content-Type", tc.contentType)
				if tc.name == "Farnam Street" {
					resp.Header().Set("cf-mitigated", "challenge")
				}
				resp.WriteHeader(tc.status)
				io.WriteString(resp, tc.body)
				return resp.Result(), nil
			})
			client := &http.Client{Transport: rt}
			f := newPublicFetcherWithClients("", client, client)
			check := func(err error) {
				t.Helper()
				if tc.challenge {
					if err == nil || !strings.Contains(err.Error(), "human verification") {
						t.Fatalf("expected explicit challenge failure, got %v", err)
					}
					return
				}
				if tc.status != 200 {
					if err == nil || !strings.Contains(err.Error(), "403") {
						t.Fatalf("expected status denial, got %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			got, err := f.Fetch(context.Background(), "https://publisher.example/rss", "", "")
			check(err)
			if err == nil && (len(got.Feed.Items) != 1 || !strings.HasSuffix(got.Feed.Items[0].Link, "/story")) {
				t.Fatalf("wrong feed: %+v", got.Feed)
			}
			prev, err := f.Preview(context.Background(), "https://publisher.example/rss")
			check(err)
			if err == nil && (prev.FeedType != "rss" || len(prev.Items) != 1) {
				t.Fatalf("wrong preview: %+v", prev)
			}
		})
	}
}

func TestFeedChallengeStopsAlternateTransport(t *testing.T) {
	blocked := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader(`<!doctype html><script src="/__challenge/probes.js"></script>`))}, nil
	})}
	fallback := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("must not retry a publisher challenge on a different transport")
		return nil, nil
	})}
	f := newPublicFetcherWithClients("", fallback, fallback)
	f.directFeedClient = blocked
	if _, err := f.Fetch(t.Context(), "https://publisher.example/feed", "", ""); !errors.Is(err, ErrFeedHumanVerification) {
		t.Fatalf("challenge not preserved: %v", err)
	}
}

// Run only on demand from the runtime's network, never in the ordinary suite.
// Fetch performs no app database writes or quota mutations.
func TestLivePublisherFeedSmoke(t *testing.T) {
	if os.Getenv("RSSPAL_LIVE_FEED_SMOKE") != "1" {
		t.Skip("live publisher smoke is opt-in")
	}
	fetcher := NewPublicFetcher(os.Getenv("RSSHUB_BASE_URL"))
	for _, target := range []string{
		"https://www.theregister.com/headlines.atom", "https://fs.blog/feed/", "https://www.saastr.com/feed/",
		"https://www.businessinsider.com/rss", "https://www.gcores.com/rss",
	} {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
			defer cancel()
			result, err := fetcher.Fetch(ctx, target, "", "")
			if err != nil {
				t.Fatal(err)
			}
			if result == nil || result.Feed == nil || len(result.Feed.Items) == 0 {
				t.Fatal("publisher returned no usable feed articles")
			}
			t.Logf("%s: %d articles", result.Feed.Title, len(result.Feed.Items))
		})
	}
}

func TestFeedFetchPreservesTransportError(t *testing.T) {
	f := &Fetcher{client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) { return nil, errors.New("connection reset") })}}
	_, err := f.Fetch(context.Background(), "https://publisher.example/rss", "", "")
	if err == nil || !strings.Contains(err.Error(), "connection reset") {
		t.Fatalf("transport error lost: %v", err)
	}
}
