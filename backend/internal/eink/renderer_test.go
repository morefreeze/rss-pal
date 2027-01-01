package eink

import (
	"bytes"
	"image/png"
	"os"
	"sync"
	"testing"
	"time"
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
