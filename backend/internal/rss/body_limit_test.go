package rss

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestFetchResponseLimit(t *testing.T) {
	for _, encoding := range []string{"length", "chunked", "gzip"} {
		t.Run(encoding, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var out io.Writer = w
				switch encoding {
				case "length":
					w.Header().Set("Content-Length", strconv.Itoa(maxFetchBodyBytes+1))
				case "chunked":
					w.(http.Flusher).Flush()
				case "gzip":
					w.Header().Set("Content-Encoding", "gzip")
					gz := gzip.NewWriter(w)
					defer gz.Close()
					out = gz
				}
				_, _ = io.Copy(out, strings.NewReader(strings.Repeat("x", maxFetchBodyBytes+1)))
			}))
			defer srv.Close()
			fetcher := NewFetcher("")
			fetcher.client = srv.Client()
			fetcher.directFeedClient = nil
			checks := map[string]func() error{
				"rss":       func() error { _, err := fetcher.Fetch(context.Background(), srv.URL, "", ""); return err },
				"html-feed": func() error { _, err := fetcher.FetchHTML(context.Background(), srv.URL); return err },
				"preview":   func() error { _, err := fetcher.Preview(context.Background(), srv.URL); return err },
				"article": func() error {
					_, _, err := fetchArticleDocumentWithClient(context.Background(), srv.URL, srv.Client())
					return err
				},
			}
			for name, check := range checks {
				t.Run(name, func(t *testing.T) {
					if err := check(); !errors.Is(err, ErrResponseTooLarge) {
						t.Fatalf("got %v", err)
					}
				})
			}
		})
	}
}

func TestFetchBodyAllowsExactLimit(t *testing.T) {
	for _, n := range []int{0, maxFetchBodyBytes} {
		body, err := readFetchBody(&http.Response{ContentLength: -1, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", n)))})
		if err != nil || len(body) != n {
			t.Fatalf("size %d: len=%d err=%v", n, len(body), err)
		}
	}
}
