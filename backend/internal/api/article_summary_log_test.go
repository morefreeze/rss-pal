package api

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bytedance/rss-pal/internal/ai"
	"github.com/bytedance/rss-pal/internal/airouting"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/service"
	"github.com/gin-gonic/gin"
)

func TestSummaryStreamLogsFailureWithoutRoutedCredentials(t *testing.T) {
	const routedKey = "routed-secret-api-key"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprintf(w, "invalid Authorization: %s", r.Header.Get("Authorization"))
	}))
	defer provider.Close()
	_, db, id := summaryTestRouter(t, provider.URL, false)
	repo := repository.NewArticleRepository(db)
	token, err := repo.ClaimSummary(context.Background(), id, true)
	if err != nil {
		t.Fatal(err)
	}
	var templateID int
	if err := db.QueryRow(`SELECT id FROM summary_templates WHERE is_system = TRUE ORDER BY id LIMIT 1`).Scan(&templateID); err != nil {
		t.Fatal(err)
	}
	summarizer := ai.NewSummarizerWithModel("original-key", provider.URL, "test-model")
	summarizer.SetArticleResolver(func(context.Context, int) (airouting.Target, error) {
		return airouting.Target{BaseURL: provider.URL, APIKey: routedKey, Model: "glm-5.3-flash"}, nil
	})
	svc := service.NewSummarizerService(summarizer)
	handler := &ArticleHandler{articleRepo: repo, templateRepo: repository.NewTemplateRepository(db)}
	router := gin.New()
	router.POST("/summary", func(c *gin.Context) {
		if handler.streamSummary(c, id, &model.Article{ID: id, Title: "title", Content: "article body"}, svc, templateID, token, nil) {
			t.Error("failed summary reported success")
		}
	})
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/summary", nil))
	want := fmt.Sprintf("summary stream failed article=%d template=%d:", id, templateID)
	if strings.Count(logs.String(), want) != 1 || !strings.Contains(logs.String(), "AI API error 401") {
		t.Fatalf("missing actionable failure log: %s", &logs)
	}
	if strings.Contains(logs.String(), routedKey) || strings.Contains(w.Body.String(), routedKey) {
		t.Fatal("stream failure exposed routed API key")
	}
	if !strings.Contains(w.Body.String(), `"type":"error"`) || strings.Contains(w.Body.String(), `"type":"done"`) {
		t.Fatalf("unexpected frames: %s", w.Body)
	}
	var summary, state string
	if err := db.QueryRow(`SELECT a.summary_brief,j.state FROM articles a JOIN article_summary_jobs j ON j.article_id=a.id WHERE a.id=$1`, id).Scan(&summary, &state); err != nil {
		t.Fatal(err)
	}
	if summary != "prior brief" || state != "failed" {
		t.Fatalf("summary=%q state=%q", summary, state)
	}
}

func TestSummaryStreamClientCancelDoesNotConsumeFailureBudget(t *testing.T) {
	started := make(chan struct{})
	unblock := make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-unblock:
		}
	}))
	defer func() {
		close(unblock)
		provider.Close()
	}()

	_, db, id := summaryTestRouter(t, provider.URL, false)
	repo := repository.NewArticleRepository(db)
	token, err := repo.ClaimSummary(context.Background(), id, true)
	if err != nil {
		t.Fatal(err)
	}
	summarizer := ai.NewSummarizerWithModel("key", provider.URL, "test-model")
	svc := service.NewSummarizerService(summarizer)
	handler := &ArticleHandler{articleRepo: repo, templateRepo: repository.NewTemplateRepository(db)}

	router := gin.New()
	router.POST("/summary", func(c *gin.Context) {
		if handler.streamSummary(c, id, &model.Article{ID: id, Title: "title", Content: "article body"}, svc, 0, token, nil) {
			t.Error("canceled summary reported success")
		}
	})

	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)

	reqCtx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/summary", nil).WithContext(reqCtx)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		router.ServeHTTP(w, req)
	}()
	<-started
	cancel()
	<-done

	if !strings.Contains(logs.String(), fmt.Sprintf("summary stream canceled article=%d", id)) {
		t.Fatalf("expected cancel log, got: %s", &logs)
	}
	var state string
	var attempts int
	if err := db.QueryRow(`SELECT state,attempts FROM article_summary_jobs WHERE article_id=$1`, id).Scan(&state, &attempts); err != nil {
		t.Fatal(err)
	}
	if state != "failed" || attempts != 0 {
		t.Fatalf("client cancel consumed failure budget: state=%q attempts=%d", state, attempts)
	}
}

func TestRLSTxMiddlewareClientDisconnectDoesNotLogCritical(t *testing.T) {
	_, db, _ := summaryTestRouter(t, "http://127.0.0.1:1", false)
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)

	reqCtx, cancel := context.WithCancel(context.Background())
	router := gin.New()
	router.POST("/stream", func(c *gin.Context) {
		c.Set("userID", 1)
		c.Next()
	}, RLSTxMiddleware(db), func(c *gin.Context) {
		c.Writer.WriteHeader(http.StatusOK)
		cancel()
		// Run a query on the canceled tx so database/sql's context rollback completes deterministically.
		_, _ = repository.NewArticleRepository(db).WithCtx(c).GetByID(1, 1)
	})

	req := httptest.NewRequest(http.MethodPost, "/stream", nil).WithContext(reqCtx)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if strings.Contains(logs.String(), "CRITICAL: rls: tx.Commit failed") {
		t.Fatalf("client disconnect logged CRITICAL: %s", &logs)
	}
}
