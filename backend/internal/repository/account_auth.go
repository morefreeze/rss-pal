package repository

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	namepolicy "github.com/bytedance/rss-pal/internal/nickname"
	"github.com/lib/pq"
)

var (
	ErrAccountAuth              = errors.New("authentication request invalid or expired")
	ErrAccountRateLimit         = errors.New("please wait before requesting another code")
	ErrEmailAlreadyBound        = errors.New("email belongs to another account")
	ErrEmailAlreadyBoundSelf    = errors.New("email belongs to this account")
	ErrEmailAccountAlreadyBound = errors.New("account already has another email identity")
	ErrEmailCodeExpired         = errors.New("email challenge expired or unavailable")
	ErrEmailCodeIncorrect       = errors.New("incorrect email code")
)

type AccountAuthRepository struct{ db *sql.DB }

func NewAccountAuthRepository(db *sql.DB) *AccountAuthRepository {
	return &AccountAuthRepository{db: db}
}
func lockIdentitySubject(ctx context.Context, tx *sql.Tx, provider, subject string) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, provider+":"+subject)
	return err
}

func resolveIdentity(ctx context.Context, tx *sql.Tx, provider, subject, email string, bind int, signup bool) (int, bool, error) {
	// Serialize a provider subject (and each target user's provider slot) before resolving.
	if err := lockIdentitySubject(ctx, tx, provider, subject); err != nil {
		return 0, false, err
	}
	var uid int
	created := false
	err := tx.QueryRowContext(ctx, `SELECT user_id FROM account_identities WHERE provider=$1 AND subject=$2`, provider, subject).Scan(&uid)
	if err == nil {
		if bind != 0 && bind != uid {
			return 0, false, ErrAccountAuth
		}
		return uid, false, nil
	}
	if err != sql.ErrNoRows {
		return 0, false, err
	}
	if bind > 0 {
		if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, bind).Scan(&uid); err != nil {
			return 0, false, ErrAccountAuth
		}
	} else {
		if !signup {
			return 0, false, ErrAccountAuth
		}
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return 0, false, err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,is_admin,nickname_setup_required) VALUES($1,'!external',false,true) RETURNING id`, "reader_"+hex.EncodeToString(b)).Scan(&uid); err != nil {
			return 0, false, err
		}
		created = true
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO account_identities(provider,subject,user_id,email) VALUES($1,$2,$3,$4)`, provider, subject, uid, email)
	return uid, created && err == nil, err
}
func (r *AccountAuthRepository) ResolveIdentity(ctx context.Context, p, s, e string, bind int, signup bool) (int, bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	id, created, err := resolveIdentity(ctx, tx, p, s, e, bind, signup)
	if err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return id, created, nil
}

// ResolveQQIdentity commits display metadata together with the verified identity.
// Updating a QQ profile must never replace a user's chosen nickname or privileges.
func (r *AccountAuthRepository) ResolveQQIdentity(ctx context.Context, subject string, bind int, signup bool, nickname, avatar string) (int, bool, error) {
	nickname = namepolicy.QQ(nickname)
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	id, created, err := resolveIdentity(ctx, tx, "qq", subject, "", bind, signup)
	if err != nil {
		return 0, false, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE account_identities SET display_name=$1,avatar_url=$2 WHERE provider='qq' AND subject=$3 AND user_id=$4`, nickname, avatar, subject, id); err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return id, created, nil
}

// CheckEmailBinding is a preflight for authenticated binding only. Public
// email login must never use it to disclose whether an identity exists.
func (r *AccountAuthRepository) CheckEmailBinding(ctx context.Context, email string, bind int) error {
	return checkEmailBinding(ctx, r.db, email, bind)
}

func checkEmailBinding(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, email string, bind int) error {
	var same, other, occupied bool
	err := q.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM account_identities WHERE provider='email' AND subject=$1 AND user_id=$2),
		EXISTS(SELECT 1 FROM account_identities WHERE provider='email' AND subject=$1 AND user_id<>$2),
		EXISTS(SELECT 1 FROM account_identities WHERE provider='email' AND user_id=$2)`, email, bind).Scan(&same, &other, &occupied)
	switch {
	case err != nil:
		return err
	case same:
		return ErrEmailAlreadyBoundSelf
	case other:
		return ErrEmailAlreadyBound
	case occupied:
		return ErrEmailAccountAlreadyBound
	default:
		return nil
	}
}

func emailBindingInsertError(err error) error {
	var pgErr *pq.Error
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		switch pgErr.Constraint {
		case "account_identities_pkey":
			return ErrEmailAlreadyBound
		case "account_identities_user_id_provider_key":
			return ErrEmailAccountAlreadyBound
		}
	}
	return err
}

func (r *AccountAuthRepository) CreateEmailChallenge(ctx context.Context, id, email, hash, ip string, bind int) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A global transaction lock makes all three budgets atomic across API replicas.
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(674064)`); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM account_email_challenges WHERE created_at < now()-interval '1 day'`); err != nil {
		return err
	}
	var allowed bool
	err = tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM account_email_challenges WHERE email=$1 AND created_at>now()-interval '60 seconds') AND (SELECT count(*) FROM account_email_challenges WHERE email=$1 AND created_at>now()-interval '1 hour')<5 AND (SELECT count(*) FROM account_email_challenges WHERE ip_hash=$2 AND created_at>now()-interval '1 hour')<20 AND (SELECT count(*) FROM account_email_challenges WHERE created_at>now()-interval '1 hour')<200`, email, ip).Scan(&allowed)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrAccountRateLimit
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO account_email_challenges(id,email,code_hash,ip_hash,bind_user_id) VALUES($1,$2,$3,$4,$5)`, id, email, hash, ip, bind)
	if err != nil {
		return err
	}
	return tx.Commit()
}
func (r *AccountAuthRepository) InvalidateEmail(ctx context.Context, id string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE account_email_challenges SET consumed=true WHERE id=$1`, id)
	return err
}
func (r *AccountAuthRepository) VerifyEmailChallenge(ctx context.Context, id, hash string, bind int, signup bool) (int, bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	var email, want string
	var owner, attempts int
	var expires time.Time
	var consumed bool
	err = tx.QueryRowContext(ctx, `SELECT email,code_hash,bind_user_id,attempts,expires_at,consumed FROM account_email_challenges WHERE id=$1 FOR UPDATE`, id).Scan(&email, &want, &owner, &attempts, &expires, &consumed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	if errors.Is(err, sql.ErrNoRows) || owner != bind || consumed || attempts >= 5 || !time.Now().Before(expires) {
		return 0, false, ErrEmailCodeExpired
	}
	if bind > 0 {
		// The email comes only from the owned challenge, never from the verify request.
		// Lock in the same order as resolveIdentity, so public signup and competing
		// binds cannot change either unique key between preflight and insert.
		email = strings.ToLower(strings.TrimSpace(email))
		if err := lockIdentitySubject(ctx, tx, "email", email); err != nil {
			return 0, false, err
		}
		var uid int
		if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, bind).Scan(&uid); err != nil {
			return 0, false, err
		}
		if err := checkEmailBinding(ctx, tx, email, bind); err != nil {
			return 0, false, err
		}
		if !time.Now().Before(expires) {
			return 0, false, ErrEmailCodeExpired
		}
	}
	if subtle.ConstantTimeCompare([]byte(hash), []byte(want)) != 1 {
		if _, err = tx.ExecContext(ctx, `UPDATE account_email_challenges SET attempts=attempts+1 WHERE id=$1`, id); err != nil {
			return 0, false, err
		}
		if err = tx.Commit(); err != nil {
			return 0, false, err
		}
		return 0, false, ErrEmailCodeIncorrect
	}
	uid, created := bind, false
	if bind > 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO account_identities(provider,subject,user_id,email) VALUES('email',$1,$2,$1)`, email, bind)
		if err != nil {
			return 0, false, emailBindingInsertError(err)
		}
	} else {
		uid, created, err = resolveIdentity(ctx, tx, "email", email, email, bind, signup)
		if err != nil {
			return 0, false, err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE account_email_challenges SET consumed=true WHERE id=$1`, id); err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return uid, created, nil
}

type AccountIdentity struct {
	DisplayName string    `json:"display_name,omitempty"`
	AvatarURL   string    `json:"avatar_url,omitempty"`
	Provider    string    `json:"provider"`
	Email       string    `json:"email,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

func (r *AccountAuthRepository) Identities(ctx context.Context, uid int) ([]AccountIdentity, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT provider,email,created_at,display_name,avatar_url FROM account_identities WHERE user_id=$1 ORDER BY created_at`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AccountIdentity{}
	for rows.Next() {
		var i AccountIdentity
		if err := rows.Scan(&i.Provider, &i.Email, &i.CreatedAt, &i.DisplayName, &i.AvatarURL); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}
func (r *AccountAuthRepository) PutFlow(ctx context.Context, hash, kind, browser string, payload any) error {
	_, _ = r.db.ExecContext(ctx, `DELETE FROM account_auth_flows WHERE expires_at < now()-interval '1 day'`)
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO account_auth_flows(token_hash,kind,browser_hash,payload,expires_at) VALUES($1,$2,$3,$4,now()+CASE WHEN $2='completion' THEN interval '2 minutes' ELSE interval '10 minutes' END)`, hash, kind, browser, b)
	return err
}
func (r *AccountAuthRepository) TakeFlow(ctx context.Context, hash, kind, browser string, out any) error {
	var b []byte
	err := r.db.QueryRowContext(ctx, `DELETE FROM account_auth_flows WHERE token_hash=$1 AND kind=$2 AND browser_hash=$3 AND expires_at>now() RETURNING payload`, hash, kind, browser).Scan(&b)
	if err != nil {
		return ErrAccountAuth
	}
	return json.Unmarshal(b, out)
}
