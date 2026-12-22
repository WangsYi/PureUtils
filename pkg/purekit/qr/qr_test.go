package qr

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"testing"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	cases := []struct {
		name  string
		text  string
		isURL bool
	}{
		{name: "ascii", text: "PureUtils QR round-trip 12345", isURL: false},
		{name: "utf8_zh", text: "PureUtils 截图二维码识别测试 · 剪贴板生成", isURL: false},
		{name: "https_url", text: "https://github.com/WangsYi/PureUtils/releases", isURL: true},
		{name: "http_url", text: "http://127.0.0.1:8080/health?ok=1", isURL: true},
		{name: "non_url_text", text: "Visit https://example.com later", isURL: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rgba, pngBytes, err := Encode(tc.text, 320)
			if err != nil {
				t.Fatalf("Encode(%q) error = %v", tc.text, err)
			}
			if rgba == nil || rgba.Bounds().Empty() {
				t.Fatalf("Encode(%q) returned empty image", tc.text)
			}
			decodedPNG, err := png.Decode(bytes.NewReader(pngBytes))
			if err != nil {
				t.Fatalf("invalid PNG bytes: %v", err)
			}
			results, err := Decode(decodedPNG)
			if err != nil {
				t.Fatalf("Decode error = %v", err)
			}
			if len(results) != 1 {
				t.Fatalf("Decode got %d results, want 1: %+v", len(results), results)
			}
			if results[0].Text != tc.text {
				t.Fatalf("Decode text = %q, want %q", results[0].Text, tc.text)
			}
			if results[0].IsURL != tc.isURL {
				t.Fatalf("Decode IsURL = %v, want %v", results[0].IsURL, tc.isURL)
			}
		})
	}
}

func TestDecodeInvertedAndTightlyCropped(t *testing.T) {
	src, _, err := Encode("https://pureutils.dev/dark-qr", 240)
	if err != nil {
		t.Fatal(err)
	}
	inv := image.NewRGBA(src.Bounds())
	for y := 0; y < src.Bounds().Dy(); y++ {
		for x := 0; x < src.Bounds().Dx(); x++ {
			c := src.RGBAAt(x, y)
			inv.SetRGBA(x, y, color.RGBA{R: 255 - c.R, G: 255 - c.G, B: 255 - c.B, A: 255})
		}
	}
	res, err := Decode(inv)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Text != "https://pureutils.dev/dark-qr" {
		t.Fatalf("inverted decode failed: %+v", res)
	}

	// Crop tightly to the dark modules (stripping quiet zone).
	minX, minY, maxX, maxY := src.Bounds().Dx(), src.Bounds().Dy(), 0, 0
	for y := 0; y < src.Bounds().Dy(); y++ {
		for x := 0; x < src.Bounds().Dx(); x++ {
			if src.RGBAAt(x, y).R < 128 {
				if x < minX {
					minX = x
				}
				if y < minY {
					minY = y
				}
				if x > maxX {
					maxX = x
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	tight := src.SubImage(image.Rect(minX, minY, maxX+1, maxY+1))
	res, err = Decode(tight)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Text != "https://pureutils.dev/dark-qr" {
		t.Fatalf("tightly cropped decode failed: %+v", res)
	}
}

func TestDecodeMultipleCodes(t *testing.T) {
	q1, _, err := Encode("first-code", 240)
	if err != nil {
		t.Fatal(err)
	}
	q2, _, err := Encode("https://example.com/second", 240)
	if err != nil {
		t.Fatal(err)
	}
	canvas := image.NewRGBA(image.Rect(0, 0, 560, 280))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	draw.Draw(canvas, image.Rect(20, 20, 260, 260), q1, image.Point{}, draw.Src)
	draw.Draw(canvas, image.Rect(300, 20, 540, 260), q2, image.Point{}, draw.Src)

	res, err := Decode(canvas)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 {
		t.Fatalf("expected 2 QR codes, got %d: %+v", len(res), res)
	}
	found := map[string]bool{}
	for _, r := range res {
		found[r.Text] = true
	}
	if !found["first-code"] || !found["https://example.com/second"] {
		t.Fatalf("unexpected decoded payloads: %+v", res)
	}
}

func TestDecodeBlankImage(t *testing.T) {
	blank := image.NewRGBA(image.Rect(0, 0, 200, 200))
	draw.Draw(blank, blank.Bounds(), &image.Uniform{C: color.RGBA{R: 240, G: 240, B: 240, A: 255}}, image.Point{}, draw.Src)
	res, err := Decode(blank)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 0 {
		t.Fatalf("expected 0 results for blank image, got %+v", res)
	}
}

func TestEncodeSizeLimits(t *testing.T) {
	if _, _, err := Encode("", 256); !errors.Is(err, ErrEmptyContent) {
		t.Fatalf("empty err = %v, want ErrEmptyContent", err)
	}
	if _, _, err := Encode("   \n\t ", 256); !errors.Is(err, ErrEmptyContent) {
		t.Fatalf("whitespace err = %v, want ErrEmptyContent", err)
	}

	exact := strings.Repeat("a", MaxEncodeBytes)
	if img, pngBytes, err := Encode(exact, 512); err != nil || img == nil || len(pngBytes) == 0 {
		t.Fatalf("exact limit (%d bytes) failed: err=%v len=%d", MaxEncodeBytes, err, len(pngBytes))
	}

	over := strings.Repeat("b", MaxEncodeBytes+1)
	_, _, err := Encode(over, 512)
	if !errors.Is(err, ErrContentTooLarge) {
		t.Fatalf("over-limit err = %v, want ErrContentTooLarge", err)
	}
	var szErr *SizeError
	if !errors.As(err, &szErr) || szErr.Size != MaxEncodeBytes+1 || szErr.Max != MaxEncodeBytes {
		t.Fatalf("unexpected SizeError: %#v", err)
	}
}

func TestIsHTTPURL(t *testing.T) {
	for _, s := range []string{"https://example.com", "http://localhost:3000/a?b=c", "  https://pureutils.dev  "} {
		if !IsHTTPURL(s) {
			t.Errorf("IsHTTPURL(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"", "javascript:alert(1)", "file:///C:/a.txt", "ftp://example.com", "https://", "hello https://example.com"} {
		if IsHTTPURL(s) {
			t.Errorf("IsHTTPURL(%q) = true, want false", s)
		}
	}
}
