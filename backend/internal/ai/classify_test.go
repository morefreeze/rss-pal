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

	"github.com/bytedance/rss-pal/internal/airouting"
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

func TestClassifyArticleUsesSmallModelAndTruncatesContent(t *testing.T) {
	t.Run("custom_resolver_routes_small_and_truncates_body", func(t *testing.T) {
		var resolvedLen int
		var gotModel, gotUserContent string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Model    string `json:"model"`
				Messages []struct {
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			gotModel = req.Model
			if len(req.Messages) > 1 {
				gotUserContent = req.Messages[1].Content
			}
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"topic\":\"AI\",\"tags\":[\"ACE Music\"],\"category\":\"ai\"}"},"finish_reason":"stop"}]}`)
		}))
		defer srv.Close()

		s := NewSummarizerWithModel("key", srv.URL, "default-model")
		s.SetArticleResolver(func(_ context.Context, n int) (airouting.Target, error) {
			resolvedLen = n
			if n > 1000 {
				return airouting.Target{Model: "glm-5.4", APIKey: "key", BaseURL: srv.URL, Protocol: "openai", Large: true}, nil
			}
			return airouting.Target{Model: "glm-5.3-flash", APIKey: "key", BaseURL: srv.URL, Protocol: "openai", Large: false}, nil
		})

		longBody := strings.Repeat("音", 15000) + "TAIL_MARKER_MUST_BE_TRUNCATED"
		cls, err := s.ClassifyArticle(context.Background(), "ACE Music V1 Flash", longBody, []string{"AI"})
		if err != nil {
			t.Fatalf("ClassifyArticle: %v", err)
		}
		if cls.Category != "ai" {
			t.Fatalf("category=%q want ai", cls.Category)
		}
		if resolvedLen != 0 {
			t.Fatalf("resolvedLen=%d, want 0 so classification always selects small model", resolvedLen)
		}
		if gotModel != "glm-5.3-flash" {
			t.Fatalf("model=%q, want glm-5.3-flash", gotModel)
		}
		if strings.Contains(gotUserContent, "TAIL_MARKER_MUST_BE_TRUNCATED") {
			t.Fatal("classification prompt was not truncated")
		}
		if !strings.Contains(gotUserContent, "...(内容已截断)") {
			t.Fatal("classification prompt missing truncation marker")
		}
		if gotRunes := len([]rune(gotUserContent)); gotRunes > maxClassificationContentRunes+1000 {
			t.Fatalf("classification prompt unexpectedly long: %d runes", gotRunes)
		}
	})

	t.Run("default_glm_routing_stays_on_flash_for_long_articles", func(t *testing.T) {
		var gotModel string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			gotModel = req.Model
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"topic\":\"AI\",\"tags\":[\"ACE Music\"],\"category\":\"ai\"}"},"finish_reason":"stop"}]}`)
		}))
		defer srv.Close()

		s := NewSummarizerWithModel("key", srv.URL, "glm-5.3-flash")
		longBody := strings.Repeat("文", 20000)
		if _, err := s.ClassifyArticle(context.Background(), "Long Title", longBody, []string{"AI"}); err != nil {
			t.Fatalf("ClassifyArticle: %v", err)
		}
		if gotModel != "glm-5.3-flash" {
			t.Fatalf("model=%q, want glm-5.3-flash", gotModel)
		}
	})

	t.Run("default_classification_reuse_pins_small_model", func(t *testing.T) {
		s := NewSummarizerWithModel("key", "https://provider.example", "glm-5.3-flash")
		smallModel := "glm-5.3-flash"
		var calls int
		s.SetArticleResolver(func(_ context.Context, n int) (airouting.Target, error) {
			calls++
			if n > 0 {
				return airouting.Target{Model: "glm-5.4", APIKey: "key", BaseURL: "https://provider.example", Large: true}, nil
			}
			return airouting.Target{Model: smallModel, APIKey: "key", BaseURL: "https://provider.example"}, nil
		})
		selected, idA, err := s.ForDefaultClassificationReuse(context.Background())
		if err != nil {
			t.Fatalf("ForDefaultClassificationReuse: %v", err)
		}
		if selected.Model() != "glm-5.3-flash" {
			t.Fatalf("selected model=%q, want glm-5.3-flash", selected.Model())
		}
		smallModel = "glm-5.4-flash"
		_, idB, err := s.ForDefaultClassificationReuse(context.Background())
		if err != nil || idA == idB {
			t.Fatalf("identity did not change across small model switch: %q vs %q err=%v", idA, idB, err)
		}
		if calls != 2 {
			t.Fatalf("resolver calls=%d, want 2", calls)
		}
	})
}

func TestClassifyArticleEmptyOrMalformedOutputTitleFallback(t *testing.T) {
	t.Run("empty_category_falls_back_to_title_and_succeeds", func(t *testing.T) {
		var userPrompts []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			userPrompts = append(userPrompts, userMsg)
			if len(userPrompts) == 1 {
				fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"topic\":\"\",\"tags\":[\"Viet2、TX CS就可以、WS\"],\"category\":\"\"}"},"finish_reason":"stop"}]}`)
				return
			}
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"topic\":\"AI\",\"tags\":[\"ACE Music\",\"音乐生成\"],\"category\":\"ai\"}"},"finish_reason":"stop"}]}`)
		}))
		defer srv.Close()

		s := NewSummarizerWithModel("key", srv.URL, "glm-5.3-flash")
		cls, err := s.ClassifyArticle(context.Background(), "Ace Music V1 Flash", "BODY_SENTINEL_CONTENT", []string{"AI"})
		if err != nil {
			t.Fatalf("ClassifyArticle: %v", err)
		}
		if cls.Category != "ai" || cls.Topic != "AI" {
			t.Fatalf("unexpected cls=%+v", cls)
		}
		if len(userPrompts) != 2 {
			t.Fatalf("calls=%d, want 2", len(userPrompts))
		}
		if !strings.Contains(userPrompts[0], "BODY_SENTINEL_CONTENT") {
			t.Fatal("primary call missing body")
		}
		if strings.Contains(userPrompts[1], "BODY_SENTINEL_CONTENT") {
			t.Fatal("title-only fallback must not include body")
		}
	})

	t.Run("out_of_enum_category_falls_back_to_title_and_succeeds", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls == 1 {
				fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"topic\":\"音乐\",\"tags\":[\"ACE Music\"],\"category\":\"music\"}"},"finish_reason":"stop"}]}`)
				return
			}
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"topic\":\"AI\",\"tags\":[\"ACE Music\"],\"category\":\"ai\"}"},"finish_reason":"stop"}]}`)
		}))
		defer srv.Close()

		s := NewSummarizerWithModel("key", srv.URL, "glm-5.3-flash")
		cls, err := s.ClassifyArticle(context.Background(), "Ace Music V1 Flash", "body text", []string{"AI"})
		if err != nil {
			t.Fatalf("ClassifyArticle: %v", err)
		}
		if cls.Category != "ai" || calls != 2 {
			t.Fatalf("cls=%+v calls=%d, want category=ai calls=2", cls, calls)
		}
	})

	t.Run("malformed_json_falls_back_to_title_and_succeeds", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls == 1 {
				fmt.Fprint(w, `{"choices":[{"message":{"content":"garbled non-json output"},"finish_reason":"stop"}]}`)
				return
			}
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"topic\":\"AI\",\"tags\":[\"ACE Music\"],\"category\":\"ai\"}"},"finish_reason":"stop"}]}`)
		}))
		defer srv.Close()

		s := NewSummarizerWithModel("key", srv.URL, "glm-5.3-flash")
		cls, err := s.ClassifyArticle(context.Background(), "Ace Music V1 Flash", "body text", []string{"AI"})
		if err != nil {
			t.Fatalf("ClassifyArticle: %v", err)
		}
		if cls.Category != "ai" || calls != 2 {
			t.Fatalf("cls=%+v calls=%d, want category=ai calls=2", cls, calls)
		}
	})

	t.Run("both_empty_category_returns_empty_after_two_calls", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"topic\":\"\",\"tags\":[\"junk\"],\"category\":\"\"}"},"finish_reason":"stop"}]}`)
		}))
		defer srv.Close()

		s := NewSummarizerWithModel("key", srv.URL, "glm-5.3-flash")
		cls, err := s.ClassifyArticle(context.Background(), "Ace Music V1 Flash", "body text", []string{"AI"})
		if err != nil {
			t.Fatalf("ClassifyArticle: %v", err)
		}
		if cls.Category != "" || calls != 2 {
			t.Fatalf("cls=%+v calls=%d, want empty category and 2 calls", cls, calls)
		}
	})

	t.Run("empty_content_does_not_repeat_identical_prompt", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"topic\":\"\",\"tags\":[],\"category\":\"\"}"},"finish_reason":"stop"}]}`)
		}))
		defer srv.Close()

		s := NewSummarizerWithModel("key", srv.URL, "glm-5.3-flash")
		cls, err := s.ClassifyArticle(context.Background(), "Title Only", "", []string{"AI"})
		if err != nil {
			t.Fatalf("ClassifyArticle: %v", err)
		}
		if cls.Category != "" || calls != 1 {
			t.Fatalf("cls=%+v calls=%d, want empty category and 1 call", cls, calls)
		}
	})
}
