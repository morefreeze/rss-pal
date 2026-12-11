package zaiquota

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"time"
)

type inflightCall struct {
	done         chan struct{}
	revision     int64
	keySig       string
	forceRefresh bool
	result       Snapshot
}

// Service manages Z.AI quota discovery, concurrent fetching, in-memory TTL
// caching, in-flight coalescing, and automatic invalidation on config revision
// changes.
type Service struct {
	routing        RoutingProvider
	env            EnvConfig
	client         *Client
	ttl            time.Duration
	maxConcurrency int
	now            func() time.Time

	mu             sync.Mutex
	hasCache       bool
	cached         Snapshot
	cachedAt       time.Time
	cachedRevision int64
	cachedKeySig   string
	inflight       *inflightCall
}

// NewService creates a Service with a 120s cache TTL and 4-way bounded
// concurrency.
func NewService(routing RoutingProvider, env EnvConfig) *Service {
	return &Service{
		routing:        routing,
		env:            env,
		client:         NewClient(nil),
		ttl:            DefaultCacheTTL,
		maxConcurrency: DefaultMaxConcurrency,
		now:            time.Now,
	}
}

// WithHTTPClient overrides the underlying HTTP client (useful for testing).
func (s *Service) WithHTTPClient(hc *http.Client) *Service {
	s.client = NewClient(hc)
	s.client.now = s.now
	return s
}

// WithClock overrides the clock (useful for testing TTL and 5h reset guards).
func (s *Service) WithClock(now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	s.now = now
	s.client.now = now
	return s
}

// WithTTL overrides the cache TTL (useful for testing).
func (s *Service) WithTTL(ttl time.Duration) *Service {
	if ttl > 0 {
		s.ttl = ttl
	}
	return s
}

// GetQuota returns the current quota snapshot for all discovered Z.AI keys.
// When forceRefresh is false, a fresh cached snapshot matching the current
// platform_ai_config revision and discovered key set is returned immediately.
func (s *Service) GetQuota(ctx context.Context, forceRefresh bool) (Snapshot, error) {
	keys, configRev := discoverKeys(ctx, s.routing, s.env)
	keySig := computeKeySig(keys)

	s.mu.Lock()
	if !forceRefresh && s.hasCache &&
		s.cachedRevision == configRev &&
		s.cachedKeySig == keySig &&
		s.now().Sub(s.cachedAt) < s.ttl {
		snap := cloneSnapshot(s.cached)
		snap.Cached = true
		s.mu.Unlock()
		return snap, nil
	}

	if s.inflight != nil &&
		s.inflight.revision == configRev &&
		s.inflight.keySig == keySig &&
		(!forceRefresh || s.inflight.forceRefresh) {
		call := s.inflight
		s.mu.Unlock()
		select {
		case <-call.done:
			snap := cloneSnapshot(call.result)
			snap.Cached = false
			return snap, nil
		case <-ctx.Done():
			return Snapshot{}, ctx.Err()
		}
	}

	call := &inflightCall{
		done:         make(chan struct{}),
		revision:     configRev,
		keySig:       keySig,
		forceRefresh: forceRefresh,
	}
	s.inflight = call
	s.mu.Unlock()

	// Run the shared upstream fetch in a detached context with bounded timeout
	// so one caller disconnecting doesn't abort other coalesced callers.
	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	go func() {
		defer cancel()
		results := s.fetchAll(fetchCtx, keys)
		fetchedAt := s.now().UTC()
		snap := Snapshot{
			FetchedAt:       fetchedAt,
			Cached:          false,
			CacheTTLSeconds: int(s.ttl / time.Second),
			Keys:            results,
		}

		s.mu.Lock()
		s.cached = cloneSnapshot(snap)
		s.cachedAt = fetchedAt
		s.cachedRevision = configRev
		s.cachedKeySig = keySig
		s.hasCache = true
		if s.inflight == call {
			s.inflight = nil
		}
		call.result = snap
		close(call.done)
		s.mu.Unlock()
	}()

	select {
	case <-call.done:
		snap := cloneSnapshot(call.result)
		snap.Cached = false
		return snap, nil
	case <-ctx.Done():
		return Snapshot{}, ctx.Err()
	}
}

func (s *Service) fetchAll(ctx context.Context, keys []discoveredKey) []KeyQuota {
	results := make([]KeyQuota, len(keys))
	if len(keys) == 0 {
		return results
	}
	limit := s.maxConcurrency
	if limit <= 0 {
		limit = DefaultMaxConcurrency
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for i, dk := range keys {
		wg.Add(1)
		go func(idx int, key discoveredKey) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[idx] = s.client.Fetch(ctx, key)
		}(i, dk)
	}
	wg.Wait()
	return results
}

func computeKeySig(keys []discoveredKey) string {
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k.ID))
		h.Write([]byte{0})
		h.Write([]byte(k.Origin))
		h.Write([]byte{0})
		h.Write([]byte(k.EndpointLabel))
		h.Write([]byte{0})
		h.Write([]byte(strings.Join(k.Sources, ",")))
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func cloneSnapshot(src Snapshot) Snapshot {
	dst := src
	dst.Keys = make([]KeyQuota, len(src.Keys))
	for i, k := range src.Keys {
		kc := k
		kc.Sources = append([]string(nil), k.Sources...)
		if k.Weekly != nil {
			w := cloneWindow(*k.Weekly)
			kc.Weekly = &w
		}
		if k.FiveHour != nil {
			f := cloneWindow(*k.FiveHour)
			kc.FiveHour = &f
		}
		if k.MCPMonthly != nil {
			m := *k.MCPMonthly
			m.Usage = cloneInt64Ptr(k.MCPMonthly.Usage)
			m.CurrentValue = cloneInt64Ptr(k.MCPMonthly.CurrentValue)
			m.Remaining = cloneInt64Ptr(k.MCPMonthly.Remaining)
			if len(k.MCPMonthly.Details) > 0 {
				m.Details = append([]MCPUsageDetail(nil), k.MCPMonthly.Details...)
			}
			kc.MCPMonthly = &m
		}
		dst.Keys[i] = kc
	}
	return dst
}

func cloneWindow(w QuotaWindow) QuotaWindow {
	w.Usage = cloneInt64Ptr(w.Usage)
	w.CurrentValue = cloneInt64Ptr(w.CurrentValue)
	w.Remaining = cloneInt64Ptr(w.Remaining)
	return w
}

func cloneInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
