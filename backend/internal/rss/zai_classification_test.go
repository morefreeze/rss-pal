package rss

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestZAIReaderClassificationRejectsIncidentalNumbers(t *testing.T) {
	for _, message := range []string{
		"failed to fetch https://example.com/posts/1308: 404 Not Found",
		"dial tcp example.com:1302: connection refused",
		`{"url":"https://example.com/1111","message":"404 Not Found"}`,
		`{"path":"/quota exceeded/1308","host":"rate limit.example.com","detail":"404"}`,
	} {
		t.Run(message, func(t *testing.T) {
			if got := classifyZAIReaderFailure("tool call", 0, 0, message); got.class != "" {
				t.Fatalf("incidental metadata opened circuit: %s", got.class)
			}
		})
	}
}

func TestZAIReaderURLAndBillingAreNotProviderEvidence(t *testing.T) {
	for _, message := range []string{
		"failed to fetch https://example.com/article?code=1308: 404 Not Found",
		"failed to fetch https://example.com/?errcode=1302: 404 Not Found",
		"GET /article?code=1308 returned 404",
		"GET /p?a=1&errcode=1302 returned 404",
		"foo&errcode=1302",
		"target url https://example.com/billing returned 404 Not Found",
		"target site returned 429 Too Many Requests; see /billing",
		"failed to fetch HTTPS://example.com/额度不足?code=1308",
		"failed to fetch https://example.com/insufficient-balance/billing",
		"billing page is missing",
	} {
		t.Run(message, func(t *testing.T) {
			payloads := []string{message}
			for _, field := range []string{"message", "msg", "detail", "error"} {
				raw, _ := json.Marshal(map[string]string{field: message})
				payloads = append(payloads, string(raw))
			}
			for _, payload := range payloads {
				if got := classifyZAIReaderToolFailure("tool call", payload); got.class != "" {
					t.Errorf("target metadata classified as %s: %q", got.class, payload)
				}
			}
		})
	}
}

func TestZAIReaderExplicitProviderEvidenceStillCools(t *testing.T) {
	for _, tt := range []struct{ message, class string }{
		{`{"code":1113}`, "quota_or_auth"}, {`{"error":{"code":"1308"}}`, "quota_or_auth"},
		{"error code: 1308", "quota_or_auth"}, {"MCP failed (code=1113)", "quota_or_auth"},
		{"错误码：1302", "rate_limit"}, {"insufficient balance", "quota_or_auth"},
		{"billing limit", "quota_or_auth"}, {"billing quota", "quota_or_auth"}, {"billing hard limit", "quota_or_auth"},
		{"余额不足", "quota_or_auth"}, {"https://example.com/ignored?code=1302 error code: 1308", "quota_or_auth"},
	} {
		t.Run(tt.message, func(t *testing.T) {
			failure := classifyZAIReaderToolFailure("tool call", tt.message)
			if failure.class != tt.class {
				t.Fatalf("class=%s want=%s", failure.class, tt.class)
			}
			reader := newZAIReader("key", "https://reader.invalid", nil)
			epoch, _ := reader.cooldown.acquire()
			reader.cooldown.finish(epoch, false, failure)
			if reader.isAvailable() {
				t.Fatal("provider failure did not cool reader")
			}
		})
	}
}

func TestZAIReaderRPCCodePrecedesText(t *testing.T) {
	for _, message := range []string{"target site returned 429 Too Many Requests", "error code 1302", "rate limit", "quota exceeded"} {
		for _, code := range []int{1113, 1308, 1302} {
			want := "quota_or_auth"
			if code == 1302 {
				want = "rate_limit"
			}
			if got := classifyZAIReaderFailure("tool call", 0, code, message); got.class != want {
				t.Errorf("RPC code=%d message=%q class=%s want=%s", code, message, got.class, want)
			}
		}
	}
}

func TestZAIReaderToolSiteFailureDoesNotDisableHealthyArticle(t *testing.T) {
	for _, kind := range []string{"tool", "nested"} {
		for _, message := range []string{
			"429 Too Many Requests from example.com",
			"target returned 429 Too Many Requests",
			"failed to fetch https://example.com/article: 429 Too Many Requests",
			"cloudflare rate limit exceeded",
			"failed to fetch https://example.com/posts/1308: 404 Not Found",
			"dial tcp example.com:1302: connection refused",
			`{"url":"https://example.com/1111","message":"404 Not Found"}`,
			"failed to fetch https://example.com/article?code=1308: 404 Not Found",
			"failed to fetch https://example.com/?errcode=1302: 404 Not Found",
			`{"message":"failed to fetch https://example.com/article?code=1308: 404 Not Found"}`,
			"GET /article?code=1308 returned 404",
			"GET /p?a=1&errcode=1302 returned 404",
			"target url https://example.com/billing returned 404 Not Found",
			"target site returned 429 Too Many Requests; see /billing",
		} {
			t.Run(kind+"/"+message, func(t *testing.T) {
				var toolCalls, jinaCalls int
				client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					switch req.URL.Host {
					case "source.invalid":
						return contentBudgetResponse(403, ""), nil
					case "jina.invalid":
						jinaCalls++
						return contentBudgetResponse(200, "Jina for failed page"), nil
					case "reader.invalid":
						var call struct {
							Method string `json:"method"`
						}
						_ = json.NewDecoder(req.Body).Decode(&call)
						switch call.Method {
						case "initialize":
							response := contentBudgetResponse(200, `{"result":{}}`)
							response.Header.Set("Mcp-Session-Id", "test-session")
							return response, nil
						case "notifications/initialized":
							return contentBudgetResponse(202, ""), nil
						default:
							toolCalls++
							body := toolResult(false, `{"content":"Healthy MCP article"}`)
							if toolCalls == 1 {
								text := message
								if kind == "nested" {
									raw, _ := json.Marshal(map[string]string{"error": message})
									text = string(raw)
								}
								body = toolResult(kind == "tool", text)
							}
							raw, _ := json.Marshal(body)
							return contentBudgetResponse(200, string(raw)), nil
						}
					}
					return nil, fmt.Errorf("unexpected host")
				})}
				reader := newZAIReader("key", "https://reader.invalid", client)
				fetcher := &ContentFetcher{client: client, reader: reader, jinaBaseURL: "https://jina.invalid/"}
				if got, err := fetcher.FetchContent(context.Background(), "https://source.invalid/bad"); err != nil || got != "Jina for failed page" {
					t.Fatalf("failed-page fallback=%q %v", got, err)
				}
				if !reader.isAvailable() {
					t.Fatal("single-page error disabled MCP globally")
				}
				if got, err := fetcher.FetchContent(context.Background(), "https://source.invalid/healthy"); err != nil || got != "Healthy MCP article" {
					t.Fatalf("healthy page=%q %v", got, err)
				}
				if toolCalls != 2 || jinaCalls != 1 {
					t.Fatalf("tool=%d Jina=%d", toolCalls, jinaCalls)
				}
			})
		}
	}
}

func TestZAIReaderStructuredCodeAllowlist(t *testing.T) {
	for _, code := range []int{1302, 1303, 1305, 1111, 1112, 1113, 1308, 1309, 1310} {
		want := "quota_or_auth"
		if code == 1302 || code == 1303 || code == 1305 {
			want = "rate_limit"
		}
		for _, field := range []string{"code", "error_code", "errorCode", "errcode", "errno"} {
			for _, quoted := range []bool{false, true} {
				for _, nested := range []bool{false, true} {
					t.Run(fmt.Sprintf("%d/%s/string=%t/nested=%t", code, field, quoted, nested), func(t *testing.T) {
						var value any = code
						if quoted {
							value = fmt.Sprint(code)
						}
						var body any = map[string]any{field: value, "message": "conflicting rate limit and quota exceeded"}
						if nested {
							body = map[string]any{"error": body}
						}
						raw, _ := json.Marshal(body)
						for _, result := range []*zaiReaderFailure{classifyZAIReaderFailure("initialize", 400, 0, string(raw)), classifyZAIReaderToolFailure("tool call", string(raw))} {
							if result.class != want {
								t.Fatalf("%s classified as %s want %s", raw, result.class, want)
							}
						}
					})
				}
			}
		}
	}
	for _, message := range []string{`{"code":"1308x"}`, `{"code":1308.5}`, `{"code":"+1308"}`, `{"code":" 1308 "}`, `{"code":1.308e3}`, `{"data":{"code":1308}}`, `{"message":{"url":"quota exceeded"}}`, `{"error":1308}`, `[1308]`, `{"url":"quota exceeded"`, "1308", "example.com:1302"} {
		if got := classifyZAIReaderToolFailure("tool call", message); got.class != "" {
			t.Errorf("non-code classified: %s", message)
		}
	}
	for _, prefix := range []string{"error code ", "errcode:", "code=", "错误码："} {
		if got := classifyZAIReaderToolFailure("tool call", prefix+"1308"); got.class != "quota_or_auth" {
			t.Errorf("explicit prefix missed: %q", prefix)
		}
	}
	for _, field := range []string{"message", "msg", "detail", "error"} {
		raw, _ := json.Marshal(map[string]string{field: "QUOTA EXCEEDED"})
		if got := classifyZAIReaderToolFailure("tool call", string(raw)); got.class != "quota_or_auth" {
			t.Errorf("message field missed: %s", field)
		}
	}
	if got := classifyZAIReaderToolFailure("tool call", `{"url":"quota exceeded"}`, `{"error":{"code":1302}}`); got.class != "rate_limit" {
		t.Fatal("separate JSON blocks lost structured code")
	}
	deeplyNested := "quota exceeded"
	for range 12 {
		raw, _ := json.Marshal(map[string]string{"error": deeplyNested})
		deeplyNested = string(raw)
	}
	if got := classifyZAIReaderToolFailure("tool call", deeplyNested); got.class != "" {
		t.Fatal("unbounded recursive decoding")
	}
}

func TestZAIReaderRateKeywordsRequireProviderSource(t *testing.T) {
	for _, message := range []string{"too many requests", "rate limit", "concurrency limit", "qps limit", "频率限制", "请求过于频繁", "触发限流"} {
		if got := classifyZAIReaderFailure("tool call", 0, -32000, message); got.class != "rate_limit" {
			t.Errorf("RPC rate missed %q", message)
		}
		if got := classifyZAIReaderToolFailure("tool call", message); got.class != "" {
			t.Errorf("ambiguous tool rate opened circuit: %q", message)
		}
	}
}

type zaiCooldownLogWriter func([]byte) (int, error)

func (f zaiCooldownLogWriter) Write(p []byte) (int, error) { return f(p) }

func TestZAIReaderCooldownLogsOutsideLock(t *testing.T) {
	c := &zaiReaderCooldown{}
	old := log.Writer()
	defer log.SetOutput(old)
	var messages []string
	log.SetOutput(zaiCooldownLogWriter(func(p []byte) (int, error) {
		if !c.mu.TryLock() {
			t.Error("log writer called under cooldown lock")
		} else {
			c.mu.Unlock()
		}
		messages = append(messages, string(p))
		return len(p), nil
	}))
	epoch, _ := c.acquire()
	c.finish(epoch, false, &zaiReaderFailure{class: "rate_limit", stage: "test"})
	c.cooldownUntil = time.Now().Add(-time.Second)
	epoch, _ = c.acquire()
	c.finish(epoch, true, nil)
	if len(messages) != 2 || !strings.Contains(messages[1], "cleared") {
		t.Fatalf("transition logs=%v", messages)
	}
}

func TestZAIReaderRetryAfterOverflowClamps(t *testing.T) {
	for _, value := range []string{"999999999999999999999999", " 999999999999999999999999 "} {
		if got := parseZAIReaderRetryAfter(value, time.Now()); got != 24*time.Hour {
			t.Fatalf("overflow parsed as %s", got)
		}
	}
	for _, value := range []string{"-999999999999999999999999", "+999999999999999999999999", "999999999999999999999999x"} {
		if got := parseZAIReaderRetryAfter(value, time.Now()); got != 0 {
			t.Fatalf("invalid/negative overflow %q parsed as %s", value, got)
		}
	}
}

func TestZAIReaderPrefixedMCPJSONQuotaErrorCools(t *testing.T) {
	for _, payload := range []string{
		`MCP error -429: {"error":{"code":"1310","message":"Weekly/Monthly Limit Exhausted. Your limit will reset at 2026-12-29 01:41:58"}}`,
		`MCP error -429: {"error":{"message":"Weekly/Monthly Limit Exhausted. Your limit will reset at 2026-12-29 01:41:58"}}`,
	} {
		t.Run(payload, func(t *testing.T) {
			failure := classifyZAIReaderToolFailure("tool call", payload)
			if failure.class != "quota_or_auth" {
				t.Fatalf("class=%q want=quota_or_auth", failure.class)
			}

			var toolCalls int
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				var call struct {
					Method string `json:"method"`
				}
				_ = json.NewDecoder(req.Body).Decode(&call)
				switch call.Method {
				case "initialize":
					resp := contentBudgetResponse(200, `{"result":{}}`)
					resp.Header.Set("Mcp-Session-Id", "session")
					return resp, nil
				case "notifications/initialized":
					return contentBudgetResponse(202, ""), nil
				default:
					toolCalls++
					raw, _ := json.Marshal(toolResult(true, payload))
					return contentBudgetResponse(200, string(raw)), nil
				}
			})}
			reader := newZAIReader("key", "https://reader.invalid", client)
			if _, err := reader.fetch(context.Background(), "https://example.com", false); err == nil {
				t.Fatal("expected first call to fail")
			}
			if reader.isAvailable() {
				t.Fatal("prefixed MCP quota error did not open cooldown")
			}
			if _, err := reader.fetch(context.Background(), "https://example.com", false); err == nil {
				t.Fatal("expected second call to short-circuit")
			}
			if toolCalls != 1 {
				t.Fatalf("toolCalls=%d want 1", toolCalls)
			}
		})
	}

	// Prefixed JSON whose only quota/code tokens live in non-error metadata must stay ignored.
	for _, benign := range []string{
		`MCP error -1: {"url":"https://example.com/quota exceeded","data":{"code":1308},"message":"404 Not Found"}`,
		`MCP error -1: {"url":"https://example.com/weekly/monthly limit exhausted","detail":"target 404"}`,
	} {
		if got := classifyZAIReaderToolFailure("tool call", benign); got.class != "" {
			t.Errorf("benign prefixed JSON opened circuit (%s): %s", got.class, benign)
		}
	}
}
