package ai

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/taskbudget"
)

// ErrAdaptionExhausted is returned when the Adaption Labs free-tier channel
// has been automatically disabled after credit/quota exhaustion and no other
// AI provider channel is configured to serve the request.
var ErrAdaptionExhausted = errors.New("Adaption AI 额度已耗尽，通道已自动停用")

type adaptionChannel struct {
	cfg       config.AdaptionConfig
	mu        sync.Mutex
	keys      []string
	exhausted []bool
	disabled  atomic.Bool
	logOnce   sync.Once
}

// ConfigureAdaption enables the optional zero-UI-config Adaption Labs priority
// channel on this platform Summarizer. Must be called before concurrent use,
// just like ConfigureFailover. Personal clients never call this method.
func (s *Summarizer) ConfigureAdaption(c config.AdaptionConfig) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if !c.Enabled() {
		s.adaption = nil
		return nil
	}
	baseURL := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if baseURL == "" {
		baseURL = config.DefaultAdaptionBaseURL
	}
	model := strings.TrimSpace(c.Model)
	if model == "" {
		model = config.DefaultAdaptionModel
	}
	keys := config.SplitAPIKeys(c.APIKey)
	c.BaseURL = baseURL
	c.Model = model
	c.APIKey = strings.Join(keys, ",")
	s.adaption = &adaptionChannel{
		cfg:       c,
		keys:      keys,
		exhausted: make([]bool, len(keys)),
	}
	return nil
}

// IsAdaptionDisabled reports whether Adaption Labs was configured and has been
// automatically disabled after detecting credit/quota exhaustion.
func (s *Summarizer) IsAdaptionDisabled() bool {
	return s.adaption != nil && s.adaption.isDisabled()
}

func (a *adaptionChannel) isDisabled() bool {
	return a == nil || a.disabled.Load()
}

func (a *adaptionChannel) markKeyExhausted(idx int, reason string, hasFallback bool) {
	a.mu.Lock()
	if idx >= 0 && idx < len(a.exhausted) {
		a.exhausted[idx] = true
	}
	allExhausted := true
	for _, done := range a.exhausted {
		if !done {
			allExhausted = false
			break
		}
	}
	if allExhausted {
		a.disabled.Store(true)
	}
	a.mu.Unlock()

	if allExhausted {
		a.logOnce.Do(func() {
			if hasFallback {
				log.Printf("ai: adaption channel disabled (%s); falling back to default provider", reason)
			} else {
				log.Printf("ai: adaption channel disabled (%s); no fallback provider configured", reason)
			}
		})
	}
}

func (a *adaptionChannel) exhaustedSnapshot() map[int]bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[int]bool, len(a.exhausted))
	for i, done := range a.exhausted {
		if done {
			out[i] = true
		}
	}
	return out
}

func (s *Summarizer) adaptionActive() bool {
	return s.adaption != nil && !s.adaption.isDisabled()
}

func (s *Summarizer) hasPrimaryChannel() bool {
	return s.routingErr == nil && s.baseURL != "" && len(config.SplitAPIKeys(s.apiKey)) > 0
}

func (s *Summarizer) hasFallbackChannel() bool {
	return s.resilience != nil && s.resilience.config.Enabled()
}

func (s *Summarizer) hasNonAdaptionChannel() bool {
	return s.hasPrimaryChannel() || s.hasFallbackChannel()
}

func (s *Summarizer) effectiveRoutingErr() error {
	if s.adaptionActive() {
		return nil
	}
	if s.adaption != nil && s.adaption.isDisabled() && s.routingErr != nil && !s.hasFallbackChannel() {
		return &availabilityError{cause: ErrAdaptionExhausted}
	}
	return s.routingErr
}

func (s *Summarizer) effectiveModel() string {
	if s.adaptionActive() {
		return s.adaption.cfg.Model
	}
	return s.model
}

func (s *Summarizer) effectiveIdentity() (baseURL, model, protocol string) {
	if s.adaptionActive() {
		return s.adaption.cfg.BaseURL, s.adaption.cfg.Model, "openai-compatible"
	}
	return s.baseURL, s.model, s.providerProtocol
}

// isQuotaExhaustedStatusAndBody detects Adaption Labs credit/quota exhaustion
// from HTTP status and a bounded response body prefix without retaining or
// surfacing any raw upstream bytes.
//
// HTTP 402 always means credits are exhausted. HTTP 400/403/429 are treated as
// permanent exhaustion only when the response explicitly indicates credits or
// quota exhaustion (so transient RPM/TPM 429 rate limits do not permanently
// disable Adaption).
func isQuotaExhaustedStatusAndBody(status int, raw []byte) (bool, string) {
	if status == http.StatusPaymentRequired {
		return true, "HTTP 402 payment required"
	}
	if status != http.StatusTooManyRequests && status != http.StatusForbidden && status != http.StatusBadRequest {
		return false, ""
	}

	var codes []string
	var messages []string

	var envelope struct {
		Code                any             `json:"code"`
		Type                string          `json:"type"`
		Message             string          `json:"message"`
		Detail              string          `json:"detail"`
		InsufficientCredits json.RawMessage `json:"insufficientCredits"`
		Error               json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &envelope) == nil {
		if trimmed := strings.TrimSpace(string(envelope.InsufficientCredits)); trimmed != "" && trimmed != "null" && trimmed != "false" {
			return true, fmt.Sprintf("HTTP %d insufficient_credits", status)
		}
		if s := stringifyJSONScalar(envelope.Code); s != "" {
			codes = append(codes, s)
		}
		if envelope.Type != "" {
			codes = append(codes, envelope.Type)
		}
		if envelope.Message != "" {
			messages = append(messages, envelope.Message)
		}
		if envelope.Detail != "" {
			messages = append(messages, envelope.Detail)
		}
		if len(envelope.Error) > 0 {
			var errObj struct {
				Code    any    `json:"code"`
				Type    string `json:"type"`
				Message string `json:"message"`
				Detail  string `json:"detail"`
			}
			if json.Unmarshal(envelope.Error, &errObj) == nil {
				if s := stringifyJSONScalar(errObj.Code); s != "" {
					codes = append(codes, s)
				}
				if errObj.Type != "" {
					codes = append(codes, errObj.Type)
				}
				if errObj.Message != "" {
					messages = append(messages, errObj.Message)
				}
				if errObj.Detail != "" {
					messages = append(messages, errObj.Detail)
				}
			} else {
				var errStr string
				if json.Unmarshal(envelope.Error, &errStr) == nil && errStr != "" {
					messages = append(messages, errStr)
				}
			}
		}
	} else if len(raw) > 0 {
		messages = append(messages, string(raw))
	}

	for _, c := range codes {
		norm := strings.ToLower(strings.TrimSpace(c))
		switch norm {
		case "insufficient_quota",
			"insufficient_credits",
			"insufficient_credit",
			"insufficient_balance",
			"credit_exhausted",
			"credits_exhausted",
			"quota_exhausted",
			"quota_exceeded",
			"out_of_credits",
			"no_credits",
			"billing_hard_limit_reached",
			"billing_not_active",
			"payment_required",
			"balance_exhausted":
			return true, fmt.Sprintf("HTTP %d %s", status, norm)
		}
	}

	exhaustionPhrases := []string{
		"insufficient_quota",
		"insufficient quota",
		"insufficient_credits",
		"insufficient credits",
		"insufficient credit",
		"insufficient balance",
		"credit exhausted",
		"credits exhausted",
		"quota exhausted",
		"exceeded your current quota",
		"out of credits",
		"out of credit",
		"no credits remaining",
		"not enough credits",
		"not enough credit",
		"billing hard limit",
		"credit balance is too low",
		"balance is insufficient",
		"credits depleted",
		"quota depleted",
	}
	for _, msg := range messages {
		lower := strings.ToLower(msg)
		for _, phrase := range exhaustionPhrases {
			if strings.Contains(lower, phrase) {
				return true, fmt.Sprintf("HTTP %d quota/credits exhausted", status)
			}
		}
	}
	return false, ""
}

func stringifyJSONScalar(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return fmt.Sprintf("%.0f", x)
	default:
		return ""
	}
}

func (s *Summarizer) buildAdaptionRequest(req *http.Request) (*http.Request, error) {
	if req.GetBody == nil {
		return nil, errors.New("AI request cannot be replayed")
	}
	origBody, err := req.GetBody()
	if err != nil {
		return nil, errors.New("AI request cannot be replayed")
	}
	var payload map[string]json.RawMessage
	decodeErr := json.NewDecoder(origBody).Decode(&payload)
	origBody.Close()
	if decodeErr != nil || payload == nil {
		return nil, errors.New("invalid AI request payload")
	}
	payload["model"], _ = json.Marshal(s.adaption.cfg.Model)
	delete(payload, "reasoning_effort")
	if effort := s.summaryReasoningEffort(s.adaption.cfg.Model); effort != "" {
		payload["reasoning_effort"], _ = json.Marshal(effort)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, errors.New("invalid AI request payload")
	}
	next, err := http.NewRequestWithContext(req.Context(), req.Method, s.adaption.cfg.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid adaption endpoint")
	}
	next.Header = req.Header.Clone()
	return next, nil
}

// tryAdaption attempts the request on the Adaption Labs priority channel.
// It returns (resp, err, fallback):
//   - fallback == false: return (resp, err) directly to the caller.
//   - fallback == true:  Adaption could not serve the request (exhausted,
//     temporarily rate-limited/down, or rejected); caller should fall back to
//     the default/fallback provider if configured.
func (s *Summarizer) tryAdaption(req *http.Request, r *resilience) (*http.Response, error, bool) {
	if err := req.Context().Err(); err != nil {
		return nil, err, false
	}
	if !s.adaptionActive() {
		return nil, &availabilityError{cause: ErrAdaptionExhausted}, true
	}
	adaptionReq, err := s.buildAdaptionRequest(req)
	if err != nil {
		return nil, err, s.hasNonAdaptionChannel()
	}
	if adaptionReq.Body != nil {
		defer adaptionReq.Body.Close()
	}

	if r == nil {
		r = newResilience()
	}
	adaptionClient := *s
	adaptionClient.baseURL = s.adaption.cfg.BaseURL
	adaptionClient.apiKey = s.adaption.cfg.APIKey
	adaptionClient.model = s.adaption.cfg.Model
	adaptionClient.providerProtocol = "openai-compatible"
	adaptionClient.articleRouted = true // disallow redirecting credentials
	adaptionClient.adaption = nil

	p := r.state(&adaptionClient)
	tried := s.adaption.exhaustedSnapshot()
	hasFallback := s.hasNonAdaptionChannel()
	var lastErr error

	for {
		if err := req.Context().Err(); err != nil {
			return nil, err, false
		}
		if s.adaption.isDisabled() {
			return nil, &availabilityError{cause: ErrAdaptionExhausted}, true
		}
		k, epoch, err := p.acquire(r.now(), tried)
		if err != nil {
			if lastErr != nil {
				err = lastErr
			}
			return nil, &availabilityError{cause: err}, true
		}
		tried[k] = true

		next := adaptionReq.Clone(req.Context())
		if adaptionReq.GetBody != nil {
			next.Body, err = adaptionReq.GetBody()
			if err != nil {
				p.finish(k, epoch, r.now(), r.config, false, false, false)
				return nil, errors.New("AI request cannot be replayed"), hasFallback
			}
		}
		selected := adaptionClient
		selected.apiKey = p.keys[k]
		next.Header.Set("Authorization", "Bearer "+selected.apiKey)

		resp, err := selected.doAdmittedOnce(next)
		if next.Body != nil {
			next.Body.Close()
		}
		if s.generation != nil {
			s.lastSummaryRequest = selected.lastSummaryRequest
		}
		if err != nil {
			if taskbudget.IsDenied(err) || req.Context().Err() != nil {
				p.finish(k, epoch, r.now(), r.config, false, false, false)
				return nil, safeRequestError(err), false
			}
			failed := networkFailure(err)
			p.finish(k, epoch, r.now(), r.config, failed, failed, false)
			lastErr = safeRequestError(err)
			if !failed {
				return nil, lastErr, hasFallback
			}
			continue
		}

		if resp.StatusCode == http.StatusOK {
			resp.Body = &providerBody{ReadCloser: resp.Body, finish: func(readErr error) {
				failed := readErr != nil && req.Context().Err() == nil && networkFailure(readErr)
				p.finish(k, epoch, r.now(), r.config, failed, failed, readErr == nil)
			}}
			return resp, nil, false
		}

		// Inspect a bounded prefix for quota exhaustion or content filter without
		// ever retaining or surfacing raw upstream bytes.
		var raw []byte
		if resp.StatusCode == http.StatusPaymentRequired ||
			resp.StatusCode == http.StatusTooManyRequests ||
			resp.StatusCode == http.StatusForbidden ||
			resp.StatusCode == http.StatusBadRequest ||
			resp.StatusCode == http.StatusUnprocessableEntity ||
			resp.StatusCode == http.StatusUnavailableForLegalReasons {
			raw, _ = io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		}
		exhausted, reason := isQuotaExhaustedStatusAndBody(resp.StatusCode, raw)
		if exhausted {
			resp.Body.Close() // release admission lease before retry/fallback
			p.finish(k, epoch, r.now(), r.config, false, false, false)
			s.adaption.markKeyExhausted(k, reason, hasFallback)
			lastErr = ErrAdaptionExhausted
			continue
		}

		if retryableStatus(resp.StatusCode) {
			resp.Body.Close() // release admission lease before next key/fallback
			p.finish(k, epoch, r.now(), r.config, true, resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500, false)
			lastErr = fmt.Errorf("AI provider HTTP %d", resp.StatusCode)
			continue
		}

		// Other 4xx responses (content_filter, unsupported payload/vision, etc.).
		filtered := (resp.StatusCode == http.StatusBadRequest ||
			resp.StatusCode == http.StatusUnprocessableEntity ||
			resp.StatusCode == http.StatusUnavailableForLegalReasons) && isContentFilterErrorBody(raw)
		resp.Body.Close()
		p.finish(k, epoch, r.now(), r.config, false, false, false)
		if hasFallback {
			if filtered {
				return nil, &completionError{reason: "content_filter"}, true
			}
			return nil, fmt.Errorf("AI provider HTTP %d", resp.StatusCode), true
		}
		if filtered {
			return nil, &completionError{reason: "content_filter"}, false
		}
		resp.Body = io.NopCloser(bytes.NewBufferString(fmt.Sprintf("AI provider HTTP %d", resp.StatusCode)))
		resp.ContentLength = -1
		return resp, nil, false
	}
}
