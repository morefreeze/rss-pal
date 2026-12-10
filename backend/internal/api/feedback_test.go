package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/gin-gonic/gin"
)

type feedbackBudget struct {
	keys    []string
	limits  []int
	windows []time.Duration
	reject  bool
	err     error
}

func (b *feedbackBudget) Allow(_ context.Context, key string, limit int, window time.Duration) (bool, time.Duration, error) {
	b.keys = append(b.keys, key)
	b.limits = append(b.limits, limit)
	b.windows = append(b.windows, window)
	return !b.reject, 30 * time.Second, b.err
}

type feedbackVerifier struct {
	err    error
	action string
	called bool
}

func (v *feedbackVerifier) Verify(context.Context, string, string) error {
	v.called = true
	return v.err
}
func (v *feedbackVerifier) VerifyAction(_ context.Context, _, _, action string) error {
	v.called = true
	v.action = action
	return v.err
}

type unreadableFeedbackBody struct{ t *testing.T }

func (b unreadableFeedbackBody) Read([]byte) (int, error) {
	b.t.Error("read body before guard/captcha")
	return 0, io.EOF
}
func (b unreadableFeedbackBody) Close() error { return nil }

func TestFeedbackPreBodyGuards(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, proof  string
		verifyErr    error
		reject, full bool
		status       int
		code         string
	}{
		{name: "missing", status: 403, code: "captcha_required"},
		{name: "oversized", proof: strings.Repeat("x", 2049), status: 403, code: "captcha_required"},
		{name: "rejected", proof: "token", verifyErr: ErrVerificationRequired, status: 403, code: "captcha_required"},
		{name: "unavailable", proof: "token", verifyErr: ErrVerificationUnavailable, status: 503, code: "captcha_unavailable"},
		{name: "rate", proof: "token", reject: true, status: 429, code: "rate_limited"},
		{name: "concurrency", proof: "token", full: true, status: 429, code: "rate_limited"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &feedbackBudget{reject: tc.reject}
			v := &feedbackVerifier{err: tc.verifyErr}
			h := NewFeedbackHandler(nil, nil, b, v, t.TempDir(), nil)
			if tc.full {
				for i := 0; i < 6; i++ {
					h.slots <- struct{}{}
				}
			}
			r := gin.New()
			r.POST("/api/public/feedback", h.CreatePublic)
			req := httptest.NewRequest("POST", "/api/public/feedback", unreadableFeedbackBody{t})
			req.Header.Set("X-Captcha-Response", tc.proof)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), `"code":"`+tc.code+`"`) {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			if tc.full && len(b.keys) > 0 {
				t.Fatal("budget consumed before semaphore")
			}
			if tc.reject && v.called {
				t.Fatal("captcha before budget")
			}
			if v.called && v.action != "feedback" {
				t.Fatal(v.action)
			}
			if w.Code == 429 && w.Header().Get("Retry-After") == "" {
				t.Fatal("missing retry")
			}
		})
	}
}

func feedbackRequest(t *testing.T, path string, fields map[string]string, files int) *http.Request {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for key, value := range fields {
		if err := mw.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < files; i++ {
		part, err := mw.CreateFormFile("attachments", "../../fake.svg")
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(part, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", path, &b)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Captcha-Response", "valid")
	return req
}
func TestFeedbackValidation(t *testing.T) {
	for _, tc := range []struct {
		key, value string
		files      int
		status     int
	}{
		{"category", "bad", 0, 400}, {"content", " \n ", 0, 400}, {"content", strings.Repeat("中", 5001), 0, 400},
		{"title", strings.Repeat("中", 201), 0, 400}, {"contact", strings.Repeat("中", 201), 0, 400},
		{"page_url", "//evil.test", 0, 400}, {"page_url", "javascript:alert(1)", 0, 400},
		{"client_context", "null", 0, 400}, {"client_context", "[]", 0, 400}, {"client_context", `{"unknown":"secret"}`, 0, 400},
		{"client_context", `{"theme":"` + strings.Repeat("x", 33) + `"}`, 0, 400},
		{"client_context", strings.Repeat("x", 4097), 0, 400}, {"content", "valid", 4, 400},
	} {
		t.Run(tc.key+fmt.Sprint(tc.files)+fmt.Sprint(len(tc.value)), func(t *testing.T) {
			h := NewFeedbackHandler(nil, nil, &feedbackBudget{}, &feedbackVerifier{}, t.TempDir(), nil)
			r := gin.New()
			r.POST("/api/public/feedback", h.CreatePublic)
			fields := map[string]string{"category": "bug", "content": "valid"}
			fields[tc.key] = tc.value
			w := httptest.NewRecorder()
			r.ServeHTTP(w, feedbackRequest(t, "/api/public/feedback", fields, tc.files))
			if w.Code != tc.status || !strings.Contains(w.Body.String(), `"code":"validation_error"`) {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
		})
	}
}

func newFeedbackTestRouter(t *testing.T) (*gin.Engine, *FeedbackHandler, *sql.DB, int, string) {
	t.Helper()
	db, schema, cleanup := testdb.NewWithSchema(t)
	t.Cleanup(cleanup)
	app, cleanupApp := testdb.NewAsApp(t, schema)
	t.Cleanup(cleanupApp)
	var uid int
	if err := db.QueryRow(`INSERT INTO users(username,password_hash,is_admin) VALUES('feedback-admin','x',true) RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	h := NewFeedbackHandler(repository.NewFeedbackRepository(app), db, repository.NewAuthRateLimitRepository(app), &feedbackVerifier{}, dir, nil)
	r := gin.New()
	r.Use(ResponseCompression(), ArticleImageCacheControl())
	r.POST("/api/public/feedback", h.CreatePublic)
	g := r.Group("/api", func(c *gin.Context) { c.Set("userID", uid); c.Next() })
	u := g.Group("/feedback", RLSTxMiddleware(app))
	u.POST("", h.Create)
	u.GET("", h.ListMine)
	u.GET("/:id/attachments/:attachment_id", h.GetAttachment)
	a := g.Group("/admin/feedback", h.RequireAdmin)
	a.GET("", h.ListAdmin)
	a.GET("/:id", h.GetAdmin)
	a.PATCH("/:id", h.UpdateAdmin)
	a.DELETE("/:id", h.DeleteAdmin)
	a.GET("/:id/attachments/:attachment_id", h.GetAdminAttachment)
	return r, h, db, uid, dir
}
func feedbackDo(r *gin.Engine, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestFeedbackHTTPContractsAndAdminLifecycle(t *testing.T) {
	r, _, db, uid, dir := newFeedbackTestRouter(t)
	fields := map[string]string{"category": "bug", "title": "  100%_ literal  ", "content": " body ", "contact": " hi ", "page_url": "/articles/1", "client_context": `{"theme":"dark"}`}
	w := feedbackDo(r, feedbackRequest(t, "/api/feedback", fields, 1))
	if w.Code != 201 {
		t.Fatalf("create %d %s", w.Code, w.Body.String())
	}
	var item model.UserFeedbackDTO
	if err := json.Unmarshal(w.Body.Bytes(), &item); err != nil {
		t.Fatal(err)
	}
	if item.Content != "body" || len(item.Attachments) != 1 || item.Title != "100%_ literal" {
		t.Fatalf("%+v", item)
	}
	if strings.Contains(w.Body.String(), "admin_note") || strings.Contains(w.Body.String(), "replied_by") || strings.Contains(w.Body.String(), "client_context") {
		t.Fatal(w.Body.String())
	}
	pub := feedbackDo(r, feedbackRequest(t, "/api/public/feedback", fields, 1))
	if pub.Code != 201 {
		t.Fatalf("public %d %s", pub.Code, pub.Body.String())
	}
	var receipt model.PublicFeedbackReceiptDTO
	_ = json.Unmarshal(pub.Body.Bytes(), &receipt)
	if receipt.AttachmentCount != 1 || strings.Contains(pub.Body.String(), "content") {
		t.Fatal(pub.Body.String())
	}
	list := feedbackDo(r, httptest.NewRequest("GET", "/api/feedback", nil))
	if list.Code != 200 || strings.Contains(list.Body.String(), fmt.Sprintf(`"id":%d,`, receipt.ID)) {
		t.Fatal(list.Body.String())
	}
	empty := feedbackDo(r, feedbackRequest(t, "/api/feedback", map[string]string{"category": "other", "content": "no image"}, 0))
	if empty.Code != 201 || !strings.Contains(empty.Body.String(), `"attachments":[]`) {
		t.Fatal(empty.Body.String())
	}
	path := fmt.Sprintf("/api/feedback/%d/attachments/%d", item.ID, item.Attachments[0].ID)
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("Accept-Encoding", "gzip")
	img := feedbackDo(r, req)
	if img.Code != 200 || img.Header().Get("Content-Type") != "image/png" || img.Header().Get("Content-Encoding") != "" || img.Header().Get("Cache-Control") != "private, no-store" || img.Header().Get("Vary") != "Authorization" || img.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Fatalf("image %d %v", img.Code, img.Header())
	}
	patchPath := fmt.Sprintf("/api/admin/feedback/%d", item.ID)
	patch := func(body string) model.AdminFeedbackDTO {
		t.Helper()
		req := httptest.NewRequest("PATCH", patchPath, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := feedbackDo(r, req)
		if w.Code != 200 {
			t.Fatalf("patch %d %s", w.Code, w.Body.String())
		}
		var out model.AdminFeedbackDTO
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	a := patch(`{"status":"resolved","admin_reply":" replied ","admin_note":"private"}`)
	if a.RepliedBy == nil || *a.RepliedBy != uid || a.RepliedAt == nil || a.ResolvedAt == nil || a.AdminReply != "replied" {
		t.Fatalf("%+v", a)
	}
	b := patch(`{"status":"closed","admin_reply":"replied"}`)
	if !a.RepliedAt.Equal(*b.RepliedAt) || !a.ResolvedAt.Equal(*b.ResolvedAt) || b.AdminNote != "private" {
		t.Fatal("timestamp not preserved")
	}
	c := patch(`{"status":"in_progress","admin_reply":"","admin_note":""}`)
	if c.ResolvedAt != nil || c.RepliedAt != nil || c.RepliedBy != nil || c.AdminNote != "" {
		t.Fatal("clear did not clear")
	}
	for _, query := range []string{"?source=anonymous", "?q=%231", "?q=100%25_", "?status=in_progress&category=bug&source=user&limit=50"} {
		got := feedbackDo(r, httptest.NewRequest("GET", "/api/admin/feedback"+query, nil))
		if got.Code != 200 || !strings.Contains(got.Body.String(), `"counts":`) {
			t.Fatalf("%s: %d %s", query, got.Code, got.Body.String())
		}
	}
	for _, query := range []string{"?status=bad", "?category=bad", "?source=bad", "?q=" + strings.Repeat("x", 101)} {
		if got := feedbackDo(r, httptest.NewRequest("GET", "/api/admin/feedback"+query, nil)); got.Code != 400 {
			t.Fatal(query, got.Code)
		}
	}
	got := feedbackDo(r, httptest.NewRequest("GET", patchPath, nil))
	if got.Code != 200 {
		t.Fatal(got.Body.String())
	}
	adminImg := feedbackDo(r, httptest.NewRequest("GET", strings.Replace(path, "/api/feedback/", "/api/admin/feedback/", 1), nil))
	if adminImg.Code != 200 {
		t.Fatal(adminImg.Body.String())
	}
	got = feedbackDo(r, httptest.NewRequest("DELETE", patchPath, nil))
	if got.Code != 200 || got.Body.String() != `{"deleted":true}` {
		t.Fatal(got.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "feedback_attachments", fmt.Sprint(item.ID))); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if got = feedbackDo(r, httptest.NewRequest("GET", patchPath, nil)); got.Code != 404 {
		t.Fatal(got.Code)
	}
	if _, err := db.Exec(`UPDATE users SET is_admin=false WHERE id=$1`, uid); err != nil {
		t.Fatal(err)
	}
	if got = feedbackDo(r, httptest.NewRequest("GET", "/api/admin/feedback", nil)); got.Code != 403 {
		t.Fatal("stale admin accepted", got.Code)
	}
}

func TestFeedbackWriteFailureRollsBack(t *testing.T) {
	r, _, db, _, dir := newFeedbackTestRouter(t)
	if err := os.WriteFile(filepath.Join(dir, "feedback_attachments"), []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/feedback", "/api/public/feedback"} {
		w := feedbackDo(r, feedbackRequest(t, path, map[string]string{"category": "bug", "content": "fail"}, 1))
		if w.Code != 500 {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM user_feedback`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("partial insert %d %v", n, err)
		}
	}
}

type feedbackNotifyRecorder struct {
	calls int
	db    *sql.DB
	t     *testing.T
}

func (n *feedbackNotifyRecorder) NotifyAsync(item model.AdminFeedbackDTO) {
	n.calls++
	var count int
	if err := n.db.QueryRow(`SELECT count(*) FROM user_feedback WHERE id=$1`, item.ID).Scan(&count); err != nil || count != 1 {
		n.t.Errorf("notification before commit: count=%d err=%v", count, err)
	}
}

func TestFeedbackCommitFailureCleanupAndNotificationOrdering(t *testing.T) {
	r, h, db, _, dir := newFeedbackTestRouter(t)
	notifications := &feedbackNotifyRecorder{db: db, t: t}
	h.notifier = notifications
	// A deferred FK deliberately fails at COMMIT, after attachment writes succeed.
	if _, err := db.Exec(`CREATE TABLE feedback_commit_guard(id integer PRIMARY KEY);
	ALTER TABLE user_feedback ADD CONSTRAINT feedback_commit_guard_fk FOREIGN KEY(id) REFERENCES feedback_commit_guard(id) DEFERRABLE INITIALLY DEFERRED`); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/feedback", "/api/public/feedback"} {
		w := feedbackDo(r, feedbackRequest(t, path, map[string]string{"category": "bug", "content": "commit failure"}, 1))
		if w.Code != 500 || !strings.Contains(w.Body.String(), `"code":"internal_error"`) {
			t.Fatalf("commit %d %s", w.Code, w.Body.String())
		}
		for _, table := range []string{"user_feedback", "user_feedback_attachments"} {
			var count int
			if err := db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&count); err != nil || count != 0 {
				t.Fatalf("%s count=%d err=%v", table, count, err)
			}
		}
		entries, err := os.ReadDir(filepath.Join(dir, "feedback_attachments"))
		if err != nil || len(entries) != 0 {
			t.Fatalf("orphaned files %v %v", entries, err)
		}
		if notifications.calls != 0 {
			t.Fatal("notified failed submission")
		}
	}
	if _, err := db.Exec(`ALTER TABLE user_feedback DROP CONSTRAINT feedback_commit_guard_fk`); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/feedback", "/api/public/feedback"} {
		w := feedbackDo(r, feedbackRequest(t, path, map[string]string{"category": "bug", "content": "committed"}, 0))
		if w.Code != 201 {
			t.Fatalf("success %d %s", w.Code, w.Body.String())
		}
	}
	if notifications.calls != 2 {
		t.Fatalf("notifications=%d", notifications.calls)
	}
}

func TestFeedbackTurnstileActionAndFactory(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"success":true,"hostname":"rss.test","action":"feedback"}`)
	}))
	defer srv.Close()
	v := NewTurnstileVerifier("secret", []string{"rss.test"})
	v.endpoint = srv.URL
	if err := v.VerifyAction(context.Background(), "token", "127.0.0.1", "feedback"); err != nil {
		t.Fatal(err)
	}
	if err := v.Verify(context.Background(), "token", "127.0.0.1"); !errors.Is(err, ErrVerificationRequired) {
		t.Fatal(err)
	}
	if _, ok := NewRegistrationVerifier(config.AuthConfig{CaptchaProvider: "turnstile"}).(*TurnstileVerifier); !ok {
		t.Fatal("turnstile factory")
	}
	if _, ok := NewRegistrationVerifier(config.AuthConfig{CaptchaProvider: "tencent"}).(*TencentCaptchaVerifier); !ok {
		t.Fatal("tencent factory")
	}
}

func TestFeedbackCaptchaFailureDoesNotConsumeGlobalBudget(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name      string
		proof     string
		verifyErr error
	}{
		{name: "missing proof"},
		{name: "rejected", proof: "token", verifyErr: ErrVerificationRequired},
		{name: "unavailable", proof: "token", verifyErr: ErrVerificationUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &feedbackBudget{}
			h := NewFeedbackHandler(nil, nil, b, &feedbackVerifier{err: tc.verifyErr}, t.TempDir(), nil)
			r := gin.New()
			r.POST("/api/public/feedback", h.CreatePublic)
			req := httptest.NewRequest("POST", "/api/public/feedback", unreadableFeedbackBody{t})
			req.Header.Set("X-Captcha-Response", tc.proof)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != 403 && w.Code != 503 {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			if len(b.keys) != 1 || !strings.HasPrefix(b.keys[0], "feedback:pub:net:") || b.limits[0] != 5 || b.windows[0] != 15*time.Minute {
				t.Fatalf("captcha failure consumed unexpected budgets: %v", b.keys)
			}
		})
	}
	b := &feedbackBudget{}
	h := NewFeedbackHandler(nil, nil, b, &feedbackVerifier{}, t.TempDir(), nil)
	r := gin.New()
	r.POST("/api/public/feedback", h.CreatePublic)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, feedbackRequest(t, "/api/public/feedback", map[string]string{"category": "bad", "content": "x"}, 0))
	if len(b.keys) != 2 || !strings.HasPrefix(b.keys[0], "feedback:pub:net:") || b.keys[1] != "feedback:pub:global" || b.limits[1] != 30 || b.windows[1] != time.Hour {
		t.Fatalf("verified request must charge net then global budget: %v", b.keys)
	}
}

func TestFeedbackRedactsShareTokensInPageURL(t *testing.T) {
	r, _, db, _, _ := newFeedbackTestRouter(t)
	w := feedbackDo(r, feedbackRequest(t, "/api/feedback", map[string]string{"category": "bug", "content": "x", "page_url": "/share/secret-share-token"}, 0))
	if w.Code != 201 {
		t.Fatalf("create %d %s", w.Code, w.Body.String())
	}
	var item model.UserFeedbackDTO
	if err := json.Unmarshal(w.Body.Bytes(), &item); err != nil {
		t.Fatal(err)
	}
	if item.PageURL != "/share/:token" {
		t.Fatalf("page_url %q", item.PageURL)
	}
	pub := feedbackDo(r, feedbackRequest(t, "/api/public/feedback", map[string]string{"category": "bug", "content": "x", "page_url": "https://rss.example.com/s/shortcode9"}, 0))
	if pub.Code != 201 {
		t.Fatalf("public %d %s", pub.Code, pub.Body.String())
	}
	rows, err := db.Query(`SELECT page_url FROM user_feedback ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var stored []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		stored = append(stored, v)
	}
	if strings.Join(stored, ",") != "/share/:token,https://rss.example.com/s/:code" {
		t.Fatalf("stored page_url %v", stored)
	}
}
