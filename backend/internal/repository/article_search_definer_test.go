package repository

import (
	"reflect"
	"testing"

	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/lib/pq"
)

func TestArticleSearchDefinerBoundary(t *testing.T) {
	db, schema, cleanup := testdb.NewWithSchema(t)
	defer cleanup()
	if _, err := db.Exec(`
INSERT INTO users(id,username,password_hash) VALUES(1,'definer-a','x'),(2,'definer-b','x');
INSERT INTO feeds(id,url,title,owner_id) VALUES
 (1,'https://a','needle',1),(2,'https://b','needle',2),(3,'https://shared','needle',NULL);
INSERT INTO articles(id,feed_id,title,url,published_at) VALUES
 (10,1,'needle A','https://a/10',NOW()),(11,1,'needle hidden A','https://a/11',NOW()),
 (20,2,'needle B','https://b/20',NOW()),(30,3,'needle unowned','https://shared/30',NOW());
INSERT INTO hidden_articles(user_id,article_id) VALUES(1,11);`); err != nil {
		t.Fatal(err)
	}
	var hardened bool
	if err := db.QueryRow(`SELECT p.prosecdef AND (r.rolsuper OR r.rolbypassrls)
AND p.proconfig @> ARRAY['search_path=public, pg_catalog','row_security=off']
AND p.pronargs=2 AND pg_get_function_result(p.oid)='TABLE(article_id integer)'
AND has_function_privilege('rsspal_app',p.oid,'EXECUTE')
AND NOT EXISTS (SELECT 1 FROM aclexplode(COALESCE(p.proacl,acldefault('f',p.proowner))) acl WHERE acl.grantee=0 AND acl.privilege_type='EXECUTE')
FROM pg_proc p JOIN pg_roles r ON r.oid=p.proowner
WHERE p.oid='search_current_user_article_ids(text,integer)'::regprocedure`).Scan(&hardened); err != nil || !hardened {
		t.Fatalf("definer owner/search_path/ACL/signature: hardened=%v err=%v", hardened, err)
	}
	app, closeApp := testdb.NewAsApp(t, schema)
	defer closeApp()
	tx, err := app.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	assertIDs := func(want []int) {
		t.Helper()
		rows, err := tx.Query(`SELECT article_id FROM search_current_user_article_ids('%needle%',20) ORDER BY article_id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var got []int
		for rows.Next() {
			var id int
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			got = append(got, id)
		}
		if err := rows.Err(); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("IDs=%v want=%v err=%v", got, want, err)
		}
	}
	assertIDs(nil) // no session identity
	for _, uid := range []string{"", "invalid", "0", "-1", "2147483648", "1; SELECT 2", "1.5"} {
		if _, err := tx.Exec(`SELECT set_config('app.user_id',$1,true)`, uid); err != nil {
			t.Fatal(err)
		}
		assertIDs(nil)
	}
	for _, tc := range []struct {
		uid  string
		want []int
	}{{"1", []int{10}}, {"2", []int{20}}, {"999", nil}} {
		if _, err := tx.Exec(`SELECT set_config('app.user_id',$1,true)`, tc.uid); err != nil {
			t.Fatal(err)
		}
		assertIDs(tc.want)
	}
	if _, err := tx.Exec(`SELECT set_config('app.user_id','1',true)`); err != nil {
		t.Fatal(err)
	}
	// Candidate IDs and article bodies are independently tenant-scoped.
	repo := &ArticleRepository{db: tx}
	for _, uid := range []int{1, 2} {
		articles, err := repo.Search("needle", uid, 20)
		if err != nil {
			t.Fatal(err)
		}
		if uid == 1 && (len(articles) != 1 || articles[0].ID != 10) || uid == 2 && len(articles) != 0 {
			t.Fatalf("outer RLS read uid=%d articles=%v", uid, articles)
		}
	}
	var role string
	var active bool
	var foreignRows int
	if err := tx.QueryRow(`SELECT current_user, row_security_active('articles'),
(SELECT count(*) FROM articles WHERE id=20)`).Scan(&role, &active, &foreignRows); err != nil || role != "rsspal_app" || !active || foreignRows != 0 {
		t.Fatalf("outer session after definer: role=%q RLS=%v foreignRows=%d err=%v", role, active, foreignRows, err)
	}
	if _, err := tx.Exec(`SELECT set_config('app.bypass_rls','true',true)`); err != nil {
		t.Fatal(err)
	}
	assertIDs([]int{10}) // bypass never broadens this function
	articles, err := repo.Search("needle", 2, 20)
	if err != nil || len(articles) != 1 || articles[0].ID != 20 {
		t.Fatalf("existing explicit-user bypass path changed: articles=%v err=%v", articles, err)
	}
	if _, err := tx.Exec(`SELECT set_config('app.bypass_rls','false',true)`); err != nil {
		t.Fatal(err)
	}
	// Temporary tables cannot replace definer-owned base relations.
	if _, err := tx.Exec(`CREATE TEMP TABLE articles(id integer); CREATE TEMP TABLE feeds(id integer);
CREATE TEMP TABLE hidden_articles(id integer)`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`SET LOCAL search_path = pg_temp, ` + pq.QuoteIdentifier(schema) + `, public, pg_catalog`); err != nil {
		t.Fatal(err)
	}
	assertIDs([]int{10})
}
