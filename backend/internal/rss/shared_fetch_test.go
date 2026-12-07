package rss

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSharedURLKey(t *testing.T) {
	for _, raw := range []string{"HTTPS://Example.COM:443/rss#fragment", "https://example.com/rss"} {
		if got := SharedURLKey(raw); got != "https://example.com/rss" {
			t.Fatalf("%s: %s", raw, got)
		}
	}
	for _, raw := range []string{"https://user:secret@example.com/rss", "https://example.com/rss?token=private", "https://example.com/rss?", "file:///rss", "rsspal://clips"} {
		if SharedURLKey(raw) != "" {
			t.Fatalf("unsafe %s", raw)
		}
	}
	if SharedURLKey("https://example.com/RSS") == SharedURLKey("https://example.com/rss") {
		t.Fatal("case-sensitive path collapsed")
	}
}

func TestSharedFetchCoalescesAndClones(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "" {
			t.Error("subscriber validators leaked")
		}
		fmt.Fprint(w, `<rss version="2.0"><channel><title>public</title><item><title>original</title><link>https://example.com/post</link></item></channel></rss>`)
	}))
	defer server.Close()
	f := NewFetcher("")
	f.directFeedClient = nil
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := f.FetchShared(context.Background(), server.URL+"#fragment", "old", "old")
			if err != nil {
				t.Error(err)
				return
			}
			if r.Feed.Items[0].Title != "original" {
				t.Error("shared mutable item")
			}
			r.Feed.Items[0].Title = "mutated"
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("requests %d", calls.Load())
	}
	if _, err := f.Fetch(context.Background(), server.URL, "", ""); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatal("manual fetch was cached")
	}
	f.shared.mu.Lock()
	f.shared.entries[SharedURLKey(server.URL)].expires = time.Now().Add(-time.Second)
	f.shared.mu.Unlock()
	if _, err := f.FetchShared(context.Background(), server.URL, "", ""); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatal("expired cache was reused")
	}
}

func TestSharedFetchWaiterCancellationAndFailureRetry(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	f := NewFetcher("")
	f.directFeedClient = nil
	done := make(chan struct{})
	go func() { defer close(done); _, _ = f.FetchShared(context.Background(), server.URL, "", "") }()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.FetchShared(ctx, server.URL, "", ""); err != context.Canceled {
		t.Fatalf("cancellation: %v", err)
	}
	close(release)
	<-done
	if _, err := f.FetchShared(context.Background(), server.URL, "", ""); err == nil {
		t.Fatal("expected upstream failure")
	}
	if calls.Load() != 2 {
		t.Fatal("failure was cached")
	}
}
