package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/bytedance/rss-pal/internal/model"
)

func seedShareHistory(t *testing.T, f *shareAPIFixture, articleID int) int {
	t.Helper()
	var id int
	if err := f.privDB.QueryRow(`INSERT INTO article_summary_history(article_id,template_key,summary_brief,summary_detailed) VALUES($1,'default','history brief','history detailed') RETURNING id`, articleID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestShareSelectedSummaryHistorySnapshot(t *testing.T) {
	f := newShareAPIFixture(t)
	historyID := seedShareHistory(t, f, f.article)
	if _, err := f.privDB.Exec(`UPDATE articles SET summary_brief='current brief',summary_detailed='current detailed' WHERE id=$1`, f.article); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, body, brief, detailed string }{
		{"selected history", fmt.Sprintf(`{"expires_at":null,"summary_history_id":%d}`, historyID), "history brief", "history detailed"},
		{"current without selection", `{"expires_at":null}`, "current brief", "current detailed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			share := f.createShare(t, f.userA, tc.body)
			w := f.publicRequest(http.MethodGet, "/api/s/"+f.shortCode(t, share))
			if w.Code != http.StatusOK {
				t.Fatalf("public status=%d body=%s", w.Code, w.Body.String())
			}
			var snapshot model.ArticleShareSnapshot
			if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil {
				t.Fatal(err)
			}
			if snapshot.SummaryBrief != tc.brief || snapshot.SummaryDetailed != tc.detailed || snapshot.Content != "shareable body" {
				t.Fatalf("wrong snapshot: %+v", snapshot)
			}
		})
	}
}

func TestShareRejectsInvalidSummaryHistory(t *testing.T) {
	f := newShareAPIFixture(t)
	var otherArticle, privateArticle, privateFeed int
	if err := f.privDB.QueryRow(`INSERT INTO articles(feed_id,title,url,content,processing_state) SELECT feed_id,'Other','https://article.example/other','body','ready' FROM articles WHERE id=$1 RETURNING id`, f.article).Scan(&otherArticle); err != nil {
		t.Fatal(err)
	}
	if err := f.privDB.QueryRow(`INSERT INTO feeds(url,title,owner_id) VALUES('https://private.example/feed','Private',$1) RETURNING id`, f.userB).Scan(&privateFeed); err != nil {
		t.Fatal(err)
	}
	if err := f.privDB.QueryRow(`INSERT INTO articles(feed_id,title,url,content,processing_state) VALUES($1,'Private','https://private.example/article','body','ready') RETURNING id`, privateFeed).Scan(&privateArticle); err != nil {
		t.Fatal(err)
	}
	ownHistory := seedShareHistory(t, f, f.article)
	otherHistory := seedShareHistory(t, f, otherArticle)
	privateHistory := seedShareHistory(t, f, privateArticle)
	for _, tc := range []struct {
		name, value string
		status      int
	}{
		{"missing", "2147483647", http.StatusNotFound},
		{"another article", fmt.Sprint(otherHistory), http.StatusNotFound},
		{"another user", fmt.Sprint(privateHistory), http.StatusNotFound},
		{"zero", "0", http.StatusBadRequest},
		{"negative", "-1", http.StatusBadRequest},
		{"string", `"1"`, http.StatusBadRequest},
		{"fraction", "1.5", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := f.request(t, http.MethodPost, f.articlePath("/shares"), f.userA, fmt.Sprintf(`{"expires_at":null,"summary_history_id":%s}`, tc.value))
			if w.Code != tc.status {
				t.Fatalf("status=%d want=%d body=%s", w.Code, tc.status, w.Body.String())
			}
		})
	}
	// A valid history ID must not let another user share a hidden article.
	w := f.request(t, http.MethodPost, f.articlePath("/shares"), f.userB, fmt.Sprintf(`{"expires_at":null,"summary_history_id":%d}`, ownHistory))
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-user status=%d body=%s", w.Code, w.Body.String())
	}
	var count int
	if err := f.privDB.QueryRow(`SELECT COUNT(*) FROM article_shares`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rejected requests created shares: %d %v", count, err)
	}
}
