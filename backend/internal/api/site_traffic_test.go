package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bytedance/rss-pal/internal/opsmonitor"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/gin-gonic/gin"
)

func TestSiteTrafficAndAdminWindow(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	var userID int
	if err := db.QueryRow("INSERT INTO users(username,password_hash,is_admin) VALUES('traffic-admin','unused',true) RETURNING id").Scan(&userID); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.POST("/api/traffic/page-view", NewSiteTrafficHandler(db, "https://rss.example").Post)
	router.GET("/api/admin/monitoring", func(c *gin.Context) { c.Set("userID", userID) },
		NewAdminMonitoringHandler(db, opsmonitor.NewService(db, opsmonitor.DefaultConfig(), nil)).Get)
	post := func(origin, fetchSite, body string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/traffic/page-view", strings.NewReader(body))
		req.Header.Set("Origin", origin)
		req.Header.Set("Sec-Fetch-Site", fetchSite)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("post: got %d, want %d: %s", w.Code, want, w.Body.String())
		}
	}
	const first = `{"event":"12345678-1234-4234-a234-123456789010","visitor":"12345678-1234-4234-a234-123456789020","source":"campaign"}`
	const second = `{"event":"12345678-1234-4234-a234-123456789011","visitor":"12345678-1234-4234-a234-123456789020","source":"internal"}`
	const third = `{"event":"12345678-1234-4234-a234-123456789012","visitor":"12345678-1234-4234-a234-123456789021","source":"direct"}`
	post("https://other.example", "cross-site", first, 403)
	post("https://rss.example", "same-origin", strings.Replace(first, "campaign", "private.example", 1), 400)
	post("https://rss.example", "same-origin", first+first, 400)
	post("https://rss.example", "same-origin", first, 204)
	post("https://rss.example", "same-origin", first, 204)
	post("https://rss.example", "same-origin", second, 204)
	post("https://rss.example", "same-origin", third, 204)
	if _, err := db.Exec("UPDATE site_page_views SET at=at-interval '1 hour' WHERE event_id=$1", "12345678-1234-4234-a234-123456789010"); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/admin/monitoring?hours=3", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("admin status %d: %s", w.Code, w.Body.String())
	}
	var result opsmonitor.Response
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Traffic == nil || result.Traffic.PageViews != 3 || result.Traffic.Visitors != 2 || !result.Traffic.Partial {
		t.Fatalf("incorrect traffic window: %+v", result.Traffic)
	}
	if len(result.Traffic.TimeSeries) != 2 || len(result.Traffic.BySource) != 3 || result.Traffic.BySource[0].Source != "campaign" || result.NewUsers != 1 {
		t.Fatalf("unexpected trend, source or new users: %s", w.Body.String())
	}
}

func TestSiteTrafficFunnelValidationAndWindow(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	h := NewSiteTrafficHandler(db, "https://rss.example", "https://r.example")
	router := gin.New()
	router.POST("/api/traffic/funnel", h.PostFunnel)
	router.POST("/api/s/funnel", h.PostFunnel)
	const body = `{"event":"12345678-1234-4234-a234-123456789010","visitor":"12345678-1234-4234-a234-123456789020","step":"public_view","entry":"share"}`
	post := func(path, origin, fetchSite, contentType, payload string, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(payload))
		req.Header.Set("Origin", origin)
		req.Header.Set("Sec-Fetch-Site", fetchSite)
		req.Header.Set("Content-Type", contentType)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("got %d, want %d, cache=%s", w.Code, want, w.Header().Get("Cache-Control"))
		}
	}
	for _, origin := range []string{"", "null", "https://evil.example", "https://rss.example/", "https://rss.example.evil"} {
		post("/api/traffic/funnel", origin, "same-origin", "application/json", body, 403)
	}
	post("/api/traffic/funnel", "https://r.example", "same-origin", "application/json", body, 403)
	post("/api/s/funnel", "https://r.example", "cross-site", "application/json", body, 403)
	post("/api/traffic/funnel", "https://rss.example", "same-site", "application/json", body, 403)
	post("/api/traffic/funnel", "https://rss.example", "same-origin", "text/plain", body, 415)
	for _, invalid := range []string{
		body + body, body + strings.Repeat(" ", 512), strings.Replace(body, "public_view", "private", 1),
		strings.Replace(body, "share", "https://private.example", 1), strings.Replace(body, "4234", "1234", 1),
		strings.Replace(body, "a234-123456789020", "7234-123456789020", 1),
		strings.Replace(body, `"entry"`, `"url":"secret","entry"`, 1), `{}`, `null`,
	} {
		post("/api/traffic/funnel", "https://rss.example", "same-origin", "application/json", invalid, 400)
	}
	post("/api/s/funnel", "https://r.example", "same-origin", "application/json", body, 204)
	post("/api/s/funnel", "https://r.example", "", "application/json", body, 204)
	for i, step := range []string{"cta_click", "register_success", "first_subscribe", "first_read", "d1_return"} {
		payload := strings.Replace(strings.Replace(body, "public_view", step, 1), "123456789010", fmt.Sprintf("1234567890%02d", i+11), 1)
		post("/api/traffic/funnel", "https://rss.example", "same-origin", "application/json", payload, 204)
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM funnel_events`).Scan(&count); err != nil || count != 6 {
		t.Fatalf("dedup count=%d err=%v", count, err)
	}
	snapshot, err := opsmonitor.NewService(db, opsmonitor.DefaultConfig(), nil).Snapshot(t.Context(), 3, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Funnel == nil || !snapshot.Funnel.Partial || len(snapshot.Funnel.Steps) != 6 || len(snapshot.Funnel.ByEntry) != 4 {
		t.Fatalf("funnel: %+v", snapshot.Funnel)
	}
	for _, step := range snapshot.Funnel.Steps {
		if step.Events != 1 || step.Visitors != 1 {
			t.Fatalf("step: %+v", step)
		}
	}
	for _, entry := range snapshot.Funnel.ByEntry {
		for _, step := range entry.Steps {
			want := int64(0)
			if entry.Entry == "share" {
				want = 1
			}
			if step.Visitors != want {
				t.Fatalf("entry: %+v", entry)
			}
		}
	}
	for i := 0; i < cap(h.slots); i++ {
		h.slots <- struct{}{}
	}
	post("/api/traffic/funnel", "https://rss.example", "same-origin", "application/json", body, 429)
	for i := 0; i < cap(h.slots); i++ {
		<-h.slots
	}
	for i := 0; i < 300; i++ {
		h.budget.allow("all")
	}
	post("/api/s/funnel", "https://r.example", "same-origin", "application/json", body, 429)
}
