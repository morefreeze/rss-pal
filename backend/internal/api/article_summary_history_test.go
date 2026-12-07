package api_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/model"
)

func TestSummaryHistoryHTTP(t *testing.T) {
	f, cleanup := newHTTPLeakFixture(t)
	defer cleanup()
	path := "/api/articles/" + itoa(f.articleA)
	for _, suffix := range []string{"", "/summaries"} {
		w := f.do(t, http.MethodGet, path+suffix, f.userA)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", suffix, w.Code, w.Body.String())
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &fields); err != nil {
			t.Fatal(err)
		}
		key := "summary_history"
		if suffix != "" {
			key = "items"
		}
		if string(fields[key]) != "[]" {
			t.Fatalf("%s empty = %s", key, fields[key])
		}
	}
	if _, err := f.privDB.Exec(`INSERT INTO article_summary_history(article_id,user_id,template_key,version,summary_brief,created_at) VALUES($1,$2,'default',1,'first','2026-12-01T00:00:00Z'),($1,$2,'default',2,'second','2026-12-02T00:00:00Z'),($1,$2,'default',3,'third','2026-12-02T00:00:00Z')`, f.articleA, f.userA); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "/summaries"} {
		w := f.do(t, http.MethodGet, path+suffix, f.userA)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", suffix, w.Code, w.Body.String())
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &fields); err != nil {
			t.Fatal(err)
		}
		key := "summary_history"
		if suffix != "" {
			key = "items"
		}
		var items []model.ArticleSummaryHistory
		if err := json.Unmarshal(fields[key], &items); err != nil {
			t.Fatal(err)
		}
		if len(items) != 3 || items[0].Version != 3 || items[1].Version != 2 || items[2].Version != 1 || items[0].CreatedAt.Format(time.RFC3339) != "2026-12-02T00:00:00Z" {
			t.Fatalf("history: %+v", items)
		}
		w = f.do(t, http.MethodGet, path+suffix, f.userB)
		if w.Code != http.StatusNotFound {
			t.Fatalf("cross user: %d %s", w.Code, w.Body.String())
		}
	}
	w := f.do(t, http.MethodGet, "/api/articles/invalid/summaries", f.userA)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid: %d", w.Code)
	}
}
