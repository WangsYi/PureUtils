package ocr

import (
	"image"
	"image/color"
	"strings"
	"testing"
)

func TestJoinWordsWithBoxes(t *testing.T) {
	tests := []struct {
		name  string
		words []Word
		want  string
	}{
		{
			name: "cjk removes intra-word spaces",
			words: []Word{
				{Text: "截", Box: Box{X: 10, Y: 10, W: 16, H: 18}},
				{Text: "图", Box: Box{X: 28, Y: 10, W: 16, H: 18}},
				{Text: "识", Box: Box{X: 46, Y: 10, W: 16, H: 18}},
				{Text: "别", Box: Box{X: 64, Y: 10, W: 16, H: 18}},
			},
			want: "截图识别",
		},
		{
			name: "cjk preserves wide column gap",
			words: []Word{
				{Text: "名称", Box: Box{X: 10, Y: 10, W: 32, H: 16}},
				{Text: "大小", Box: Box{X: 90, Y: 10, W: 32, H: 16}},
			},
			want: "名称 大小",
		},
		{
			name: "english words keep single space",
			words: []Word{
				{Text: "PureUtils", Box: Box{X: 10, Y: 10, W: 70, H: 18}},
				{Text: "OCR", Box: Box{X: 86, Y: 10, W: 32, H: 18}},
				{Text: "Engine", Box: Box{X: 124, Y: 10, W: 54, H: 18}},
			},
			want: "PureUtils OCR Engine",
		},
		{
			name: "mixed cjk and latin tight vs spaced",
			words: []Word{
				{Text: "使", Box: Box{X: 10, Y: 10, W: 16, H: 16}},
				{Text: "用", Box: Box{X: 26, Y: 10, W: 16, H: 16}},
				{Text: "WinRT", Box: Box{X: 50, Y: 10, W: 44, H: 16}}, // gap=8 > 0.25*16
				{Text: "识", Box: Box{X: 102, Y: 10, W: 16, H: 16}}, // gap=8 > 0.25*16
				{Text: "别", Box: Box{X: 118, Y: 10, W: 16, H: 16}},
			},
			want: "使用 WinRT 识别",
		},
		{
			name: "cjk with trailing punctuation",
			words: []Word{
				{Text: "完", Box: Box{X: 10, Y: 10, W: 16, H: 16}},
				{Text: "成", Box: Box{X: 26, Y: 10, W: 16, H: 16}},
				{Text: "！", Box: Box{X: 43, Y: 10, W: 10, H: 16}},
			},
			want: "完成！",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := JoinWordsWithBoxes(tc.words); got != tc.want {
				t.Fatalf("JoinWordsWithBoxes() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFormatLinesPreserveAndMerge(t *testing.T) {
	lines := []Line{
		{Text: "这是第一行较长", Box: Box{X: 20, Y: 10, W: 200, H: 20}},
		{Text: "的被折断中文。", Box: Box{X: 20, Y: 36, W: 180, H: 20}}, // small vertical gap (6px), soft wrap
		{Text: "第二段第一句", Box: Box{X: 20, Y: 100, W: 180, H: 20}}, // large gap (44px > 1.45*20)
		{Text: "- bullet item", Box: Box{X: 20, Y: 126, W: 140, H: 20}},
	}
	preserved := FormatLines(lines, false)
	wantPreserved := "这是第一行较长\n的被折断中文。\n第二段第一句\n- bullet item"
	if preserved != wantPreserved {
		t.Fatalf("FormatLines(false) = %q, want %q", preserved, wantPreserved)
	}

	merged := FormatLines(lines, true)
	wantMerged := "这是第一行较长的被折断中文。\n\n第二段第一句\n- bullet item"
	if merged != wantMerged {
		t.Fatalf("FormatLines(true) = %q, want %q", merged, wantMerged)
	}

	// Out-of-order columns on the same visual row should sort left-to-right.
	rowSort := []Line{
		{Text: "Right", Box: Box{X: 200, Y: 12, W: 60, H: 20}},
		{Text: "Left", Box: Box{X: 20, Y: 10, W: 60, H: 20}},
	}
	if got := FormatLines(rowSort, false); got != "Left\nRight" {
		t.Fatalf("SortLinesReadingOrder got %q", got)
	}
}

func TestPrepareForWinRTUpscaleCapAndUnmap(t *testing.T) {
	// Small image: dark border should trigger 2x upscale + 12px dark padding.
	small := image.NewRGBA(image.Rect(0, 0, 100, 40))
	dark := color.RGBA{R: 20, G: 24, B: 30, A: 255}
	fillRGBA(small, dark)

	out, scale, pad := PrepareForWinRT(small, 2600)
	if scale != 2 || pad != 12 {
		t.Fatalf("small PrepareForWinRT scale=%v pad=%d, want scale=2 pad=12", scale, pad)
	}
	if out.Bounds().Dx() != 100*2+24 || out.Bounds().Dy() != 40*2+24 {
		t.Fatalf("small output bounds = %v", out.Bounds())
	}
	if c := out.RGBAAt(2, 2); c != dark {
		t.Fatalf("pad color = %+v, want %+v", c, dark)
	}
	ub := UnmapBox(Box{X: 32, Y: 22, W: 40, H: 20}, scale, pad, 100, 40)
	if ub.X != 10 || ub.Y != 5 || ub.W != 20 || ub.H != 10 {
		t.Fatalf("UnmapBox = %+v, want {10 5 20 10}", ub)
	}

	// Oversized image: should downscale within maxDim.
	large := image.NewRGBA(image.Rect(0, 0, 4000, 2000))
	fillRGBA(large, color.RGBA{R: 250, G: 250, B: 250, A: 255})
	outLarge, scaleLarge, padLarge := PrepareForWinRT(large, 1024)
	if outLarge.Bounds().Dx() > 1024 || outLarge.Bounds().Dy() > 1024 {
		t.Fatalf("oversized image exceeded maxDim 1024: %v", outLarge.Bounds())
	}
	if scaleLarge >= 1 || padLarge != 12 {
		t.Fatalf("unexpected scaleLarge=%v padLarge=%d", scaleLarge, padLarge)
	}
	if !strings.Contains(ErrEmptyImage.Error(), "empty") {
		t.Fatal("unexpected ErrEmptyImage")
	}
}
