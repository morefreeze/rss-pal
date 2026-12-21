package repository_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/ctxkey"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
)

// tocCtx mirrors what RLSTxMiddleware hands to WithCtx: only the per-request
// transaction is exposed, so reads go through the articles policy.
type tocCtx struct{ tx *sql.Tx }

func (c tocCtx) Get(key string) (any, bool) {
	if key == ctxkey.Tx {
		return c.tx, true
	}
	return nil, false
}

// tocFixture seeds one owner, one private feed and one article. privDB seeds
// data with RLS bypassed; appDB is bound to rsspal_app so the TOC lease/cache
// writes are actually filtered by the articles policy.
type tocFixture struct {
	privDB  *sql.DB
	appDB   *sql.DB
	ownerA  int
	ownerB  int
	feedA   int
	feedB   int
	article int
}

func newTOCFixture(t *testing.T) (*tocFixture, func()) {
	t.Helper()
	privDB, schema, cleanupSchema := testdb.NewWithSchema(t)
	appDB, cleanupApp := testdb.NewAsApp(t, schema)
	f := &tocFixture{privDB: privDB, appDB: appDB}
	cleanup := func() {
		cleanupApp()
		cleanupSchema()
	}

	if err := privDB.QueryRow(`INSERT INTO users (username, password_hash) VALUES ('toc-a', 'x') RETURNING id`).Scan(&f.ownerA); err != nil {
		t.Fatalf("seed owner A: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO users (username, password_hash) VALUES ('toc-b', 'y') RETURNING id`).Scan(&f.ownerB); err != nil {
		t.Fatalf("seed owner B: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO feeds (url, title, owner_id) VALUES ('http://toc-a', 'A', $1) RETURNING id`, f.ownerA).Scan(&f.feedA); err != nil {
		t.Fatalf("seed feed A: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO feeds (url, title, owner_id) VALUES ('http://toc-b', 'B', $1) RETURNING id`, f.ownerB).Scan(&f.feedB); err != nil {
		t.Fatalf("seed feed B: %v", err)
	}
	if err := privDB.QueryRow(`
		INSERT INTO articles (feed_id, title, url, content, published_at)
		VALUES ($1, '原文标题', 'http://toc-a/1', '正文内容足够长，可以生成目录。', NOW())
		RETURNING id`, f.feedA).Scan(&f.article); err != nil {
		t.Fatalf("seed article: %v", err)
	}
	return f, cleanup
}

func (f *tocFixture) repo() *repository.ArticleRepository {
	return repository.NewArticleRepository(f.appDB)
}

// sourceFor reads through a per-request transaction carrying owner's identity,
// exactly as the handler does via repo.WithCtx(c).
func (f *tocFixture) sourceFor(t *testing.T, repo *repository.ArticleRepository, owner int) (*repository.ArticleTOCSource, error) {
	t.Helper()
	tx, err := f.appDB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`SELECT set_config('app.user_id', $1, true)`, owner); err != nil {
		t.Fatalf("set user: %v", err)
	}
	return repo.WithCtx(tocCtx{tx: tx}).GetArticleTOCSource(f.article)
}

func (f *tocFixture) readTOCState(t *testing.T) (sql.NullString, []byte, int) {
	t.Helper()
	var state sql.NullString
	var generation []byte
	var attempts int
	if err := f.privDB.QueryRow(`SELECT toc_state, toc_generation, toc_attempts FROM articles WHERE id = $1`, f.article).
		Scan(&state, &generation, &attempts); err != nil {
		t.Fatalf("read toc state: %v", err)
	}
	return state, generation, attempts
}

func TestArticleTOCClaimStoreAndInvalidation(t *testing.T) {
	f, cleanup := newTOCFixture(t)
	defer cleanup()
	repo := f.repo()
	writer := repository.ArticleTOCWriter{UserID: f.ownerA}
	ctx := context.Background()

	source, err := f.sourceFor(t, repo, f.ownerA)
	if err != nil {
		t.Fatalf("read source: %v", err)
	}
	if source.State.Valid || source.Title != "原文标题" {
		t.Fatalf("source=%+v", source)
	}

	claimed, err := repo.ClaimArticleTOC(ctx, writer, f.article)
	if err != nil || !claimed {
		t.Fatalf("first claim: claimed=%v err=%v", claimed, err)
	}
	// The lease is single-flight: a second reader must not pay for a call.
	if claimed, err = repo.ClaimArticleTOC(ctx, writer, f.article); err != nil || claimed {
		t.Fatalf("second claim must be refused: claimed=%v err=%v", claimed, err)
	}

	generation := model.ArticleTOCGeneration{
		Schema:      1,
		State:       model.ArticleTOCStateReady,
		Source:      model.ArticleTOCSourceModel,
		Model:       "glm-5.3-flash",
		BlockCount:  12,
		SourceChars: 2400,
		Entries:     []model.ArticleTOCEntry{{Anchor: "article-section-001", Title: "第一节", Level: 1}},
	}
	if err := repo.StoreArticleTOC(ctx, writer, f.article, generation); err != nil {
		t.Fatalf("store: %v", err)
	}

	stored, err := f.sourceFor(t, repo, f.ownerA)
	if err != nil {
		t.Fatalf("read stored: %v", err)
	}
	if stored.State.String != model.ArticleTOCStateReady {
		t.Fatalf("state=%q", stored.State.String)
	}
	var decoded model.ArticleTOCGeneration
	if err := json.Unmarshal(stored.Generation, &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(decoded.Entries) != 1 || decoded.Entries[0].Anchor != "article-section-001" {
		t.Fatalf("generation=%+v", decoded)
	}

	// A cached verdict is terminal: readers never re-derive it.
	if claimed, err = repo.ClaimArticleTOC(ctx, writer, f.article); err != nil || claimed {
		t.Fatalf("claim on cached verdict must be refused: claimed=%v err=%v", claimed, err)
	}

	// Content changes invalidate the cache so a re-summarized article gets a
	// fresh TOC instead of a stale index into moved anchors.
	if _, err := f.privDB.Exec(`UPDATE articles SET content = '正文已经改写。' WHERE id = $1`, f.article); err != nil {
		t.Fatalf("edit content: %v", err)
	}
	state, _, attempts := f.readTOCState(t)
	if state.Valid {
		t.Fatalf("content edit must clear toc_state, got %q", state.String)
	}
	if attempts != 0 {
		t.Fatalf("content edit must reset attempts, got %d", attempts)
	}
	if claimed, err = repo.ClaimArticleTOC(ctx, writer, f.article); err != nil || !claimed {
		t.Fatalf("claim after invalidation: claimed=%v err=%v", claimed, err)
	}

	// A title-only change invalidates too.
	if err := repo.StoreArticleTOC(ctx, writer, f.article, generation); err != nil {
		t.Fatalf("re-store: %v", err)
	}
	if _, err := f.privDB.Exec(`UPDATE articles SET title = '改过的标题' WHERE id = $1`, f.article); err != nil {
		t.Fatalf("edit title: %v", err)
	}
	if state, _, _ := f.readTOCState(t); state.Valid {
		t.Fatalf("title edit must clear toc_state, got %q", state.String)
	}
}

func TestArticleTOCReleaseAppliesBackoff(t *testing.T) {
	f, cleanup := newTOCFixture(t)
	defer cleanup()
	repo := f.repo()
	writer := repository.ArticleTOCWriter{UserID: f.ownerA}
	ctx := context.Background()

	if claimed, err := repo.ClaimArticleTOC(ctx, writer, f.article); err != nil || !claimed {
		t.Fatalf("claim: claimed=%v err=%v", claimed, err)
	}
	if err := repo.ReleaseArticleTOCLease(ctx, writer, f.article); err != nil {
		t.Fatalf("release: %v", err)
	}
	// attempts=1 therefore the cooldown is 60s; a release must not clear it.
	if claimed, err := repo.ClaimArticleTOC(ctx, writer, f.article); err != nil || claimed {
		t.Fatalf("immediate reclaim must be refused: claimed=%v err=%v", claimed, err)
	}
	if _, err := f.privDB.Exec(`UPDATE articles SET toc_attempted_at = now() - interval '10 minutes' WHERE id = $1`, f.article); err != nil {
		t.Fatalf("age attempt: %v", err)
	}
	if claimed, err := repo.ClaimArticleTOC(ctx, writer, f.article); err != nil || !claimed {
		t.Fatalf("reclaim after cooldown: claimed=%v err=%v", claimed, err)
	}
	// A released lease leaves no verdict behind, so the reader is not told
	// "no TOC" for a transient upstream failure.
	if state, _, _ := f.readTOCState(t); state.Valid {
		t.Fatalf("release must not write a verdict, got %q", state.String)
	}
}

func TestArticleTOCWritesRespectRLS(t *testing.T) {
	f, cleanup := newTOCFixture(t)
	defer cleanup()
	repo := f.repo()
	ctx := context.Background()

	// Reads go through the per-request transaction exactly like the handler, so
	// the policy — not the query — decides visibility.
	readAs := func(owner int) (*repository.ArticleTOCSource, error) { return f.sourceFor(t, repo, owner) }

	if _, err := readAs(f.ownerA); err != nil {
		t.Fatalf("owner A read: %v", err)
	}
	if _, err := readAs(f.ownerB); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("owner B must not read owner A's article, err=%v", err)
	}

	// A claim as owner B matches no row, so it must not take the lease.
	claimed, err := repo.ClaimArticleTOC(ctx, repository.ArticleTOCWriter{UserID: f.ownerB}, f.article)
	if err != nil || claimed {
		t.Fatalf("cross-owner claim: claimed=%v err=%v", claimed, err)
	}
	// A store as owner B must fail loudly rather than silently drop the write.
	err = repo.StoreArticleTOC(ctx, repository.ArticleTOCWriter{UserID: f.ownerB}, f.article,
		model.ArticleTOCGeneration{State: model.ArticleTOCStateNone})
	if !errors.Is(err, repository.ErrArticleTOCNotWritable) {
		t.Fatalf("cross-owner store err=%v", err)
	}
	if state, _, _ := f.readTOCState(t); state.Valid {
		t.Fatalf("cross-owner store must leave state empty, got %q", state.String)
	}

	// The owner still succeeds, proving the rejection above was the policy and
	// not a blanket write failure.
	if claimed, err := repo.ClaimArticleTOC(ctx, repository.ArticleTOCWriter{UserID: f.ownerA}, f.article); err != nil || !claimed {
		t.Fatalf("owner claim: claimed=%v err=%v", claimed, err)
	}
	if err := repo.StoreArticleTOC(ctx, repository.ArticleTOCWriter{UserID: f.ownerA}, f.article,
		model.ArticleTOCGeneration{State: model.ArticleTOCStateNone, Reason: "正文过短"}); err != nil {
		t.Fatalf("owner store: %v", err)
	}
	if state, _, _ := f.readTOCState(t); state.String != model.ArticleTOCStateNone {
		t.Fatalf("state=%q", state.String)
	}
}

// TestArticleTOCStoreRejectsUnsettledVerdict guards the cache against an
// empty state: it would look terminal to ClaimArticleTOC and permanently
// block the article from ever producing a TOC.
func TestArticleTOCStoreRejectsUnsettledVerdict(t *testing.T) {
	f, cleanup := newTOCFixture(t)
	defer cleanup()
	repo := f.repo()
	writer := repository.ArticleTOCWriter{UserID: f.ownerA}
	ctx := context.Background()

	if claimed, err := repo.ClaimArticleTOC(ctx, writer, f.article); err != nil || !claimed {
		t.Fatalf("claim: claimed=%v err=%v", claimed, err)
	}
	if err := repo.StoreArticleTOC(ctx, writer, f.article, model.ArticleTOCGeneration{Schema: 1}); err == nil {
		t.Fatal("storing an unsettled generation must fail")
	}
	if state, _, _ := f.readTOCState(t); state.Valid {
		t.Fatalf("unsettled store must leave state empty, got %q", state.String)
	}
	// The rejection happened before any write, so the lease is still held and
	// the article remains derivable once it is released.
	if err := repo.ReleaseArticleTOCLease(ctx, writer, f.article); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, err := f.privDB.Exec(`UPDATE articles SET toc_attempted_at = now() - interval '1 hour' WHERE id = $1`, f.article); err != nil {
		t.Fatalf("age attempt: %v", err)
	}
	if err := repo.StoreArticleTOC(ctx, writer, f.article, model.ArticleTOCGeneration{State: model.ArticleTOCStateNone}); err != nil {
		t.Fatalf("store after release: %v", err)
	}
	if state, _, _ := f.readTOCState(t); state.String != model.ArticleTOCStateNone {
		t.Fatalf("state=%q", state.String)
	}
}
