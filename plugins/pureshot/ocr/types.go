package ocr

import (
	"context"
	"errors"
	"image"
	"image/color"
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	xdraw "golang.org/x/image/draw"
)

const (
	EngineAuto     = "auto"
	EngineWindows  = "windows"
	EngineEnhanced = "enhanced"
)

var (
	ErrEnhancedNotInstalled = errors.New("ocr: enhanced PP-OCRv5 engine is not installed")
	ErrNoWindowsLanguages   = errors.New("ocr: no Windows OCR language pack installed")
	ErrEmptyImage           = errors.New("ocr: empty image")
)

// Box represents an axis-aligned rectangle in original image pixels.
type Box struct {
	X float32 `json:"x"`
	Y float32 `json:"y"`
	W float32 `json:"w"`
	H float32 `json:"h"`
}

// Word represents one recognized token inside a line.
type Word struct {
	Text       string  `json:"text"`
	Box        Box     `json:"box,omitempty"`
	Confidence float32 `json:"confidence,omitempty"`
}

// Line represents one recognized text line in image reading order.
type Line struct {
	Text       string  `json:"text"`
	Box        Box     `json:"box,omitempty"`
	Words      []Word  `json:"words,omitempty"`
	Confidence float32 `json:"confidence,omitempty"`
}

// Result holds normalized OCR output across engines.
type Result struct {
	EngineID    string `json:"engineId"`
	EngineLabel string `json:"engineLabel,omitempty"`
	Language    string `json:"language,omitempty"`
	Lines       []Line `json:"lines,omitempty"`
	Text        string `json:"text"`
	ElapsedMs   int64  `json:"elapsedMs"`
}

// LanguageInfo describes one installed Windows OCR recognizer language pack.
type LanguageInfo struct {
	Tag         string `json:"tag"`
	DisplayName string `json:"displayName,omitempty"`
}

// Options configures a single OCR invocation.
type Options struct {
	EngineMode      string
	WindowsLanguage string
	MergeLines      bool
}

// Status summarizes available local OCR backends and installed assets.
type Status struct {
	EnhancedInstalled bool
	EnhancedLoaded    bool
	EnhancedDiskBytes int64
	EnhancedVersion   string
	EnhancedModel     string
	WindowsAvailable  bool
	WindowsLanguages  []LanguageInfo
}

// Backend executes OCR on a cropped RGBA image.
type Backend interface {
	ID() string
	Label() string
	Available() bool
	Recognize(ctx context.Context, img *image.RGBA, opts Options) (*Result, error)
}

// ToRGBA converts any non-empty image.Image into a zero-origin *image.RGBA.
func ToRGBA(src image.Image) *image.RGBA {
	if src == nil {
		return nil
	}
	b := src.Bounds()
	if b.Empty() {
		return nil
	}
	if r, ok := src.(*image.RGBA); ok && r.Bounds().Min == (image.Point{}) {
		return r
	}
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	xdraw.Draw(dst, dst.Bounds(), src, b.Min, xdraw.Src)
	return dst
}

// PrepareForWinRT composites src onto an adaptive solid border canvas, upscales
// tiny text crops 2x, caps at maxDim, and returns the scaled factor and padding.
func PrepareForWinRT(src *image.RGBA, maxDim int) (out *image.RGBA, scale float32, pad int) {
	if src == nil || src.Bounds().Empty() {
		return nil, 1, 0
	}
	if maxDim <= 0 {
		maxDim = 2600
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()

	scale64 := 1.0
	if min(w, h) < 120 || (w < 320 && h < 80) {
		scale64 = 2.0
	}

	pad = 12
	if maxDim <= pad*4 {
		pad = max(0, maxDim/8)
	}
	maxContent := max(1, maxDim-pad*2)
	longSide := float64(max(w, h))
	if longSide*scale64 > float64(maxContent) {
		scale64 = float64(maxContent) / longSide
	}
	if scale64 <= 0 {
		scale64 = 1.0
	}

	scaledW := max(1, int(math.Round(float64(w)*scale64)))
	scaledH := max(1, int(math.Round(float64(h)*scale64)))
	if scaledW > maxContent {
		scaledW = maxContent
	}
	if scaledH > maxContent {
		scaledH = maxContent
	}
	scale = float32(scaledW) / float32(w)
	if scale <= 0 {
		scale = 1
	}

	outW := scaledW + pad*2
	outH := scaledH + pad*2
	bg := sampleBorderColor(src)
	out = image.NewRGBA(image.Rect(0, 0, outW, outH))
	fillRGBA(out, bg)

	dstRect := image.Rect(pad, pad, pad+scaledW, pad+scaledH)
	if scaledW == w && scaledH == h {
		xdraw.Draw(out, dstRect, src, b.Min, xdraw.Over)
	} else {
		xdraw.BiLinear.Scale(out, dstRect, src, b, xdraw.Over, nil)
	}
	return out, scale, pad
}

// UnmapBox maps a bounding box in PrepareForWinRT coordinates back to original
// crop coordinates [0..origW, 0..origH].
func UnmapBox(box Box, scale float32, pad, origW, origH int) Box {
	if scale <= 0 {
		scale = 1
	}
	x0 := (box.X - float32(pad)) / scale
	y0 := (box.Y - float32(pad)) / scale
	x1 := (box.X + box.W - float32(pad)) / scale
	y1 := (box.Y + box.H - float32(pad)) / scale

	x0 = clampBoxAxis(x0, float32(origW))
	y0 = clampBoxAxis(y0, float32(origH))
	x1 = clampBoxAxis(x1, float32(origW))
	y1 = clampBoxAxis(y1, float32(origH))
	if x1 < x0 {
		x1 = x0
	}
	if y1 < y0 {
		y1 = y0
	}
	return Box{
		X: x0,
		Y: y0,
		W: x1 - x0,
		H: y1 - y0,
	}
}

func clampBoxAxis(v, limit float32) float32 {
	if v < 0 {
		return 0
	}
	if limit > 0 && v > limit {
		return limit
	}
	return v
}

func sampleBorderColor(src *image.RGBA) color.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return color.RGBA{R: 255, G: 255, B: 255, A: 255}
	}
	var rs, gs, bs []int
	add := func(x, y int) {
		c := src.RGBAAt(x, y)
		rs = append(rs, int(c.R))
		gs = append(gs, int(c.G))
		bs = append(bs, int(c.B))
	}
	stepX := max(1, w/8)
	for x := b.Min.X; x < b.Max.X; x += stepX {
		add(x, b.Min.Y)
		add(x, b.Max.Y-1)
	}
	stepY := max(1, h/8)
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		add(b.Min.X, y)
		add(b.Max.X-1, y)
	}
	if len(rs) == 0 {
		return color.RGBA{R: 255, G: 255, B: 255, A: 255}
	}
	sort.Ints(rs)
	sort.Ints(gs)
	sort.Ints(bs)
	mid := len(rs) / 2
	return color.RGBA{
		R: uint8(rs[mid]),
		G: uint8(gs[mid]),
		B: uint8(bs[mid]),
		A: 255,
	}
}

func fillRGBA(dst *image.RGBA, col color.RGBA) {
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return
	}
	row := make([]byte, w*4)
	for x := 0; x < w; x++ {
		i := x * 4
		row[i] = col.R
		row[i+1] = col.G
		row[i+2] = col.B
		row[i+3] = col.A
	}
	for y := 0; y < h; y++ {
		off := y * dst.Stride
		copy(dst.Pix[off:off+w*4], row)
	}
}

// JoinWordsWithBoxes reconstructs clean line text from WinRT OCR words without
// spurious spaces between consecutive CJK characters while preserving ASCII/tabular spacing.
func JoinWordsWithBoxes(words []Word) string {
	var clean []Word
	for _, w := range words {
		t := strings.TrimSpace(w.Text)
		if t == "" {
			continue
		}
		w.Text = t
		clean = append(clean, w)
	}
	if len(clean) == 0 {
		return ""
	}
	if len(clean) == 1 {
		return clean[0].Text
	}

	var sumH float32
	var cntH int
	for _, w := range clean {
		if w.Box.H > 0 {
			sumH += w.Box.H
			cntH++
		}
	}
	var avgH float32
	if cntH > 0 {
		avgH = sumH / float32(cntH)
	}

	var b strings.Builder
	b.WriteString(clean[0].Text)
	for i := 1; i < len(clean); i++ {
		prev := clean[i-1]
		cur := clean[i]
		prevLast, _ := utf8.DecodeLastRuneInString(prev.Text)
		curFirst, _ := utf8.DecodeRuneInString(cur.Text)

		hasBoxes := avgH > 0 && prev.Box.W > 0 && cur.Box.W > 0
		gap := cur.Box.X - (prev.Box.X + prev.Box.W)

		if needSpaceBetweenWords(prevLast, curFirst, hasBoxes, gap, avgH) {
			b.WriteByte(' ')
		}
		b.WriteString(cur.Text)
	}
	return b.String()
}

func needSpaceBetweenWords(prevLast, curFirst rune, hasBoxes bool, gap, avgH float32) bool {
	if hasBoxes && gap > 1.2*avgH {
		return true
	}
	if isCJKNoSpace(prevLast) && isCJKNoSpace(curFirst) {
		return false
	}
	if isClosingOrJoinPunct(curFirst) || isOpeningOrJoinPunct(prevLast) {
		return hasBoxes && gap > 0.6*avgH
	}
	if isCJKNoSpace(prevLast) || isCJKNoSpace(curFirst) {
		if isASCIIPunct(prevLast) || isASCIIPunct(curFirst) {
			return hasBoxes && gap > 0.5*avgH
		}
		if hasBoxes {
			return gap > 0.25*avgH
		}
		return false
	}
	return true
}

func isCJKNoSpace(r rune) bool {
	if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) {
		return true
	}
	// CJK symbols & punctuation (U+3000..U+303F), fullwidth forms (U+FF00..U+FFEF).
	return (r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFFEF)
}

func isOpeningOrJoinPunct(r rune) bool {
	switch r {
	case '(', '[', '{', '<', '/', '\\', '-', '_', '“', '‘', '（', '【', '《', '「', '『':
		return true
	}
	return false
}

func isClosingOrJoinPunct(r rune) bool {
	switch r {
	case ',', '.', ';', ':', '!', '?', ')', ']', '}', '>', '/', '%', '、', '。', '，', '；', '：', '！', '？', '）', '】', '》', '」', '』', '”', '’', '…':
		return true
	}
	return false
}

func isASCIIPunct(r rune) bool {
	return r < 0x80 && unicode.IsPunct(r)
}

// SortLinesReadingOrder orders recognized lines top-to-bottom, left-to-right
// within rows sharing vertical overlap.
func SortLinesReadingOrder(lines []Line) []Line {
	clean := make([]Line, 0, len(lines))
	hasBoxes := false
	for _, ln := range lines {
		ln.Text = strings.TrimSpace(ln.Text)
		if ln.Text == "" {
			continue
		}
		if ln.Box.W > 0 && ln.Box.H > 0 {
			hasBoxes = true
		}
		clean = append(clean, ln)
	}
	if !hasBoxes || len(clean) <= 1 {
		return clean
	}

	sort.SliceStable(clean, func(i, j int) bool {
		ci := clean[i].Box.Y + clean[i].Box.H/2
		cj := clean[j].Box.Y + clean[j].Box.H/2
		if ci != cj {
			return ci < cj
		}
		return clean[i].Box.X < clean[j].Box.X
	})

	var rows [][]Line
	var rowMinY, rowMaxY float32
	for _, ln := range clean {
		ly0 := ln.Box.Y
		ly1 := ln.Box.Y + maxf(ln.Box.H, 1)
		if len(rows) == 0 {
			rows = append(rows, []Line{ln})
			rowMinY, rowMaxY = ly0, ly1
			continue
		}
		overlap := minf(rowMaxY, ly1) - maxf(rowMinY, ly0)
		minH := minf(rowMaxY-rowMinY, ly1-ly0)
		if minH > 0 && overlap > 0.5*minH {
			last := len(rows) - 1
			rows[last] = append(rows[last], ln)
			if ly0 < rowMinY {
				rowMinY = ly0
			}
			if ly1 > rowMaxY {
				rowMaxY = ly1
			}
		} else {
			rows = append(rows, []Line{ln})
			rowMinY, rowMaxY = ly0, ly1
		}
	}

	out := make([]Line, 0, len(clean))
	for _, row := range rows {
		sort.SliceStable(row, func(i, j int) bool {
			return row[i].Box.X < row[j].Box.X
		})
		out = append(out, row...)
	}
	return out
}

// FormatLines turns OCR lines into display/copy text, optionally merging soft line wraps.
func FormatLines(lines []Line, mergeLines bool) string {
	ordered := SortLinesReadingOrder(lines)
	if len(ordered) == 0 {
		return ""
	}
	if !mergeLines {
		var b strings.Builder
		for i, ln := range ordered {
			if i > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(ln.Text)
		}
		return b.String()
	}

	var b strings.Builder
	b.WriteString(ordered[0].Text)
	for i := 1; i < len(ordered); i++ {
		prev := ordered[i-1]
		cur := ordered[i]
		b.WriteString(mergeSeparator(prev, cur))
		b.WriteString(cur.Text)
	}
	return b.String()
}

func mergeSeparator(prev, cur Line) string {
	if startsWithListMarker(cur.Text) {
		return "\n"
	}
	if prev.Box.H > 0 && cur.Box.H > 0 {
		gap := cur.Box.Y - (prev.Box.Y + prev.Box.H)
		if gap > 1.45*prev.Box.H {
			return "\n\n"
		}
	}
	if endsParagraphPunct(prev.Text) {
		return "\n"
	}
	prevLast, _ := utf8.DecodeLastRuneInString(prev.Text)
	curFirst, _ := utf8.DecodeRuneInString(cur.Text)
	if isCJKNoSpace(prevLast) && isCJKNoSpace(curFirst) {
		return ""
	}
	return " "
}

func endsParagraphPunct(s string) bool {
	r, _ := utf8.DecodeLastRuneInString(strings.TrimSpace(s))
	switch r {
	case '.', '!', '?', ':', '。', '！', '？', '：', '；':
		return true
	}
	return false
}

func startsWithListMarker(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	if strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") || strings.HasPrefix(t, "• ") || strings.HasPrefix(t, "· ") {
		return true
	}
	// Ordered list markers like "1. foo" or "1) foo".
	i := 0
	for i < len(t) && t[i] >= '0' && t[i] <= '9' {
		i++
	}
	if i > 0 && i < len(t) && (t[i] == '.' || t[i] == ')') {
		return i+1 < len(t) && t[i+1] == ' '
	}
	return false
}

func minf(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}

func maxf(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}
