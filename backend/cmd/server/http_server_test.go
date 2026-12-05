package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/config"
)

func TestStreamingSurvivesServerWriteDeadline(t *testing.T) {
	cfg := config.Load().Server
	server := newHTTPServer(cfg)
	if server.ReadTimeout != cfg.ReadTimeout || server.ReadHeaderTimeout != cfg.ReadHeaderTimeout || server.WriteTimeout != cfg.WriteTimeout || server.IdleTimeout != cfg.IdleTimeout {
		t.Fatal("timeouts not wired")
	}
	for _, tc := range []struct {
		method, path string
		streams      bool
	}{
		{"POST", "/api/articles/1/summary?stream=1", true},
		{"GET", "/api/proxy/media", true},
		{"GET", "/api/media/youtube/ticket/audio", true},
		{"GET", "/api/articles", false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			s := httptest.NewUnstartedServer(preserveStreaming(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				time.Sleep(40 * time.Millisecond)
				_, _ = io.WriteString(w, "alive")
			})))
			s.Config.WriteTimeout = 10 * time.Millisecond
			s.Start()
			defer s.Close()
			req, _ := http.NewRequest(tc.method, s.URL+tc.path, nil)
			resp, err := s.Client().Do(req)
			if err != nil {
				if tc.streams {
					t.Fatal(err)
				}
				return
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if tc.streams && (err != nil || string(body) != "alive") {
				t.Fatalf("stream interrupted: %q %v", body, err)
			}
			if !tc.streams && err == nil && string(body) == "alive" {
				t.Fatal("ordinary response bypassed deadline")
			}
		})
	}
}
