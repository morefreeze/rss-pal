package rss

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestContentFetcherCooldownFallsBackQuietly(t *testing.T) {
	for _, race := range []bool{false, true} {
		name := "open after 429"
		if race {
			name = "opens after availability check"
		}
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			old := log.Writer()
			log.SetOutput(&logs)
			defer log.SetOutput(old)
			var readerCalls, jinaCalls int
			var reader *zaiReader
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Host {
				case "source.invalid":
					if race && reader.isAvailable() {
						epoch, _ := reader.cooldown.acquire()
						reader.cooldown.finish(epoch, false, &zaiReaderFailure{class: "rate_limit", stage: "test"})
					}
					return contentBudgetResponse(403, ""), nil
				case "reader.invalid":
					readerCalls++
					return contentBudgetResponse(429, "secret-response"), nil
				case "jina.invalid":
					jinaCalls++
					return contentBudgetResponse(200, "Complete Jina fallback article"), nil
				}
				return nil, errors.New("unexpected host")
			})}
			reader = newZAIReader("key", "https://reader.invalid", client)
			f := &ContentFetcher{client: client, reader: reader, jinaBaseURL: "https://jina.invalid/"}
			for range 2 {
				result, err := f.FetchContent(context.Background(), "https://source.invalid/article")
				if err != nil || result != "Complete Jina fallback article" {
					t.Fatalf("fallback=%q err=%v", result, err)
				}
			}
			want := 1
			if race {
				want = 0
			}
			if readerCalls != want || jinaCalls != 2 {
				t.Fatalf("calls reader=%d jina=%d", readerCalls, jinaCalls)
			}
			if strings.Count(logs.String(), "Z.ai Reader fallback failed") != want {
				t.Fatalf("unexpected fallback logs: %s", logs.String())
			}
			if strings.Contains(logs.String(), "secret-response") {
				t.Fatal("response leaked")
			}
		})
	}
}

func TestContentFetcherHalfOpenConcurrentFallback(t *testing.T) {
	var readerCalls, jinaCalls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "source.invalid":
			return contentBudgetResponse(403, ""), nil
		case "jina.invalid":
			jinaCalls.Add(1)
			return contentBudgetResponse(200, "Jina article"), nil
		case "reader.invalid":
			if readerCalls.Add(1) == 1 {
				close(entered)
				<-release
			}
			return contentBudgetResponse(429, ""), nil
		}
		return nil, errors.New("unexpected host")
	})}
	reader := newZAIReader("key", "https://reader.invalid", client)
	reader.cooldown.cooldownUntil = time.Now().Add(-time.Second)
	reader.cooldown.streak = 1
	f := &ContentFetcher{client: client, reader: reader, jinaBaseURL: "https://jina.invalid/"}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = f.FetchContent(context.Background(), "https://source.invalid/article")
	}()
	<-entered
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := f.FetchContent(context.Background(), "https://source.invalid/article")
			if err != nil || got != "Jina article" {
				t.Errorf("fallback=%q err=%v", got, err)
			}
		}()
	}
	wg.Wait()
	if readerCalls.Load() != 1 || jinaCalls.Load() != 20 {
		t.Fatalf("calls reader=%d jina=%d", readerCalls.Load(), jinaCalls.Load())
	}
	close(release)
	<-done
	if reader.cooldown.streak != 2 || reader.isAvailable() {
		t.Fatal("failed probe did not extend cooldown")
	}
}
