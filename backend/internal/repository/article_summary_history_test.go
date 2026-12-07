package repository

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/model"
)

func TestSummaryHistoryVersionsAndSnapshots(t *testing.T) {
	repo, db, feedID, id := seedLinkSetParent(t)
	var userID, templateID int
	if err := db.QueryRow(`INSERT INTO users(username,password_hash) VALUES('history','x') RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE feeds SET owner_id=$1 WHERE id=$2`, userID, feedID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE articles SET title='Title',content='body' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO summary_templates(user_id,name,brief_prompt,detailed_prompt) VALUES($1,'My template','brief','details') RETURNING id`, userID).Scan(&templateID); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("body"))
	generated := time.Date(2026, 12, 7, 1, 2, 3, 0, time.UTC)
	for i, tid := range []int{0, 0, templateID} {
		g := &model.SummaryGeneration{ContentHash: hex.EncodeToString(sum[:]), SourceTitle: "Title", GeneratedAt: generated.Add(time.Duration(i) * time.Second), EntryPoint: "test"}
		g.BindTemplate(tid, "brief", "details")
		token, err := repo.ClaimSummary(t.Context(), id, true)
		if err != nil {
			t.Fatal(err)
		}
		var ok bool
		if i == 1 {
			ok, err = repo.CompleteLocalSummary(id, token, "body", "brief1", "details1", "brief0", "details0", g)
		} else {
			ok, err = repo.CompleteSummary(id, token, "body", fmt.Sprint("brief", i), fmt.Sprint("details", i), g)
		}
		if err != nil || !ok {
			t.Fatalf("complete %d: %v %v", i, ok, err)
		}
	}
	items, err := repo.GetSummaryHistory(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("history: %+v", items)
	}
	if items[0].TemplateID == nil || *items[0].TemplateID != templateID || items[0].TemplateKey != fmt.Sprint("template:", templateID) || items[0].TemplateName != "My template" || items[0].Version != 1 || !items[0].CreatedAt.Equal(generated.Add(2*time.Second)) || items[0].EntryPoint != "test" {
		t.Fatalf("template snapshot: %+v", items[0])
	}
	if items[1].Version != 2 || items[2].Version != 1 || items[1].TemplateKey != "default" || items[1].TemplateName != "默认模板" || items[1].TemplateID != nil {
		t.Fatalf("default versions: %+v", items)
	}
	var owner int
	if err := db.QueryRow(`SELECT user_id FROM article_summary_history WHERE id=$1`, items[0].ID).Scan(&owner); err != nil || owner != userID {
		t.Fatalf("owner %d %v", owner, err)
	}
	if _, err := db.Exec(`DELETE FROM summary_templates WHERE id=$1`, templateID); err != nil {
		t.Fatal(err)
	}
	items, err = repo.GetSummaryHistory(id)
	if err != nil {
		t.Fatal(err)
	}
	if items[0].TemplateID != nil || items[0].TemplateKey == "default" || items[0].TemplateName != "My template" {
		t.Fatalf("deleted template snapshot: %+v", items[0])
	}
	if _, err := db.Exec(`UPDATE article_summary_history SET created_at=$1`, generated); err != nil {
		t.Fatal(err)
	}
	items, err = repo.GetSummaryHistory(id)
	if err != nil {
		t.Fatal(err)
	}
	if items[0].ID < items[1].ID || items[1].ID < items[2].ID {
		t.Fatalf("tie ordering: %+v", items)
	}
	empty, err := repo.GetSummaryHistory(-1)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty: %#v %v", empty, err)
	}
}

func TestSummaryHistoryRejectedWritesAreNotRecorded(t *testing.T) {
	repo, db, _, id := seedLinkSetParent(t)
	if _, err := db.Exec(`UPDATE articles SET content='body',summary_brief='prior',summary_detailed='prior' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	token, err := repo.ClaimSummary(t.Context(), id, true)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.CompleteSummary(id, token, "body", "", ""); err == nil || ok {
		t.Fatal("empty result accepted")
	}
	if ok, err := repo.CompleteSummary(id, token, "stale body", "new", "new"); err != nil || ok {
		t.Fatalf("stale content: %v %v", ok, err)
	}
	if ok, err := repo.CompleteLocalSummary(id, token, "body", "new", "new", "stale", "stale"); err != nil || ok {
		t.Fatalf("stale prior: %v %v", ok, err)
	}
	if ok, err := repo.CompleteSummary(id, "wrong lease", "body", "new", "new"); err != nil || ok {
		t.Fatalf("stale lease: %v %v", ok, err)
	}
	items, err := repo.GetSummaryHistory(id)
	if err != nil || len(items) != 0 {
		t.Fatalf("rejected history: %+v %v", items, err)
	}
	// A history insert failure must roll back both article and lease updates.
	if _, err := db.Exec(`ALTER TABLE article_summary_history ADD CONSTRAINT reject_test CHECK (entry_point='impossible')`); err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.CompleteSummary(id, token, "body", "new", "new"); err == nil || ok {
		t.Fatalf("history failure: %v %v", ok, err)
	}
	var brief, state string
	if err := db.QueryRow(`SELECT a.summary_brief,j.state FROM articles a JOIN article_summary_jobs j ON j.article_id=a.id WHERE a.id=$1`, id).Scan(&brief, &state); err != nil || brief != "prior" || state != "running" {
		t.Fatalf("not atomic: %s %s %v", brief, state, err)
	}
}

func TestSummaryHistoryConcurrentCompletion(t *testing.T) {
	repo, db, _, id := seedLinkSetParent(t)
	if _, err := db.Exec(`UPDATE articles SET content='body' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	for version := 1; version <= 2; version++ {
		token, err := repo.ClaimSummary(t.Context(), id, true)
		if err != nil {
			t.Fatal(err)
		}
		type result struct {
			saved bool
			err   error
		}
		results := make(chan result, 2)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				saved, err := repo.CompleteSummary(id, token, "body", "brief", "details")
				results <- result{saved, err}
			}()
		}
		close(start)
		wg.Wait()
		close(results)
		accepted := 0
		for r := range results {
			if r.err != nil {
				t.Fatal(r.err)
			}
			if r.saved {
				accepted++
			}
		}
		if accepted != 1 {
			t.Fatalf("accepted %d duplicate completions", accepted)
		}
		items, err := repo.GetSummaryHistory(id)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != version || items[0].Version != version || items[0].CreatedAt.IsZero() {
			t.Fatalf("history: %+v", items)
		}
	}
}
