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
		log.Printf("Z.ai Reader cooldown: class=%s stage=%s http_status=%d rpc_code=%d duration=%s", failure.class, failure.stage, failure.status, failure.code, duration)
	} else if probe && success {
		c.cooldownUntil = time.Time{}
		c.streak = 0
		log.Printf("Z.ai Reader cooldown cleared after successful probe")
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

var zaiRateCode = regexp.MustCompile(`\b(?:1302|1303|1305)\b`)
var zaiQuotaCode = regexp.MustCompile(`\b(?:1111|1112|1113|1308|1309|1310)\b`)

func classifyZAIReaderFailure(stage string, status, code int, message string) *zaiReaderFailure {
	failure := &zaiReaderFailure{stage: stage, status: status, code: code}
	// Endpoint status is authoritative. Target-site status numbers in a tool's
	// error message are not endpoint statuses and must never trip this circuit.
	switch {
	case status == http.StatusTooManyRequests:
		failure.class = "rate_limit"
	case status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusPaymentRequired:
		failure.class = "quota_or_auth"
	case status >= 500:
		return failure
	default:
		// JSON strings/objects can use Unicode escapes; classify decoded text.
		// This representation is internal only and is never retained in errors.
		var decoded any
		if json.Unmarshal([]byte(message), &decoded) == nil {
			message = fmt.Sprint(decoded)
		}
		text := strings.ToLower(message)
		// These messages explicitly attribute the failure to the requested website,
		// not to Z.ai. Even a spelled-out "429 Too Many Requests" is page-local.
		if strings.Contains(text, "target url") || strings.Contains(text, "target site") {
			return failure
		}
		if zaiRateCode.MatchString(strconv.Itoa(code)) || zaiRateCode.MatchString(text) {
			failure.class = "rate_limit"
		} else if zaiQuotaCode.MatchString(strconv.Itoa(code)) || zaiQuotaCode.MatchString(text) {
			failure.class = "quota_or_auth"
		} else {
			for _, keyword := range []string{"rate limit", "too many requests", "concurrency limit", "qps limit", "频率限制", "请求过于频繁", "触发限流"} {
				if strings.Contains(text, keyword) {
					failure.class = "rate_limit"
					break
				}
			}
			if failure.class == "" {
				for _, keyword := range []string{"insufficient balance", "quota exceeded", "quota exhausted", "out of quota", "usage limit", "plan limit", "package expired", "billing", "credit exhausted", "余额不足", "额度不足", "额度已用完", "配额已用完", "配额超限", "套餐已到期", "欠费", "次数已用完"} {
					if strings.Contains(text, keyword) {
						failure.class = "quota_or_auth"
						break
					}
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
	if date, err := http.ParseTime(value); err == nil && date.After(now) {
		return min(date.Sub(now), limit)
	}
	return 0
}
