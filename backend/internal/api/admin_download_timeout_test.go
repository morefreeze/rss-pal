package api_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/api"
	"github.com/bytedance/rss-pal/internal/config"
	"github.com/gin-gonic/gin"
)

// Throttle actual socket writes, so both ServeContent and dynamic tar/gzip
// output take longer than the ordinary server deadline without minute-long tests.
type slowBackupWriter struct {
	http.ResponseWriter
	deadlines *atomic.Int64
}

func (w *slowBackupWriter) SetWriteDeadline(deadline time.Time) error {
	w.deadlines.Add(1)
	return http.NewResponseController(w.ResponseWriter).SetWriteDeadline(deadline)
}

func (w *slowBackupWriter) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		time.Sleep(10 * time.Millisecond)
		n, err := w.ResponseWriter.Write(p[:min(len(p), 8192)])
		total += n
		p = p[n:]
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func newBackupDownloadServer(t *testing.T, dir string, timeout time.Duration) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	cfg := &config.Config{JWT: config.JWTConfig{Secret: httpTestJWTSecret}, Backup: config.BackupConfig{Dir: dir, DownloadTimeout: timeout}}
	r := gin.New()
	r.Use(api.ResponseCompression())
	h := api.NewAdminHandler(nil, nil, cfg)
	r.GET("/api/admin/backups/download/:name", api.NewAuthHandler(cfg, nil, nil).AuthMiddleware(), h.DownloadBackup)
	deadlines := &atomic.Int64{}
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.ServeHTTP(&slowBackupWriter{ResponseWriter: w, deadlines: deadlines}, req)
	}))
	s.Config.WriteTimeout = 40 * time.Millisecond
	s.Start()
	t.Cleanup(s.Close)
	return s, deadlines
}

func backupDownloadRequest(t *testing.T, s *httptest.Server, name, token string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, s.URL+"/api/admin/backups/download/"+name, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept-Encoding", "gzip")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := s.Client()
	client.Timeout = 15 * time.Second
	return client.Do(req)
}

func TestBackupDownloadsSurviveOrdinaryWriteTimeout(t *testing.T) {
	payload := make([]byte, 256<<10)
	_, _ = rand.New(rand.NewSource(1)).Read(payload)
	for _, kind := range []string{"dump", "archive", "legacy-json", "legacy-pair"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			name := "snapshot.json"
			if kind == "dump" {
				name = "snapshot.dump"
			}
			if kind == "archive" {
				name = "snapshot.tar.gz"
			}
			if err := os.WriteFile(filepath.Join(dir, name), payload, 0600); err != nil {
				t.Fatal(err)
			}
			if kind == "legacy-pair" {
				if err := os.WriteFile(filepath.Join(dir, "snapshot.saved.json.gz"), payload, 0600); err != nil {
					t.Fatal(err)
				}
			}
			s, deadlines := newBackupDownloadServer(t, dir, 10*time.Second)
			start := time.Now()
			resp, err := backupDownloadRequest(t, s, name, signTestJWT(t, httpTestJWTSecret, 1, true))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "" || deadlines.Load() != 1 {
				t.Fatalf("status=%d encoding=%q deadlines=%d", resp.StatusCode, resp.Header.Get("Content-Encoding"), deadlines.Load())
			}
			if time.Since(start) <= s.Config.WriteTimeout {
				t.Fatal("download did not cross ordinary timeout")
			}
			if kind != "legacy-pair" {
				if !bytes.Equal(body, payload) {
					t.Fatal("download truncated")
				}
				return
			}
			gz, err := gzip.NewReader(bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			defer gz.Close()
			tarBytes, err := io.ReadAll(gz)
			if err != nil {
				t.Fatalf("gzip trailer/content truncated: %v", err)
			}
			tr := tar.NewReader(bytes.NewReader(tarBytes))
			for _, name := range []string{"snapshot.json", "snapshot.saved.json.gz"} {
				hdr, err := tr.Next()
				if err != nil || hdr.Name != name {
					t.Fatalf("entry %s: %v %v", name, hdr, err)
				}
				got, err := io.ReadAll(tr)
				if err != nil || !bytes.Equal(got, payload) {
					t.Fatalf("entry truncated: %v", err)
				}
			}
			if _, err := tr.Next(); err != io.EOF {
				t.Fatalf("invalid tar ending: %v", err)
			}
		})
	}
}

func TestBackupDownloadDeadlineRequiresAdmin(t *testing.T) {
	for _, authenticated := range []bool{false, true} {
		t.Run(map[bool]string{false: "unauthenticated", true: "non-admin"}[authenticated], func(t *testing.T) {
			s, deadlines := newBackupDownloadServer(t, t.TempDir(), time.Second)
			token := ""
			want := http.StatusUnauthorized
			if authenticated {
				token = signTestJWT(t, httpTestJWTSecret, 1, false)
				want = http.StatusForbidden
			}
			resp, err := backupDownloadRequest(t, s, "missing.json", token)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != want || deadlines.Load() != 0 {
				t.Fatalf("unauthorized deadline override: status=%d calls=%d", resp.StatusCode, deadlines.Load())
			}
		})
	}
}

func TestBackupDownloadTransferDeadlineRemainsBounded(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "snapshot.json"), bytes.Repeat([]byte("x"), 256<<10), 0600); err != nil {
		t.Fatal(err)
	}
	s, deadlines := newBackupDownloadServer(t, dir, 20*time.Millisecond)
	resp, err := backupDownloadRequest(t, s, "snapshot.json", signTestJWT(t, httpTestJWTSecret, 1, true))
	if err == nil {
		defer resp.Body.Close()
		if _, err := io.ReadAll(resp.Body); err == nil {
			t.Fatal("transfer ignored its dedicated deadline")
		}
	}
	if deadlines.Load() != 1 {
		t.Fatal("transfer deadline not installed")
	}
}
