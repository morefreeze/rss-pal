package repository_test

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/bytedance/rss-pal/internal/repository/testdb"
)

// rlsFixture stages two users with distinct private feeds (owner_id set)
// plus one shared feed (owner_id NULL) and one article in each feed.
// privDB bypasses RLS (used to seed cross-user data); appDB is bound to
// the rsspal_app role and is subject to migration 033's policies.
type rlsFixture struct {
	privDB                                 *sql.DB
	appDB                                  *sql.DB
	userA, userB                           int
	privateFeedA, privateFeedB, sharedFeed int
	articleA, articleB, articleShared      int
}

func newRLSFixture(t *testing.T) (*rlsFixture, func()) {
	t.Helper()
	privDB, schema, cleanupSchema := testdb.NewWithSchema(t)
	appDB, cleanupApp := testdb.NewAsApp(t, schema)
	f := &rlsFixture{privDB: privDB, appDB: appDB}

	if err := privDB.QueryRow(`INSERT INTO users (username, password_hash) VALUES ('a', 'x') RETURNING id`).Scan(&f.userA); err != nil {
		t.Fatalf("seed userA: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO users (username, password_hash) VALUES ('b', 'y') RETURNING id`).Scan(&f.userB); err != nil {
		t.Fatalf("seed userB: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO feeds (url, title, owner_id) VALUES ('http://a', 'A', $1) RETURNING id`, f.userA).Scan(&f.privateFeedA); err != nil {
		t.Fatalf("seed feedA: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO feeds (url, title, owner_id) VALUES ('http://b', 'B', $1) RETURNING id`, f.userB).Scan(&f.privateFeedB); err != nil {
		t.Fatalf("seed feedB: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO feeds (url, title) VALUES ('http://s', 'S') RETURNING id`).Scan(&f.sharedFeed); err != nil {
		t.Fatalf("seed sharedFeed: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO articles (feed_id, title, url, published_at) VALUES ($1, 'a1', 'http://a/1', NOW()) RETURNING id`, f.privateFeedA).Scan(&f.articleA); err != nil {
		t.Fatalf("seed articleA: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO articles (feed_id, title, url, published_at) VALUES ($1, 'b1', 'http://b/1', NOW()) RETURNING id`, f.privateFeedB).Scan(&f.articleB); err != nil {
		t.Fatalf("seed articleB: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO articles (feed_id, title, url, published_at) VALUES ($1, 's1', 'http://s/1', NOW()) RETURNING id`, f.sharedFeed).Scan(&f.articleShared); err != nil {
		t.Fatalf("seed articleShared: %v", err)
	}
	var providerID, sourceID int
	if err := privDB.QueryRow(`INSERT INTO recommended_feeds (url, title, category, language, normalized_url) VALUES ('https://Example.test/feed', 'fixture', 'test', 'en', 'https://example.test/feed') RETURNING id`).Scan(&sourceID); err != nil {
		t.Fatalf("seed recommended source: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO explore_registry_providers (provider_key, provider_kind, endpoint, sync_interval_minutes) VALUES ('rls-fixture', 'opml', 'https://example.test/fixture', 360) RETURNING id`).Scan(&providerID); err != nil {
		t.Fatalf("seed explore provider: %v", err)
	}
	if _, err := privDB.Exec(`INSERT INTO explore_source_observations (provider_id, source_id, external_key) VALUES ($1, $2, 'fixture')`, providerID, sourceID); err != nil {
		t.Fatalf("seed explore source: %v", err)
	}
	if _, err := privDB.Exec(`INSERT INTO explore_articles (source_id, title, url, normalized_url) VALUES ($1, 'fixture article', 'https://example.test/article', 'https://example.test/article')`, sourceID); err != nil {
		t.Fatalf("seed explore article: %v", err)
	}
	return f, func() { cleanupApp(); cleanupSchema() }
}

// asUser runs fn inside a tx on appDB with app.user_id = uid set via
// set_config(..., true) — i.e. SET LOCAL, scoped to the tx. The tx is
// rolled back on return so each test stays hermetic.
func (f *rlsFixture) asUser(t *testing.T, uid int, fn func(*sql.Tx)) {
	t.Helper()
	tx, err := f.appDB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`SELECT set_config('app.user_id', $1, true)`, uid); err != nil {
		t.Fatalf("set_config: %v", err)
	}
	fn(tx)
}

// seedUserScopedRow inserts a row using the privileged DB. Failure is fatal
// because the matrix tests cannot prove isolation if the seed itself was
// rejected.
func seedUserScopedRow(t *testing.T, privDB *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := privDB.Exec(query, args...); err != nil {
		t.Fatalf("seed row: %v\nSQL: %s", err, query)
	}
}

// ----------------------------------------------------------------------------
// feeds + articles: shared-but-owned matrix.
// ----------------------------------------------------------------------------

func TestRLS_FeedbackAnonymousParentAndPrivileges(t *testing.T) {
	f, cleanup := newRLSFixture(t)
	defer cleanup()
	var own, other, anonymous int
	for _, row := range []struct {
		uid any
		id  *int
	}{{f.userA, &own}, {f.userB, &other}, {nil, &anonymous}} {
		if err := f.privDB.QueryRow(`INSERT INTO user_feedback(user_id,category,content) VALUES($1,'bug','body') RETURNING id`, row.uid).Scan(row.id); err != nil {
			t.Fatal(err)
		}
		seedUserScopedRow(t, f.privDB, `INSERT INTO user_feedback_attachments(feedback_id,user_id,storage_key,content_type,size_bytes) VALUES($1,$2,'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.png','image/png',10)`, *row.id, row.uid)
	}
	// Matching user_id on an attachment alone must never bypass parent visibility.
	seedUserScopedRow(t, f.privDB, `INSERT INTO user_feedback_attachments(feedback_id,user_id,storage_key,content_type,size_bytes) VALUES($1,$2,'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.png','image/png',10)`, anonymous, f.userA)
	for _, table := range []string{"user_feedback", "user_feedback_attachments"} {
		f.asUser(t, f.userA, func(tx *sql.Tx) {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil || n != 1 {
				t.Fatalf("%s count=%d err=%v", table, n, err)
			}
			var forced, enabled bool
			if err := tx.QueryRow(`SELECT relrowsecurity,relforcerowsecurity FROM pg_class WHERE oid=$1::regclass`, table).Scan(&enabled, &forced); err != nil || !enabled || !forced {
				t.Fatalf("RLS %s %v", table, err)
			}
		})
		for _, operation := range []string{"UPDATE", "DELETE"} {
			f.asUser(t, f.userA, func(tx *sql.Tx) {
				var granted bool
				if err := tx.QueryRow(`SELECT has_table_privilege(current_user,$1,$2)`, table, operation).Scan(&granted); err != nil || granted {
					t.Fatalf("granted %s on %s: %v", operation, table, err)
				}
				query := `DELETE FROM ` + table
				if operation == "UPDATE" {
					query = `UPDATE ` + table + ` SET user_id=user_id`
				}
				if _, err := tx.Exec(query); err == nil {
					t.Fatalf("%s accepted", query)
				}
			})
		}
	}
	for _, parent := range []int{other, anonymous} {
		f.asUser(t, f.userA, func(tx *sql.Tx) {
			if _, err := tx.Exec(`INSERT INTO user_feedback_attachments(feedback_id,user_id,storage_key,content_type,size_bytes) VALUES($1,$2,'cccccccccccccccccccccccccccccccc.png','image/png',10)`, parent, f.userA); err == nil {
				t.Fatal("attached to invisible parent")
			}
		})
	}
	f.asUser(t, f.userA, func(tx *sql.Tx) {
		if _, err := tx.Exec(`INSERT INTO user_feedback(user_id,category,content) VALUES(NULL,'bug','anonymous')`); err == nil {
			t.Fatal("app inserted anonymous feedback")
		}
	})
}

// Re-running 084 must keep data, policies, FORCE RLS and least-privilege grants.
func TestRLS_FeedbackMigrationIdempotent(t *testing.T) {
	f, cleanup := newRLSFixture(t)
	defer cleanup()
	var id int
	if err := f.privDB.QueryRow(`INSERT INTO user_feedback(user_id,category,content) VALUES($1,'bug','kept') RETURNING id`, f.userA).Scan(&id); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		t.Helper()
		var s string
		if err := f.privDB.QueryRow(`SELECT jsonb_build_object(
'policies', (SELECT jsonb_agg(jsonb_build_array(tablename,policyname,qual,with_check) ORDER BY tablename,policyname) FROM pg_policies WHERE schemaname=current_schema() AND tablename LIKE 'user_feedback%'),
'flags', (SELECT jsonb_agg(jsonb_build_array(relname,relrowsecurity,relforcerowsecurity) ORDER BY relname) FROM pg_class WHERE relnamespace=current_schema()::regnamespace AND relname LIKE 'user_feedback%' AND relkind='r'),
'grants', (SELECT jsonb_agg(jsonb_build_array(table_name,privilege_type) ORDER BY table_name,privilege_type) FROM information_schema.role_table_grants WHERE table_schema=current_schema() AND grantee='rsspal_app' AND table_name LIKE 'user_feedback%'))::text`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := state()
	for i := 0; i < 2; i++ {
		if err := testdb.ExecuteMigrationFile(f.privDB, "084_user_feedback.sql"); err != nil {
			t.Fatalf("rerun %d: %v", i, err)
		}
	}
	if after := state(); after != before {
		t.Fatalf("migration rerun changed security state:\n%s\n%s", before, after)
	}
	f.asUser(t, f.userA, func(tx *sql.Tx) {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM user_feedback WHERE id=$1`, id).Scan(&n); err != nil || n != 1 {
			t.Fatalf("row lost: n=%d err=%v", n, err)
		}
	})
}

func TestRLS_Feeds_ScopedByOwner(t *testing.T) {
	f, cleanup := newRLSFixture(t)
	defer cleanup()

	f.asUser(t, f.userA, func(tx *sql.Tx) {
		rows, err := tx.Query(`SELECT id FROM feeds ORDER BY id`)
		if err != nil {
			t.Fatalf("query: %v", err)
		}
		defer rows.Close()
		seen := map[int]bool{}
		for rows.Next() {
			var id int
			if err := rows.Scan(&id); err != nil {
				t.Fatalf("scan: %v", err)
			}
			seen[id] = true
		}
		if seen[f.privateFeedB] {
			t.Errorf("userA leaked privateFeedB (id=%d)", f.privateFeedB)
		}
		if !seen[f.privateFeedA] {
			t.Errorf("userA missing own privateFeedA (id=%d): seen=%v", f.privateFeedA, seen)
		}
		if seen[f.sharedFeed] {
			t.Errorf("userA leaked unowned feed (id=%d): seen=%v", f.sharedFeed, seen)
		}
	})
}

func TestRLS_Articles_ScopedByFeedOwner(t *testing.T) {
	f, cleanup := newRLSFixture(t)
	defer cleanup()

	f.asUser(t, f.userB, func(tx *sql.Tx) {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM articles WHERE id = $1`, f.articleA).Scan(&n); err != nil {
			t.Fatalf("count articleA: %v", err)
		}
		if n != 0 {
			t.Errorf("userB sees userA's private article (count=%d)", n)
		}
		if err := tx.QueryRow(`SELECT COUNT(*) FROM articles WHERE id = $1`, f.articleShared).Scan(&n); err != nil {
			t.Fatalf("count articleShared: %v", err)
		}
		if n != 0 {
			t.Errorf("userB leaked unowned article (count=%d)", n)
		}
		if err := tx.QueryRow(`SELECT COUNT(*) FROM articles WHERE id = $1`, f.articleB).Scan(&n); err != nil {
			t.Fatalf("count articleB: %v", err)
		}
		if n != 1 {
			t.Errorf("userB cannot see own articleB (count=%d)", n)
		}
	})
}

// ----------------------------------------------------------------------------
// Private tables: scoped by user_id.
//
// For each table the seed inserts one row each for userA + userB via the
// privileged DB, then asserts the appDB tx bound to userA sees exactly the
// single A row. $1 = an article id (used by article-FK tables to vary the
// row across users) and $2 = the user id.
// ----------------------------------------------------------------------------

func TestRLS_PrivateTablesAreScoped(t *testing.T) {
	cases := []struct {
		name     string
		seedSQL  string
		countSQL string
	}{
		{
			name:     "user_feedback",
			seedSQL:  `INSERT INTO user_feedback(user_id,category,content) VALUES($2,'bug','feedback-' || $1::text)`,
			countSQL: `SELECT COUNT(*) FROM user_feedback`,
		},
		{
			name: "user_feedback_attachments",
			seedSQL: `WITH f AS (INSERT INTO user_feedback(user_id,category,content) VALUES($2,'bug','feedback-' || $1::text) RETURNING id)
			INSERT INTO user_feedback_attachments(feedback_id,user_id,storage_key,content_type,size_bytes) SELECT id,$2,'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.png','image/png',10 FROM f`,
			countSQL: `SELECT COUNT(*) FROM user_feedback_attachments`,
		},
		{
			name:     "reading_progress",
			seedSQL:  `INSERT INTO reading_progress (article_id, scroll_position, user_id) VALUES ($1, 0.5, $2)`,
			countSQL: `SELECT COUNT(*) FROM reading_progress`,
		},
		{
			name:     "reading_history",
			seedSQL:  `INSERT INTO reading_history (article_id, user_id) VALUES ($1, $2)`,
			countSQL: `SELECT COUNT(*) FROM reading_history`,
		},
		{
			name:     "playback_progress",
			seedSQL:  `INSERT INTO playback_progress (article_id, position_seconds, user_id) VALUES ($1, 30, $2)`,
			countSQL: `SELECT COUNT(*) FROM playback_progress`,
		},
		{
			name:     "hidden_articles",
			seedSQL:  `INSERT INTO hidden_articles (article_id, user_id) VALUES ($1, $2)`,
			countSQL: `SELECT COUNT(*) FROM hidden_articles`,
		},
		{
			name:     "article_events",
			seedSQL:  `INSERT INTO article_events (article_id, user_id, event_type, occurred_at) VALUES ($1, $2, 'read', NOW())`,
			countSQL: `SELECT COUNT(*) FROM article_events`,
		},
		{
			name:     "user_tags",
			seedSQL:  `INSERT INTO user_tags (user_id, name) VALUES ($2, 'tag-' || $1::text)`,
			countSQL: `SELECT COUNT(*) FROM user_tags`,
		},
		{
			name:     "interest_topics",
			seedSQL:  `INSERT INTO interest_topics (user_id, topic, weight) VALUES ($2, 'topic-' || $1::text, 1.0)`,
			countSQL: `SELECT COUNT(*) FROM interest_topics`,
		},
		{
			name:     "interest_tags",
			seedSQL:  `INSERT INTO interest_tags (user_id, tag, weight) VALUES ($2, 'tag-' || $1::text, 1.0)`,
			countSQL: `SELECT COUNT(*) FROM interest_tags`,
		},
		{
			name:     "interest_categories",
			seedSQL:  `INSERT INTO interest_categories (user_id, category, weight) VALUES ($2, 'cat-' || $1::text, 1.0)`,
			countSQL: `SELECT COUNT(*) FROM interest_categories`,
		},
		{
			name:     "explore_batches",
			seedSQL:  `INSERT INTO explore_batches (user_id, slot_at, status) VALUES ($2, NOW() + $1::integer * INTERVAL '0 seconds', 'pending')`,
			countSQL: `SELECT COUNT(*) FROM explore_batches`,
		},
		{
			name: "explore_batch_sources",
			seedSQL: `WITH b AS (INSERT INTO explore_batches (user_id, slot_at, status) VALUES ($2, NOW() + $1::integer * INTERVAL '0 seconds', 'pending') RETURNING id)
				INSERT INTO explore_batch_sources (user_id, batch_id, source_id, rank, score)
				SELECT $2, b.id, s.id, 1, 1.0 FROM b
				CROSS JOIN (SELECT id FROM recommended_feeds ORDER BY id LIMIT 1) s
				LIMIT 1`,
			countSQL: `SELECT COUNT(*) FROM explore_batch_sources`,
		},
		{
			name:     "article_capture_notes",
			seedSQL:  `INSERT INTO article_capture_notes (article_id,user_id,capture_note) VALUES ($1,$2,'private')`,
			countSQL: `SELECT COUNT(*) FROM article_capture_notes`,
		},
		{
			name: "explore_feedback",
			seedSQL: `INSERT INTO explore_feedback (user_id, source_id, feedback_type)
				SELECT $2, id, 'hide_source' FROM recommended_feeds WHERE $1::integer IS NOT NULL ORDER BY id LIMIT 1`,
			countSQL: `SELECT COUNT(*) FROM explore_feedback`,
		},
		{
			name: "explore_article_events",
			seedSQL: `INSERT INTO explore_article_events (user_id, explore_article_id, event_type)
				SELECT $2, id, 'exposure' FROM explore_articles WHERE $1::integer IS NOT NULL ORDER BY id LIMIT 1`,
			countSQL: `SELECT COUNT(*) FROM explore_article_events`,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			f, cleanup := newRLSFixture(t)
			defer cleanup()

			seedUserScopedRow(t, f.privDB, tc.seedSQL, f.articleA, f.userA)
			seedUserScopedRow(t, f.privDB, tc.seedSQL, f.articleB, f.userB)

			// Sanity: priv connection must see both rows (RLS bypassed).
			var total int
			if err := f.privDB.QueryRow(tc.countSQL).Scan(&total); err != nil {
				t.Fatalf("priv count: %v", err)
			}
			if total != 2 {
				t.Fatalf("priv seed sanity: want 2 rows, got %d", total)
			}

			f.asUser(t, f.userA, func(tx *sql.Tx) {
				var n int
				if err := tx.QueryRow(tc.countSQL).Scan(&n); err != nil {
					t.Fatalf("scoped count: %v", err)
				}
				if n != 1 {
					t.Errorf("userA scoped: want 1, got %d", n)
				}
			})
		})
	}
}

// ----------------------------------------------------------------------------
// WITH CHECK: userA cannot forge a row carrying userB's id.
// ----------------------------------------------------------------------------

func TestRLS_InsertWithWrongUserIDIsBlocked(t *testing.T) {
	f, cleanup := newRLSFixture(t)
	defer cleanup()

	f.asUser(t, f.userA, func(tx *sql.Tx) {
		if _, err := tx.Exec(`INSERT INTO user_tags (user_id, name) VALUES ($1, 'forged')`, f.userB); err == nil {
			t.Fatalf("userA forging row for userB should fail RLS WITH CHECK, but insert succeeded")
		}
	})
}

// ----------------------------------------------------------------------------
// Fail-closed: with no app.user_id set, private tables return zero rows.
// ----------------------------------------------------------------------------

func TestRLS_NoUserIDSeesNothingPrivate(t *testing.T) {
	f, cleanup := newRLSFixture(t)
	defer cleanup()
	seedUserScopedRow(t, f.privDB,
		`INSERT INTO reading_progress (article_id, scroll_position, user_id) VALUES ($1, 0.5, $2)`,
		f.articleA, f.userA)

	tx, err := f.appDB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback()

	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM reading_progress`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Errorf("unset app.user_id leaks reading_progress (got %d rows)", n)
	}
}

func TestNewsletterRLS(t *testing.T) {
	db, schema, done := testdb.NewWithSchema(t)
	defer done()
	b, e := os.ReadFile("../../migrations/088_newsletter_workbench.sql")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(string(b)); e != nil {
		t.Fatal(e)
	}
	app, closeApp := testdb.NewAsApp(t, schema)
	defer closeApp()
	for _, pair := range [][2]string{
		{"newsletter_issues", "(issue_number,slug,title,period_start,period_end) values(1,'week','week',now(),now())"},
		{"newsletter_items", "(issue_id,url,normalized_url,title) values(1,'x','x','x')"},
		{"newsletter_candidate_states", "(normalized_url,url) values('x','x')"},
		{"newsletter_subscribers", "(email,normalized_email,unsubscribe_token) values('x','x','x')"},
	} {
		q := "insert into " + pair[0] + pair[1]
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
		var n int
		if e = app.QueryRow("select count(*) from " + pair[0]).Scan(&n); e != nil || n != 0 {
			t.Fatal(pair, n, e)
		}
		if _, e = app.Exec(q); e == nil || !strings.Contains(e.Error(), "row-level security") {
			t.Fatal(pair, e)
		}
	}
}
