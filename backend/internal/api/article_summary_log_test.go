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
		if handler.streamSummary(c, id, &model.Article{ID: id, Title: "title", Content: "article body"}, svc, templateID, token) {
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
