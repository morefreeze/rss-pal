package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCompletionStreamLengthRetry(t *testing.T) {
	for _, vision := range []bool{false, true} {
		for _, tc := range []struct {
			name        string
			budget      int
			partial     string
			firstReason string
			retryReason string
			wantBudgets []int
			wantOutput  string
			wantReason  string
		}{
			{"zero-output", 1500, "", "length", "stop", []int{1500, 3000}, "complete", ""},
			{"partial-output", 1500, "x", "length", "stop", []int{1500}, "x", "length"},
			{"whitespace-is-visible", 1500, " ", "length", "stop", []int{1500}, " ", "length"},
			{"at-limit", 16000, "", "length", "stop", []int{16000}, "", "length"},
			{"above-limit", 20000, "", "length", "stop", []int{20000}, "", "length"},
			{"cap-retry", 10000, "", "length", "stop", []int{10000, 16000}, "complete", ""},
			{"bounded-retry", 1500, "", "length", "length", []int{1500, 3000}, "", "length"},
			{"partial-retry", 1500, "", "length", "partial", []int{1500, 3000}, "x", "length"},
			{"content-filter", 1500, "", "content_filter", "stop", []int{1500}, "", "content_filter"},
			{"empty-output", 1500, "", "stop", "stop", []int{1500}, "", "empty_output"},
		} {
			t.Run(fmt.Sprintf("vision=%t/%s", vision, tc.name), func(t *testing.T) {
				var requests []chatStreamRequest
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var req chatStreamRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
						return
					}
					requests = append(requests, req)
					reason, content := tc.firstReason, tc.partial
					if len(requests) > 1 {
						reason, content = tc.retryReason, ""
						if reason == "stop" {
							content = "complete"
						} else if reason == "partial" {
							reason, content = "length", "x"
						}
					}
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"thinking\",\"content\":\"\"}}]}\n\n")
					fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q},\"finish_reason\":%q}]}\n\ndata: [DONE]\n\n", content, reason)
				}))
				defer srv.Close()
				s := NewSummarizerWithModel("key", srv.URL, "glm-5.3-flash")
				s.defaultSummaryReasoning = true
				s.SetVisionModel("glm-5.3")
				admissions, releases, active := 0, 0, 0
				s.SetAdmission(func(context.Context) (func(), error) {
					if active != 0 {
						t.Error("previous response body still holds a lease at next admission")
					}
					admissions++
					active++
					return func() { releases++; active-- }, nil
				})
				var deltas []string
				cb := func(delta string) { deltas = append(deltas, delta) }
				var got string
				var err error
				if vision {
					path := filepath.Join(t.TempDir(), "test.jpg")
					writeTestJPEG(t, path)
					got, err = s.callVisionStream(context.Background(), "prompt", []string{path}, tc.budget, cb)
				} else {
					got, err = s.callStream(context.Background(), "prompt", tc.budget, cb)
				}
				if tc.wantReason == "" {
					if err != nil {
						t.Fatal(err)
					}
				} else {
					var incomplete *completionError
					if !errors.As(err, &incomplete) || incomplete.reason != tc.wantReason {
						t.Fatalf("err=%v, want completion error %q", err, tc.wantReason)
					}
				}
				if got != tc.wantOutput || strings.Join(deltas, "") != tc.wantOutput {
					t.Errorf("result=%q deltas=%q want=%q", got, deltas, tc.wantOutput)
				}
				wantCallbacks := 0
				if tc.wantOutput != "" {
					wantCallbacks = 1
				}
				if len(deltas) != wantCallbacks {
					t.Errorf("callback count=%d want=%d", len(deltas), wantCallbacks)
				}
				var budgets []int
				for _, req := range requests {
					budgets = append(budgets, req.MaxTokens)
					if req.ReasoningEffort != "low" || !req.Stream || !req.StreamOptions["include_usage"] {
						t.Errorf("lost streaming/reasoning settings: %+v", req)
					}
					if !reflect.DeepEqual(req.Messages, requests[0].Messages) || req.Model != requests[0].Model {
						t.Error("retry changed prompt, images or model")
					}
				}
				if !reflect.DeepEqual(budgets, tc.wantBudgets) {
					t.Errorf("budgets=%v want=%v", budgets, tc.wantBudgets)
				}
				if admissions != len(tc.wantBudgets) || releases != admissions || active != 0 {
					t.Errorf("admissions=%d releases=%d active=%d", admissions, releases, active)
				}
			})
		}
	}
}

func TestCallStreamRedactsCredentials(t *testing.T) {
	const key = "test-secret-api-key"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprintf(w, "invalid Authorization: %s", r.Header.Get("Authorization"))
	}))
	defer srv.Close()
	s := NewSummarizerWithModel(key, srv.URL, "test-model")
	_, err := s.callStream(context.Background(), "prompt", 1500, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err=%v", err)
	}
	if strings.Contains(err.Error(), key) {
		t.Fatal("stream error exposes API key")
	}
}
