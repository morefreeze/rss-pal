package taskbudget

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"
)

const (
	MinBucketLimit = 1
	MaxBucketLimit = 1000000

	defaultOverrideCacheTTL = 5 * time.Second
)

var ErrRevisionConflict = errors.New("配置已被其他管理员更新，请刷新后重试")

type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

type BucketMeta struct {
	Bucket      string
	Group       string
	Label       string
	Description string
}

// EditableBuckets defines all 11 taskbudget buckets editable via admin API,
// ordered by group ("ai" first, then "system").
var EditableBuckets = []BucketMeta{
	{Bucket: "ai_auto", Group: "ai", Label: "自动总结", Description: "后台抓取文章后的自动 AI 总结与翻译"},
	{Bucket: "ai_manual", Group: "ai", Label: "手动总结", Description: "用户主动触发的 AI 总结、标签建议与问答"},
	{Bucket: "ai_briefing", Group: "ai", Label: "AI 简报", Description: "每日与每周 AI 简报生成"},
	{Bucket: "subscription_fetch", Group: "system", Label: "订阅源刷新", Description: "后台定时拉取用户订阅源更新"},
	{Bucket: "background_fetch", Group: "system", Label: "后台正文抓取", Description: "后台自动抓取文章全文与媒体信息"},
	{Bucket: "fetch", Group: "system", Label: "内容抓取", Description: "按需抓取文章正文、播客或外部链接内容"},
	{Bucket: "capture", Group: "system", Label: "网页网摘", Description: "手动收藏或剪藏网页内容"},
	{Bucket: "subscribe", Group: "system", Label: "订阅源添加", Description: "新增、探测或校验 RSS 订阅源"},
	{Bucket: "interactive", Group: "system", Label: "交互请求", Description: "常规用户交互与高频接口请求"},
	{Bucket: "pdf", Group: "system", Label: "PDF 解析", Description: "PDF 文档解析与图片提取"},
	{Bucket: "background_ocr", Group: "system", Label: "后台 OCR", Description: "后台图片文字识别任务"},
}

var editableBucketSet = func() map[string]BucketMeta {
	m := make(map[string]BucketMeta, len(EditableBuckets))
	for _, b := range EditableBuckets {
		m[b.Bucket] = b
	}
	return m
}()

func IsEditableBucket(bucket string) bool {
	_, ok := editableBucketSet[bucket]
	return ok
}

type BucketLimits struct {
	GlobalDaily      int `json:"global_daily"`
	Daily            int `json:"daily"`
	GlobalConcurrent int `json:"global_concurrent"`
	Concurrent       int `json:"concurrent"`
}

func LimitsFromPolicy(p Policy) BucketLimits {
	return BucketLimits{
		GlobalDaily:      p.GlobalDaily,
		Daily:            p.Daily,
		GlobalConcurrent: p.GlobalConcurrent,
		Concurrent:       p.Concurrent,
	}
}

func ValidateBucketLimits(bucket string, l BucketLimits) error {
	meta, ok := editableBucketSet[bucket]
	if !ok {
		return &ValidationError{Message: fmt.Sprintf("不支持的任务额度类型：%s", bucket)}
	}
	name := meta.Label
	if name == "" {
		name = bucket
	}
	checkRange := func(field string, v int) error {
		if v < MinBucketLimit || v > MaxBucketLimit {
			return &ValidationError{Message: fmt.Sprintf("%s的%s须为 %d～%d", name, field, MinBucketLimit, MaxBucketLimit)}
		}
		return nil
	}
	if err := checkRange("全局每日上限", l.GlobalDaily); err != nil {
		return err
	}
	if err := checkRange("单用户每日上限", l.Daily); err != nil {
		return err
	}
	if err := checkRange("全局并发上限", l.GlobalConcurrent); err != nil {
		return err
	}
	if err := checkRange("单用户并发上限", l.Concurrent); err != nil {
		return err
	}
	if l.Daily > l.GlobalDaily {
		return &ValidationError{Message: fmt.Sprintf("%s的单用户每日上限不能大于全局每日上限", name)}
	}
	if l.Concurrent > l.GlobalConcurrent {
		return &ValidationError{Message: fmt.Sprintf("%s的单用户并发上限不能大于全局并发上限", name)}
	}
	return nil
}

type OverrideRecord struct {
	Revision  int64                   `json:"revision"`
	Overrides map[string]BucketLimits `json:"overrides"`
	UpdatedAt time.Time               `json:"updated_at"`
}

type OverrideStore struct {
	db   *sql.DB
	base Policies
	ttl  time.Duration

	mu       sync.RWMutex
	cached   map[string]BucketLimits
	cachedAt time.Time
	hasCache bool
}

func NewOverrideStore(db *sql.DB, base Policies) *OverrideStore {
	cloned := make(Policies, len(base))
	maps.Copy(cloned, base)
	return &OverrideStore{
		db:   db,
		base: cloned,
		ttl:  defaultOverrideCacheTTL,
	}
}

func (s *OverrideStore) BasePolicies() Policies {
	out := make(Policies, len(s.base))
	maps.Copy(out, s.base)
	return out
}

func (s *OverrideStore) InvalidateCache() {
	s.mu.Lock()
	s.cached = nil
	s.hasCache = false
	s.cachedAt = time.Time{}
	s.mu.Unlock()
}

func (s *OverrideStore) getOverridesCached(ctx context.Context) (map[string]BucketLimits, bool) {
	if s == nil || s.db == nil {
		return nil, false
	}
	s.mu.RLock()
	if s.hasCache && time.Since(s.cachedAt) < s.ttl {
		out := s.cached
		s.mu.RUnlock()
		return out, true
	}
	s.mu.RUnlock()

	rec, err := s.Load(ctx)
	if err != nil {
		return nil, false
	}
	return rec.Overrides, true
}

func applyBucketOverride(p Policy, l BucketLimits) Policy {
	p.Daily = l.Daily
	p.GlobalDaily = l.GlobalDaily
	p.Concurrent = l.Concurrent
	p.GlobalConcurrent = l.GlobalConcurrent
	return p
}

// EffectivePolicies clones base Policies and applies cached/DB overrides for
// allowed buckets. On DB error, it gracefully falls back to base Policies.
func (s *OverrideStore) EffectivePolicies(ctx context.Context) Policies {
	policies, ok := s.ObservedPolicies(ctx)
	if !ok {
		return s.BasePolicies()
	}
	return policies
}

// ObservedPolicies never substitutes defaults for an unavailable override store.
// Admission may fail open to defaults, but the monitor must not infer recovery.
func (s *OverrideStore) ObservedPolicies(ctx context.Context) (Policies, bool) {
	overrides, ok := s.getOverridesCached(ctx)
	if !ok {
		return nil, false
	}
	out := s.BasePolicies()
	for bucket, limits := range overrides {
		if !IsEditableBucket(bucket) {
			continue
		}
		if basePolicy, exists := out[bucket]; exists {
			out[bucket] = applyBucketOverride(basePolicy, limits)
		}
	}
	return out, true
}

// EffectivePolicy returns the live effective Policy for a single bucket.
func (s *OverrideStore) EffectivePolicy(ctx context.Context, bucket string) (Policy, bool) {
	if s == nil {
		return Policy{}, false
	}
	basePolicy, exists := s.base[bucket]
	if !exists {
		return Policy{}, false
	}
	if !IsEditableBucket(bucket) {
		return basePolicy, true
	}
	overrides, ok := s.getOverridesCached(ctx)
	if !ok {
		return basePolicy, true
	}
	if limits, found := overrides[bucket]; found {
		return applyBucketOverride(basePolicy, limits), true
	}
	return basePolicy, true
}

// Load reads revision, overrides, and updated_at directly from DB and refreshes
// the short-TTL in-memory cache.
func (s *OverrideStore) Load(ctx context.Context) (OverrideRecord, error) {
	if s == nil || s.db == nil {
		return OverrideRecord{}, errors.New("override store db not configured")
	}
	qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var rec OverrideRecord
	var raw []byte
	err := s.db.QueryRowContext(qctx, `SELECT revision, overrides, updated_at FROM task_budget_overrides WHERE id = 1`).Scan(&rec.Revision, &raw, &rec.UpdatedAt)
	if err != nil {
		return OverrideRecord{}, err
	}
	parsed := make(map[string]BucketLimits)
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return OverrideRecord{}, err
		}
	}
	// Only keep valid editable buckets from persisted JSONB.
	clean := make(map[string]BucketLimits, len(parsed))
	for bucket, limits := range parsed {
		if IsEditableBucket(bucket) && ValidateBucketLimits(bucket, limits) == nil {
			clean[bucket] = limits
		}
	}
	rec.Overrides = clean

	cacheCopy := make(map[string]BucketLimits, len(clean))
	maps.Copy(cacheCopy, clean)
	s.mu.Lock()
	s.cached = cacheCopy
	s.cachedAt = time.Now()
	s.hasCache = true
	s.mu.Unlock()

	return rec, nil
}

// Save validates and persists the override map using optimistic locking on revision.
// Nil entries are stripped so clearing a bucket reverts to its environment default.
func (s *OverrideStore) Save(ctx context.Context, expectedRevision int64, overrides map[string]*BucketLimits) (OverrideRecord, error) {
	if s == nil || s.db == nil {
		return OverrideRecord{}, errors.New("override store db not configured")
	}
	if expectedRevision < 0 {
		return OverrideRecord{}, &ValidationError{Message: "无效的配置版本号"}
	}
	clean := make(map[string]BucketLimits, len(overrides))
	for bucket, limits := range overrides {
		if !IsEditableBucket(bucket) {
			return OverrideRecord{}, &ValidationError{Message: fmt.Sprintf("不支持的任务额度类型：%s", bucket)}
		}
		if limits == nil {
			continue
		}
		if err := ValidateBucketLimits(bucket, *limits); err != nil {
			return OverrideRecord{}, err
		}
		clean[bucket] = *limits
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return OverrideRecord{}, err
	}

	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var newRev int64
	var updatedAt time.Time
	err = s.db.QueryRowContext(
		qctx,
		`UPDATE task_budget_overrides
		 SET revision = revision + 1, overrides = $2::jsonb, updated_at = clock_timestamp()
		 WHERE id = 1 AND revision = $1
		 RETURNING revision, updated_at`,
		expectedRevision,
		string(raw),
	).Scan(&newRev, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return OverrideRecord{}, ErrRevisionConflict
	}
	if err != nil {
		return OverrideRecord{}, err
	}

	s.InvalidateCache()
	return OverrideRecord{
		Revision:  newRev,
		Overrides: clean,
		UpdatedAt: updatedAt,
	}, nil
}

// UsageSnapshot returns the current UTC date from PostgreSQL, today's global
// attempt counts (owner_id = 0), and active concurrency lease counts per bucket.
func (s *OverrideStore) UsageSnapshot(ctx context.Context, buckets []string) (string, map[string]int, map[string]int, error) {
	if s == nil || s.db == nil {
		return "", nil, nil, errors.New("override store db not configured")
	}
	qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	var utcDay string
	if err := s.db.QueryRowContext(qctx, `SELECT (clock_timestamp() AT TIME ZONE 'UTC')::date::text`).Scan(&utcDay); err != nil {
		return "", nil, nil, err
	}

	allowed := make(map[string]bool, len(buckets))
	for _, b := range buckets {
		allowed[b] = true
	}

	todayAttempts := make(map[string]int, len(buckets))
	rows, err := s.db.QueryContext(qctx, `SELECT bucket, used FROM task_budget_daily WHERE owner_id = 0 AND day = $1::date`, utcDay)
	if err != nil {
		return "", nil, nil, err
	}
	for rows.Next() {
		var bucket string
		var used int
		if err := rows.Scan(&bucket, &used); err != nil {
			rows.Close()
			return "", nil, nil, err
		}
		if len(allowed) == 0 || allowed[bucket] {
			todayAttempts[bucket] = used
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return "", nil, nil, err
	}
	rows.Close()

	activeLeases := make(map[string]int, len(buckets))
	rows, err = s.db.QueryContext(qctx, `SELECT bucket, count(*) FROM task_budget_leases WHERE expires_at > clock_timestamp() GROUP BY bucket`)
	if err != nil {
		return "", nil, nil, err
	}
	for rows.Next() {
		var bucket string
		var count int
		if err := rows.Scan(&bucket, &count); err != nil {
			rows.Close()
			return "", nil, nil, err
		}
		if len(allowed) == 0 || allowed[bucket] {
			activeLeases[bucket] = count
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return "", nil, nil, err
	}
	rows.Close()

	return utcDay, todayAttempts, activeLeases, nil
}
