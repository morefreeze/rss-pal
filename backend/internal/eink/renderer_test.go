package eink

import (
	"bytes"
	"image/png"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/image/font"
)

func TestCanvasBitPackingMSBFirst(t *testing.T) {
	c := NewCanvas()
	if len(c.Bytes()) != BufferSize {
		t.Fatalf("buffer size = %d, want %d", len(c.Bytes()), BufferSize)
	}
	// Initial canvas is all white (1).
	for i, b := range c.Bytes() {
		if b != 0xFF {
			t.Fatalf("initial byte[%d] = 0x%02x, want 0xFF", i, b)
		}
	}

	// Pixel (0, 0) is MSB (bit 7 = 0x80) of byte 0. Setting black clears it to 0.
	c.SetPixel(0, 0, true)
	if got := c.Bytes()[0]; got != 0x7F {
		t.Fatalf("after SetPixel(0,0,black): byte[0] = 0x%02x, want 0x7F", got)
	}
	// Pixel (7, 0) is LSB (bit 0 = 0x01) of byte 0.
	c.SetPixel(7, 0, true)
	if got := c.Bytes()[0]; got != 0x7E {
		t.Fatalf("after SetPixel(7,0,black): byte[0] = 0x%02x, want 0x7E", got)
	}
	// Pixel (8, 1) is bit 7 of byte RowBytes+1 (53).
	c.SetPixel(8, 1, true)
	if got := c.Bytes()[RowBytes+1]; got != 0x7F {
		t.Fatalf("after SetPixel(8,1,black): byte[%d] = 0x%02x, want 0x7F", RowBytes+1, got)
	}
	// Setting white restores the bit to 1.
	c.SetPixel(0, 0, false)
	if got := c.Bytes()[0]; got != 0xFE {
		t.Fatalf("after SetPixel(0,0,white): byte[0] = 0x%02x, want 0xFE", got)
	}
}

func TestFormatRelativeTime(t *testing.T) {
	now := time.Date(2027, 1, 1, 17, 15, 0, 0, shanghaiTZ)
	cases := []struct {
		at   time.Time
		want string
	}{
		{now.Add(-20 * time.Second), "刚刚"},
		{now.Add(-12 * time.Minute), "12m"},
		{now.Add(-3 * time.Hour), "3h"},
		{now.Add(-48 * time.Hour), "2d"},
		{now.Add(-10 * 24 * time.Hour), "12-22"},
	}
	for _, tc := range cases {
		if got := FormatRelativeTime(tc.at, now); got != tc.want {
			t.Errorf("FormatRelativeTime(%v) = %q, want %q", tc.at, got, tc.want)
		}
	}
}

func TestRenderBitmapAndPreviewPNG(t *testing.T) {
	r := NewRenderer()
	now := time.Date(2027, 1, 1, 17, 15, 0, 0, shanghaiTZ)
	data := ScreenData{
		Now:           now,
		UnreadCount:   18,
		WiFiConnected: true,
		Articles: []ArticleItem{
			{
				Title:       "Go 1.25 性能实测：GC 停顿与容器内存优化深度解析",
				FeedTitle:   "Go 官方博客",
				PublishedAt: now.Add(-14 * time.Minute),
			},
			{
				Title:       "ESP32-C3 Ultra-Low-Power E-Ink Desk Calendar Build Notes & Deep Sleep Tips",
				FeedTitle:   "Hackaday",
				PublishedAt: now.Add(-2 * time.Hour),
			},
			{
				Title:       "科技爱好者周刊（第 399 期）：本地大模型与家庭边缘计算",
				FeedTitle:   "阮一峰的网络日志",
				PublishedAt: now.Add(-5 * time.Hour),
			},
			{
				Title:       "Postgres Row-Level Security in Production: Lessons Learned",
				FeedTitle:   "Engineering Notes",
				PublishedAt: now.Add(-26 * time.Hour),
			},
			{
				Title:       "AI Agent 工程实践：从工具调用到多智能体协作架构演进",
				FeedTitle:   "机器之心",
				PublishedAt: now.Add(-3 * 24 * time.Hour),
				IsRead:      true,
			},
		},
	}

	buf := r.RenderBitmap(data)
	if len(buf) != BufferSize {
		t.Fatalf("rendered buffer size = %d, want %d", len(buf), BufferSize)
	}

	// Verify header top-left pixel (0,0) is black (0 = inverted header background).
	if (buf[0] & 0x80) != 0 {
		t.Fatalf("expected header corner (0,0) to be black (0), got white (1)")
	}
	// Verify body has both black ink pixels and white background pixels.
	bodyStart := headerHeight * RowBytes
	bodyEnd := footerTop * RowBytes
	blackCount, whiteCount := 0, 0
	for _, b := range buf[bodyStart:bodyEnd] {
		for bit := 0; bit < 8; bit++ {
			if (b & (1 << uint(bit))) == 0 {
				blackCount++
			} else {
				whiteCount++
			}
		}
	}
	if blackCount < 500 || whiteCount < 10000 {
		t.Fatalf("unexpected body ink balance: black=%d white=%d", blackCount, whiteCount)
	}

	pngBytes, err := EncodePNG(buf)
	if err != nil {
		t.Fatalf("EncodePNG: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	if img.Bounds().Dx() != Width || img.Bounds().Dy() != Height {
		t.Fatalf("PNG dimensions = %dx%d, want %dx%d", img.Bounds().Dx(), img.Bounds().Dy(), Width, Height)
	}

	if outPath := os.Getenv("EINK_PREVIEW_OUT"); outPath != "" {
		if err := os.WriteFile(outPath, pngBytes, 0o644); err != nil {
			t.Fatalf("write preview PNG %s: %v", outPath, err)
		}
		t.Logf("wrote preview PNG to %s (font=%q)", outPath, r.FontPath())
	}
}

func TestRenderBitmapConcurrentAndEmptyState(t *testing.T) {
	r := NewRenderer()
	now := time.Date(2027, 1, 1, 9, 0, 0, 0, shanghaiTZ)

	emptyBuf := r.RenderBitmap(ScreenData{Now: now, WiFiConnected: true})
	if len(emptyBuf) != BufferSize {
		t.Fatalf("empty buffer size = %d, want %d", len(emptyBuf), BufferSize)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := r.RenderBitmap(ScreenData{
				Now:           now,
				UnreadCount:   1,
				WiFiConnected: true,
				Articles: []ArticleItem{
					{Title: "并发渲染测试 Concurrent Render", FeedTitle: "Test", PublishedAt: now},
				},
			})
			if len(buf) != BufferSize {
				t.Errorf("concurrent buffer size = %d, want %d", len(buf), BufferSize)
			}
		}()
	}
	wg.Wait()
}

func TestFooterHintsFitWithoutOverlap(t *testing.T) {
	if ListFooterHint != "1x:Mode 2x:Next Hold:AI" {
		t.Fatalf("ListFooterHint = %q, want %q", ListFooterHint, "1x:Mode 2x:Next Hold:AI")
	}
	if SummaryFooterHint != "1x:Mode  Hold:Back" {
		t.Fatalf("SummaryFooterHint = %q, want %q", SummaryFooterHint, "1x:Mode  Hold:Back")
	}

	r := NewRenderer()
	footerFace, closeFooter := r.newFace(11.5)
	defer closeFooter()

	listHintW := font.MeasureString(footerFace, ListFooterHint).Ceil()
	for _, left := range []string{"rss.morefreeze.top", "暂无未读 · 显示最新文章"} {
		leftW := font.MeasureString(footerFace, left).Ceil()
		if 8+leftW+8 >= Width-8-listHintW {
			t.Fatalf("list footer text overlaps: left=%q (%dpx) right=%q (%dpx) width=%d", left, leftW, ListFooterHint, listHintW, Width)
		}
	}

	summaryHintW := font.MeasureString(footerFace, SummaryFooterHint).Ceil()
	for _, left := range []string{"AI 摘要 · 14m", "正文节选 · 12-22"} {
		leftW := font.MeasureString(footerFace, left).Ceil()
		if 8+leftW+8 >= Width-8-summaryHintW {
			t.Fatalf("summary footer text overlaps: left=%q (%dpx) right=%q (%dpx) width=%d", left, leftW, SummaryFooterHint, summaryHintW, Width)
		}
	}

	buf := r.RenderBitmap(ScreenData{
		Now:           time.Date(2027, 1, 1, 17, 15, 0, 0, shanghaiTZ),
		WiFiConnected: true,
	})
	rightBlack := countBlackPixels(buf, Width-8-listHintW, footerTop+1, Width-8, Height)
	if rightBlack < 50 {
		t.Fatalf("expected list footer hint ink in right footer region, got %d black pixels", rightBlack)
	}
}

func TestClampSelection(t *testing.T) {
	cases := []struct {
		sel, count, want int
	}{
		{0, 0, 0},
		{3, 0, 0},
		{-2, 5, 0},
		{0, 5, 0},
		{2, 5, 2},
		{5, 5, 4},
		{99, 3, 2},
	}
	for _, tc := range cases {
		if got := ClampSelection(tc.sel, tc.count); got != tc.want {
			t.Errorf("ClampSelection(%d, %d) = %d, want %d", tc.sel, tc.count, got, tc.want)
		}
	}
}

func TestListSelectionHighlightMovesWithSelectedIndex(t *testing.T) {
	r := NewRenderer()
	now := time.Date(2027, 1, 1, 17, 15, 0, 0, shanghaiTZ)
	articles := []ArticleItem{
		{Title: "第一篇文章", FeedTitle: "源一", PublishedAt: now.Add(-10 * time.Minute)},
		{Title: "Second Article", FeedTitle: "Feed Two", PublishedAt: now.Add(-20 * time.Minute)},
		{Title: "第三篇文章", FeedTitle: "源三", PublishedAt: now.Add(-30 * time.Minute)},
	}

	buf0 := r.RenderBitmap(ScreenData{Now: now, UnreadCount: 3, WiFiConnected: true, Articles: articles, SelectedIndex: 0})
	buf1 := r.RenderBitmap(ScreenData{Now: now, UnreadCount: 3, WiFiConnected: true, Articles: articles, SelectedIndex: 1})
	bufClamped := r.RenderBitmap(ScreenData{Now: now, UnreadCount: 3, WiFiConnected: true, Articles: articles, SelectedIndex: 99})
	bufLast := r.RenderBitmap(ScreenData{Now: now, UnreadCount: 3, WiFiConnected: true, Articles: articles, SelectedIndex: 2})

	if bytes.Equal(buf0, buf1) {
		t.Fatalf("expected sel=0 and sel=1 bitmaps to differ")
	}
	if !bytes.Equal(bufClamped, bufLast) {
		t.Fatalf("expected out-of-range sel=99 to clamp to last item sel=2")
	}

	// Row 1 left selection tab (x=2..12) must be densely black when sel=1 and mostly white when sel=0.
	row1Top := bodyTop + 1*rowHeight
	row1BlackWhenSel1 := countBlackPixels(buf1, 2, row1Top+1, 13, row1Top+rowHeight-2)
	row1BlackWhenSel0 := countBlackPixels(buf0, 2, row1Top+1, 13, row1Top+rowHeight-2)
	if row1BlackWhenSel1 < 250 || row1BlackWhenSel0 > 40 {
		t.Fatalf("unexpected row 1 selection tab ink: sel=1 had %d black px, sel=0 had %d black px", row1BlackWhenSel1, row1BlackWhenSel0)
	}
}

func TestPrepareSummaryBodyAndWrapText(t *testing.T) {
	body, fallback := PrepareSummaryBody("• **核心要点**：Go 1.25 优化 GC 停顿\n- 降低内存占用", "ignored detailed", "<p>ignored content</p>")
	if fallback {
		t.Fatalf("expected AI summary, got fallback")
	}
	if strings.Contains(body, "**") || !strings.Contains(body, "• 核心要点") || !strings.Contains(body, "• 降低内存占用") {
		t.Fatalf("unexpected cleaned summary: %q", body)
	}

	body, fallback = PrepareSummaryBody("", "### 详细总结\n[查看原文](https://example.com) 介绍了 **E-Ink**。", "<p>content</p>")
	if fallback || !strings.Contains(body, "详细总结") || !strings.Contains(body, "查看原文") || strings.Contains(body, "https://") {
		t.Fatalf("unexpected detailed summary fallback: fallback=%v body=%q", fallback, body)
	}

	body, fallback = PrepareSummaryBody("", "", "<p>Hello &amp; <b>world</b>!<script>bad()</script></p><p>第二段中文正文内容。</p>")
	if !fallback {
		t.Fatalf("expected fallback excerpt when AI summary is empty")
	}
	if !strings.HasPrefix(body, "[No AI summary - Excerpt]\n") {
		t.Fatalf("missing fallback note prefix: %q", body)
	}
	if strings.Contains(body, "<p>") || strings.Contains(body, "bad()") || !strings.Contains(body, "Hello & world!") || !strings.Contains(body, "第二段中文正文内容") {
		t.Fatalf("unexpected stripped excerpt: %q", body)
	}

	r := NewRenderer()
	face, closeFace := r.newFace(12)
	defer closeFace()
	lines := WrapText(face, "ESP32-C3 Ultra-Low-Power 电子墨水屏 RSS 阅读器支持中文与 English 混合自动换行测试，确保超过行数限制时末尾优雅截断。", 180, 3)
	if len(lines) != 3 {
		t.Fatalf("WrapText returned %d lines, want 3: %v", len(lines), lines)
	}
	if !strings.HasSuffix(lines[2], "…") {
		t.Fatalf("expected ellipsis on truncated last line, got %q", lines[2])
	}
	for i, line := range lines {
		if w := font.MeasureString(face, line).Ceil(); w > 180 {
			t.Errorf("line %d %q exceeds maxPx=180 (%dpx)", i, line, w)
		}
	}
}

func TestRenderSummaryBitmap(t *testing.T) {
	r := NewRenderer()
	now := time.Date(2027, 1, 1, 17, 15, 0, 0, shanghaiTZ)

	summaryBuf := r.RenderSummaryBitmap(SummaryScreenData{
		Now:          now,
		Index:        1,
		Total:        5,
		Title:        "ESP32-C3 Ultra-Low-Power E-Ink Desk Calendar Build Notes & Deep Sleep Tips",
		FeedTitle:    "Hackaday",
		PublishedAt:  now.Add(-2 * time.Hour),
		SummaryBrief: "• 采用 ESP32-C3 驱动 416x240 黑白电子墨水屏，支持 Deep Sleep 低功耗待机。\n• 通过 HTTP 拉取预渲染 1-bit 位图，单片机端无需内嵌中文字库即可显示清晰 CJK 排版。\n• 单击切换模式，双击选择下一篇，长按进入 AI 摘要阅读视图。",
		HasArticle:   true,
	})
	if len(summaryBuf) != BufferSize {
		t.Fatalf("summary buffer size = %d, want %d", len(summaryBuf), BufferSize)
	}
	if (summaryBuf[0] & 0x80) != 0 {
		t.Fatalf("expected summary header corner (0,0) to be black (0)")
	}
	bodyInk := countBlackPixels(summaryBuf, 0, summaryHeaderHeight, Width, footerTop)
	if bodyInk < 400 {
		t.Fatalf("expected rich title + AI summary body ink, got %d black pixels", bodyInk)
	}
	footerInk := countBlackPixels(summaryBuf, 0, footerTop+1, Width, Height)
	if footerInk < 80 {
		t.Fatalf("expected summary footer ink, got %d black pixels", footerInk)
	}

	excerptBuf := r.RenderSummaryBitmap(SummaryScreenData{
		Now:         now,
		Index:       0,
		Total:       5,
		Title:       "无 AI 摘要文章测试",
		FeedTitle:   "测试源",
		PublishedAt: now.Add(-5 * time.Minute),
		Content:     "<p>这是一段正文 HTML 内容，用来验证没有 AI 摘要时的优雅降级展示效果。</p>",
		HasArticle:  true,
	})
	if len(excerptBuf) != BufferSize || bytes.Equal(summaryBuf, excerptBuf) {
		t.Fatalf("excerpt buffer invalid or identical to summary buffer")
	}

	emptyBuf := r.RenderSummaryBitmap(SummaryScreenData{Now: now, HasArticle: false})
	if len(emptyBuf) != BufferSize {
		t.Fatalf("empty summary buffer size = %d, want %d", len(emptyBuf), BufferSize)
	}

	if outPath := os.Getenv("EINK_SUMMARY_PREVIEW_OUT"); outPath != "" {
		pngBytes, err := EncodePNG(summaryBuf)
		if err != nil {
			t.Fatalf("EncodePNG summary: %v", err)
		}
		if err := os.WriteFile(outPath, pngBytes, 0o644); err != nil {
			t.Fatalf("write summary preview PNG: %v", err)
		}
	}
	if outPath := os.Getenv("EINK_EXCERPT_PREVIEW_OUT"); outPath != "" {
		pngBytes, err := EncodePNG(excerptBuf)
		if err != nil {
			t.Fatalf("EncodePNG excerpt: %v", err)
		}
		if err := os.WriteFile(outPath, pngBytes, 0o644); err != nil {
			t.Fatalf("write excerpt preview PNG: %v", err)
		}
	}
}

func countBlackPixels(buf []byte, x0, y0, x1, y1 int) int {
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > Width {
		x1 = Width
	}
	if y1 > Height {
		y1 = Height
	}
	count := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			idx := y*RowBytes + (x >> 3)
			mask := byte(0x80 >> (uint(x) & 7))
			if (buf[idx] & mask) == 0 {
				count++
			}
		}
	}
	return count
}
