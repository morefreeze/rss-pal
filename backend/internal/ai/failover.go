package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/taskbudget"
)

type resilience struct {
	mu        sync.Mutex
	providers map[string]*providerState
	config    config.FailoverConfig
	now       func() time.Time
}

func newResilience() *resilience {
	return &resilience{providers: make(map[string]*providerState), now: time.Now,
		config: config.FailoverConfig{FailureThreshold: 3, Cooldown: 30 * time.Second, KeyCooldown: 30 * time.Second}}
}

// ConfigureFailover must be called before concurrent use, just like SetVisionModel.
// Explicit configuration keeps platform credentials out of personal clients.
func (s *Summarizer) ConfigureFailover(c config.FailoverConfig) error {
	if err := c.Validate(); err != nil {
		return err
	}
	r := newResilience()
	if c.FailureThreshold <= 0 {
		c.FailureThreshold = r.config.FailureThreshold
	}
	if c.Cooldown <= 0 {
		c.Cooldown = r.config.Cooldown
	}
	if c.KeyCooldown <= 0 {
		c.KeyCooldown = r.config.KeyCooldown
	}
	r.config = c
	s.resilience = r
	return nil
}

type providerState struct {
	mu        sync.Mutex
	keys      []string
	cooling   []time.Time
	next      int
	failures  int
	openUntil time.Time
	probing   bool
	epoch     uint64 // ignore completions from requests admitted before an open
}

func (r *resilience) state(s *Summarizer) *providerState {
	// Models share a circuit and key pool; changed credentials get fresh state.
	protocol := "openai-compatible"
	if s.providerProtocol == "anthropic" {
		protocol = "anthropic"
	}
	keys := config.SplitAPIKeys(s.apiKey)
	id := summaryHash(strings.TrimRight(s.baseURL, "/") + "\x00" + protocol + "\x00" + strings.Join(keys, ","))
	r.mu.Lock()
	defer r.mu.Unlock()
	if p := r.providers[id]; p != nil {
		return p
	}
	p := &providerState{keys: keys, cooling: make([]time.Time, len(keys))}
	r.providers[id] = p
	return p
}

var errCircuitOpen = errors.New("AI provider circuit is open")
var errKeysCooling = errors.New("AI provider has no available API keys")

// One permit per HTTP attempt. A half-open permit remains held until the body
// closes, including streamed responses. Never wait under the mutex for I/O.
func (p *providerState) acquire(now time.Time, tried map[int]bool) (int, uint64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.probing || now.Before(p.openUntil) {
		return 0, 0, errCircuitOpen
	}
	for i := 0; i < len(p.keys); i++ {
		k := (p.next + i) % len(p.keys)
		if !tried[k] && !now.Before(p.cooling[k]) {
			p.next = (k + 1) % len(p.keys)
			p.probing = !p.openUntil.IsZero()
			return k, p.epoch, nil
		}
	}
	return 0, 0, errKeysCooling
}

func (p *providerState) finish(k int, epoch uint64, now time.Time, c config.FailoverConfig, cool, failed, success bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if cool {
		p.cooling[k] = now.Add(c.KeyCooldown)
	}
	if epoch != p.epoch {
		return
	}
	probe := p.probing
	p.probing = false
	if success {
		p.failures = 0
		p.openUntil = time.Time{}
		return
	}
	if failed {
		p.failures++
	}
	if failed && (probe || p.failures >= c.FailureThreshold) {
		p.openUntil = now.Add(c.Cooldown)
		p.epoch++
	}
}

// availabilityError prevents the older outer retry loops from replaying an
// already exhausted key/fallback cycle (or sleeping on an open circuit).
type availabilityError struct{ cause error }

func (e *availabilityError) Error() string   { return e.cause.Error() }
func (e *availabilityError) Unwrap() error   { return e.cause }
func (e *availabilityError) Transient() bool { return false }
func isAvailabilityError(err error) bool     { var e *availabilityError; return errors.As(err, &e) }

func retryableStatus(status int) bool {
	return status == 429 || status == 401 || status == 403 || status >= 500 && status <= 599
}
func networkFailure(err error) bool {
	// url.Error implements net.Error even when its cause is a permanent local
	// configuration/TLS error. Classify the underlying transport failure.
	var urlErr *url.Error
	for errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	var netErr net.Error
	return errors.As(err, &netErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || isTransientNetErr(err)
}

// Sanitizing at the common transport boundary also protects nonstream callers.
// Do not return upstream error bodies: they can echo any key, including a key
// other than the one used on this attempt, in arbitrary encodings. Inspect a
// bounded JSON prefix strictly to detect provider content-filter rejections
// without retaining or surfacing any raw bytes.
func safeResponse(resp *http.Response) bool {
	if resp.StatusCode == http.StatusOK {
		return false
	}
	filtered := false
	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity || resp.StatusCode == http.StatusUnavailableForLegalReasons {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		filtered = isContentFilterErrorBody(raw)
	}
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewBufferString(fmt.Sprintf("AI provider HTTP %d", resp.StatusCode)))
	resp.ContentLength = -1
	return filtered
}

func isContentFilterErrorBody(raw []byte) bool {
	var body struct {
		ContentFilter []json.RawMessage `json:"contentFilter"`
		Error         struct {
			Code string `json:"code"`
			Type string `json:"type"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return false
	}
	if len(body.ContentFilter) > 0 {
		return true
	}
	code := strings.ToLower(strings.TrimSpace(body.Error.Code))
	errType := strings.ToLower(strings.TrimSpace(body.Error.Type))
	return code == "1301" || code == "content_filter" || errType == "content_filter"
}

func safeRequestError(err error) error {
	if err == nil || taskbudget.IsDenied(err) {
		return err
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return &anthropicNetworkError{message: "AI provider request failed", transient: networkFailure(err)}
}

func (s *Summarizer) doAdmitted(req *http.Request) (*http.Response, error) {
	r := s.resilience
	if s.adaption != nil {
		var adaptionErr error
		if s.adaptionActive() {
			resp, err, fallback := s.tryAdaption(req, r)
			if !fallback {
				if req.Body != nil {
					req.Body.Close()
				}
				return resp, err
			}
			adaptionErr = err
		}
		if req.Context().Err() != nil {
			if req.Body != nil {
				req.Body.Close()
			}
			return nil, req.Context().Err()
		}
		if !s.hasPrimaryChannel() {
			if s.hasFallbackChannel() {
				if req.Body != nil {
					defer req.Body.Close()
				}
				return s.tryFallback(req, r)
			}
			if req.Body != nil {
				req.Body.Close()
			}
			if s.adaption.isDisabled() {
				return nil, &availabilityError{cause: ErrAdaptionExhausted}
			}
			if adaptionErr != nil {
				return nil, adaptionErr
			}
			if s.routingErr != nil {
				return nil, s.routingErr
			}
			return nil, &availabilityError{cause: ErrAdaptionExhausted}
		}
	}
	if r == nil || len(config.SplitAPIKeys(s.apiKey)) <= 1 && !r.config.Enabled() {
		resp, err := s.doAdmittedOnce(req)
		if err != nil {
			return nil, safeRequestError(err)
		}
		if safeResponse(resp) {
			return nil, &completionError{reason: "content_filter"}
		}
		resp.Body = &providerBody{ReadCloser: resp.Body, finish: func(error) {}}
		return resp, nil
	}
	if req.Body != nil {
		defer req.Body.Close()
	}
	resp, err, eligible := s.tryProvider(req, r)
	if !eligible || !r.config.Enabled() || req.Context().Err() != nil {
		return resp, err
	}
	return s.tryFallback(req, r)
}

func (s *Summarizer) tryFallback(req *http.Request, r *resilience) (*http.Response, error) {
	fallback := *s
	fallback.baseURL, fallback.apiKey, fallback.model = r.config.BaseURL, r.config.APIKey, r.config.Model
	fallback.providerProtocol = r.config.Provider
	fallback.articleRouted = true // disallow redirecting credentials
	fallback.adaption = nil
	if req.GetBody == nil {
		return nil, errors.New("AI fallback request cannot be replayed")
	}
	fallbackReq, buildErr := req.GetBody()
	if buildErr != nil {
		return nil, errors.New("AI fallback request cannot be replayed")
	}
	var payload map[string]json.RawMessage
	decodeErr := json.NewDecoder(fallbackReq).Decode(&payload)
	fallbackReq.Close()
	if decodeErr != nil || payload == nil {
		return nil, errors.New("invalid AI fallback request")
	}
	payload["model"], _ = json.Marshal(fallback.model)
	delete(payload, "reasoning_effort")
	if effort := fallback.summaryReasoningEffort(fallback.model); effort != "" {
		payload["reasoning_effort"], _ = json.Marshal(effort)
	}
	body, _ := json.Marshal(payload)
	next, buildErr := http.NewRequestWithContext(req.Context(), req.Method, fallback.baseURL+"/chat/completions", bytes.NewReader(body))
	if buildErr != nil {
		return nil, errors.New("invalid AI fallback endpoint")
	}
	next.Header = req.Header.Clone()
	defer next.Body.Close()
	resp, err, _ := fallback.tryProvider(next, r)
	if s.generation != nil {
		s.lastSummaryRequest = fallback.lastSummaryRequest
	}
	return resp, err
}

func (s *Summarizer) tryProvider(req *http.Request, r *resilience) (*http.Response, error, bool) {
	if req.Body != nil && req.GetBody == nil {
		return nil, errors.New("AI request cannot be replayed"), false
	}
	p := r.state(s)
	tried := map[int]bool{}
	var lastErr error
	for {
		if err := req.Context().Err(); err != nil {
			return nil, err, false
		}
		k, epoch, err := p.acquire(r.now(), tried)
		if err != nil {
			if lastErr != nil {
				err = lastErr
			}
			return nil, &availabilityError{cause: err}, true
		}
		tried[k] = true
		next := req.Clone(req.Context())
		if req.GetBody != nil {
			next.Body, err = req.GetBody()
			if err != nil {
				p.finish(k, epoch, r.now(), r.config, false, false, false)
				return nil, errors.New("AI request cannot be replayed"), false
			}
		}
		selected := *s
		selected.apiKey = p.keys[k]
		selected.articleRouted = true
		next.Header.Set("Authorization", "Bearer "+selected.apiKey)
		resp, err := selected.doAdmittedOnce(next)
		if next.Body != nil {
			next.Body.Close()
		}
		if s.generation != nil {
			s.lastSummaryRequest = selected.lastSummaryRequest
		}
		if err != nil {
			failed := !taskbudget.IsDenied(err) && req.Context().Err() == nil && networkFailure(err)
			p.finish(k, epoch, r.now(), r.config, failed, failed, false)
			lastErr = safeRequestError(err)
			if !failed {
				return nil, lastErr, false
			}
			continue
		}
		if retryableStatus(resp.StatusCode) {
			resp.Body.Close() // release admission before the next key/provider
			p.finish(k, epoch, r.now(), r.config, true, resp.StatusCode == 429 || resp.StatusCode >= 500, false)
			lastErr = fmt.Errorf("AI provider HTTP %d", resp.StatusCode)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			p.finish(k, epoch, r.now(), r.config, false, false, false)
			if safeResponse(resp) {
				// Content moderation is content-specific, not an API key/provider
				// outage: do not trip the primary breaker, but allow a distinct
				// fallback provider (if configured) to process the request.
				return nil, &completionError{reason: "content_filter"}, true
			}
			return resp, nil, false
		}
		resp.Body = &providerBody{ReadCloser: resp.Body, finish: func(readErr error) {
			failed := readErr != nil && req.Context().Err() == nil && networkFailure(readErr)
			p.finish(k, epoch, r.now(), r.config, failed, failed, readErr == nil)
		}}
		return resp, nil, false
	}
}

type providerBody struct {
	io.ReadCloser
	once   sync.Once
	finish func(error)
}

func (b *providerBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		cause := err
		if err == io.EOF {
			cause = nil
		}
		b.once.Do(func() { b.finish(cause) })
		if err != io.EOF {
			err = safeRequestError(err)
		}
	}
	return n, err
}
func (b *providerBody) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(func() { b.finish(err) })
	return safeRequestError(err)
}
