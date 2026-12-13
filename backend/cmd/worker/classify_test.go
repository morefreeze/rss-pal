package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bytedance/rss-pal/internal/ai"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/lib/pq"
)

func TestRunClassifyCycleSkipsPersistAndPropagationOnEmptyCategory(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()

	var userID, feedID int
	if err := db.QueryRow(`INSERT INTO users(username,password_hash) VALUES('cls-guard','x') RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO feeds(owner_id,url,title,feed_type) VALUES($1,'https://cls-guard.example/rss','guard','rss') RETURNING id`, userID).Scan(&feedID); err != nil {
		t.Fatal(err)
	}
	art := &model.Article{
		FeedID:  feedID,
		Title:   "Ace Music V1 Flash",
		URL:     "https://cls-guard.example/article",
		Content: "Detailed body about ACE Music V1 Flash.",
	}
	articleRepo := repository.NewArticleRepository(db)
	if err := articleRepo.Create(art); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO user_preferences(user_id,article_id,signal_type,signal_value) VALUES($1,$2,'like',1)`, userID, art.ID); err != nil {
		t.Fatal(err)
	}

	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"topic\":\"乱码主题\",\"tags\":[\"Viet2、TX CS就可以、WS\"],\"category\":\"\"}"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	s := ai.NewSummarizerWithModel("test-key", srv.URL, "glm-5.3-flash")
	prefRepo := repository.NewPreferenceRepository(db)

	runClassifyCycle(context.Background(), articleRepo, prefRepo, s, nil)

	if calls != 2 {
		t.Fatalf("calls=%d, want 2 (body + title-only fallback)", calls)
	}

	var topic, category sql.NullString
	var tags []string
	var attempts int
	var attemptedAt sql.NullTime
	if err := db.QueryRow(`SELECT topic, category, tags, classification_attempts, classification_attempted_at FROM articles WHERE id=$1`, art.ID).
		Scan(&topic, &category, pq.Array(&tags), &attempts, &attemptedAt); err != nil {
		t.Fatal(err)
	}
	if category.Valid || (topic.Valid && topic.String != "") || len(tags) > 0 {
		t.Fatalf("invalid classification polluted article row: topic=%+v category=%+v tags=%v", topic, category, tags)
	}
	if attempts != 1 || !attemptedAt.Valid {
		t.Fatalf("attempts=%d attemptedAt=%+v, want 1 attempt recorded for retry backoff", attempts, attemptedAt)
	}

	var topicCount, catCount, tagCount int
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM interest_topics WHERE user_id=$1), (SELECT count(*) FROM interest_categories WHERE user_id=$1), (SELECT count(*) FROM interest_tags WHERE user_id=$1)`, userID).
		Scan(&topicCount, &catCount, &tagCount); err != nil {
		t.Fatal(err)
	}
	if topicCount != 0 || catCount != 0 || tagCount != 0 {
		t.Fatalf("invalid classification polluted user preferences: topics=%d categories=%d tags=%d", topicCount, catCount, tagCount)
	}
}

func TestRunClassifyCycleRecoversViaTitleFallback(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()

	var userID, feedID int
	if err := db.QueryRow(`INSERT INTO users(username,password_hash) VALUES('cls-recover','x') RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO feeds(owner_id,url,title,feed_type) VALUES($1,'https://cls-recover.example/rss','recover','rss') RETURNING id`, userID).Scan(&feedID); err != nil {
		t.Fatal(err)
	}
	art := &model.Article{
		FeedID:  feedID,
		Title:   "Ace Music V1 Flash",
		URL:     "https://cls-recover.example/article",
		Content: strings.Repeat("音乐生成正文", 3000),
	}
	articleRepo := repository.NewArticleRepository(db)
	if err := articleRepo.Create(art); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO user_preferences(user_id,article_id,signal_type,signal_value) VALUES($1,$2,'like',1)`, userID, art.ID); err != nil {
		t.Fatal(err)
	}

	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Model != "glm-5.3-flash" {
			t.Errorf("call %d routed to %q, want glm-5.3-flash", calls, req.Model)
		}
		if calls == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"topic\":\"\",\"tags\":[],\"category\":\"\"}"},"finish_reason":"stop"}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"topic\":\"AI\",\"tags\":[\"ACE Music\",\"音乐生成\"],\"category\":\"ai\"}"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	s := ai.NewSummarizerWithModel("test-key", srv.URL, "glm-5.3-flash")
	prefRepo := repository.NewPreferenceRepository(db)

	runClassifyCycle(context.Background(), articleRepo, prefRepo, s, nil)

	if calls != 2 {
		t.Fatalf("calls=%d, want 2", calls)
	}

	var topic, category string
	var tags []string
	if err := db.QueryRow(`SELECT topic, category, tags FROM articles WHERE id=$1`, art.ID).
		Scan(&topic, &category, pq.Array(&tags)); err != nil {
		t.Fatal(err)
	}
	if topic != "AI" || category != "ai" || len(tags) != 2 {
		t.Fatalf("unexpected persisted classification: topic=%q category=%q tags=%v", topic, category, tags)
	}

	var topicCount, catCount, tagCount int
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM interest_topics WHERE user_id=$1), (SELECT count(*) FROM interest_categories WHERE user_id=$1), (SELECT count(*) FROM interest_tags WHERE user_id=$1)`, userID).
		Scan(&topicCount, &catCount, &tagCount); err != nil {
		t.Fatal(err)
	}
	if topicCount != 1 || catCount != 1 || tagCount != 2 {
		t.Fatalf("expected preferences populated: topics=%d categories=%d tags=%d", topicCount, catCount, tagCount)
	}
}
