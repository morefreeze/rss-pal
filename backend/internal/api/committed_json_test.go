package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func committedJSONContext(t *testing.T) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	// Only the presence of the key matters for deferral.
	c.Set(CtxKeyTx, struct{}{})
	return c, w
}

func TestCommittedJSONRejectionBodies(t *testing.T) {
	c, w := committedJSONContext(t)
	jsonAfterCommit(c, http.StatusCreated, gin.H{"ok": true})
	if w.Body.Len() != 0 {
		t.Fatal("response written before commit")
	}
	rejectCommittedJSON(c)
	if w.Code != 500 || w.Body.String() != `{"error":"保存失败，请重试；更改尚未确认保存"}` {
		t.Fatalf("legacy rejection %d %s", w.Code, w.Body.String())
	}

	c, w = committedJSONContext(t)
	jsonAfterCommitOrReject(c, http.StatusCreated, gin.H{"ok": true}, gin.H{"error": "失败", "code": "internal_error"})
	rejectCommittedJSON(c)
	if w.Code != 500 || w.Body.String() != `{"code":"internal_error","error":"失败"}` {
		t.Fatalf("custom rejection %d %s", w.Code, w.Body.String())
	}

	c, w = committedJSONContext(t)
	jsonAfterCommitOrReject(c, http.StatusCreated, gin.H{"ok": true}, gin.H{"code": "x"})
	writeCommittedJSON(c)
	if w.Code != 201 || w.Body.String() != `{"ok":true}` {
		t.Fatalf("commit %d %s", w.Code, w.Body.String())
	}
}

func TestCommittedJSONWithoutTransactionWritesImmediately(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	jsonAfterCommitOrReject(c, http.StatusCreated, gin.H{"ok": true}, gin.H{"code": "x"})
	if w.Code != 201 || w.Body.String() != `{"ok":true}` {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}
