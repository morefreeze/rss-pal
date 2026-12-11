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

	do := func(method, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/admin/ai/budgets", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s status=%d want=%d body=%s", method, w.Code, want, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("missing Cache-Control: no-store")
		}
		return w
	}

	// 1. GET returns all 11 buckets ordered by group (3 ai + 8 system) and live usage.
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

	// 2. Validation errors -> 400.
	do("PUT", `{"revision":0,"overrides":{"unknown":{"global_daily":100,"daily":10,"global_concurrent":2,"concurrent":1}}}`, 400)
	do("PUT", `{"revision":0,"overrides":{"ai_auto":{"global_daily":100,"daily":200,"global_concurrent":2,"concurrent":1}}}`, 400)
	do("PUT", `{"revision":0,"overrides":{"ai_auto":{"global_daily":100,"daily":10,"global_concurrent":2,"concurrent":3}}}`, 400)
	do("PUT", `{"revision":0,"overrides":{"ai_auto":{"global_daily":0,"daily":10,"global_concurrent":2,"concurrent":1}}}`, 400)
	do("PUT", `{"revision":0,"unknown_field":1}`, 400)

	// 3. Valid PUT updates both AI and system buckets and increments revision.
	w = do("PUT", `{"revision":0,"overrides":{"ai_auto":{"global_daily":2000,"daily":100,"global_concurrent":4,"concurrent":2},"subscription_fetch":{"global_daily":9000,"daily":800,"global_concurrent":8,"concurrent":3},"ai_manual":null}}`, 200)
	var updated AdminAIBudgetsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Revision != 1 {
		t.Fatalf("revision=%d want 1", updated.Revision)
	}
	if !updated.Buckets[0].Overridden || updated.Buckets[0].Effective.GlobalDaily != 2000 || updated.Buckets[0].Default.GlobalDaily != 1000 {
		t.Fatalf("ai_auto not updated properly: %+v", updated.Buckets[0])
	}
	if updated.Buckets[1].Overridden {
		t.Fatalf("ai_manual should not be overridden: %+v", updated.Buckets[1])
	}
	if !updated.Buckets[3].Overridden || updated.Buckets[3].Effective.GlobalDaily != 9000 {
		t.Fatalf("subscription_fetch not updated properly: %+v", updated.Buckets[3])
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

	userID = 0
	do("GET", "", 401)
	do("PUT", `{"revision":2,"overrides":{}}`, 401)
}
