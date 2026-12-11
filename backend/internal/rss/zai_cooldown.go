package rss

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var errZAIReaderCooling = errors.New("z.ai reader is cooling down")

// Registry identities contain no plaintext credentials. Only production constructors
// use this registry; newZAIReader always owns an isolated state for tests and callers.
var zaiReaderCooldowns sync.Map

func sharedZAIReaderCooldown(endpoint, apiKey string) *zaiReaderCooldown {
	id := sha256.Sum256([]byte(endpoint + "\x00" + strings.TrimSpace(apiKey)))
	state, _ := zaiReaderCooldowns.LoadOrStore(id, &zaiReaderCooldown{now: time.Now})
	return state.(*zaiReaderCooldown)
}

type zaiReaderCooldown struct {
	mu            sync.Mutex
	now           func() time.Time // Set before use; called under mu.
	cooldownUntil time.Time
	streak        int
	probing       bool
	epoch         uint64
}

func (c *zaiReaderCooldown) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (r *zaiReader) isAvailable() bool {
	if r == nil || r.apiKey == "" {
		return false
	}
	c := r.cooldown
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.probing && !c.clock().Before(c.cooldownUntil)
}

// Acquire the half-open permit before waiting for a transport slot. No I/O or
// semaphore wait may occur under mu. Every permit must be finished, even on panic.
func (c *zaiReaderCooldown) acquire() (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.probing || c.clock().Before(c.cooldownUntil) {
		return 0, errZAIReaderCooling
	}
	c.probing = !c.cooldownUntil.IsZero()
	return c.epoch, nil
}

func (c *zaiReaderCooldown) current(epoch uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.epoch == epoch
}

func (c *zaiReaderCooldown) finish(epoch uint64, success bool, err error) {
	var logMessage string
	// Snapshot allowlisted log metadata under the lock, but never wait for a
	// potentially blocking log writer while holding the admission mutex.
	defer func() {
		if logMessage != "" {
			log.Print(logMessage)
		}
	}()
	c.mu.Lock()
	defer c.mu.Unlock()
	// Old in-flight requests may neither clear a new cooldown nor steal its probe.
	if epoch != c.epoch {
		return
	}
	probe := c.probing
	c.probing = false
	var failure *zaiReaderFailure
	if errors.As(err, &failure) && failure.class != "" {
		if c.streak < 16 {
			c.streak++
		}
		base, cap := 10*time.Minute, time.Hour
		if failure.class == "quota_or_auth" {
			base, cap = time.Hour, 6*time.Hour
		}
		duration := min(base*time.Duration(1<<uint(c.streak-1)), cap)
		duration = max(duration, min(failure.retryAfter, 24*time.Hour))
		c.cooldownUntil = c.clock().Add(duration)
		c.epoch++
		logMessage = fmt.Sprintf("Z.ai Reader cooldown: class=%s stage=%s http_status=%d rpc_code=%d duration=%s", failure.class, failure.stage, failure.status, failure.code, duration)
	} else if probe && success {
		c.cooldownUntil = time.Time{}
		c.streak = 0
		logMessage = "Z.ai Reader cooldown cleared after successful probe"
	}
	// A cancelled/panicking/failed probe only releases its permit. Its expired
	// deadline and backoff streak remain intact so the next caller can probe.
}

// Only allowlisted metadata survives the response boundary, never raw messages,
// URLs, headers, session IDs or transport errors (which can echo credentials).
type zaiReaderFailure struct {
	class      string
	stage      string
	status     int
	code       int
	retryAfter time.Duration
}

func (e *zaiReaderFailure) Error() string {
	return fmt.Sprintf("z.ai reader %s: upstream error (http status %d, json-rpc error %d)", e.stage, e.status, e.code)
}

// Bare numbers are never provider codes: they may be ports or article IDs.
var zaiExplicitCode = regexp.MustCompile(`(?i)(?:^|[\s,(\[{;])(?:error code|errcode|code|错误码)[\s:=：]+(1302|1303|1305|1111|1112|1113|1308|1309|1310)\b`)
var zaiErrorURL = regexp.MustCompile(`(?i)\bhttps?://\S+`)

func zaiReaderCodeClass(code int) string {
	switch code {
	case 1302, 1303, 1305:
		return "rate_limit"
	case 1111, 1112, 1113, 1308, 1309, 1310:
		return "quota_or_auth"
	default:
		return ""
	}
}

// Only named error fields carry provider evidence. Never flatten JSON objects:
// url/host/path or unrelated metadata must not contribute codes or keywords.
func zaiReaderErrorEvidence(raw string, depth int) (codes []int, messages []string) {
	if depth > 8 {
		return nil, nil
	}
	var object map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &object) == nil && object != nil {
		for _, field := range []string{"code", "error_code", "errorCode", "errcode", "errno"} {
			value, ok := object[field]
			if !ok {
				continue
			}
			number := string(value)
			var text string
			if json.Unmarshal(value, &text) == nil {
				number = text
			}
			if number != "" && strings.Trim(number, "0123456789") == "" {
				if code, err := strconv.Atoi(number); err == nil && zaiReaderCodeClass(code) != "" {
					codes = append(codes, code)
				}
			}
		}
		for _, field := range []string{"error", "message", "msg", "detail"} {
			value, ok := object[field]
			if !ok {
				continue
			}
			// Only error may be an object. Message fields must be strings.
			var text string
			if json.Unmarshal(value, &text) == nil {
				nestedCodes, nestedMessages := zaiReaderErrorEvidence(text, depth+1)
				codes = append(codes, nestedCodes...)
				messages = append(messages, nestedMessages...)
			} else if field == "error" {
				nestedCodes, nestedMessages := zaiReaderErrorEvidence(string(value), depth+1)
				codes = append(codes, nestedCodes...)
				messages = append(messages, nestedMessages...)
			}
		}
		return codes, messages
	}
	var text string
	if json.Unmarshal([]byte(raw), &text) == nil {
		return zaiReaderErrorEvidence(text, depth+1)
	}
	// Other JSON types and malformed object/array payloads are not plain messages.
	trimmed := strings.TrimSpace(raw)
	if json.Valid([]byte(raw)) || strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		return nil, nil
	}
	// A message can quote a target URL whose path/query contains code labels or
	// quota words. Remove the complete token before either kind of matching.
	raw = zaiErrorURL.ReplaceAllString(raw, " ")
	// MCP tool errors frequently wrap a provider JSON error with a short prefix
	// (e.g. `MCP error -429: {"error":{"code":"1310",...}}`). Split and decode
	// the embedded JSON object through the strict allowlisted field extractor so
	// unrelated JSON fields like `url` or `data` never act as cooldown evidence.
	if idx := strings.IndexByte(raw, '{'); idx > 0 {
		suffix := strings.TrimSpace(raw[idx:])
		var embedded map[string]json.RawMessage
		if json.Unmarshal([]byte(suffix), &embedded) == nil && embedded != nil {
			prefixCodes, prefixMessages := zaiReaderErrorEvidence(strings.TrimSpace(raw[:idx]), depth+1)
			suffixCodes, suffixMessages := zaiReaderErrorEvidence(suffix, depth+1)
			return append(prefixCodes, suffixCodes...), append(prefixMessages, suffixMessages...)
		}
	}
	for _, match := range zaiExplicitCode.FindAllStringSubmatch(raw, -1) {
		code, _ := strconv.Atoi(match[1])
		codes = append(codes, code)
	}
	return codes, []string{strings.ToLower(raw)}
}

// HTTP endpoint and JSON-RPC failures identify the provider itself.
func classifyZAIReaderFailure(stage string, status, code int, message string) *zaiReaderFailure {
	return classifyZAIReaderEvidence(stage, status, code, true, []string{message})
}

// tools/call errors can originate at the target website. Generic rate-limit
// wording there is insufficient to disable every source sharing this API key.
func classifyZAIReaderToolFailure(stage string, messages ...string) *zaiReaderFailure {
	return classifyZAIReaderEvidence(stage, 0, 0, false, messages)
}

func classifyZAIReaderEvidence(stage string, status, code int, provider bool, rawMessages []string) *zaiReaderFailure {
	failure := &zaiReaderFailure{stage: stage, status: status, code: code}
	switch {
	case status == http.StatusTooManyRequests:
		failure.class = "rate_limit"
		return failure
	case status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusPaymentRequired:
		failure.class = "quota_or_auth"
		return failure
	case status >= 500:
		return failure
	}
	if class := zaiReaderCodeClass(code); class != "" {
		failure.class = class
		return failure
	}
	var messages []string
	for _, raw := range rawMessages {
		codes, texts := zaiReaderErrorEvidence(raw, 0)
		if len(codes) > 0 {
			failure.class = zaiReaderCodeClass(codes[0])
			return failure
		}
		messages = append(messages, texts...)
	}
	for _, text := range messages {
		for _, keyword := range []string{"insufficient balance", "quota exceeded", "quota exhausted", "out of quota", "usage limit", "plan limit", "package expired", "billing limit", "billing quota", "billing hard limit", "credit exhausted", "weekly/monthly limit exhausted", "weekly limit exhausted", "monthly limit exhausted", "余额不足", "额度不足", "额度已用完", "配额已用完", "配额超限", "套餐已到期", "欠费", "次数已用完"} {
			if strings.Contains(text, keyword) {
				failure.class = "quota_or_auth"
				return failure
			}
		}
	}
	if provider {
		for _, text := range messages {
			for _, keyword := range []string{"rate limit", "too many requests", "concurrency limit", "qps limit", "频率限制", "请求过于频繁", "触发限流"} {
				if strings.Contains(text, keyword) {
					failure.class = "rate_limit"
					return failure
				}
			}
		}
	}
	return failure
}

func parseZAIReaderRetryAfter(value string, now time.Time) time.Duration {
	const limit = 24 * time.Hour
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds <= 0 {
			return 0
		}
		if seconds >= int64(limit/time.Second) {
			return limit
		}
		return time.Duration(seconds) * time.Second
	}
	// An arbitrarily large unsigned delta-seconds is still a valid duration.
	if _, err := strconv.ParseInt(value, 10, 64); errors.Is(err, strconv.ErrRange) && strings.Trim(value, "0123456789") == "" {
		return limit
	}
	if date, err := http.ParseTime(value); err == nil && date.After(now) {
		return min(date.Sub(now), limit)
	}
	return 0
}
