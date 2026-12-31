package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bytedance/rss-pal/internal/api"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/gin-gonic/gin"
)

func TestBatchFeedAllocatesOnlyNewOwnerScopedFeeds(t *testing.T) {
	f, cleanup := newHTTPLeakFixture(t)
	defer cleanup()
	auth := api.NewAuthHandler(f.cfg, repository.NewUserRepository(f.appDB), nil)
	h := api.NewFeedHandler(repository.NewFeedRepository(f.appDB), repository.NewArticleRepository(f.appDB), "")
	r := gin.New()
	r.Use(auth.AuthMiddleware(), api.RLSTxMiddleware(f.appDB))
	r.POST("/feeds/batch", h.CreateBatch)
	entries := []model.AddFeedRequest{{URL: "http://127.0.0.1/rss"}, {URL: "https://same.example/rss", Title: "Same"}}
	for i := 0; i < 43; i++ {
		entries = append(entries, model.AddFeedRequest{URL: fmt.Sprintf("https://batch.example/%02d", i)})
	}
	entries = append(entries, entries[2])
	if _, err := f.privDB.Exec(`INSERT INTO feeds(url,owner_id) VALUES ('https://same.example/rss',$1)`, f.userB); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"feeds": entries})
	submit := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/feeds/batch", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+signTestJWT(t, httpTestJWTSecret, f.userA, false))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	w := submit()
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var response struct {
		Results []struct {
			Status string
			Feed   *model.Feed
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Results) != len(entries) || response.Results[0].Status != "failed" || response.Results[1].Feed == nil || response.Results[len(entries)-1].Status != "duplicate" {
		t.Fatalf("bad response %s", w.Body)
	}
	var total, smallest, largest, count int
	if err := f.privDB.QueryRow(`SELECT sum(batch_initial_remaining),min(batch_initial_remaining),max(batch_initial_remaining),count(*) FROM feeds WHERE owner_id=$1 AND batch_initial_remaining IS NOT NULL`, f.userA).Scan(&total, &smallest, &largest, &count); err != nil {
		t.Fatal(err)
	}
	if total != 300 || smallest != 6 || largest != 7 || count != 44 {
		t.Fatalf("total %d range %d..%d feeds %d", total, smallest, largest, count)
	}
	if w := submit(); w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"status":"success"`) {
		t.Fatalf("import retry: %d %s", w.Code, w.Body)
	}
}
