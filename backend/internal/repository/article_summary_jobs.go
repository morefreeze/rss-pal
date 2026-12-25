package repository

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/bytedance/rss-pal/internal/model"
	"strings"
	"time"

	"github.com/bytedance/rss-pal/internal/taskbudget"
)

var ErrSummaryInProgress = errors.New("summary_in_progress")

// Three admitted attempts, including the initial attempt. Manual requests start
// a fresh retry budget; success resets it. Crashes also consume an attempt.
const MaxAutomaticAIAttempts = 3

type SummaryJob struct {
	State          string     `json:"state"`
	LastError      string     `json:"last_error,omitempty"`
	RetryAt        *time.Time `json:"retry_at,omitempty"`
	LeaseExpiresAt *time.Time `json:"lease_expires_at,omitempty"`
}

// SetSummaryJobDB supplies the privileged autocommit connection. Request RLS
// transactions must never own admission leases across provider network calls.
func (r *ArticleRepository) SetSummaryJobDB(db *sql.DB) { r.summaryDB = db }

func (r *ArticleRepository) ClaimSummary(ctx context.Context, id int, manual bool) (string, error) {
	if r.summaryDB == nil {
		return "", errors.New("summary job store unavailable")
	}
	var random [24]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(random[:])
	var claimed string
	err := r.summaryDB.QueryRowContext(ctx, `INSERT INTO article_summary_jobs(article_id,state,lease_token,lease_expires_at)
 VALUES($1,'running',$2,clock_timestamp()+interval '10 minutes')
 ON CONFLICT(article_id) DO UPDATE SET state='running',lease_token=EXCLUDED.lease_token,
 lease_expires_at=EXCLUDED.lease_expires_at,attempts=CASE WHEN $3 THEN 1 ELSE article_summary_jobs.attempts+1 END,last_error='',retry_at=NULL,updated_at=clock_timestamp()
 WHERE (article_summary_jobs.state!='running' OR article_summary_jobs.lease_expires_at<=clock_timestamp())
 AND ($3 OR article_summary_jobs.state!='skipped')
 AND ($3 OR article_summary_jobs.retry_at IS NULL OR article_summary_jobs.retry_at<=clock_timestamp())
 AND ($3 OR article_summary_jobs.attempts < $4)
 RETURNING lease_token`, id, token, manual, MaxAutomaticAIAttempts).Scan(&claimed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrSummaryInProgress
	}
	return claimed, err
}

func (r *ArticleRepository) GetSummaryJob(ctx context.Context, id int) (*SummaryJob, error) {
	if r.summaryDB == nil {
		return nil, errors.New("summary job store unavailable")
	}
	// A crashed regeneration may retain old summaries and never enter automatic
	// backfill. Reconcile its expired lease when the reader checks job status.
	if _, err := r.summaryDB.ExecContext(ctx, `UPDATE article_summary_jobs SET state='failed',last_error='总结任务已中断，请重试',lease_expires_at=NULL,retry_at=CASE WHEN attempts < $2 THEN clock_timestamp() ELSE NULL END,updated_at=clock_timestamp()
 WHERE article_id=$1 AND state='running' AND lease_expires_at<=clock_timestamp()`, id, MaxAutomaticAIAttempts); err != nil {
		return nil, err
	}
	job := new(SummaryJob)
	err := r.summaryDB.QueryRowContext(ctx, `SELECT state,last_error,retry_at,lease_expires_at FROM article_summary_jobs WHERE article_id=$1`, id).Scan(&job.State, &job.LastError, &job.RetryAt, &job.LeaseExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return job, err
}

// CompleteSummary locks the lease before checking content; superseded or expired
// owners cannot overwrite either summaries or a newer owner's job state.
func (r *ArticleRepository) CompleteSummary(id int, token, content, brief, detailed string, generation ...*model.SummaryGeneration) (bool, error) {
	historyID, err := r.completeSummary(id, token, content, brief, detailed, nil, nil, generation...)
	return historyID > 0, err
}

// SummaryTranscript stages derived content until the model has returned both
// summaries. The original input is the compare-and-swap value in the database.
type SummaryTranscript struct {
	OriginalContent                            string
	WordCount, ReadingMinutes, DurationSeconds int
}

func (r *ArticleRepository) CompleteStreamSummary(id int, token, content, brief, detailed string, transcript *SummaryTranscript, generation *model.SummaryGeneration) (int, error) {
	return r.completeSummary(id, token, content, brief, detailed, nil, transcript, generation)
}

// Browser results may arrive after another generation finished. Compare the
// prior summary atomically with the write, in addition to content and lease.
func (r *ArticleRepository) CompleteLocalSummary(id int, token, content, brief, detailed, priorBrief, priorDetailed string, generation ...*model.SummaryGeneration) (bool, error) {
	historyID, err := r.completeSummary(id, token, content, brief, detailed, &[2]string{priorBrief, priorDetailed}, nil, generation...)
	return historyID > 0, err
}

func (r *ArticleRepository) completeSummary(id int, token, content, brief, detailed string, prior *[2]string, transcript *SummaryTranscript, generation ...*model.SummaryGeneration) (int, error) {
	if strings.TrimSpace(brief) == "" || strings.TrimSpace(detailed) == "" {
		return 0, errors.New("AI 返回了空总结，请重试")
	}
	var provenance any
	var sourceTitle any
	var templateID any
	var generatedAt any
	var entryPoint string
	var templateBrief, templateDetailed string
	if len(generation) > 0 && generation[0] != nil {
		g := generation[0]
		entryPoint = g.EntryPoint
		if !g.GeneratedAt.IsZero() {
			generatedAt = g.GeneratedAt
		}
		sum := sha256.Sum256([]byte(content))
		if g.ContentHash != hex.EncodeToString(sum[:]) {
			return 0, errors.New("summary provenance input mismatch")
		}
		if g.TemplateID > 0 {
			templateID = g.TemplateID
			templateBrief = g.SourceTemplateBrief
			templateDetailed = g.SourceTemplateDetailed
		}
		raw, err := json.Marshal(g)
		if err != nil {
			return 0, err
		}
		provenance = string(raw)
		sourceTitle = g.SourceTitle
	}

	var priorBrief, priorDetailed string
	if prior != nil {
		priorBrief, priorDetailed = prior[0], prior[1]
	}
	// The lease lock admits only one completion, so version allocation and the
	// history snapshot commit atomically with the article and job state.
	previousContent := content
	var words, minutes, duration int
	if transcript != nil {
		previousContent, words, minutes, duration = transcript.OriginalContent, transcript.WordCount, transcript.ReadingMinutes, transcript.DurationSeconds
	}
	var historyID int
	err := r.db.QueryRow(`WITH lease AS MATERIALIZED (
 SELECT article_id FROM article_summary_jobs WHERE article_id=$1 AND lease_token=$2 AND state='running' AND lease_expires_at>clock_timestamp() FOR UPDATE
 ), template_guard AS MATERIALIZED (
 SELECT id,name FROM summary_templates WHERE id=$11 AND brief_prompt=$12 AND detailed_prompt=$13 FOR SHARE
 ), saved AS (
 UPDATE articles SET summary_brief=$4,summary_detailed=$5,summary_generation=$9::jsonb,
 processing_state=CASE WHEN processing_state='processing' THEN 'ready' ELSE processing_state END,
 content=CASE WHEN $16 THEN $17 ELSE content END,
 word_count=CASE WHEN $16 THEN $18 ELSE word_count END,
 reading_minutes=CASE WHEN $16 THEN $19 ELSE reading_minutes END,
 media_duration_seconds=CASE WHEN $16 AND $20::int>0 THEN $20 ELSE media_duration_seconds END,
 transcript_retry_started_at=CASE WHEN $16 THEN NULL ELSE transcript_retry_started_at END,
 transcript_next_attempt_at=CASE WHEN $16 THEN NULL ELSE transcript_next_attempt_at END,
 transcript_retry_attempts=CASE WHEN $16 THEN 0 ELSE transcript_retry_attempts END,
 transcript_fetched_at=CASE WHEN $16 THEN NOW() ELSE transcript_fetched_at END,
 refetch_attempts=CASE WHEN $16 THEN 0 ELSE refetch_attempts END
 WHERE id=$1 AND content IS NOT DISTINCT FROM $3 AND ($10::text IS NULL OR title=$10) AND EXISTS(SELECT 1 FROM lease)
 AND ($11::integer IS NULL OR EXISTS(SELECT 1 FROM template_guard))
 AND (NOT $6 OR (COALESCE(summary_brief,'')=$7 AND COALESCE(summary_detailed,'')=$8)) RETURNING id,feed_id
 ), history AS (
 INSERT INTO article_summary_history(article_id,user_id,template_id,template_key,template_name,version,summary_brief,summary_detailed,entry_point,created_at)
 SELECT s.id,f.owner_id,$11,COALESCE('template:' || $11::text,'default'),
 CASE WHEN $11::integer IS NULL THEN '默认模板' ELSE COALESCE((SELECT name FROM template_guard),'自定义模板') END,
 COALESCE((SELECT MAX(h.version) FROM article_summary_history h WHERE h.article_id=s.id AND h.template_key=COALESCE('template:' || $11::text,'default')),0)+1,
 $4,$5,$14,COALESCE($15::timestamptz,clock_timestamp())
 FROM saved s LEFT JOIN feeds f ON f.id=s.feed_id
 WHERE COALESCE($4,'')<>'' OR COALESCE($5,'')<>'' RETURNING id,article_id
 ), finished AS (
 UPDATE article_summary_jobs SET state='done',lease_expires_at=NULL,retry_at=NULL,last_error='',attempts=0,updated_at=clock_timestamp()
 WHERE article_id IN(SELECT id FROM saved) AND lease_token=$2 RETURNING article_id)
 SELECT COALESCE((SELECT h.id FROM history h JOIN finished f USING(article_id)),0)`, id, token, previousContent, brief, detailed, prior != nil, priorBrief, priorDetailed, provenance, sourceTitle, templateID, templateBrief, templateDetailed, entryPoint, generatedAt, transcript != nil, content, words, minutes, duration).Scan(&historyID)
	return historyID, err
}

func (r *ArticleRepository) FailSummary(id int, token string, cause error) error {
	if r.summaryDB == nil {
		return errors.New("summary job store unavailable")
	}
	if isContentFilteredError(cause) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := r.summaryDB.ExecContext(ctx, `UPDATE article_summary_jobs
 SET state='skipped',last_error='当前 AI 服务商内容审核拦截，暂无法生成总结',lease_expires_at=NULL,retry_at=NULL,attempts=0,updated_at=clock_timestamp()
 WHERE article_id=$1 AND lease_token=$2 AND state='running'`, id, token)
		if err != nil {
			return fmt.Errorf("record skipped summary: %w", err)
		}
		return nil
	}
	// Provider errors can include credential-bearing URLs or internal addresses.
	// Store only safe reader-facing reasons; callers retain the original error.
	message := "总结生成失败，请重试"
	if errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) {
		message = "总结已中断，请重试"
	}
	var retry *time.Time
	var limit *taskbudget.LimitError
	limited := errors.As(cause, &limit)
	if limited {
		retry = limit.RetryAt
		message = limit.Error()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := r.summaryDB.ExecContext(ctx, `UPDATE article_summary_jobs SET state='failed',last_error=$3,lease_expires_at=NULL,
 attempts=GREATEST(attempts-CASE WHEN $5 THEN 1 ELSE 0 END,0),
 retry_at=CASE
  WHEN NOT $5 AND attempts >= $6 THEN NULL
  WHEN $5 THEN GREATEST(clock_timestamp()+interval '5 minutes',COALESCE($4::timestamptz,clock_timestamp()+interval '5 minutes'))
  ELSE GREATEST(clock_timestamp()+CASE WHEN attempts >= 2 THEN interval '30 minutes' ELSE interval '5 minutes' END,COALESCE($4::timestamptz,clock_timestamp()))
 END,updated_at=clock_timestamp()
 WHERE article_id=$1 AND lease_token=$2 AND state='running'`, id, token, message, retry, limited, MaxAutomaticAIAttempts)
	if err != nil {
		return fmt.Errorf("record summary failure: %w", err)
	}
	return nil
}

// ResetSummaryRetries resets retry state for a single failed or lease-expired
// summary job so the worker re-attempts it.
func (r *ArticleRepository) ResetSummaryRetries(ctx context.Context, id int) (int64, error) {
	if r.summaryDB == nil {
		return 0, errors.New("summary job store unavailable")
	}
	result, err := r.summaryDB.ExecContext(ctx, `UPDATE article_summary_jobs
 SET state='failed',attempts=0,lease_expires_at=NULL,retry_at=clock_timestamp(),last_error='',updated_at=clock_timestamp()
 WHERE article_id=$1 AND state IN ('failed','running','skipped') AND (state IN ('failed','skipped') OR lease_expires_at<=clock_timestamp())`, id)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// ResetTerminalSummaryRetries clears retry exhaustion across all terminal-failed
// summary jobs so the worker re-attempts them. Matches the opsmonitor
// ai_terminal_summary predicate.
func (r *ArticleRepository) ResetTerminalSummaryRetries(ctx context.Context) (int64, error) {
	if r.summaryDB == nil {
		return 0, errors.New("summary job store unavailable")
	}
	result, err := r.summaryDB.ExecContext(ctx, `UPDATE article_summary_jobs
 SET state='failed',attempts=0,lease_expires_at=NULL,retry_at=clock_timestamp(),last_error='',updated_at=clock_timestamp()
 WHERE attempts >= $1 AND state IN ('failed','running') AND (state='failed' OR lease_expires_at<=clock_timestamp())`, MaxAutomaticAIAttempts)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// CancelSummary releases a running summary lease when the caller actively
// disconnects before completion. Unlike provider errors or timeouts, a client
// cancel does not consume retry attempts or inflate AI failure-rate alerts.
func (r *ArticleRepository) CancelSummary(id int, token string) error {
	if r.summaryDB == nil {
		return errors.New("summary job store unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := r.summaryDB.ExecContext(ctx, `UPDATE article_summary_jobs SET state='failed',last_error='总结已中断，请重试',lease_expires_at=NULL,
 attempts=GREATEST(attempts-1,0),retry_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE article_id=$1 AND lease_token=$2 AND state='running'`, id, token)
	if err != nil {
		return fmt.Errorf("cancel summary: %w", err)
	}
	return nil
}
