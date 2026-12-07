package repository

import (
	"context"
	"testing"

	"github.com/bytedance/rss-pal/internal/repository/testdb"
)

func TestSharedAIWorkerOnlyRLSAndExpiry(t *testing.T) {
	db, schema, cleanup := testdb.NewWithSchema(t)
	defer cleanup()
	ctx := context.Background()
	r := NewArticleRepository(db)
	if err := r.WriteSharedAI(ctx, "key", []byte(`{"brief":"public"}`)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := testdb.ExecuteMigrationFile(db, "048_shared_fetch_ai_reuse.sql"); err != nil {
			t.Fatal(err)
		}
	}
	app, closeApp := testdb.NewAsApp(t, schema)
	defer closeApp()
	// Normal authenticated users cannot read or poison the public result pool.
	if _, err := db.Exec(`INSERT INTO users(id,username,password_hash) VALUES(1,'reader','x')`); err != nil {
		t.Fatal(err)
	}
	tx, err := app.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`SELECT set_config('app.user_id','1',true)`); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := tx.QueryRow(`SELECT count(*) FROM shared_default_ai_results`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("RLS exposed %d results: %v", count, err)
	}
	if _, err := tx.Exec(`INSERT INTO shared_default_ai_results(cache_key,result) VALUES('poison','{}')`); err == nil {
		t.Fatal("tenant wrote shared pool")
	}
	if data, err := r.ReadSharedAI(ctx, "key"); err != nil || len(data) == 0 {
		t.Fatalf("worker read %s %v", data, err)
	}
	if _, err := db.Exec(`UPDATE shared_default_ai_results SET expires_at=now()-interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if data, err := r.ReadSharedAI(ctx, "key"); err != nil || len(data) != 0 {
		t.Fatalf("expired cache %s %v", data, err)
	}
	if err := r.WriteSharedAI(ctx, "new", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM shared_default_ai_results`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expiry cleanup %d %v", count, err)
	}
}

func TestBackgroundAIEligibilityFailsClosed(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	for _, q := range []string{
		`INSERT INTO users(id,username,password_hash) VALUES(1,'reader','x')`,
		`INSERT INTO feeds(id,owner_id,url,title,feed_type) VALUES(1,1,'https://public.example/rss','Public','rss')`,
		`INSERT INTO articles(id,feed_id,title,url,content) VALUES(1,1,'Title','https://public.example/post','body')`,
		`INSERT INTO public_feed_catalog(title,url,category,published) VALUES('Public','https://public.example/rss','blog',true)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name, change string
		allowed      bool
	}{
		{"default", "SELECT 1", true},
		{"unpublished", `UPDATE public_feed_catalog SET published=false`, false},
		{"private token even in catalog", `UPDATE feeds SET url='https://public.example/rss?token=secret'; UPDATE public_feed_catalog SET url='https://public.example/rss?token=secret' WHERE url='https://public.example/rss'`, false},
		{"article token", `UPDATE articles SET url='https://public.example/post?secret=value'`, false},
		{"clip", `UPDATE articles SET is_clip=true`, false},
		{"html", `UPDATE feeds SET feed_type='html'`, false},
		{"legacy null feed type", `UPDATE feeds SET feed_type=NULL`, false},
		{"custom system style", `UPDATE users SET default_template_id=(SELECT min(id) FROM summary_templates WHERE is_system)`, false},
		{"personal model", `INSERT INTO user_ai_configs(user_id,api_key,model) VALUES(1,'','personal-model')`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.Exec(tc.change); err != nil {
				t.Fatal(err)
			}
			r := &ArticleRepository{db: tx}
			in, err := r.BackgroundAIInput(context.Background(), 1, "Title", "body")
			if err != nil {
				t.Fatal(err)
			}
			if in.PublicDefault != tc.allowed {
				t.Fatalf("eligible=%v", in.PublicDefault)
			}
		})
	}
	if _, err := NewArticleRepository(db).BackgroundAIInput(context.Background(), 1, "stale title", "body"); err == nil {
		t.Fatal("accepted stale input")
	}
}
