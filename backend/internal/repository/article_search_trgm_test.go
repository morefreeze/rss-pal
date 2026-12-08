package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/lib/pq"
)

// Keep the pre-084 query as a semantic and performance baseline.
const legacyArticleSearchSQL = `
SELECT a.id, a.feed_id, a.title, a.url, a.content, a.published_at, a.summary_brief, a.summary_detailed, a.fetched_at, a.word_count, a.reading_minutes, a.media_url, a.media_type, a.media_duration_seconds, f.title as feed_title,
       COALESCE(rp.is_completed, false) as is_read, a.links_extendable, a.parent_article_id, a.processing_state, COALESCE(a.processing_error, '') as processing_error, a.prerank_score, a.editor_note, a.kind
FROM articles a
JOIN feeds f ON a.feed_id = f.id
LEFT JOIN reading_progress rp ON a.id = rp.article_id AND rp.user_id = $2
LEFT JOIN hidden_articles ha ON a.id = ha.article_id AND ha.user_id = $2
WHERE f.owner_id = $2 AND ha.id IS NULL
  AND (a.title ILIKE $1 OR a.url ILIKE $1 OR a.summary_brief ILIKE $1 OR a.content ILIKE $1 OR f.title ILIKE $1 OR f.url ILIKE $1)
ORDER BY DATE_TRUNC('day', GREATEST(COALESCE(a.published_at, a.fetched_at), a.fetched_at - INTERVAL '7 days')) DESC,
         COALESCE(a.published_at, a.fetched_at) DESC
LIMIT $3`

func TestArticleSearchTrgmSemanticsAndRLS(t *testing.T) {
	db, schema, cleanup := testdb.NewWithSchema(t)
	defer cleanup()
	_, err := db.Exec(`
INSERT INTO users(id,username,password_hash) VALUES (1,'search-a','x'),(2,'search-b','x');
INSERT INTO feeds(id,url,title,owner_id) VALUES
 (1,'https://ordinary.test/feed','Ordinary',1),
 (2,'https://feedneedle.test/feed','Ordinary',1),
 (3,'https://other.test/feed','FeedNeedle',1),
 (4,'https://private.test/feed','FeedNeedle',2),
 (5,'https://unowned.test/feed','FeedNeedle',NULL);
INSERT INTO articles(id,feed_id,title,url,content,summary_brief,published_at,fetched_at) VALUES
 (1,1,'TitleNeedle 数据库 100%','https://ordinary.test/1',NULL,NULL,'2026-01-01','2026-01-01'),
 (2,1,'Normal','https://ordinary.test/urlneedle',NULL,NULL,'2026-01-02','2026-01-02'),
 (3,1,'Normal','https://ordinary.test/3',NULL,'SummaryNeedle','2026-01-03','2026-01-03'),
 (4,1,'Normal','https://ordinary.test/4','ContentNeedle',NULL,NULL,'2026-01-04'),
 (5,2,'Normal','https://ordinary.test/5',NULL,NULL,'2026-01-05','2026-01-05'),
 (6,3,'FeedNeedle','https://ordinary.test/6',NULL,NULL,'2026-01-06','2026-01-06'),
 (7,1,'HiddenNeedle','https://ordinary.test/7',NULL,NULL,'2026-01-07','2026-01-07'),
 (8,4,'PrivateNeedle 数据库','https://private.test/8','ContentNeedle','SummaryNeedle','2026-01-08','2026-01-08'),
 (9,5,'UnownedNeedle','https://unowned.test/9',NULL,NULL,'2026-01-09','2026-01-09'),
 (10,1,'科技周刊','https://ordinary.test/10',NULL,NULL,'2026-01-10','2026-01-10');
INSERT INTO hidden_articles(user_id,article_id) VALUES (1,7),(2,1);
INSERT INTO reading_progress(user_id,article_id,is_completed) VALUES (1,1,true),(2,2,true);`)
	if err != nil {
		t.Fatal(err)
	}
	app, closeApp := testdb.NewAsApp(t, schema)
	defer closeApp()
	tx, err := app.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`SELECT set_config('app.user_id','1',true)`); err != nil {
		t.Fatal(err)
	}
	for _, connection := range []struct {
		name string
		db   Querier
	}{{"privileged", db}, {"rls", tx}} {
		t.Run(connection.name, func(t *testing.T) {
			repo := &ArticleRepository{db: connection.db}
			for _, tc := range []struct {
				query string
				limit int
				want  []int
			}{
				{"needle", 20, []int{6, 5, 4, 3, 2, 1}},
				{"needle", 3, []int{6, 5, 4}},
				{"needle", 1, []int{6}},
				{"TiTlEnEeDlE", 20, []int{1}},
				{"urlneedle", 20, []int{2}},
				{"summaryneedle", 20, []int{3}},
				{"contentneedle", 20, []int{4}},
				{"feedneedle", 20, []int{6, 5}},
				{"数据库", 20, []int{1}},
				{"数据", 20, []int{1}},
				{"%", 20, []int{1}},
				{"Title_eedle", 20, []int{1}}, // preserve existing underscore wildcard semantics
				{"absentneedle", 20, nil},
				{"keji", 20, []int{10}},
			} {
				t.Run(fmt.Sprintf("%s/%d", tc.query, tc.limit), func(t *testing.T) {
					articles, err := repo.Search(tc.query, 1, tc.limit)
					if err != nil {
						t.Fatal(err)
					}
					var got []int
					for _, a := range articles {
						got = append(got, a.ID)
						if a.IsRead != (a.ID == 1) {
							t.Fatalf("article %d read overlay leaked: %v", a.ID, a.IsRead)
						}
					}
					if !reflect.DeepEqual(got, tc.want) {
						t.Fatalf("IDs=%v want=%v", got, tc.want)
					}
					if tc.query == "keji" {
						return // baseline SQL excludes the separately tested pinyin fallback
					}
					q := "%" + strings.ReplaceAll(tc.query, "%", "\\%") + "%"
					rows, err := connection.db.Query(legacyArticleSearchSQL, q, 1, tc.limit)
					if err != nil {
						t.Fatal(err)
					}
					defer rows.Close()
					before, err := repo.scanArticle(rows)
					if err != nil || !reflect.DeepEqual(before, articles) {
						t.Fatalf("legacy result changed: err=%v before=%+v after=%+v", err, before, articles)
					}
				})
			}
		})
	}
	// Even an incorrect caller-supplied user ID cannot cross the RLS boundary.
	for _, userID := range []int{0, 2} {
		got, err := (&ArticleRepository{db: tx}).Search("needle", userID, 20)
		if err != nil || len(got) != 0 {
			t.Fatalf("RLS caller mismatch uid=%d got=%v err=%v", userID, got, err)
		}
	}
	if _, err := tx.Exec(`SELECT set_config('app.user_id','',true)`); err != nil {
		t.Fatal(err)
	}
	got, err := (&ArticleRepository{db: tx}).Search("needle", 1, 20)
	if err != nil || len(got) != 0 {
		t.Fatalf("RLS missing identity got=%v err=%v", got, err)
	}
}

func TestSearchTrgmMigrationIdempotent(t *testing.T) {
	db, cleanup := testdb.NewThroughMigration(t, "083_ops_alert_indexes.sql")
	defer cleanup()
	policyState := func() string {
		t.Helper()
		var state string
		err := db.QueryRow(`SELECT jsonb_build_object(
'policies', (SELECT jsonb_agg(to_jsonb(p) ORDER BY tablename,policyname) FROM pg_policies p WHERE schemaname=current_schema()),
'tables', (SELECT jsonb_agg(jsonb_build_array(relname,relrowsecurity,relforcerowsecurity) ORDER BY relname)
 FROM pg_class WHERE relnamespace=current_schema()::regnamespace AND relkind='r'))::text`).Scan(&state)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	before := policyState()
	for i := 0; i < 2; i++ {
		if err := testdb.ExecuteMigrationFile(db, "084_search_trgm_indexes.sql"); err != nil {
			t.Fatal(err)
		}
	}
	if policyState() != before {
		t.Fatal("migration changed RLS policies or table security flags")
	}
	var valid int
	err := db.QueryRow(`SELECT count(*) FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid
WHERE c.relnamespace=current_schema()::regnamespace AND i.indisvalid AND i.indisready
AND c.relname IN ('idx_articles_search_trgm','idx_feeds_search_trgm','idx_feeds_owner_id_id',
'idx_user_preferences_saved_articles','idx_articles_smart_published','idx_articles_feed_smart_published')`).Scan(&valid)
	if err != nil || valid != 6 {
		t.Fatalf("valid indexes=%d want=6 err=%v", valid, err)
	}
}

// Opt in on an isolated database: creates 100k synthetic articles and logs
// actual plans. No latency thresholds: hardware and cache state differ.
func TestArticleSearchTrgmPlan(t *testing.T) {
	if os.Getenv("RUN_SEARCH_PLAN_TEST") != "1" {
		t.Skip("set RUN_SEARCH_PLAN_TEST=1 with an isolated TEST_DB_URL")
	}
	db, cleanup := testdb.NewThroughMigration(t, "083_ops_alert_indexes.sql")
	defer cleanup()
	var schema string
	if err := db.QueryRow(`SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users(id,username,password_hash) VALUES(1,'plan-a','x'),(2,'plan-b','x');
INSERT INTO feeds(id,url,title,owner_id)
SELECT n,'https://feed.test/'||n,CASE WHEN n=100 THEN 'feedmatchtoken' ELSE 'ordinary feed '||n END,CASE WHEN n<=100 THEN 1 ELSE 2 END
FROM generate_series(1,200) n;
INSERT INTO articles(feed_id,title,url,content,summary_brief,published_at,fetched_at)
SELECT (n % 200)+1, CASE WHEN n % 10000=0 THEN 'selectiveneedle 数据库检索' ELSE 'ordinary title '||md5(n::text) END,
'https://article.test/'||n, repeat(md5(n::text)||' ordinary content ',12), 'ordinary summary '||md5((n+1)::text),
'2026-01-01'::timestamp + n * interval '1 second', '2026-01-01'::timestamp + n * interval '1 second'
FROM generate_series(1,100000) n;
ANALYZE articles; ANALYZE feeds;`); err != nil {
		t.Fatal(err)
	}
	logPlan := func(label string, q Querier, query, pattern string) string {
		t.Helper()
		var plan string
		if err := q.QueryRow("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, pattern, 1, 10).Scan(&plan); err != nil {
			t.Fatal(err)
		}
		var parsed any
		if err := json.Unmarshal([]byte(plan), &parsed); err != nil {
			t.Fatal(err)
		}
		b, _ := json.MarshalIndent(parsed, "", "  ")
		t.Logf("%s: %s", label, b)
		return plan
	}
	app, closeApp := testdb.NewAsApp(t, schema)
	defer closeApp()
	asApp := func(fn func(*sql.Tx)) {
		t.Helper()
		tx, err := app.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`SELECT set_config('app.user_id','1',true)`); err != nil {
			t.Fatal(err)
		}
		fn(tx)
	}
	patterns := []string{"%selectiveneedle%", "%数据库检索%", "%feedmatchtoken%", "%ordinary%", "%absentneedle%"}
	for _, pattern := range patterns {
		logPlan("before privileged "+pattern, db, legacyArticleSearchSQL, pattern)
		asApp(func(tx *sql.Tx) { logPlan("before RLS "+pattern, tx, legacyArticleSearchSQL, pattern) })
	}
	if err := testdb.ExecuteMigrationFile(db, "084_search_trgm_indexes.sql"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ANALYZE articles; ANALYZE feeds`); err != nil {
		t.Fatal(err)
	}
	for i, pattern := range patterns {
		query, err := (&ArticleRepository{db: db}).searchSQL()
		if err != nil {
			t.Fatal(err)
		}
		plan := logPlan("after privileged "+pattern, db, query, pattern)
		if i < 2 && !searchPlanUsedIndex(t, plan, "idx_articles_search_trgm") {
			t.Fatal("selective search did not use the GIN index")
		}
		asApp(func(tx *sql.Tx) {
			query, err := (&ArticleRepository{db: tx}).searchSQL()
			if err != nil {
				t.Fatal(err)
			}
			logPlan("after RLS "+pattern, tx, query, pattern)
		})
	}
	// Also expose the existing Go pinyin fallback cost when the normal default
	// limit is not filled; EXPLAIN of the main SQL does not measure that work.
	for _, limit := range []int{10, 20} {
		asApp(func(tx *sql.Tx) {
			started := time.Now()
			articles, err := (&ArticleRepository{db: tx}).Search("selectiveneedle", 1, limit)
			if err != nil || len(articles) != 10 {
				t.Fatalf("repository Search limit=%d rows=%d err=%v", limit, len(articles), err)
			}
			t.Logf("RLS repository Search limit=%d elapsed_ms=%.3f (includes role check and pinyin fallback)", limit, float64(time.Since(started).Microseconds())/1000)
		})
	}
	var indexBytes int64
	if err := db.QueryRow(`SELECT sum(pg_relation_size(indexrelid)) FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid
WHERE c.relnamespace=current_schema()::regnamespace AND c.relname IN
('idx_articles_search_trgm','idx_feeds_search_trgm','idx_feeds_owner_id_id',
'idx_user_preferences_saved_articles','idx_articles_smart_published','idx_articles_feed_smart_published')`).Scan(&indexBytes); err != nil {
		t.Fatal(err)
	}
	t.Logf("084 index storage: %d bytes", indexBytes)
	if os.Getenv("RUN_SEARCH_NESTED_PLAN_TEST") == "1" {
		for _, pattern := range patterns[:2] {
			testSearchDefinerNestedPlan(t, db, pattern)
		}
	}
}

// EXPLAIN of a SECURITY DEFINER call only exposes Function Scan. Capture
// auto_explain's nested plan to prove the real privileged body executes GIN.
// Instrumentation is configured by the fixture admin, then SET LOCAL ROLE
// switches to rsspal_app and bypass is cleared before executing the request.
// The ordinary before/after measurements above use a real rsspal_app login
// without instrumentation; no role/database defaults are changed here.
func testSearchDefinerNestedPlan(t *testing.T, db *sql.DB, pattern string) {
	t.Helper()
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var notices []string
	if err := conn.Raw(func(c any) error {
		pq.SetNoticeHandler(c.(driver.Conn), func(e *pq.Error) { notices = append(notices, e.Message) })
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	defer conn.Raw(func(c any) error { pq.SetNoticeHandler(c.(driver.Conn), nil); return nil })
	tx, err := conn.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`LOAD 'auto_explain';
SET LOCAL auto_explain.log_min_duration=0;
SET LOCAL auto_explain.log_analyze=on;
SET LOCAL auto_explain.log_buffers=on;
SET LOCAL auto_explain.log_nested_statements=on;
SET LOCAL auto_explain.log_format=json;
SET LOCAL auto_explain.log_level=notice;
SET LOCAL ROLE rsspal_app;
SELECT set_config('app.bypass_rls','false',true),set_config('app.user_id','1',true);`); err != nil {
		t.Fatal(err)
	}
	var role string
	var rls bool
	if err := tx.QueryRow(`SELECT current_user, row_security_active('articles')`).Scan(&role, &rls); err != nil || role != "rsspal_app" || !rls {
		t.Fatalf("instrumented role=%q RLS=%v err=%v", role, rls, err)
	}
	var outer string
	if err := tx.QueryRow("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+articleSearchRLSSQL, pattern, 1, 10).Scan(&outer); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, notice := range notices {
		_, raw, ok := strings.Cut(notice, "plan:\n")
		if !ok {
			continue
		}
		var plan struct {
			Query string `json:"Query Text"`
		}
		if err := json.Unmarshal([]byte(raw), &plan); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(plan.Query, "WITH matched AS") {
			continue
		}
		if !searchPlanUsedIndex(t, "["+raw+"]", "idx_articles_search_trgm") {
			t.Fatal("definer body did not execute the GIN index")
		}
		found = true
		t.Logf("nested RLS %s: %s", pattern, raw)
	}
	if !found {
		t.Fatal("no nested definer execution plan was captured")
	}
}

func searchPlanUsedIndex(t *testing.T, plan, name string) bool {
	t.Helper()
	type node struct {
		Index string  `json:"Index Name"`
		Loops float64 `json:"Actual Loops"`
		Plans []json.RawMessage
	}
	var roots []struct{ Plan json.RawMessage }
	if err := json.Unmarshal([]byte(plan), &roots); err != nil {
		t.Fatal(err)
	}
	var walk func(json.RawMessage) bool
	walk = func(raw json.RawMessage) bool {
		var n node
		if err := json.Unmarshal(raw, &n); err != nil {
			t.Fatal(err)
		}
		if n.Index == name && n.Loops > 0 {
			return true
		}
		for _, child := range n.Plans {
			if walk(child) {
				return true
			}
		}
		return false
	}
	return len(roots) == 1 && walk(roots[0].Plan)
}
