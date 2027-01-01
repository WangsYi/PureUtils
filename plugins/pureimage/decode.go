package pureimage

import (
	"bytes"
	"fmt"
	"image"
	stddraw "image/draw"
	"image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/kettek/apng"
	_ "golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"pureutils/pkg/purekit/platform"
)

const (
	previewDim            = 2048
	reducedPreviewDim     = 1280
	maxPanoramaPreviewDim = 8192
	animationDim          = 1000
)

func viewerPreviewDim() int {
	if platform.IsSoftwareOrVirtualGPU() {
		return reducedPreviewDim
	}
	return previewDim
}

// panoramaMaxDim preserves normal preview sizing for standard aspect ratios
// (<= 2.5:1) while expanding the long-edge budget for ultra-wide/tall panoramas
// (e.g. 20:1 scrolls like Qingming Festival) within a baseMaxDim*baseMaxDim
// pixel budget and <= maxPanoramaPreviewDim so initial previews stay crisp.
func panoramaMaxDim(srcW, srcH, baseMaxDim int) int {
	if baseMaxDim <= 0 || srcW <= 0 || srcH <= 0 {
		return baseMaxDim
	}
	longSide := max(srcW, srcH)
	shortSide := min(srcW, srcH)
	if longSide <= baseMaxDim || shortSide <= 0 {
		return baseMaxDim
	}
	ar := float64(longSide) / float64(shortSide)
	if ar <= 2.5 {
		return baseMaxDim
	}
	budget := float64(baseMaxDim) * float64(baseMaxDim)
	target := int(math.Round(math.Sqrt(budget * ar)))
	capDim := min(maxPanoramaPreviewDim, gpuMaxTextureDim)
	if target > capDim {
		target = capDim
	}
	if target > longSide {
		target = longSide
	}
	if target < baseMaxDim {
		return baseMaxDim
	}
	return target
}

func scaleImageParallel(src image.Image, nw, nh int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	b := src.Bounds()
	workers := min(runtime.GOMAXPROCS(0), 8)
	if workers <= 1 || nh < workers*4 || nw*nh < 512*512 {
		xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, b, stddraw.Src, nil)
		return dst
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		y0 := (i * nh) / workers
		y1 := ((i + 1) * nh) / workers
		if y1 <= y0 {
			continue
		}
		wg.Add(1)
		go func(dy0, dy1 int) {
			defer wg.Done()
			sy0 := b.Min.Y + (dy0*b.Dy())/nh
			sy1 := b.Min.Y + (dy1*b.Dy()+nh-1)/nh
			if sy1 <= sy0 {
				sy1 = min(b.Max.Y, sy0+1)
			}
			if sy1 > b.Max.Y {
				sy1 = b.Max.Y
			}
			subDst := image.Rect(0, dy0, nw, dy1)
			subSrc := image.Rect(b.Min.X, sy0, b.Max.X, sy1)
			xdraw.ApproxBiLinear.Scale(dst, subDst, src, subSrc, stddraw.Src, nil)
		}(y0, y1)
	}
	wg.Wait()
	return dst
}

// clampForSingleTexture ensures any single *ui.Bitmap stays within D3D11's
// 16384x16384 texture limit so CreateTexture2D never fails silently.
func clampForSingleTexture(img image.Image) image.Image {
	if img == nil {
		return nil
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= gpuMaxTextureDim && h <= gpuMaxTextureDim {
		return img
	}
	nw, nh := FitWithin(w, h, gpuMaxTextureDim)
	return scaleImageParallel(img, nw, nh)
}

type animationError struct{ s string }

func (e *animationError) Error() string { return e.s }

var errUnsupportedAnimation = &animationError{"unsupported animation"}

// DecodePreview decodes path scaled to fit maxDim (or full size if maxDim <= 0)
// and returns both the MyGo bitmap and raw transformed RGBA/image alongside metadata.
func DecodePreview(path string, maxDim, rotate int, flip bool) (*ui.Bitmap, image.Image, int, int, ExifData, bool, error) {
	return decodePreviewEx(path, maxDim, rotate, flip, false)
}

func decodePreviewEx(path string, maxDim, rotate int, flipH, flipV bool) (*ui.Bitmap, image.Image, int, int, ExifData, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, 0, 0, ExifData{}, false, err
	}
	img, ex, srcW, srcH, err := DecodeSource(data, path, maxDim)
	if err != nil {
		return nil, nil, 0, 0, ex, false, err
	}
	img = TransformImageEx(img, ex.Orientation, rotate, flipH, flipV)
	sw, sh := TransformedDims(srcW, srcH, ex.Orientation, rotate)
	if sw <= 0 || sh <= 0 {
		return nil, nil, 0, 0, ex, false, fmt.Errorf("empty image")
	}
	bmpImg := clampForSingleTexture(img)
	rgba, alpha := prepareBitmapRGBA(bmpImg, IsJPEGExt(filepath.Ext(path)))
	return ui.NewBitmap(rgba), img, sw, sh, ex, alpha, nil
}

// DecodeFull decodes path at full native resolution and transforms it.
// If the native image exceeds D3D11's single-texture limit (16384px), the
// returned bitmap is safely clamped while raw/sw/sh preserve full resolution.
func DecodeFull(path string, rotate int, flip bool) (*ui.Bitmap, image.Image, int, int, ExifData, bool, error) {
	return decodeFullEx(path, rotate, flip, false)
}

func decodeFullEx(path string, rotate int, flipH, flipV bool) (*ui.Bitmap, image.Image, int, int, ExifData, bool, error) {
	bmp, _, raw, sw, sh, ex, alpha, err := decodeFullForViewer(path, rotate, flipH, flipV, false)
	return bmp, raw, sw, sh, ex, alpha, err
}

var codecsSupportsJPEGRegionFn = CodecsSupportsJPEGRegion

// decodeFullForViewer decodes path at native 1:1 resolution. When allowTiles is
// true and the image exceeds gpuMaxTextureDim on either axis, it returns a lazy
// tiledImage (tiles != nil, bmp == nil) instead of uploading an oversized texture.
// For untransformed oversized JPEGs when native ROI decoding is available, it
// peeks header dimensions and returns an on-demand JPEG-ROI tiledImage directly
// without decoding the full image into RAM.
func decodeFullForViewer(path string, rotate int, flipH, flipV, allowTiles bool) (*ui.Bitmap, *tiledImage, image.Image, int, int, ExifData, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, nil, 0, 0, ExifData{}, false, err
	}
	return decodeFullBytesForViewer(data, path, rotate, flipH, flipV, allowTiles)
}

// isProgressiveJPEG walks top-level JPEG segments after SOI (0xFF 0xD8),
// skipping APPn/metadata segments (including embedded EXIF thumbnails), and
// reports whether the main image frame uses a progressive SOF marker.
func isProgressiveJPEG(data []byte) bool {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return false
	}
	i := 2
	for i < len(data) {
		if data[i] != 0xFF {
			return false
		}
		for i < len(data) && data[i] == 0xFF {
			i++
		}
		if i >= len(data) {
			return false
		}
		marker := data[i]
		i++
		switch marker {
		case 0x00, 0x01, 0xD0, 0xD1, 0xD2, 0xD3, 0xD4, 0xD5, 0xD6, 0xD7:
			// Byte-stuffing, TEM, or standalone restart markers have no length.
			continue
		case 0xD9, 0xDA:
			// EOI or SOS before any SOF marker.
			return false
		case 0xC2, 0xC6, 0xCA, 0xCE:
			// Progressive DCT SOF markers (Huffman/Arithmetic, differential or not).
			return true
		case 0xC0, 0xC1, 0xC3, 0xC5, 0xC7, 0xC9, 0xCB, 0xCD, 0xCF:
			// Baseline / sequential / lossless SOF markers.
			return false
		}
		if i+2 > len(data) {
			return false
		}
		segLen := int(data[i])<<8 | int(data[i+1])
		if segLen < 2 || i+segLen > len(data) {
			return false
		}
		i += segLen
	}
	return false
}

func decodeFullBytesForViewer(data []byte, path string, rotate int, flipH, flipV, allowTiles bool) (*ui.Bitmap, *tiledImage, image.Image, int, int, ExifData, bool, error) {
	isJPEG := IsJPEGExt(filepath.Ext(path))
	if isJPEG && allowTiles && rotate == 0 && !flipH && !flipV && codecsSupportsJPEGRegionFn() && !isProgressiveJPEG(data) {
		ex := ParseExif(data)
		if ex.Orientation == 1 {
			if cfg, fmtName, cerr := image.DecodeConfig(bytes.NewReader(data)); cerr == nil &&
				fmtName == "jpeg" && cfg.Width > 0 && cfg.Height > 0 &&
				(cfg.Width > gpuMaxTextureDim || cfg.Height > gpuMaxTextureDim) {
				if ti := newJPEGRegionTiledImage(data, cfg.Width, cfg.Height, viewerTileSize, nil); ti != nil {
					return nil, ti, nil, cfg.Width, cfg.Height, ex, false, nil
				}
			}
		}
	}
	img, ex, _, _, err := DecodeSource(data, path, 0)
	if err != nil {
		return nil, nil, nil, 0, 0, ex, false, err
	}
	img = TransformImageEx(img, ex.Orientation, rotate, flipH, flipV)
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return nil, nil, nil, 0, 0, ex, false, fmt.Errorf("empty image")
	}
	if allowTiles && (sw > gpuMaxTextureDim || sh > gpuMaxTextureDim) {
		alpha := false
		if !isJPEG {
			alpha = ImageHasAlpha(img)
		}
		return nil, newTiledImage(img, viewerTileSize, isJPEG), img, sw, sh, ex, alpha, nil
	}
	bmpImg := clampForSingleTexture(img)
	rgba, alpha := prepareBitmapRGBA(bmpImg, isJPEG)
	return ui.NewBitmap(rgba), nil, img, sw, sh, ex, alpha, nil
}

// prepareBitmapRGBA converts img to a tight-stride premultiplied *image.RGBA
// (matching scene.NewImage's zero-copy fast path) while detecting translucent
// pixels in the same single pass.
func prepareBitmapRGBA(img image.Image, skipAlpha bool) (*image.RGBA, bool) {
	if img == nil {
		return nil, false
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return image.NewRGBA(image.Rect(0, 0, max(1, w), max(1, h))), false
	}
	switch im := img.(type) {
	case *image.RGBA:
		alpha := false
		if !skipAlpha {
			alpha = ImageHasAlpha(im)
		}
		if im.Stride == 4*w && im.Rect.Min == (image.Point{}) {
			return im, alpha
		}
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			so := (b.Min.Y+y-im.Rect.Min.Y)*im.Stride + (b.Min.X-im.Rect.Min.X)*4
			copy(dst.Pix[y*dst.Stride:(y+1)*dst.Stride], im.Pix[so:so+w*4])
		}
		return dst, alpha
	case *image.NRGBA:
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		alpha := false
		for y := 0; y < h; y++ {
			sRow := im.Pix[(b.Min.Y+y-im.Rect.Min.Y)*im.Stride+(b.Min.X-im.Rect.Min.X)*4:]
			dRow := dst.Pix[y*dst.Stride:]
			for x := 0; x < w*4; x += 4 {
				a := sRow[x+3]
				if a == 255 {
					dRow[x+0] = sRow[x+0]
					dRow[x+1] = sRow[x+1]
					dRow[x+2] = sRow[x+2]
					dRow[x+3] = 255
					continue
				}
				if !skipAlpha {
					alpha = true
				}
				if a == 0 {
					continue
				}
				fa := uint32(a)
				dRow[x+0] = uint8((uint32(sRow[x+0])*fa + 127) / 255)
				dRow[x+1] = uint8((uint32(sRow[x+1])*fa + 127) / 255)
				dRow[x+2] = uint8((uint32(sRow[x+2])*fa + 127) / 255)
				dRow[x+3] = a
			}
		}
		return dst, alpha
	default:
		alpha := false
		if !skipAlpha {
			alpha = ImageHasAlpha(img)
		}
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		workers := min(runtime.GOMAXPROCS(0), 8)
		if workers <= 1 || h < workers*4 || w*h < 1<<20 {
			stddraw.Draw(dst, dst.Bounds(), img, b.Min, stddraw.Src)
			return dst, alpha
		}
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			y0 := (i * h) / workers
			y1 := ((i + 1) * h) / workers
			if y1 <= y0 {
				continue
			}
			wg.Add(1)
			go func(dy0, dy1 int) {
				defer wg.Done()
				stddraw.Draw(dst, image.Rect(0, dy0, w, dy1), img, image.Pt(b.Min.X, b.Min.Y+dy0), stddraw.Src)
			}(y0, y1)
		}
		wg.Wait()
		return dst, alpha
	}
}

// DecodeSource decodes raw bytes from path (applying TurboJPEG native scaling when available).
func DecodeSource(data []byte, path string, maxDim int) (image.Image, ExifData, int, int, error) {
	ext := strings.ToLower(filepath.Ext(path))
	ex := ParseExif(data)
	var img image.Image
	var srcW, srcH int

	if IsJPEGExt(ext) && LoadTurboJPEG() == nil {
		turboMaxDim := maxDim
		if maxDim > 0 {
			if cfg, _, cerr := image.DecodeConfig(bytes.NewReader(data)); cerr == nil && cfg.Width > 0 && cfg.Height > 0 {
				turboMaxDim = panoramaMaxDim(cfg.Width, cfg.Height, maxDim)
			}
		}
		if timg, w, h, err := DecodeTurboJPEG(data, turboMaxDim); err == nil {
			img, srcW, srcH = timg, w, h
		}
	}
	if img == nil && ext == ".webp" && CodecsAvailable() {
		if cimg, cex, _, _, err := DecodeCodecImage(PicFmtWebP, data, 0); err == nil {
			img = cimg
			if ex.Orientation == 1 && cex.Orientation != 1 || ex.Make == "" && cex.Make != "" {
				ex = cex
			}
		}
	}
	if img == nil {
		if IsSpecialExt(ext) {
			simg, sex, err := DecodeSpecial(data, path)
			if err != nil {
				return nil, sex, 0, 0, err
			}
			img, ex = simg, sex
		} else {
			gimg, _, err := image.Decode(bytes.NewReader(data))
			if err != nil {
				return nil, ex, 0, 0, err
			}
			img = gimg
		}
		b := img.Bounds()
		srcW, srcH = b.Dx(), b.Dy()
		if srcW <= 0 || srcH <= 0 {
			return nil, ex, 0, 0, fmt.Errorf("empty image")
		}
		effMaxDim := panoramaMaxDim(srcW, srcH, maxDim)
		if effMaxDim > 0 && max(srcW, srcH) > effMaxDim {
			nw, nh := FitWithin(srcW, srcH, effMaxDim)
			img = scaleImageParallel(img, nw, nh)
		}
	} else {
		b := img.Bounds()
		if maxDim > 0 && ext == ".webp" {
			srcW, srcH = b.Dx(), b.Dy()
			effMaxDim := panoramaMaxDim(srcW, srcH, maxDim)
			if max(srcW, srcH) > effMaxDim {
				nw, nh := FitWithin(srcW, srcH, effMaxDim)
				dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
				xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, b, stddraw.Src, nil)
				img = dst
			}
		}
		if srcW <= 0 || srcH <= 0 {
			srcW, srcH = b.Dx(), b.Dy()
		}
	}
	return img, ex, srcW, srcH, nil
}

func codecFormatForExt(ext string) (uint32, bool) {
	switch strings.ToLower(ext) {
	case ".heic", ".heif", ".hif", ".cr3":
		return PicFmtHEIC, true
	case ".avif", ".avifs":
		return PicFmtAVIF, true
	case ".jxl":
		return PicFmtJXL, true
	case ".webp":
		return PicFmtWebP, true
	case ".jpg", ".jpeg", ".jpe", ".jfif":
		return PicFmtJPEG, true
	default:
		return 0, false
	}
}

// DecodeSpecial handles HEIC, AVIF, JXL, and camera RAW files.
func DecodeSpecial(data []byte, path string) (image.Image, ExifData, error) {
	ext := strings.ToLower(filepath.Ext(path))
	ex := ExifData{Orientation: 1}
	switch ext {
	case ".heic", ".heif", ".hif":
		img, hex, _, _, err := DecodeCodecImage(PicFmtHEIC, data, 0)
		if err != nil {
			if jpg := LargestEmbeddedJPEG(data); len(jpg) > 0 {
				if jimg, _, jerr := image.Decode(bytes.NewReader(jpg)); jerr == nil {
					return jimg, ParseExif(jpg), nil
				}
			}
			return nil, ex, err
		}
		return img, hex, nil
	case ".avif", ".avifs":
		img, aex, _, _, err := DecodeCodecImage(PicFmtAVIF, data, 0)
		if err != nil {
			return nil, ex, err
		}
		return img, aex, nil
	case ".jxl":
		img, jex, _, _, err := DecodeCodecImage(PicFmtJXL, data, 0)
		if err != nil {
			return nil, ex, err
		}
		return img, jex, nil
	}

	if img, err := decodeWICRaw(path); err == nil {
		jpg := LargestEmbeddedJPEG(data)
		rex := ExifData{Orientation: 1}
		if len(jpg) > 0 {
			rex = ParseExif(jpg)
		}
		if rex.Orientation >= 2 && rex.Orientation <= 8 {
			img = OrientImage(img, rex.Orientation)
		}
		rex.Orientation = 1
		return img, rex, nil
	}
	if ext == ".cr3" {
		if img, _, _, _, err := DecodeCodecImage(PicFmtHEIC, data, 0); err == nil {
			return img, ex, nil
		}
	}
	jpg := LargestEmbeddedJPEG(data)
	if len(jpg) == 0 {
		return nil, ex, fmt.Errorf("raw: no embedded JPEG preview")
	}
	img, _, err := image.Decode(bytes.NewReader(jpg))
	if err != nil {
		return nil, ex, fmt.Errorf("raw: embedded preview: %w", err)
	}
	return img, ParseExif(jpg), nil
}

// DecodeAnimation decodes multi-frame GIF, APNG, WebP, HEIC, AVIF, or JXL files.
func DecodeAnimation(path string, maxDim, rotate int, flip bool) ([]*ui.Bitmap, image.Image, []time.Duration, int, int, ExifData, bool, error) {
	return decodeAnimationEx(path, maxDim, rotate, flip, false)
}

func decodeAnimationEx(path string, maxDim, rotate int, flipH, flipV bool) ([]*ui.Bitmap, image.Image, []time.Duration, int, int, ExifData, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, nil, 0, 0, ExifData{}, false, err
	}
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".gif":
		return decodeGIFEx(data, maxDim, rotate, flipH, flipV)
	case ".png":
		return decodeAPNGEx(data, maxDim, rotate, flipH, flipV)
	case ".heic", ".heif", ".hif", ".avif", ".avifs", ".jxl", ".webp":
		if fmtID, ok := codecFormatForExt(ext); ok {
			imgs, delays, ex, err := DecodeCodecAnimation(fmtID, data)
			if err != nil {
				return nil, nil, nil, 0, 0, ExifData{Orientation: 1}, false, err
			}
			return imagesToAnimationEx(imgs, delays, maxDim, ex, rotate, flipH, flipV)
		}
	}
	return nil, nil, nil, 0, 0, ExifData{}, false, errUnsupportedAnimation
}

// ImagesToAnimation transforms and uploads animation frames as MyGo bitmaps.
func ImagesToAnimation(images []image.Image, delays []time.Duration, maxDim int, ex ExifData, rotate int, flip bool) ([]*ui.Bitmap, image.Image, []time.Duration, int, int, ExifData, bool, error) {
	return imagesToAnimationEx(images, delays, maxDim, ex, rotate, flip, false)
}

func imagesToAnimationEx(images []image.Image, delays []time.Duration, maxDim int, ex ExifData, rotate int, flipH, flipV bool) ([]*ui.Bitmap, image.Image, []time.Duration, int, int, ExifData, bool, error) {
	if len(images) == 0 {
		return nil, nil, nil, 0, 0, ex, false, errUnsupportedAnimation
	}
	frames := make([]*ui.Bitmap, 0, len(images))
	var firstImg image.Image
	for i, src := range images {
		img := TransformImageEx(src, ex.Orientation, rotate, flipH, flipV)
		b := img.Bounds()
		w, h := b.Dx(), b.Dy()
		if maxDim > 0 && max(w, h) > maxDim {
			nw, nh := FitWithin(w, h, maxDim)
			dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
			xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, b, stddraw.Src, nil)
			img = dst
		}
		if i == 0 {
			firstImg = img
		}
		frames = append(frames, ui.NewBitmap(img))
	}
	b := images[0].Bounds()
	sw, sh := TransformedDims(b.Dx(), b.Dy(), ex.Orientation, rotate)
	if len(delays) != len(frames) {
		delays = make([]time.Duration, len(frames))
	}
	alpha := ImageHasAlpha(images[0])
	return frames, firstImg, delays, sw, sh, ex, alpha, nil
}

// DecodeGIF decodes an animated or static GIF with frame disposal composition.
func DecodeGIF(data []byte, maxDim, rotate int, flip bool) ([]*ui.Bitmap, image.Image, []time.Duration, int, int, ExifData, bool, error) {
	return decodeGIFEx(data, maxDim, rotate, flip, false)
}

func decodeGIFEx(data []byte, maxDim, rotate int, flipH, flipV bool) ([]*ui.Bitmap, image.Image, []time.Duration, int, int, ExifData, bool, error) {
	g, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		return nil, nil, nil, 0, 0, ExifData{Orientation: 1}, false, err
	}
	w, h := g.Config.Width, g.Config.Height
	if w <= 0 || h <= 0 {
		return nil, nil, nil, 0, 0, ExifData{Orientation: 1}, false, errUnsupportedAnimation
	}
	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	var previous *image.RGBA
	var prevBounds image.Rectangle
	images := make([]image.Image, 0, len(g.Image))
	for i, src := range g.Image {
		if i > 0 {
			switch g.Disposal[i-1] {
			case gif.DisposalBackground:
				stddraw.Draw(canvas, prevBounds, image.Transparent, image.Point{}, stddraw.Src)
			case gif.DisposalPrevious:
				if previous != nil {
					copy(canvas.Pix, previous.Pix)
				}
			}
		}
		previous = cloneRGBA(canvas)
		stddraw.Draw(canvas, src.Bounds(), src, src.Bounds().Min, stddraw.Over)
		prevBounds = src.Bounds()
		images = append(images, cloneRGBA(canvas))
	}
	delays := make([]time.Duration, len(g.Delay))
	for i, d := range g.Delay {
		delays[i] = time.Duration(d) * 10 * time.Millisecond
	}
	return imagesToAnimationEx(images, delays, maxDim, ExifData{Orientation: 1}, rotate, flipH, flipV)
}

func cloneRGBA(src *image.RGBA) *image.RGBA {
	dst := image.NewRGBA(src.Bounds())
	copy(dst.Pix, src.Pix)
	return dst
}

// DecodeAPNG decodes an animated PNG with disposal and blending composition.
func DecodeAPNG(data []byte, maxDim, rotate int, flip bool) ([]*ui.Bitmap, image.Image, []time.Duration, int, int, ExifData, bool, error) {
	return decodeAPNGEx(data, maxDim, rotate, flip, false)
}

func decodeAPNGEx(data []byte, maxDim, rotate int, flipH, flipV bool) ([]*ui.Bitmap, image.Image, []time.Duration, int, int, ExifData, bool, error) {
	a, err := apng.DecodeAll(bytes.NewReader(data))
	if err != nil {
		return nil, nil, nil, 0, 0, ExifData{Orientation: 1}, false, err
	}
	if len(a.Frames) == 0 {
		return nil, nil, nil, 0, 0, ExifData{Orientation: 1}, false, errUnsupportedAnimation
	}
	w, h := 0, 0
	for _, f := range a.Frames {
		b := f.Image.Bounds()
		if x := f.XOffset + b.Dx(); x > w {
			w = x
		}
		if y := f.YOffset + b.Dy(); y > h {
			h = y
		}
	}
	if w <= 0 || h <= 0 {
		return nil, nil, nil, 0, 0, ExifData{Orientation: 1}, false, errUnsupportedAnimation
	}
	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	var previous *image.RGBA
	var prevRect image.Rectangle
	var images []image.Image
	var delays []time.Duration
	for i, f := range a.Frames {
		if f.IsDefault {
			continue
		}
		if len(images) > 0 {
			switch a.Frames[i-1].DisposeOp {
			case apng.DISPOSE_OP_BACKGROUND:
				stddraw.Draw(canvas, prevRect, image.Transparent, image.Point{}, stddraw.Src)
			case apng.DISPOSE_OP_PREVIOUS:
				if previous != nil {
					copy(canvas.Pix, previous.Pix)
				}
			}
		}
		previous = cloneRGBA(canvas)
		b := f.Image.Bounds()
		dst := image.Rect(f.XOffset, f.YOffset, f.XOffset+b.Dx(), f.YOffset+b.Dy())
		op := stddraw.Over
		if f.BlendOp == apng.BLEND_OP_SOURCE {
			op = stddraw.Src
		}
		stddraw.Draw(canvas, dst, f.Image, b.Min, op)
		prevRect = dst
		images = append(images, cloneRGBA(canvas))
		delays = append(delays, time.Duration(f.GetDelay()*float64(time.Second)))
	}
	if len(images) == 0 {
		return nil, nil, nil, 0, 0, ExifData{Orientation: 1}, false, errUnsupportedAnimation
	}
	return imagesToAnimationEx(images, delays, maxDim, ExifData{Orientation: 1}, rotate, flipH, flipV)
}
