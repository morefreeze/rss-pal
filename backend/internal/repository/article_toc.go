package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/bytedance/rss-pal/internal/model"
)

// tocLeaseDuration is how long a single derivation attempt owns the article.
// It only needs to outlive one small-model call; a crashed attempt expires on
// its own and the row becomes claimable again.
const tocLeaseDuration = "3 minutes"

// tocRetryBackoffSeconds caps the exponential cooldown between failed attempts
// so a permanently broken article is not paid for on every reader open, while a
// transient upstream failure still recovers within minutes.
const tocRetryBackoffSeconds = 30

// ErrArticleTOCNotWritable reports that the cache write matched no row, which
// means the article is outside the reader's RLS scope.
var ErrArticleTOCNotWritable = errors.New("article toc not writable")

// ArticleTOCSource is the minimum state needed to derive or serve a TOC. It is
// deliberately narrower than GetByID: the TOC path must not drag the whole
// detail join along.
type ArticleTOCSource struct {
	State      sql.NullString
	Title      string
	Content    string
	MediaType  string
	Generation []byte
	ID         int
}

// ArticleTOCWriter carries the reader identity for the autonomous lease and
// cache writes. It mirrors what RLSTxMiddleware puts on the request
// transaction so the articles policy decides writability the same way it
// decided readability.
type ArticleTOCWriter struct {
	IsAdmin bool
	UserID  int
}

// GetArticleTOCSource reads the article through r.db, so when it is bound to the
// request transaction the RLS policy — not this query — decides visibility.
func (r *ArticleRepository) GetArticleTOCSource(id int) (*ArticleTOCSource, error) {
	var source ArticleTOCSource
	var mediaType sql.NullString
	var generation []byte
	err := r.db.QueryRow(`
		SELECT id, title, COALESCE(content, ''), media_type, toc_state, toc_generation
		FROM articles WHERE id = $1`, id).
		Scan(&source.ID, &source.Title, &source.Content, &mediaType, &source.State, &generation)
	if err != nil {
		return nil, err
	}
	source.MediaType = mediaType.String
	source.Generation = generation
	return &source, nil
}

// GetCachedArticleTOC serves an already-settled derivation to a caller that has
// no request-scoped RLS identity of its own — the public share reader. It is
// strictly read-only: no lease is taken, no attempt is recorded, and an
// unsettled (or missing) derivation returns no entries, so anonymous traffic
// can never trigger paid work or reset the retry backoff of a real reader.
//
// Identity comes from the share row's creator, who submitted the article for
// sharing while owning its feed; when that ownership has since moved, the
// articles policy refuses the row and the share simply renders without a TOC.
func (r *ArticleRepository) GetCachedArticleTOC(ctx context.Context, w ArticleTOCWriter, id int) ([]model.ArticleTOCEntry, error) {
	tx, err := r.tocWriteTx(ctx, w)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var state sql.NullString
	var generation []byte
	err = tx.QueryRowContext(ctx, `SELECT toc_state, toc_generation FROM articles WHERE id = $1`, id).
		Scan(&state, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrArticleTOCNotWritable
	}
	if err != nil {
		return nil, err
	}
	if state.String != model.ArticleTOCStateReady || len(generation) == 0 {
		return nil, nil
	}
	var cached model.ArticleTOCGeneration
	if err := json.Unmarshal(generation, &cached); err != nil {
		return nil, err
	}
	if cached.State != model.ArticleTOCStateReady {
		return nil, nil
	}
	return cached.Entries, nil
}

// tocWriteTx opens a short autonomous transaction on the app pool that carries
// the reader's RLS identity. Lease/cache writes must be visible to other
// requests immediately: keeping them inside the request transaction would hold
// a row lock on the article for the whole model call and stall unrelated writes
// such as the worker's summary update.
//
// The app pool is used on purpose — not the bypass pool the summary job store
// uses — so these writes stay subject to the articles policy.
func (r *ArticleRepository) tocWriteTx(ctx context.Context, w ArticleTOCWriter) (*sql.Tx, error) {
	if r.tocDB == nil {
		return nil, errors.New("article toc store unavailable")
	}
	tx, err := r.tocDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config('app.user_id', $1, true)`, w.UserID); err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	if w.IsAdmin {
		if _, err := tx.ExecContext(ctx, `SELECT set_config('app.is_admin', 'true', true)`); err != nil {
			_ = tx.Rollback()
			return nil, err
		}
	}
	return tx, nil
}

// ClaimArticleTOC takes the single-flight lease for one derivation attempt.
// It reports false when a cached verdict already exists, when another reader
// owns the lease, or while a failed attempt is still cooling down.
func (r *ArticleRepository) ClaimArticleTOC(ctx context.Context, w ArticleTOCWriter, id int) (bool, error) {
	tx, err := r.tocWriteTx(ctx, w)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	var claimed int
	err = tx.QueryRowContext(ctx, `
		UPDATE articles SET
			toc_lease_until = now() + $2::interval,
			toc_attempted_at = now(),
			toc_attempts = toc_attempts + 1
		WHERE id = $1
		  AND toc_state IS NULL
		  AND (toc_lease_until IS NULL OR toc_lease_until < now())
		  AND (
			toc_attempted_at IS NULL
			OR toc_attempted_at < now() - make_interval(secs => $3::double precision
				* power(2, LEAST(toc_attempts, 5)))
		  )
		RETURNING id`, id, tocLeaseDuration, tocRetryBackoffSeconds).Scan(&claimed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, tx.Commit()
	}
	if err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// StoreArticleTOC caches a settled verdict. Attempts are reset so a later
// invalidation starts with a clean backoff budget.
func (r *ArticleRepository) StoreArticleTOC(ctx context.Context, w ArticleTOCWriter, id int, generation model.ArticleTOCGeneration) error {
	// Only a settled verdict may be cached: writing an empty state would make
	// the article look terminal and permanently unclaimable.
	if generation.State != model.ArticleTOCStateReady && generation.State != model.ArticleTOCStateNone {
		return fmt.Errorf("article toc state %q is not a settled verdict", generation.State)
	}
	payload, err := json.Marshal(generation)
	if err != nil {
		return err
	}
	tx, err := r.tocWriteTx(ctx, w)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(ctx, `
		UPDATE articles SET
			toc_state = $2,
			toc_generation = $3,
			toc_attempted_at = now(),
			toc_attempts = 0,
			toc_lease_until = NULL
		WHERE id = $1`, id, generation.State, payload)
	if err != nil {
		return err
	}
	// A zero-row update means the article is outside this reader's policy
	// scope. Reporting success would silently lose the derivation, so the
	// caller must not acknowledge an uncommitted cache write.
	if affected, err := result.RowsAffected(); err != nil {
		return err
	} else if affected == 0 {
		return ErrArticleTOCNotWritable
	}
	return tx.Commit()
}

// ReleaseArticleTOCLease frees the lease after a transient failure without
// recording a verdict. The next reader may retry once the backoff elapses.
func (r *ArticleRepository) ReleaseArticleTOCLease(ctx context.Context, w ArticleTOCWriter, id int) error {
	tx, err := r.tocWriteTx(ctx, w)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE articles SET toc_lease_until = NULL WHERE id = $1`, id); err != nil {
		return err
	}
	return tx.Commit()
}
