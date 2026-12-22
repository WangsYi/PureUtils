package qr

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"net/url"
	"strings"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/multi/qrcode"
	singleqr "github.com/makiuchi-d/gozxing/qrcode"
	goqrcode "github.com/skip2/go-qrcode"
)

// MaxEncodeBytes caps UTF-8 payload size for generated QR codes so outputs stay
// comfortably within QR Version 40 Medium ECC capacity (2331 bytes) and remain
// reliably scannable on phone cameras.
const MaxEncodeBytes = 2048

// DefaultImageSize is the default square pixel size for encoded QR PNGs/images.
const DefaultImageSize = 512

var (
	// ErrEmptyContent is returned when attempting to encode empty or whitespace-only text.
	ErrEmptyContent = errors.New("qr: empty content")
	// ErrContentTooLarge is returned when content exceeds MaxEncodeBytes.
	ErrContentTooLarge = errors.New("qr: content exceeds maximum QR size")
)

// SizeError describes an oversized QR encode request in UTF-8 bytes.
type SizeError struct {
	Size int
	Max  int
}

func (e *SizeError) Error() string {
	return fmt.Sprintf("qr: content size %d bytes exceeds limit of %d bytes", e.Size, e.Max)
}

func (e *SizeError) Unwrap() error { return ErrContentTooLarge }

// Result represents a single decoded QR code payload and its source bounding box.
type Result struct {
	Text  string
	IsURL bool
	Box   image.Rectangle
}

// IsHTTPURL reports whether s is a well-formed http:// or https:// URL with a host.
func IsHTTPURL(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return scheme == "http" || scheme == "https"
}

// Encode encodes content into a high-contrast QR code RGBA image and PNG byte slice.
// It rejects empty/whitespace-only strings with ErrEmptyContent and payloads longer
// than MaxEncodeBytes with *SizeError (wrapping ErrContentTooLarge).
func Encode(content string, size int) (*image.RGBA, []byte, error) {
	if strings.TrimSpace(content) == "" {
		return nil, nil, ErrEmptyContent
	}
	if len(content) > MaxEncodeBytes {
		return nil, nil, &SizeError{Size: len(content), Max: MaxEncodeBytes}
	}
	if size <= 0 {
		size = DefaultImageSize
	}
	q, err := goqrcode.New(content, goqrcode.Medium)
	if err != nil {
		return nil, nil, err
	}
	q.DisableBorder = false
	pngBytes, err := q.PNG(size)
	if err != nil {
		return nil, nil, err
	}
	src := q.Image(size)
	rgba := toRGBA(src)
	return rgba, pngBytes, nil
}

// Decode extracts one or more QR codes from img. It tries multiple binarizers,
// inverted luminance (dark-mode QR codes), and a quiet-zone padded fallback for
// tightly cropped screenshots.
func Decode(img image.Image) ([]Result, error) {
	if img == nil {
		return nil, nil
	}
	b := img.Bounds()
	if b.Empty() {
		return nil, nil
	}

	if res := decodeImagePass(img, 0, 1); len(res) > 0 {
		return res, nil
	}

	// Tightly cropped screenshots frequently clip the white quiet zone or capture
	// a small QR code on a high-DPI canvas. Retry with a white border (and 2x
	// nearest-neighbor upscale when small).
	scale := 1
	if b.Dx() < 180 || b.Dy() < 180 {
		scale = 2
	}
	const quietPad = 24
	padded := padAndScaleWhite(img, quietPad, scale)
	if res := decodeImagePass(padded, quietPad, scale); len(res) > 0 {
		return clampResults(res, image.Rect(0, 0, b.Dx(), b.Dy())), nil
	}
	return nil, nil
}

func decodeImagePass(img image.Image, pad, scale int) []Result {
	src := gozxing.NewLuminanceSourceFromImage(img)
	inv := gozxing.NewInvertedLuminanceSource(src)
	bitmaps := []*gozxing.BinaryBitmap{}
	for _, ls := range []gozxing.LuminanceSource{src, inv} {
		if bmp, err := gozxing.NewBinaryBitmap(gozxing.NewHybridBinarizer(ls)); err == nil {
			bitmaps = append(bitmaps, bmp)
		}
		if bmp, err := gozxing.NewBinaryBitmap(gozxing.NewGlobalHistgramBinarizer(ls)); err == nil {
			bitmaps = append(bitmaps, bmp)
		}
	}

	hints := map[gozxing.DecodeHintType]interface{}{
		gozxing.DecodeHintType_TRY_HARDER:    true,
		gozxing.DecodeHintType_CHARACTER_SET: "UTF-8",
	}
	multiReader := qrcode.NewQRCodeMultiReader()
	singleReader := singleqr.NewQRCodeReader()

	for _, bmp := range bitmaps {
		if raw, err := multiReader.DecodeMultiple(bmp, hints); err == nil && len(raw) > 0 {
			if out := convertResults(raw, pad, scale); len(out) > 0 {
				return out
			}
		}
		if raw, err := singleReader.Decode(bmp, hints); err == nil && raw != nil {
			if out := convertResults([]*gozxing.Result{raw}, pad, scale); len(out) > 0 {
				return out
			}
		}
	}
	return nil
}

func convertResults(raw []*gozxing.Result, pad, scale int) []Result {
	if scale <= 0 {
		scale = 1
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]Result, 0, len(raw))
	for _, r := range raw {
		if r == nil {
			continue
		}
		text := r.GetText()
		if text == "" {
			continue
		}
		if _, dup := seen[text]; dup {
			continue
		}
		seen[text] = struct{}{}
		out = append(out, Result{
			Text:  text,
			IsURL: IsHTTPURL(text),
			Box:   resultBounds(r.GetResultPoints(), pad, scale),
		})
	}
	return out
}

func resultBounds(pts []gozxing.ResultPoint, pad, scale int) image.Rectangle {
	if len(pts) == 0 {
		return image.Rectangle{}
	}
	minX, minY := pts[0].GetX(), pts[0].GetY()
	maxX, maxY := minX, minY
	for _, pt := range pts[1:] {
		if pt == nil {
			continue
		}
		x, y := pt.GetX(), pt.GetY()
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
	x0 := int((minX - float64(pad)) / float64(scale))
	y0 := int((minY - float64(pad)) / float64(scale))
	x1 := int((maxX - float64(pad)) / float64(scale))
	y1 := int((maxY - float64(pad)) / float64(scale))
	if x1 <= x0 {
		x1 = x0 + 1
	}
	if y1 <= y0 {
		y1 = y0 + 1
	}
	return image.Rect(x0, y0, x1, y1)
}

func clampResults(res []Result, bounds image.Rectangle) []Result {
	for i := range res {
		if !res[i].Box.Empty() {
			res[i].Box = res[i].Box.Intersect(bounds)
		}
	}
	return res
}

func padAndScaleWhite(src image.Image, pad, scale int) *image.RGBA {
	if scale <= 0 {
		scale = 1
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	outW := w*scale + pad*2
	outH := h*scale + pad*2
	dst := image.NewRGBA(image.Rect(0, 0, outW, outH))
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	if scale == 1 {
		draw.Draw(dst, image.Rect(pad, pad, pad+w, pad+h), src, b.Min, draw.Src)
		return dst
	}
	rgba := toRGBA(src)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := rgba.RGBAAt(x, y)
			for dy := 0; dy < scale; dy++ {
				rowOff := (pad+y*scale+dy)*dst.Stride + (pad+x*scale)*4
				for dx := 0; dx < scale; dx++ {
					off := rowOff + dx*4
					dst.Pix[off] = c.R
					dst.Pix[off+1] = c.G
					dst.Pix[off+2] = c.B
					dst.Pix[off+3] = c.A
				}
			}
		}
	}
	return dst
}

func toRGBA(src image.Image) *image.RGBA {
	if src == nil {
		return nil
	}
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}
