package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/api"
	"github.com/bytedance/rss-pal/internal/backup"
	"github.com/bytedance/rss-pal/internal/config"
	"github.com/gin-gonic/gin"
)

// Cancel a real HTTP request after pg_dump or the remote hook has started,
// then allow it to finish. The accepted backup must survive both disconnects.
func TestManualBackupSurvivesClientDisconnect(t *testing.T) {
	for _, phase := range []string{"dump", "sync"} {
		t.Run(phase, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("TEST_BACKUP_CONTROL", dir)
			wait := `touch "$TEST_BACKUP_CONTROL/ready"
while [ ! -f "$TEST_BACKUP_CONTROL/release" ]; do sleep 0.01; done
`
			dump := "#!/bin/sh\nset -eu\n"
			if phase == "dump" {
				dump += wait
			}
			dump += "printf PGDMP-test\n"
			if err := os.WriteFile(filepath.Join(dir, "pg_dump"), []byte(dump), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			cfg := &config.Config{JWT: config.JWTConfig{Secret: httpTestJWTSecret}, Backup: config.BackupConfig{
				Dir: filepath.Join(dir, "backups"), DumpTimeout: 5 * time.Second, RemoteSyncTimeout: 5 * time.Second,
				RemoteSyncCmd: `test -f "$BACKUP_FILE" && cp "$BACKUP_FILE" "$TEST_BACKUP_CONTROL/uploaded"`,
			}}
			if phase == "sync" {
				cfg.Backup.RemoteSyncCmd = wait + cfg.Backup.RemoteSyncCmd
			}
			router := gin.New()
			h := api.NewAdminHandler(nil, backup.NewRunner(cfg.Database, cfg.Backup), cfg)
			router.POST("/backup", api.NewAuthHandler(cfg, nil, nil).AuthMiddleware(), h.CreateBackupNow)
			handlerDone := make(chan struct{})
			requestCanceled := make(chan struct{})
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				go func() { <-r.Context().Done(); close(requestCanceled) }()
				defer close(handlerDone)
				router.ServeHTTP(w, r)
			}))
			defer s.Close()
			// Always release the stub before closing the server, even on failure.
			defer os.WriteFile(filepath.Join(dir, "release"), nil, 0o600)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL+"/backup", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+signTestJWT(t, httpTestJWTSecret, 1, true))
			clientDone := make(chan error, 1)
			go func() {
				response, err := s.Client().Do(req)
				if response != nil {
					response.Body.Close()
				}
				clientDone <- err
			}()
			waitBackupFile(t, filepath.Join(dir, "ready"))
			cancel()
			if err := <-clientDone; err == nil {
				t.Fatal("request was not canceled")
			}
			select {
			case <-requestCanceled:
			case <-time.After(3 * time.Second):
				t.Fatal("server did not observe disconnect")
			}
			if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			select {
			case <-handlerDone:
			case <-time.After(6 * time.Second):
				t.Fatal("manual backup did not finish")
			}
			data, err := os.ReadFile(filepath.Join(dir, "uploaded"))
			if err != nil || string(data) != "PGDMP-test" {
				t.Fatalf("disconnect interrupted dump/sync: %v", err)
			}
			files, err := backup.List(cfg.Backup.Dir)
			if err != nil || len(files) != 1 {
				t.Fatalf("local dump missing: %v %v", files, err)
			}
		})
	}
}

func waitBackupFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
}
