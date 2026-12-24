package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bytedance/rss-pal/internal/model"
)

// tocLongArticle is deliberately structural: three headings and enough body
// text to clear every hard rule.
func tocLongArticle() string {
	var b strings.Builder
	for i := 1; i <= 3; i++ {
		fmt.Fprintf(&b, "## 第 %d 章 主题\n\n", i)
		for j := 1; j <= 4; j++ {
			fmt.Fprintf(&b, "这是第 %d 章的第 %d 段正文，用来把这一节的叙述展开到足够长，使可跳转的正文块数量超过硬性阈值，并且整体非空白字符数稳定超过八百个。它应当被扫描器识别为一个独立的段落块，从而获得自己的 article-section 锚点。\n\n", i, j)
		}
	}
	return b.String()
}

func TestEvaluateTOCHardRules(t *testing.T) {
	cases := []struct {
		name        string
		stats       ArticleBlockStats
		sourceChars int
		needsTOC    bool
		reasonHas   string
	}{
		{"too short", ArticleBlockStats{Total: 8, Heading: 3, Paragraph: 5}, TOCMinSourceChars - 1, false, "正文过短"},
		{"too few blocks", ArticleBlockStats{Total: TOCMinBlocks - 1, Heading: 0, Paragraph: 3}, 5000, false, "可跳转正文块过少"},
		{"flat prose", ArticleBlockStats{Total: 10, Heading: 1, Paragraph: 9 - 4}, 5000, false, "结构过于简单"},
		{"headings carry it", ArticleBlockStats{Total: 6, Heading: TOCMinHeadingBlocks, Paragraph: 4}, 5000, true, ""},
		{"paragraph run carries it", ArticleBlockStats{Total: 8, Heading: 0, Paragraph: TOCMinParagraphBlocks}, 5000, true, ""},
		{"exact short boundary still allowed", ArticleBlockStats{Total: 8, Heading: 3, Paragraph: 5}, TOCMinSourceChars, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateTOCHardRules(tc.stats, tc.sourceChars)
			if got.NeedsTOC != tc.needsTOC {
				t.Fatalf("NeedsTOC=%v want %v (%s)", got.NeedsTOC, tc.needsTOC, got.Reason)
			}
			if tc.reasonHas != "" && !strings.Contains(got.Reason, tc.reasonHas) {
				t.Fatalf("reason=%q missing %q", got.Reason, tc.reasonHas)
			}
			if tc.needsTOC && got.Reason != "" {
				t.Fatalf("accepted decision must carry no reason, got %q", got.Reason)
			}
		})
	}
}

func TestAnalyzeArticleStructureCountsKinds(t *testing.T) {
	content := strings.Join([]string{
		"# 标题一",
		"",
		"第一段正文。",
		"",
		"> 引用一段。",
		"",
		"- 列表项一",
		"- 列表项二",
		"",
		"```",
		"code block is not addressable",
		"```",
		"",
		"![只有图片](https://example.com/a.png)",
		"",
		"第二段正文。",
	}, "\n")
	anchors, stats := AnalyzeArticleStructure(content)
	if len(anchors) < 4 || anchors[0] != "article-section-001" || anchors[1] != "article-section-002" {
		t.Fatalf("anchors=%v", anchors)
	}
	if stats.Heading != 1 {
		t.Fatalf("heading count=%d", stats.Heading)
	}
	// Each list item is its own addressable block, matching the renderer.
	if stats.Blockquote != 1 || stats.List != 2 || stats.Paragraph != 2 {
		t.Fatalf("stats=%+v", stats)
	}
	if stats.Total != len(anchors) {
		t.Fatalf("total=%d anchors=%d", stats.Total, len(anchors))
	}
}

func TestParseTOCResponseWhitelistsAndOrders(t *testing.T) {
	canonical := []string{"article-section-001", "article-section-002", "article-section-003", "article-section-004"}
	raw := "```json\n" + `{"needs_toc": true, "entries": [` +
		`{"anchor": "article-section-003", "title": "### 3 第三节。", "level": 2},` +
		`{"anchor": "article-section-009", "title": "编造锚点", "level": 1},` +
		`{"anchor": "article-section-001", "title": "**第一节**", "level": "1"},` +
		`{"anchor": "article-section-001", "title": "重复锚点", "level": 1},` +
		`{"anchor": "article-section-004", "title": "   ", "level": 1}]}` + "\n```"

	entries, needsTOC, err := parseTOCResponse(raw, canonical)
	if err != nil {
		t.Fatal(err)
	}
	if !needsTOC {
		t.Fatal("needs_toc should be true")
	}
	if len(entries) != 2 {
		t.Fatalf("entries=%+v", entries)
	}
	if entries[0].Anchor != "article-section-001" || entries[0].Title != "第一节" || entries[0].Level != 1 {
		t.Fatalf("entry0=%+v", entries[0])
	}
	if entries[1].Anchor != "article-section-003" || entries[1].Title != "第三节" || entries[1].Level != 2 {
		t.Fatalf("entry1=%+v", entries[1])
	}
}

func TestParseTOCResponseRejectsUnusableOutput(t *testing.T) {
	canonical := []string{"article-section-001"}
	for _, raw := range []string{
		"not json at all",
		`{"entries": []}`,
		`{"needs_toc": true, "entries": "nope"}`,
	} {
		if _, _, err := parseTOCResponse(raw, canonical); err == nil {
			t.Fatalf("expected error for %q", raw)
		}
	}
	entries, needsTOC, err := parseTOCResponse(`{"needs_toc": false, "entries": []}`, canonical)
	if err != nil || needsTOC || len(entries) != 0 {
		t.Fatalf("entries=%v needsTOC=%v err=%v", entries, needsTOC, err)
	}
}

func TestCleanTOCTitleBoundsAndStrips(t *testing.T) {
	long := strings.Repeat("很长的目录标题", 20)
	got := cleanTOCTitle("  ##  **" + long + "**。 ")
	if n := len([]rune(got)); n > TOCMaxTitleRunes {
		t.Fatalf("title runes=%d", n)
	}
	if strings.ContainsAny(got, "#*") || strings.HasSuffix(got, "。") || strings.HasPrefix(got, " ") {
		t.Fatalf("title=%q", got)
	}
}

func TestCompressTOCContentKeepsOutline(t *testing.T) {
	blocks := []tocInputBlock{
		{marker: "article-section-001", text: "## 第一章", heading: true},
		{marker: "article-section-002", text: strings.Repeat("正文内容", 400)},
		{marker: "article-section-003", text: "## 第二章", heading: true},
	}
	out := compressTOCContent(blocks, maxTOCContentRunes)
	for _, want := range []string{"article-section-001", "第一章", "article-section-003", "第二章"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %q", want, out)
		}
	}
	if n := len([]rune(out)); n > maxTOCContentRunes {
		t.Fatalf("compressed runes=%d", n)
	}

	tight := compressTOCContent(blocks, 40)
	if n := len([]rune(tight)); n > 40+len([]rune("\n...(正文已截断)")) {
		t.Fatalf("tight runes=%d", n)
	}
}

// tocFakeServer serves one OpenAI-compatible JSON reply and counts hits.
func tocFakeServer(t *testing.T, reply string, hits *int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(hits, 1)
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model != "glm-5.3-flash" {
			t.Errorf("toc must use the small model, got %q", body.Model)
		}
		payload, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": reply}}},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))
}

func TestGenerateArticleTOCSkipsModelForShortArticle(t *testing.T) {
	var hits int32
	server := tocFakeServer(t, `{"needs_toc": true, "entries": []}`, &hits)
	defer server.Close()
	s := NewSummarizerWithModel("secret", server.URL, "glm-5.3")

	generation, err := s.GenerateArticleTOC(context.Background(), "短文章", "只有一句话的文章。", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if generation.State != model.ArticleTOCStateNone || generation.Source != model.ArticleTOCSourceHardRule {
		t.Fatalf("generation=%+v", generation)
	}
	if generation.Reason == "" {
		t.Fatal("hard-rule rejection must record a reason")
	}
	if got := atomic.LoadInt32(&hits); got != 0 {
		t.Fatalf("short article must not call the model, hits=%d", got)
	}
}

func TestGenerateArticleTOCSkipsUnchaptedMedia(t *testing.T) {
	var hits int32
	server := tocFakeServer(t, `{"needs_toc": true, "entries": []}`, &hits)
	defer server.Close()
	s := NewSummarizerWithModel("secret", server.URL, "glm-5.3")

	content := strings.Repeat("这是一段没有小标题的口播转写文本，用来模拟视频字幕段落，并且要让整体非空白字符数超过硬性阈值。\n\n", 20)
	generation, err := s.GenerateArticleTOC(context.Background(), "视频", content, "video/mp4", nil)
	if err != nil {
		t.Fatal(err)
	}
	if generation.State != model.ArticleTOCStateNone || !strings.Contains(generation.Reason, "音视频") {
		t.Fatalf("generation=%+v", generation)
	}
	if got := atomic.LoadInt32(&hits); got != 0 {
		t.Fatalf("media transcript without headings must not call the model, hits=%d", got)
	}
}

func TestGenerateArticleTOCPersistsModelEntries(t *testing.T) {
	var hits int32
	reply := `{"needs_toc": true, "entries": [{"anchor": "article-section-001", "title": "第一章", "level": 1}, {"anchor": "article-section-006", "title": "第二章", "level": 1}, {"anchor": "article-section-011", "title": "第三章", "level": 1}]}`
	server := tocFakeServer(t, reply, &hits)
	defer server.Close()
	s := NewSummarizerWithModel("secret", server.URL, "glm-5.3")

	generation, err := s.GenerateArticleTOC(context.Background(), "长文章", tocLongArticle(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if generation.State != model.ArticleTOCStateReady || generation.Source != model.ArticleTOCSourceModel {
		t.Fatalf("generation=%+v", generation)
	}
	if generation.Model != "glm-5.3-flash" {
		t.Fatalf("model=%q", generation.Model)
	}
	if len(generation.Entries) != 3 || generation.Entries[0].Anchor != "article-section-001" {
		t.Fatalf("entries=%+v", generation.Entries)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("hits=%d", got)
	}
}

func TestGenerateArticleTOCUnusableOutputIsRetryable(t *testing.T) {
	var hits int32
	server := tocFakeServer(t, "抱歉，我无法完成。", &hits)
	defer server.Close()
	s := NewSummarizerWithModel("secret", server.URL, "glm-5.3")

	generation, err := s.GenerateArticleTOC(context.Background(), "长文章", tocLongArticle(), "", nil)
	if err == nil {
		t.Fatalf("unparseable reply must surface as an error, got %+v", generation)
	}
	if generation.State != "" {
		t.Fatalf("failed derivation must not settle a state, got %q", generation.State)
	}
}

func TestGenerateArticleTOCShortValidListBecomesNone(t *testing.T) {
	var hits int32
	reply := `{"needs_toc": true, "entries": [{"anchor": "article-section-001", "title": "第一章", "level": 1}, {"anchor": "article-section-999", "title": "编造", "level": 1}]}`
	server := tocFakeServer(t, reply, &hits)
	defer server.Close()
	s := NewSummarizerWithModel("secret", server.URL, "glm-5.3")

	generation, err := s.GenerateArticleTOC(context.Background(), "长文章", tocLongArticle(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if generation.State != model.ArticleTOCStateNone {
		t.Fatalf("generation=%+v", generation)
	}
	if !strings.Contains(generation.Reason, "有效目录") {
		t.Fatalf("reason=%q", generation.Reason)
	}
}

// The prompt is product surface: these sentences are what keeps the model from
// inventing anchors or listing every paragraph.
func TestTOCPromptContract(t *testing.T) {
	prompt := buildTOCPrompt("标题", "正文")
	for _, want := range []string{
		"anchor 必须取自正文里出现过的 [正文锚点: article-section-NNN] 标记",
		"并按正文顺序排列",
		"3 到 30 条",
		"最长 40 个字",
		"level 只能是 1 或 2",
		"目录会退化成“每段一条”",
		`{"needs_toc": true 或 false`,
		"文章标题：标题",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
	if strings.Contains(prompt, "%!") {
		t.Errorf("prompt has unformatted verb: %s", prompt)
	}
}
