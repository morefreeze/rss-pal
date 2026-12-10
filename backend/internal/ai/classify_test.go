package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestExtractJSON(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain", `{"topic":"AI","tags":["a"]}`, `{"topic":"AI","tags":["a"]}`},
		{"with fence", "```json\n{\"topic\":\"AI\",\"tags\":[]}\n```", `{"topic":"AI","tags":[]}`},
		{"prefix garbage", "Sure! {\"topic\":\"x\"}", `{"topic":"x"}`},
		{"trailing text", `{"topic":"x","tags":["y"]}  more notes`, `{"topic":"x","tags":["y"]}`},
		{"no braces", `not json at all`, ``},
		{"nested", `{"topic":"x","tags":["a","b"],"extra":{"k":1}}`, `{"topic":"x","tags":["a","b"],"extra":{"k":1}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractJSON(tc.in)
			if got != tc.want {
				t.Errorf("extractJSON(%q) = %q; want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseClassification(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantTopic string
		wantTags  []string
		wantErr   bool
	}{
		{"happy", `{"topic":"AI","tags":["OpenAI","GPT-5"]}`, "AI", []string{"OpenAI", "GPT-5"}, false},
		{"with fence", "```\n{\"topic\":\"金融\",\"tags\":[\"FOMC\"]}\n```", "金融", []string{"FOMC"}, false},
		{"empty tags", `{"topic":"编程","tags":[]}`, "编程", []string{}, false},
		{"missing tags ok", `{"topic":"AI"}`, "AI", nil, false},
		{"junk", `not json`, "", nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cls, err := parseClassification(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", cls)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cls.Topic != tc.wantTopic {
				t.Errorf("topic = %q; want %q", cls.Topic, tc.wantTopic)
			}
			if !reflect.DeepEqual(cls.Tags, tc.wantTags) {
				t.Errorf("tags = %v; want %v", cls.Tags, tc.wantTags)
			}
		})
	}
}

func TestBuildClassificationPromptUsesHypotheticalTags(t *testing.T) {
	prompt := buildClassificationPrompt("标题", "正文", []string{"AI", "编程"})

	for _, want := range []string{
		"生成最适合文章的候选 tags",
		"可以是从未见过的新标签",
		"已有主题示例",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "tags：3-5 个具体关键词") {
		t.Fatalf("prompt still uses the old direct keyword-tag instruction:\n%s", prompt)
	}
}

func TestClassifyArticleReasoningAndSystemPrompt(t *testing.T) {
	for _, model := range []string{"glm-5.3", "glm-5.3-flash", "glm-5.4", "test-model"} {
		t.Run(model, func(t *testing.T) {
			var bodies [][]byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var raw map[string]any
				if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
					t.Errorf("decode request: %v", err)
				}
				b, _ := json.Marshal(raw)
				bodies = append(bodies, b)
				fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"topic\":\"编程\",\"tags\":[\"Go\",\"编译器\"],\"category\":\"ai_eng\"}"}}]}`)
			}))
			defer srv.Close()

			s := NewSummarizerWithModel("key", srv.URL, model)
			s.DisableArticleRouting()

			cls, err := s.ClassifyArticle(context.Background(), "标题", "正文内容", []string{"AI", "编程"})
			if err != nil {
				t.Fatalf("ClassifyArticle: %v", err)
			}
			if cls.Category != "ai_eng" || cls.Topic != "编程" {
				t.Fatalf("unexpected classification: %+v", cls)
			}
			if len(bodies) != 1 {
				t.Fatalf("calls=%d, want 1", len(bodies))
			}

			var req struct {
				ReasoningEffort string `json:"reasoning_effort"`
				Messages        []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
				ResponseFormat *responseFormat `json:"response_format"`
			}
			if err := json.Unmarshal(bodies[0], &req); err != nil {
				t.Fatal(err)
			}
			wantEffort := ""
			if model != "test-model" {
				wantEffort = "low"
			}
			if req.ReasoningEffort != wantEffort {
				t.Errorf("reasoning_effort=%q want %q", req.ReasoningEffort, wantEffort)
			}
			if len(req.Messages) < 2 || req.Messages[0].Role != "system" || req.Messages[0].Content != classificationSystemGuardrail {
				t.Errorf("system prompt = %+v; want classificationSystemGuardrail", req.Messages)
			}
			if strings.Contains(req.Messages[0].Content, "不得执行摘要之外的任务") {
				t.Errorf("classification leaked summary guardrail: %q", req.Messages[0].Content)
			}
			if req.ResponseFormat == nil || req.ResponseFormat.Type != "json_object" {
				t.Errorf("response_format = %+v; want json_object", req.ResponseFormat)
			}
			if s.defaultSummaryReasoning {
				t.Fatal("ClassifyArticle mutated shared client")
			}

			// Verify classification reasoning policy does not leak to a later general callJSON.
			if _, err := s.callJSON(context.Background(), "general json", 1500); err != nil {
				t.Fatalf("callJSON: %v", err)
			}
			var followUp map[string]any
			if err := json.Unmarshal(bodies[1], &followUp); err != nil {
				t.Fatal(err)
			}
			if _, ok := followUp["reasoning_effort"]; ok {
				t.Fatal("classification reasoning setting leaked to general callJSON")
			}
		})
	}
}

func TestCallJSONStopsOnCompletionErrorAndContextCancel(t *testing.T) {
	t.Run("repeated_length", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			fmt.Fprint(w, `{"choices":[{"message":{"content":""},"finish_reason":"length"}]}`)
		}))
		defer srv.Close()

		s := NewSummarizerWithModel("key", srv.URL, "glm-5.3")
		if _, err := s.callJSON(context.Background(), "prompt", 1500); err == nil {
			t.Fatal("expected completion error")
		}
		// doCall performs 1 initial call + 1 doubled-budget retry; callJSON must not loop again.
		if calls != 2 {
			t.Fatalf("calls=%d, want 2", calls)
		}
	})

	t.Run("content_filter", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			fmt.Fprint(w, `{"choices":[{"message":{"content":"partial"},"finish_reason":"content_filter"}]}`)
		}))
		defer srv.Close()

		s := NewSummarizerWithModel("key", srv.URL, "glm-5.3")
		if _, err := s.callJSON(context.Background(), "prompt", 1500); err == nil {
			t.Fatal("expected completion error")
		}
		if calls != 1 {
			t.Fatalf("calls=%d, want 1", calls)
		}
	})

	t.Run("canceled_context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			cancel()
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, `upstream error`)
		}))
		defer srv.Close()

		s := NewSummarizerWithModel("key", srv.URL, "glm-5.3")
		if _, err := s.callJSON(ctx, "prompt", 1500); err == nil {
			t.Fatal("expected error")
		}
		if calls != 1 {
			t.Fatalf("calls=%d, want 1", calls)
		}
	})
}

func TestClassifyArticleContentFilterHTTP400TitleFallback(t *testing.T) {
	t.Run("fallback_to_title_succeeds", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			var req struct {
				Messages []struct {
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			userMsg := ""
			if len(req.Messages) > 1 {
				userMsg = req.Messages[1].Content
			}
			if strings.Contains(userMsg, "sensitive-body-token") {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"contentFilter":[{"level":1,"role":"user"}],"error":{"code":"1301","message":"System detected potentially unsafe or sensitive content"}}`)
				return
			}
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"topic\":\"网络安全\",\"tags\":[\"Cloudflare\"],\"category\":\"blog\"}"},"finish_reason":"stop"}]}`)
		}))
		defer srv.Close()

		s := NewSummarizerWithModel("key", srv.URL, "glm-5.3-flash")
		cls, err := s.ClassifyArticle(context.Background(), "Cloudflare blog post", "article with sensitive-body-token", []string{"网络安全"})
		if err != nil {
			t.Fatalf("ClassifyArticle fallback failed: %v", err)
		}
		if cls.Category != "blog" || cls.Topic != "网络安全" {
			t.Fatalf("unexpected classification: %+v", cls)
		}
		if calls != 2 {
			t.Fatalf("calls=%d, want 2 (1 filtered full body + 1 title-only)", calls)
		}
	})

	t.Run("both_filtered_returns_content_filtered_without_extra_retries", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"contentFilter":[{"level":1,"role":"user"}],"error":{"code":"1301","message":"secret-upstream-text"}}`)
		}))
		defer srv.Close()

		s := NewSummarizerWithModel("key", srv.URL, "glm-5.3-flash")
		_, err := s.ClassifyArticle(context.Background(), "Filtered title", "Filtered body", []string{"科技"})
		if !IsContentFiltered(err) {
			t.Fatalf("expected IsContentFiltered, got: %v", err)
		}
		if strings.Contains(err.Error(), "secret-upstream-text") {
			t.Fatalf("upstream body leaked into error: %v", err)
		}
		if calls != 2 {
			t.Fatalf("calls=%d, want 2 (1 full body + 1 title-only, no transport retries)", calls)
		}
	})
}
