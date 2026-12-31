package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bytedance/rss-pal/internal/airouting"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/bytedance/rss-pal/internal/taskbudget"
	"github.com/gin-gonic/gin"
)

func TestAdminAIBudgetsHandlerContractAndAuth(t *testing.T) {
	db, done := testdb.New(t)
	defer done()

	var adminID int
	if err := db.QueryRow(`INSERT INTO users(username,password_hash,is_admin) VALUES('budget-admin','x',true) RETURNING id`).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO task_budget_daily(owner_id,bucket,day,used) VALUES(0,'ai_auto',(clock_timestamp() AT TIME ZONE 'UTC')::date,777)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO task_budget_leases(id,owner_id,bucket,expires_at) VALUES('lease-1',0,'ai_auto',clock_timestamp()+interval '5 minutes')`); err != nil {
		t.Fatal(err)
	}

	policies, err := taskbudget.LoadPolicies()
	if err != nil {
		t.Fatal(err)
	}
	overrideStore := taskbudget.NewOverrideStore(db, policies)
	adminAI := NewAdminAIHandler(db, airouting.NewStore(db, "secret", "key", "https://api.z.ai/api/coding/paas/v4", "glm-5.3-flash"))
	budgetsHandler := NewAdminAIBudgetsHandler(overrideStore)

	userID := adminID
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if userID > 0 {
			c.Set("userID", userID)
		}
	})
	g := r.Group("/api/admin/ai", adminAI.RequireAdmin)
	g.GET("/budgets", budgetsHandler.Get)
	g.PUT("/budgets", budgetsHandler.Save)
	g.POST("/budgets/release-backlog", budgetsHandler.ReleaseBacklog)

	doPath := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s status=%d want=%d body=%s", method, path, w.Code, want, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("missing Cache-Control: no-store")
		}
		return w
	}
	do := func(method, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		return doPath(method, "/api/admin/ai/budgets", body, want)
	}

	// Seed active feed + backlog articles to verify ai_backlog counts & release-backlog.
	var feedID int
	if err := db.QueryRow(`INSERT INTO feeds(owner_id,title,url,status,is_active) VALUES($1,'Test Feed','https://example.com/feed.xml','active',true) RETURNING id`, adminID).Scan(&feedID); err != nil {
		t.Fatal(err)
	}
	longContent := strings.Repeat("这是一篇用于测试管理员积压释放接口的长文章内容。", 10)
	var sumDef1, sumDef2, clsDef1 int
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url,content,published_at,fetched_at) VALUES($1,'A1','https://example.com/a1',$2,now()-interval '2 hours',now()-interval '2 hours') RETURNING id`, feedID, longContent).Scan(&sumDef1); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url,content,published_at,fetched_at) VALUES($1,'A2','https://example.com/a2',$2,now()-interval '1 hour',now()-interval '1 hour') RETURNING id`, feedID, longContent).Scan(&sumDef2); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int{sumDef1, sumDef2} {
		if _, err := db.Exec(`INSERT INTO article_summary_jobs(article_id,state,attempts,lease_token,retry_at,last_error) VALUES($1,'failed',0,'',clock_timestamp()+interval '6 hours','全站每日自动 AI 调用额度不足')`, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO articles(feed_id,title,url,content,published_at,fetched_at) VALUES($1,'Ready','https://example.com/ready',$2,now()-interval '30 minutes',now()-interval '30 minutes')`, feedID, longContent); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url,content,published_at,fetched_at,classification_attempts,classification_attempted_at) VALUES($1,'C1','https://example.com/c1','short body',now()-interval '1 hour',now()-interval '1 hour',0,clock_timestamp()+interval '6 hours') RETURNING id`, feedID).Scan(&clsDef1); err != nil {
		t.Fatal(err)
	}
	_ = clsDef1

	// 1. GET returns all 11 buckets ordered by group (3 ai + 8 system), live usage, and ai_backlog.
	w := do("GET", "", 200)
	var resp AdminAIBudgetsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Revision != 0 || resp.UTCDay == "" || resp.NextResetAt == "" || resp.UpdatedAt == "" {
		t.Fatalf("incomplete metadata: %+v", resp)
	}
	if len(resp.Buckets) != 11 {
		t.Fatalf("got %d buckets, want 11", len(resp.Buckets))
	}
	if resp.Buckets[0].Bucket != "ai_auto" || resp.Buckets[0].Group != "ai" || resp.Buckets[0].TodayAttempts != 777 || resp.Buckets[0].ActiveLeases != 1 || resp.Buckets[0].Overridden {
		t.Fatalf("unexpected ai_auto bucket: %+v", resp.Buckets[0])
	}
	if resp.Buckets[3].Bucket != "subscription_fetch" || resp.Buckets[3].Group != "system" {
		t.Fatalf("unexpected 4th bucket: %+v", resp.Buckets[3])
	}
	wantRemaining := max(0, resp.Buckets[0].Effective.GlobalDaily-777)
	if resp.AIBacklog.SummaryQuotaDeferred != 2 || resp.AIBacklog.SummaryReadyPending != 1 || resp.AIBacklog.ClassificationQuotaDeferred != 1 || resp.AIBacklog.AIAutoRemainingToday != wantRemaining {
		t.Fatalf("unexpected initial ai_backlog: %+v (want remaining=%d)", resp.AIBacklog, wantRemaining)
	}

	// 2. Validation errors -> 400.
	do("PUT", `{"revision":0,"overrides":{"unknown":{"global_daily":100,"daily":10,"global_concurrent":2,"concurrent":1}}}`, 400)
	do("PUT", `{"revision":0,"overrides":{"ai_auto":{"global_daily":100,"daily":200,"global_concurrent":2,"concurrent":1}}}`, 400)
	do("PUT", `{"revision":0,"overrides":{"ai_auto":{"global_daily":100,"daily":10,"global_concurrent":2,"concurrent":3}}}`, 400)
	do("PUT", `{"revision":0,"overrides":{"ai_auto":{"global_daily":0,"daily":10,"global_concurrent":2,"concurrent":1}}}`, 400)
	do("PUT", `{"revision":0,"unknown_field":1}`, 400)

	// 3. Valid PUT updates both AI and system buckets and increments revision.
	w = do("PUT", `{"revision":0,"overrides":{"ai_auto":{"global_daily":2000,"daily":1000,"global_concurrent":4,"concurrent":2},"subscription_fetch":{"global_daily":9000,"daily":800,"global_concurrent":8,"concurrent":3},"ai_manual":null}}`, 200)
	var updated AdminAIBudgetsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Revision != 1 {
		t.Fatalf("revision=%d want 1", updated.Revision)
	}
	if !updated.Buckets[0].Overridden || updated.Buckets[0].Effective.GlobalDaily != 2000 || updated.Buckets[0].Default.GlobalDaily != 10000 || updated.Buckets[0].Default.Daily != 1000 {
		t.Fatalf("ai_auto not updated properly: %+v", updated.Buckets[0])
	}
	if updated.Buckets[1].Overridden {
		t.Fatalf("ai_manual should not be overridden: %+v", updated.Buckets[1])
	}
	if !updated.Buckets[3].Overridden || updated.Buckets[3].Effective.GlobalDaily != 9000 {
		t.Fatalf("subscription_fetch not updated properly: %+v", updated.Buckets[3])
	}
	if updated.AIBacklog.AIAutoRemainingToday != 2000-777 {
		t.Fatalf("expected ai_auto_remaining_today=%d after raising global_daily, got %+v", 2000-777, updated.AIBacklog)
	}

	// 3b. Release backlog validation errors -> 400 with Chinese message.
	wErr := doPath("POST", "/api/admin/ai/budgets/release-backlog", `{"task":"unknown","limit":10}`, 400)
	if !strings.Contains(wErr.Body.String(), "不支持") {
		t.Fatalf("expected Chinese error for invalid task: %s", wErr.Body.String())
	}
	wErr = doPath("POST", "/api/admin/ai/budgets/release-backlog", `{"task":"summary","limit":0}`, 400)
	if !strings.Contains(wErr.Body.String(), "1～5000") {
		t.Fatalf("expected Chinese range error for limit=0: %s", wErr.Body.String())
	}
	doPath("POST", "/api/admin/ai/budgets/release-backlog", `{"task":"summary","limit":5001}`, 400)
	doPath("POST", "/api/admin/ai/budgets/release-backlog", `{"task":"summary","limit":10,"extra":1}`, 400)

	// 3c. Release backlog with empty task defaults to "summary" and respects limit=1.
	w = doPath("POST", "/api/admin/ai/budgets/release-backlog", `{"limit":1}`, 200)
	var rel1 ReleaseAIBacklogResponse
	if err := json.Unmarshal(w.Body.Bytes(), &rel1); err != nil {
		t.Fatal(err)
	}
	if rel1.ReleasedSummary != 1 || rel1.ReleasedClassification != 0 {
		t.Fatalf("unexpected release 1 counts: %+v", rel1)
	}
	if rel1.AIBacklog.SummaryQuotaDeferred != 1 || rel1.AIBacklog.SummaryReadyPending != 2 || rel1.AIBacklog.ClassificationQuotaDeferred != 1 || rel1.AIBacklog.AIAutoRemainingToday != 2000-777 {
		t.Fatalf("unexpected ai_backlog after release 1: %+v", rel1.AIBacklog)
	}

	// 3d. Release remaining with task="both".
	w = doPath("POST", "/api/admin/ai/budgets/release-backlog", `{"task":"both","limit":50}`, 200)
	var rel2 ReleaseAIBacklogResponse
	if err := json.Unmarshal(w.Body.Bytes(), &rel2); err != nil {
		t.Fatal(err)
	}
	if rel2.ReleasedSummary != 1 || rel2.ReleasedClassification != 1 {
		t.Fatalf("unexpected release 2 counts: %+v", rel2)
	}
	if rel2.AIBacklog.SummaryQuotaDeferred != 0 || rel2.AIBacklog.SummaryReadyPending != 3 || rel2.AIBacklog.ClassificationQuotaDeferred != 0 {
		t.Fatalf("unexpected ai_backlog after release 2: %+v", rel2.AIBacklog)
	}

	// 4. Stale revision -> 409 Conflict with Chinese error message.
	w = do("PUT", `{"revision":0,"overrides":{}}`, 409)
	if !strings.Contains(w.Body.String(), "配置已被其他管理员更新，请刷新后重试") {
		t.Fatalf("unexpected 409 body: %s", w.Body.String())
	}

	// 5. Resetting bucket with null reverts it.
	w = do("PUT", `{"revision":1,"overrides":{"ai_auto":null,"subscription_fetch":null}}`, 200)
	var reset AdminAIBudgetsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &reset); err != nil {
		t.Fatal(err)
	}
	if reset.Revision != 2 || reset.Buckets[0].Overridden || reset.Buckets[3].Overridden {
		t.Fatalf("buckets not reset: %+v", reset)
	}

	// 6. Auth checks: non-admin -> 403, unauthenticated -> 401.
	if _, err := db.Exec(`UPDATE users SET is_admin=false WHERE id=$1`, adminID); err != nil {
		t.Fatal(err)
	}
	do("GET", "", 403)
	do("PUT", `{"revision":2,"overrides":{}}`, 403)
	doPath("POST", "/api/admin/ai/budgets/release-backlog", `{"task":"summary","limit":10}`, 403)

	userID = 0
	do("GET", "", 401)
	do("PUT", `{"revision":2,"overrides":{}}`, 401)
	doPath("POST", "/api/admin/ai/budgets/release-backlog", `{"task":"summary","limit":10}`, 401)
}
