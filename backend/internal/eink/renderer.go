package eink

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"strings"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

const (
	Width      = 416
	Height     = 240
	RowBytes   = Width / 8         // 52 bytes per row
	BufferSize = RowBytes * Height // 12,480 bytes total

	headerHeight = 26
	footerTop    = 222
	bodyTop      = 27
	rowHeight    = 39
	maxArticles  = 5

	// ListFooterHint is the right-aligned gesture hint on the article list view.
	ListFooterHint = "1x:Mode 2x:Next Hold:AI"
	// SummaryFooterHint is the right-aligned gesture hint on the AI summary detail view.
	SummaryFooterHint = "1x:Mode  Hold:Back"
)

var shanghaiTZ = time.FixedZone("Asia/Shanghai", 8*3600)

// DefaultFontPaths lists CJK-capable font files checked in order across
// production Alpine Linux (font-noto-cjk), Debian/Ubuntu CI (fonts-noto-cjk),
// and macOS development machines.
var DefaultFontPaths = []string{
	"/usr/share/fonts/noto/NotoSansCJK-Regular.ttc",
	"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
	"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc",
	"/System/Library/Fonts/Hiragino Sans GB.ttc",
	"/System/Library/Fonts/STHeiti Medium.ttc",
	"/System/Library/Fonts/PingFang.ttc",
	"/System/Library/Fonts/Supplemental/Arial Unicode.ttf",
}

// ArticleItem is the minimal article projection needed to paint one list row.
type ArticleItem struct {
	Title       string
	FeedTitle   string
	PublishedAt time.Time
	IsRead      bool
}

// ScreenData holds all inputs rendered onto the 416x240 1-bit e-ink frame.
type ScreenData struct {
	Now             time.Time
	UnreadCount     int
	Articles        []ArticleItem
	ShowingFallback bool
	WiFiConnected   bool
	SelectedIndex   int
}

// Renderer paints RSS Pal digest screens into 416x240 1-bit bitmaps.
// Its immutable *opentype.Font makes RenderBitmap safe for concurrent use.
type Renderer struct {
	otf      *opentype.Font
	fontPath string
}

// NewRenderer loads the first available CJK font from EINK_FONT_PATH or
// DefaultFontPaths. If no font file exists on disk it falls back to Go's
// built-in basicfont.Face7x13 so callers never fail to start.
func NewRenderer(extraPaths ...string) *Renderer {
	candidates := make([]string, 0, len(extraPaths)+len(DefaultFontPaths)+1)
	if envPath := strings.TrimSpace(os.Getenv("EINK_FONT_PATH")); envPath != "" {
		candidates = append(candidates, envPath)
	}
	candidates = append(candidates, extraPaths...)
	candidates = append(candidates, DefaultFontPaths...)

	for _, p := range candidates {
		if p == "" {
			continue
		}
		f, err := loadOpenTypeFont(p)
		if err == nil {
			return &Renderer{otf: f, fontPath: p}
		}
	}
	log.Printf("eink: no CJK TTF/TTC font found; falling back to basicfont.Face7x13")
	return &Renderer{}
}

// FontPath returns the filesystem path of the loaded TTF/TTC font, or "" if
// using the ASCII fallback face.
func (r *Renderer) FontPath() string {
	if r == nil {
		return ""
	}
	return r.fontPath
}

func loadOpenTypeFont(path string) (*opentype.Font, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if f, err := opentype.Parse(data); err == nil {
		return f, nil
	}
	col, err := opentype.ParseCollection(data)
	if err != nil {
		return nil, err
	}
	if col.NumFonts() == 0 {
		return nil, fmt.Errorf("font collection %s has no fonts", path)
	}
	// Prefer a proportional Simplified Chinese face (e.g. "Noto Sans CJK SC"
	// at index 2 in NotoSansCJK-Regular.ttc) before falling back to index 0.
	var firstValid *opentype.Font
	var monoSC *opentype.Font
	var buf sfnt.Buffer
	for i := 0; i < col.NumFonts(); i++ {
		f, err := col.Font(i)
		if err != nil {
			continue
		}
		if firstValid == nil {
			firstValid = f
		}
		name, err := f.Name(&buf, sfnt.NameIDFull)
		if err != nil {
			continue
		}
		upper := strings.ToUpper(name)
		isSC := strings.Contains(upper, "CJK SC") || strings.Contains(upper, "SANS SC") || strings.Contains(upper, "SANS GB") || strings.Contains(upper, "HANS")
		if isSC {
			if !strings.Contains(upper, "MONO") {
				return f, nil
			}
			if monoSC == nil {
				monoSC = f
			}
		}
	}
	if monoSC != nil {
		return monoSC, nil
	}
	if firstValid != nil {
		return firstValid, nil
	}
	return nil, fmt.Errorf("font collection %s had no parseable fonts", path)
}

func (r *Renderer) newFace(sizePt float64) (font.Face, func()) {
	if r != nil && r.otf != nil {
		face, err := opentype.NewFace(r.otf, &opentype.FaceOptions{
			Size:    sizePt,
			DPI:     72,
			Hinting: font.HintingFull,
		})
		if err == nil {
			return face, func() { _ = face.Close() }
		}
	}
	return basicfont.Face7x13, func() {}
}

// Canvas represents a 416x240 1-bit monochrome framebuffer.
// Encoding: row-major, 52 bytes/row x 240 rows = 12,480 bytes, MSB-first,
// 1 = white, 0 = black.
type Canvas struct {
	buf []byte
}

// NewCanvas allocates an all-white 416x240 1-bit canvas.
func NewCanvas() *Canvas {
	buf := make([]byte, BufferSize)
	for i := range buf {
		buf[i] = 0xFF
	}
	return &Canvas{buf: buf}
}

// Bytes returns the underlying 12,480-byte packed 1-bit buffer.
func (c *Canvas) Bytes() []byte {
	return c.buf
}

// SetPixel sets (x, y) to black (0) or white (1). Out-of-bounds writes are ignored.
func (c *Canvas) SetPixel(x, y int, black bool) {
	if x < 0 || x >= Width || y < 0 || y >= Height {
		return
	}
	idx := y*RowBytes + (x >> 3)
	mask := byte(0x80 >> (uint(x) & 7))
	if black {
		c.buf[idx] &^= mask
	} else {
		c.buf[idx] |= mask
	}
}

// GetPixelBlack reports whether (x, y) is black (bit == 0).
func (c *Canvas) GetPixelBlack(x, y int) bool {
	if x < 0 || x >= Width || y < 0 || y >= Height {
		return false
	}
	idx := y*RowBytes + (x >> 3)
	mask := byte(0x80 >> (uint(x) & 7))
	return (c.buf[idx] & mask) == 0
}

func (c *Canvas) FillRect(x, y, w, h int, black bool) {
	for yy := y; yy < y+h; yy++ {
		for xx := x; xx < x+w; xx++ {
			c.SetPixel(xx, yy, black)
		}
	}
}

func (c *Canvas) DrawHLine(x0, x1, y int, black bool) {
	for x := x0; x <= x1; x++ {
		c.SetPixel(x, y, black)
	}
}

func (c *Canvas) DrawRect(x, y, w, h int, black bool) {
	if w <= 0 || h <= 0 {
		return
	}
	c.DrawHLine(x, x+w-1, y, black)
	c.DrawHLine(x, x+w-1, y+h-1, black)
	for yy := y; yy < y+h; yy++ {
		c.SetPixel(x, yy, black)
		c.SetPixel(x+w-1, yy, black)
	}
}

func (c *Canvas) DrawDottedHLine(x0, x1, y int, step int, black bool) {
	if step < 2 {
		step = 2
	}
	for x := x0; x <= x1; x += step {
		c.SetPixel(x, y, black)
	}
}

// DrawText renders s onto an alpha scratch surface and thresholds pixels onto
// the 1-bit canvas so both white-on-black and black-on-white glyphs stay sharp.
func (c *Canvas) DrawText(face font.Face, x, baselineY int, s string, black bool, threshold uint8) {
	if s == "" {
		return
	}
	metrics := face.Metrics()
	ascent := metrics.Ascent.Ceil()
	descent := metrics.Descent.Ceil()
	w := font.MeasureString(face, s).Ceil() + 4
	h := ascent + descent + 4
	if w <= 0 || h <= 0 {
		return
	}

	mask := image.NewAlpha(image.Rect(0, 0, w, h))
	d := &font.Drawer{
		Dst:  mask,
		Src:  image.NewUniform(color.Alpha{A: 255}),
		Face: face,
		Dot:  fixed.P(1, ascent+1),
	}
	d.DrawString(s)

	topY := baselineY - ascent - 1
	leftX := x - 1
	for py := 0; py < h; py++ {
		rowOffset := py * mask.Stride
		for px := 0; px < w; px++ {
			if mask.Pix[rowOffset+px] >= threshold {
				c.SetPixel(leftX+px, topY+py, black)
			}
		}
	}
}

// DrawTextBold simulates a crisp 1px horizontal bold weight for 1-bit headers.
func (c *Canvas) DrawTextBold(face font.Face, x, baselineY int, s string, black bool, threshold uint8) {
	c.DrawText(face, x, baselineY, s, black, threshold)
	c.DrawText(face, x+1, baselineY, s, black, threshold)
}

func (c *Canvas) DrawTextRight(face font.Face, rightX, baselineY int, s string, black bool, threshold uint8) {
	w := font.MeasureString(face, s).Ceil()
	c.DrawText(face, rightX-w, baselineY, s, black, threshold)
}

// drawWiFiIcon draws a crisp 11x8 pixel Wi-Fi arcs icon at (x, y).
func (c *Canvas) drawWiFiIcon(x, y int, black bool) {
	pattern := []string{
		"..#######..",
		".#.......#.",
		"#..#####..#",
		"..#.....#..",
		"...#####...",
		"....#.#....",
		".....#.....",
		".....#.....",
	}
	for dy, row := range pattern {
		for dx, ch := range row {
			if ch == '#' {
				c.SetPixel(x+dx, y+dy, black)
			}
		}
	}
}

// drawArticleDot draws a 4x4 unread (solid) or read (hollow) marker.
func (c *Canvas) drawArticleDot(x, y int, unread bool) {
	if unread {
		c.FillRect(x, y, 4, 4, true)
		return
	}
	c.FillRect(x, y, 4, 4, true)
	c.FillRect(x+1, y+1, 2, 2, false)
}

// drawSelectionArrow draws a crisp 5x9 right-pointing triangle at (x, y).
func (c *Canvas) drawSelectionArrow(x, y int, black bool) {
	pattern := []string{
		"#....",
		"##...",
		"###..",
		"####.",
		"#####",
		"####.",
		"###..",
		"##...",
		"#....",
	}
	for dy, row := range pattern {
		for dx, ch := range row {
			if ch == '#' {
				c.SetPixel(x+dx, y+dy, black)
			}
		}
	}
}

// ClampSelection clamps sel to [0, count-1], returning 0 when count <= 0.
func ClampSelection(sel, count int) int {
	if count <= 0 || sel < 0 {
		return 0
	}
	if sel >= count {
		return count - 1
	}
	return sel
}

// RenderBitmap paints data into a 416x240 1-bit monochrome bitmap (12,480 bytes).
func (r *Renderer) RenderBitmap(data ScreenData) []byte {
	canvas := NewCanvas()

	headerFace, closeHeader := r.newFace(13)
	defer closeHeader()
	titleFace, closeTitle := r.newFace(15)
	defer closeTitle()
	metaFace, closeMeta := r.newFace(12)
	defer closeMeta()
	footerFace, closeFooter := r.newFace(11.5)
	defer closeFooter()

	now := data.Now
	if now.IsZero() {
		now = time.Now()
	}
	nowLocal := now.In(shanghaiTZ)

	// 1. Header bar (solid black, white text)
	canvas.FillRect(0, 0, Width, headerHeight, true)
	canvas.DrawTextBold(headerFace, 8, 18, "RSS PAL", false, 100)

	rightCursor := Width - 8
	wifiLabel := "WIFI"
	if !data.WiFiConnected {
		wifiLabel = "OFF"
	}
	wifiLabelW := font.MeasureString(headerFace, wifiLabel).Ceil()
	canvas.DrawText(headerFace, rightCursor-wifiLabelW, 18, wifiLabel, false, 100)
	rightCursor -= wifiLabelW + 4
	if data.WiFiConnected {
		canvas.drawWiFiIcon(rightCursor-11, 9, false)
		rightCursor -= 19
	} else {
		rightCursor -= 8
	}

	unreadLabel := fmt.Sprintf("%d未读", data.UnreadCount)
	if data.UnreadCount <= 0 {
		unreadLabel = "0未读"
	}
	unreadW := font.MeasureString(headerFace, unreadLabel).Ceil()
	canvas.DrawText(headerFace, rightCursor-unreadW, 18, unreadLabel, false, 100)
	rightCursor -= unreadW + 12

	timeLabel := nowLocal.Format("01-02 15:04")
	timeW := font.MeasureString(headerFace, timeLabel).Ceil()
	canvas.DrawText(headerFace, rightCursor-timeW, 18, timeLabel, false, 100)

	// 2. Article list (up to 5 items)
	articles := data.Articles
	if len(articles) > maxArticles {
		articles = articles[:maxArticles]
	}

	if len(articles) == 0 {
		msg := "暂无文章 · 请先在 RSS Pal 添加订阅"
		msgW := font.MeasureString(titleFace, msg).Ceil()
		canvas.DrawText(titleFace, (Width-msgW)/2, 126, msg, true, 90)
	} else {
		selectedIndex := ClampSelection(data.SelectedIndex, len(articles))
		for i, a := range articles {
			rowY := bodyTop + i*rowHeight
			selected := i == selectedIndex

			rightEdge := Width - 8
			if selected {
				// Solid black left selection tab with white ▶ marker + crisp 1px outer box.
				canvas.DrawRect(2, rowY+1, Width-4, rowHeight-3, true)
				canvas.FillRect(2, rowY+1, 11, rowHeight-3, true)
				canvas.drawSelectionArrow(5, rowY+15, false)
				rightEdge = Width - 10
			} else {
				canvas.drawArticleDot(8, rowY+10, !a.IsRead)
			}

			title := cleanSingleLine(a.Title)
			if title == "" {
				title = "(无标题)"
			}
			title = TruncateToWidth(titleFace, title, rightEdge-17)
			canvas.DrawText(titleFace, 17, rowY+16, title, true, 92)

			relTime := FormatRelativeTime(a.PublishedAt, nowLocal)
			relW := font.MeasureString(metaFace, relTime).Ceil()
			canvas.DrawText(metaFace, rightEdge-relW, rowY+32, relTime, true, 88)

			feedName := cleanSingleLine(a.FeedTitle)
			if feedName == "" {
				feedName = "RSS"
			}
			maxFeedW := (rightEdge - relW - 12) - 17
			if maxFeedW > 20 {
				feedName = TruncateToWidth(metaFace, feedName, maxFeedW)
				canvas.DrawText(metaFace, 17, rowY+32, feedName, true, 88)
			}

			if i < len(articles)-1 && !selected && i+1 != selectedIndex {
				canvas.DrawDottedHLine(8, Width-9, rowY+rowHeight-1, 3, true)
			}
		}
	}

	// 3. Footer bar
	canvas.DrawHLine(0, Width-1, footerTop, true)
	leftFooter := "rss.morefreeze.top"
	if data.ShowingFallback && len(articles) > 0 {
		leftFooter = "暂无未读 · 显示最新文章"
	}
	canvas.DrawText(footerFace, 8, footerTop+13, leftFooter, true, 88)
	canvas.DrawTextRight(footerFace, Width-8, footerTop+13, ListFooterHint, true, 88)

	return canvas.Bytes()
}

// TruncateToWidth trims s so its rendered advance width does not exceed maxPx,
// appending "…" when truncated.
func TruncateToWidth(face font.Face, s string, maxPx int) string {
	if maxPx <= 0 || s == "" {
		return ""
	}
	if font.MeasureString(face, s).Ceil() <= maxPx {
		return s
	}
	const ellipsis = "…"
	ellipsisW := font.MeasureString(face, ellipsis).Ceil()
	if ellipsisW >= maxPx {
		return ellipsis
	}
	runes := []rune(s)
	lo, hi := 0, len(runes)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if font.MeasureString(face, string(runes[:mid])).Ceil()+ellipsisW <= maxPx {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return strings.TrimRight(string(runes[:lo]), " \t") + ellipsis
}

// FormatRelativeTime formats t relative to now in compact form suited for e-ink rows.
func FormatRelativeTime(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	default:
		return t.In(shanghaiTZ).Format("01-02")
	}
}

func cleanSingleLine(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return strings.Join(strings.Fields(s), " ")
}

// DecodeToImage unpacks a 12,480-byte 1-bit MSB-first framebuffer (1=white, 0=black)
// into a 416x240 grayscale image for inspection or PNG export.
func DecodeToImage(buf []byte) (*image.Gray, error) {
	if len(buf) != BufferSize {
		return nil, fmt.Errorf("invalid eink buffer size: got %d, want %d", len(buf), BufferSize)
	}
	img := image.NewGray(image.Rect(0, 0, Width, Height))
	for y := 0; y < Height; y++ {
		for x := 0; x < Width; x++ {
			idx := y*RowBytes + (x >> 3)
			mask := byte(0x80 >> (uint(x) & 7))
			v := uint8(0)
			if (buf[idx] & mask) != 0 {
				v = 255
			}
			img.SetGray(x, y, color.Gray{Y: v})
		}
	}
	return img, nil
}

// EncodePNG encodes a 12,480-byte 1-bit framebuffer as a PNG image.
func EncodePNG(buf []byte) ([]byte, error) {
	img, err := DecodeToImage(buf)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
