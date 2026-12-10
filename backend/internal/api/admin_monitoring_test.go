package api

import (
	"bytes"
	"encoding/json"
	"github.com/bytedance/rss-pal/internal/opsmonitor"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/gin-gonic/gin"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAdminMonitoringDatabaseAuthority(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	var id int
	if e := db.QueryRow(`INSERT INTO users(username,password_hash,is_admin) VALUES('monitor-admin','unused',true) RETURNING id`).Scan(&id); e != nil {
		t.Fatal(e)
	}
	handler := NewAdminMonitoringHandler(db, opsmonitor.NewService(db, opsmonitor.DefaultConfig(), nil))
	router := gin.New()
	router.GET("/", func(c *gin.Context) { c.Set("userID", id); c.Set("isAdmin", true) }, handler.Get)
	check := func(url string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		if w.Code != want {
			t.Fatalf("%s got %d %s", url, w.Code, w.Body.String())
		}
	}
	check("/?hours=1", 200)
	check("/?hours=2", 400)
	check("/?limit=51", 400)
	if _, e := db.Exec(`UPDATE users SET is_admin=false WHERE id=$1`, id); e != nil {
		t.Fatal(e)
	}
	check("/", 403)
	if _, e := db.Exec(`UPDATE users SET is_admin=true WHERE id=$1;`, id); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(`DROP TABLE operations_events`); e != nil {
		t.Fatal(e)
	}
	check("/", 503)
}

func TestAdminMonitoringResetAIRetries(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	var adminID, userID, feedID, art1, art2 int
	if err := db.QueryRow(`INSERT INTO users(username,password_hash,is_admin) VALUES('retry-admin','x',true) RETURNING id`).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO users(username,password_hash,is_admin) VALUES('retry-user','x',false) RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO feeds(url,owner_id) VALUES('https://retry.example/feed',$1) RETURNING id`, userID).Scan(&feedID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url,content,classification_attempts,classification_attempted_at)
 VALUES($1,'t1','https://retry.example/1',repeat('body ',30),3,now()-interval '10 minutes') RETURNING id`, feedID).Scan(&art1); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url,content,classification_attempts,classification_attempted_at)
 VALUES($1,'t2','https://retry.example/2',repeat('body ',30),2,now()-interval '10 minutes') RETURNING id`, feedID).Scan(&art2); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO article_summary_jobs(article_id,state,lease_token,attempts,last_error,updated_at)
 VALUES($1,'failed','test-lease',3,'err',now()-interval '10 minutes')`, art1); err != nil {
		t.Fatal(err)
	}

	handler := NewAdminMonitoringHandler(db, opsmonitor.NewService(db, opsmonitor.DefaultConfig(), nil))
	call := func(uid int, body string) *httptest.ResponseRecorder {
		router := gin.New()
		router.POST("/reset", func(c *gin.Context) { c.Set("userID", uid) }, handler.ResetAIRetries)
		req := httptest.NewRequest(http.MethodPost, "/reset", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	if w := call(userID, `{"task":"classification"}`); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin got %d %s", w.Code, w.Body.String())
	}
	if w := call(adminID, `{"task":"unknown"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid task got %d %s", w.Code, w.Body.String())
	}
	if w := call(adminID, `{"task":"classification","article_id":-1}`); w.Code != http.StatusBadRequest {
		t.Fatalf("negative article_id got %d %s", w.Code, w.Body.String())
	}

	// Bulk classification reset resets only terminal art1 (attempts=3), leaving art2 (attempts=2).
	w := call(adminID, `{"task":"classification"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("bulk classification got %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Task       string `json:"task"`
		ResetCount int64  `json:"reset_count"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Task != "classification" || resp.ResetCount != 1 {
		t.Fatalf("bulk classification resp=%+v err=%v", resp, err)
	}
	// Single-article classification reset on art2 resets it too.
	w = call(adminID, `{"task":"classification","article_id":`+jsonInt(art2)+`}`)
	if w.Code != http.StatusOK {
		t.Fatalf("single classification got %d %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.ResetCount != 1 {
		t.Fatalf("single classification resp=%+v err=%v", resp, err)
	}

	// Bulk summary reset resets art1's terminal failed summary job.
	w = call(adminID, `{"task":"summary"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("bulk summary got %d %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Task != "summary" || resp.ResetCount != 1 {
		t.Fatalf("bulk summary resp=%+v err=%v", resp, err)
	}
	var attempts int
	if err := db.QueryRow(`SELECT attempts FROM article_summary_jobs WHERE article_id=$1`, art1).Scan(&attempts); err != nil || attempts != 0 {
		t.Fatalf("summary attempts=%d err=%v", attempts, err)
	}
}

func jsonInt(v int) string {
	b, _ := json.Marshal(v)
	return string(b)
}
