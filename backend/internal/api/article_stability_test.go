package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/bytedance/rss-pal/internal/api"
	"github.com/bytedance/rss-pal/internal/repository"
)

func TestArticleListLimitAndProjectionHTTP(t *testing.T) {
	f, cleanup := newHTTPLeakFixture(t)
	defer cleanup()
	_, err := f.privDB.Exec(`INSERT INTO articles(feed_id,title,url,content,summary_brief,summary_detailed)
	SELECT $1,'bulk','http://a/bulk/'||n,repeat('body',10000),'brief',repeat('detail',10000) FROM generate_series(1,105) n`, f.privateFeedA)
	if err != nil {
		t.Fatal(err)
	}
	h := api.NewArticleHandler(repository.NewArticleRepository(f.appDB), repository.NewArticleUserTagRepository(f.appDB), nil, nil, nil, nil, nil)
	f.router.GET("/api/articles", api.NewAuthHandler(f.cfg, repository.NewUserRepository(f.appDB), repository.NewRefreshTokenRepository(f.appDB)).AuthMiddleware(), api.RLSTxMiddleware(f.appDB), h.GetAll)
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"", 20}, {"?limit=101", 100}, {"?limit=1000000000", 100}, {"?limit=100", 100}, {"?limit=1", 1},
		{"?limit=-1", 20}, {"?limit=0", 20}, {"?limit=invalid", 20}, {"?limit=999999999999999999999999999", 100},
		{"?limit=100&offset=-3", 100},
	} {
		t.Run(fmt.Sprintf("query=%s", tc.query), func(t *testing.T) {
			w := f.do(t, http.MethodGet, "/api/articles"+tc.query, f.userA)
			if w.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			var items []map[string]json.RawMessage
			if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
				t.Fatal(err)
			}
			if len(items) != tc.want {
				t.Fatalf("got %d items, want %d", len(items), tc.want)
			}
			for _, item := range items {
				for _, field := range []string{"content", "summary_detailed"} {
					if _, ok := item[field]; ok {
						t.Fatalf("heavy field %s returned", field)
					}
				}
			}
		})
	}
	w := f.do(t, http.MethodGet, "/api/articles?limit=100", f.userB)
	if w.Code != http.StatusOK || w.Body.String() != "[]" {
		t.Fatalf("other user saw list: %d %s", w.Code, w.Body.String())
	}
}
