package api

import (
	"encoding/xml"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/gin-gonic/gin"
)

func TestNewsletterFlow(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	var uid int
	if e := db.QueryRow("insert into users(username,password_hash,is_admin) values('newsadmin','x',false) returning id").Scan(&uid); e != nil {
		t.Fatal(e)
	}
	h := NewNewsletterHandler(db, nil, "https://test")
	r := gin.New()
	user := 0
	r.Use(func(c *gin.Context) { c.Set("userID", user) })
	h.Public(r)
	h.Admin(r.Group("/admin", h.RequireAdmin))
	call := func(method, path, body string, code int) string {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if w.Code != code {
			t.Fatalf("%s %s %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	const a = "/admin/issues"
	const p = "/api/public/newsletter"
	const slug = p + "/issues/weekly-1"
	call("GET", a, "", 401)
	user = uid
	call("GET", a, "", 403)
	if _, e := db.Exec("update users set is_admin=true where id=$1", uid); e != nil {
		t.Fatal(e)
	}
	call("POST", a, `{"title":"Test & <script>"}`, 201)
	call("GET", slug, "", 404)
	call("POST", a+"/1/publish", "", 400)
	call("POST", "/admin/candidates/manual", `{"title":"<script>","url":"https://example.org","issue_id":1}`, 200)
	if !strings.Contains(call("GET", "/admin/candidates?issue_id=1", "", 200), `"in_issue":true`) {
		t.Fatal("manual candidate missing")
	}
	call("PATCH", "/admin/candidates/state", `{"url":"https://example.org","status":"deferred"}`, 200)
	call("PUT", a+"/1", `{"title":"Test <script>","slug":"weekly-1","sections":[{"key":"ai","title":"AI"}],"period_start":"2026-01-01T00:00:00Z","period_end":"2026-01-08T00:00:00Z"}`, 200)
	call("POST", a+"/1/items", `{"title":"story","url":"https://example.net"}`, 201)
	call("PUT", a+"/1/items/1", `{"title":"<script>","article_id":88,"url":"https://example.org"}`, 200)
	call("POST", a+"/1/items/reorder", `{"items":[{"id":1,"section_key":"ai","sort_order":2}]}`, 200)
	call("DELETE", a+"/1/items/2", "", 200)
	for _, format := range []string{"markdown", "html", "wechat", "social"} {
		call("GET", a+"/1/export?format="+format, "", 200)
	}
	call("POST", a+"/1/publish", "", 200)
	call("DELETE", a+"/1", "", 400)
	if !strings.Contains(call("GET", "/admin/candidates?status=published", "", 200), `"total":0`) {
		t.Fatal("out of window status")
	}
	var status string
	if e := db.QueryRow("select status from newsletter_candidate_states where normalized_url='https://example.org'").Scan(&status); e != nil || status != "published" {
		t.Fatal(status, e)
	}
	body := call("GET", slug, "", 200)
	if strings.Contains(body, "article_id") || strings.Contains(body, "normalized_url") || !strings.Contains(body, "example.org") {
		t.Fatal(body)
	}
	var feed struct {
		Items []struct {
			Description string `xml:"description"`
			Link        string `xml:"link"`
		} `xml:"channel>item"`
	}
	body = call("GET", p+"/rss.xml", "", 200)
	if xml.Unmarshal([]byte(body), &feed) != nil || len(feed.Items) != 1 || strings.Contains(feed.Items[0].Description, "<script>") || feed.Items[0].Link != "https://test/newsletter/weekly-1" {
		t.Fatal(body)
	}
	call("POST", a+"/1/unpublish", "", 200)
	call("GET", slug, "", 404)
	if _, e := db.Exec("update newsletter_issues set status='archived' where id=1"); e != nil {
		t.Fatal(e)
	}
	call("GET", slug, "", 404)
	call("DELETE", a+"/1", "", 200)
	call("POST", p+"/subscribe", `{"email":"invalid"}`, 400)
	sub := func() { call("POST", p+"/subscribe", `{"email":"A@example.org","source":"=unsafe"}`, 200) }
	sub()
	sub()
	var token string
	if e := db.QueryRow("select unsubscribe_token from newsletter_subscribers").Scan(&token); e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(call("GET", "/admin/subscribers?format=csv", "", 200), "'=unsafe") {
		t.Fatal("unsafe csv")
	}
	call("GET", p+"/unsubscribe?token=x", "", 404)
	call("GET", p+"/unsubscribe?token="+token, "", 200)
	if !strings.Contains(call("GET", p+"/issues", "", 200), `"subscriber_count":0`) {
		t.Fatal("unsubscribe")
	}
	sub()
	if !strings.Contains(call("GET", p+"/issues", "", 200), `"subscriber_count":1`) {
		t.Fatal("reactivation")
	}
	call("GET", p+"/unsubscribe?token="+token, "", 404)
	for range 6 {
		sub()
	}
	call("POST", p+"/subscribe", `{"email":"A@example.org"}`, 429)
}

func TestNewsletterCSVSafe(t *testing.T) {
	for _, s := range []string{"=1", "+2", "-3", "@cmd", "\tfoo", "  =1"} {
		if csvSafe(s) != "'"+s {
			t.Fatal(s)
		}
	}
	if csvSafe("a@example.org") != "a@example.org" {
		t.Fatal("email altered")
	}
}
