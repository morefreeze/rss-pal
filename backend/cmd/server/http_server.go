package main

import (
	"net/http"
	"strings"
	"time"

	"github.com/bytedance/rss-pal/internal/config"
)

func newHTTPServer(cfg config.ServerConfig) *http.Server {
	return &http.Server{
		Addr:              ":" + cfg.Port,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
	}
}

// A Server WriteTimeout is an absolute deadline, not an inactivity timeout.
// Clear it on long-lived summary/media responses before Gin wraps the writer.
// These handlers retain their request cancellation and upstream timeouts;
// nginx supplies the downstream idle timeout for streaming connections.
// Backup downloads install a finite transfer deadline in DownloadBackup after
// authentication, rather than receiving an unauthenticated path exemption.
func preserveStreaming(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		media := (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
			(path == "/api/proxy/media" || strings.HasPrefix(path, "/api/media/youtube/"))
		summary := r.Method == http.MethodPost && strings.HasPrefix(path, "/api/articles/") && strings.HasSuffix(path, "/summary")
		if media || summary {
			if err := http.NewResponseController(w).SetWriteDeadline(time.Time{}); err != nil {
				http.Error(w, "stream unavailable", http.StatusInternalServerError)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
