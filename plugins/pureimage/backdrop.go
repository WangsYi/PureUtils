package pureimage

import (
	"image"
	"math"

	"github.com/egoist/mygo/ui"
)

const ambientBackdropMaxDim = 64

// buildAmbientBackdropRGBA derives a tiny, deeply box-blurred ambient glow image
// from src. It is intentionally small (<= 64px on the long edge) so generation
// takes sub-millisecond CPU time and GPU bilinear upscaling produces a silky,
// band-free Microsoft Photos-style ambient backdrop with zero per-frame cost.
func buildAmbientBackdropRGBA(src image.Image, dark bool) *image.RGBA {
	if src == nil {
		return nil
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return nil
	}

	dw, dh := ambientBackdropDims(sw, sh)
	buf := downscaleAreaRGBA(src, dw, dh)

	// 3-pass separable box blur approximates a wide Gaussian blur smoothly.
	radius := max(5, min(dw, dh)/4)
	boxBlurRGBA(buf, radius, 3)

	// Shape color richness, luminance, and soft radial vignette into the cached
	// bitmap so painting is a single zero-allocation GPU textured draw.
	shapeAmbientTone(buf, dark)
	return buf
}

func ambientBackdropDims(sw, sh int) (int, int) {
	if sw >= sh {
		dw := ambientBackdropMaxDim
		dh := max(20, int(math.Round(float64(sh)*float64(dw)/float64(sw))))
		if dh > ambientBackdropMaxDim {
			dh = ambientBackdropMaxDim
		}
		return dw, dh
	}
	dh := ambientBackdropMaxDim
	dw := max(20, int(math.Round(float64(sw)*float64(dh)/float64(sh))))
	if dw > ambientBackdropMaxDim {
		dw = ambientBackdropMaxDim
	}
	return dw, dh
}

// downscaleAreaRGBA performs fast area-averaged downscaling into a tiny RGBA buffer.
func downscaleAreaRGBA(src image.Image, dw, dh int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()

	// Fast path for RGBA/NRGBA sources.
	rgbaSrc, isRGBA := src.(*image.RGBA)
	nrgbaSrc, isNRGBA := src.(*image.NRGBA)

	for y := 0; y < dh; y++ {
		sy0 := b.Min.Y + (y*sh)/dh
		sy1 := b.Min.Y + ((y+1)*sh)/dh
		if sy1 <= sy0 {
			sy1 = min(b.Max.Y, sy0+1)
		}
		// Sample stride caps work on huge 50MP photos while preserving color fidelity.
		stepY := max(1, (sy1-sy0)/4)
		for x := 0; x < dw; x++ {
			sx0 := b.Min.X + (x*sw)/dw
			sx1 := b.Min.X + ((x+1)*sw)/dw
			if sx1 <= sx0 {
				sx1 = min(b.Max.X, sx0+1)
			}
			stepX := max(1, (sx1-sx0)/4)

			var rSum, gSum, bSum, count uint64
			for sy := sy0; sy < sy1; sy += stepY {
				for sx := sx0; sx < sx1; sx += stepX {
					var r, g, bl, a uint64
					switch {
					case isRGBA:
						off := rgbaSrc.PixOffset(sx, sy)
						r = uint64(rgbaSrc.Pix[off])
						g = uint64(rgbaSrc.Pix[off+1])
						bl = uint64(rgbaSrc.Pix[off+2])
						a = uint64(rgbaSrc.Pix[off+3])
					case isNRGBA:
						off := nrgbaSrc.PixOffset(sx, sy)
						a = uint64(nrgbaSrc.Pix[off+3])
						r = uint64(nrgbaSrc.Pix[off]) * a / 255
						g = uint64(nrgbaSrc.Pix[off+1]) * a / 255
						bl = uint64(nrgbaSrc.Pix[off+2]) * a / 255
					default:
						cr, cg, cb, ca := src.At(sx, sy).RGBA()
						r = uint64(cr >> 8)
						g = uint64(cg >> 8)
						bl = uint64(cb >> 8)
						a = uint64(ca >> 8)
					}
					if a == 0 {
						continue
					}
					rSum += r
					gSum += g
					bSum += bl
					count++
				}
			}
			off := dst.PixOffset(x, y)
			if count == 0 {
				dst.Pix[off] = 28
				dst.Pix[off+1] = 30
				dst.Pix[off+2] = 36
				dst.Pix[off+3] = 255
				continue
			}
			dst.Pix[off] = uint8(min(uint64(255), rSum/count))
			dst.Pix[off+1] = uint8(min(uint64(255), gSum/count))
			dst.Pix[off+2] = uint8(min(uint64(255), bSum/count))
			dst.Pix[off+3] = 255
		}
	}
	return dst
}

// boxBlurRGBA applies passes iterations of separable horizontal + vertical box blur in-place.
func boxBlurRGBA(img *image.RGBA, radius, passes int) {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w <= 1 || h <= 1 || radius <= 0 || passes <= 0 {
		return
	}
	tmp := make([]byte, len(img.Pix))
	stride := img.Stride
	diam := radius*2 + 1

	for pass := 0; pass < passes; pass++ {
		// Horizontal pass: img.Pix -> tmp
		for y := 0; y < h; y++ {
			row := y * stride
			var rSum, gSum, bSum int
			for i := -radius; i <= radius; i++ {
				sx := min(w-1, max(0, i))
				o := row + sx*4
				rSum += int(img.Pix[o])
				gSum += int(img.Pix[o+1])
				bSum += int(img.Pix[o+2])
			}
			for x := 0; x < w; x++ {
				o := row + x*4
				tmp[o] = uint8(rSum / diam)
				tmp[o+1] = uint8(gSum / diam)
				tmp[o+2] = uint8(bSum / diam)
				tmp[o+3] = 255

				outX := min(w-1, max(0, x-radius))
				inX := min(w-1, max(0, x+radius+1))
				oo := row + outX*4
				io := row + inX*4
				rSum += int(img.Pix[io]) - int(img.Pix[oo])
				gSum += int(img.Pix[io+1]) - int(img.Pix[oo+1])
				bSum += int(img.Pix[io+2]) - int(img.Pix[oo+2])
			}
		}

		// Vertical pass: tmp -> img.Pix
		for x := 0; x < w; x++ {
			col := x * 4
			var rSum, gSum, bSum int
			for i := -radius; i <= radius; i++ {
				sy := min(h-1, max(0, i))
				o := sy*stride + col
				rSum += int(tmp[o])
				gSum += int(tmp[o+1])
				bSum += int(tmp[o+2])
			}
			for y := 0; y < h; y++ {
				o := y*stride + col
				img.Pix[o] = uint8(rSum / diam)
				img.Pix[o+1] = uint8(gSum / diam)
				img.Pix[o+2] = uint8(bSum / diam)
				img.Pix[o+3] = 255

				outY := min(h-1, max(0, y-radius))
				inY := min(h-1, max(0, y+radius+1))
				oo := outY*stride + col
				io := inY*stride + col
				rSum += int(tmp[io]) - int(tmp[oo])
				gSum += int(tmp[io+1]) - int(tmp[oo+1])
				bSum += int(tmp[io+2]) - int(tmp[oo+2])
			}
		}
	}
}

func shapeAmbientTone(img *image.RGBA, dark bool) {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	cx := float64(w-1) * 0.5
	cy := float64(h-1) * 0.5
	invRx := 1.0 / max(1.0, cx)
	invRy := 1.0 / max(1.0, cy)

	for y := 0; y < h; y++ {
		dy := (float64(y) - cy) * invRy
		row := y * img.Stride
		for x := 0; x < w; x++ {
			dx := (float64(x) - cx) * invRx
			dist := math.Min(1.35, math.Sqrt(dx*dx+dy*dy))
			off := row + x*4
			r := float64(img.Pix[off])
			g := float64(img.Pix[off+1])
			b := float64(img.Pix[off+2])

			luma := 0.299*r + 0.587*g + 0.114*b
			if dark {
				// Gentle saturation boost + velvety deep charcoal/Mica vignette
				sat := 1.28
				r = luma + (r-luma)*sat
				g = luma + (g-luma)*sat
				b = luma + (b-luma)*sat

				// Keep the ambient aura rich yet deep so the active photo pops crisply.
				vignette := 0.42 - 0.16*math.Pow(dist/1.35, 1.45)
				base := 11.0
				r = base + clamp255(r)*vignette
				g = base + clamp255(g)*vignette
				b = base + 2.0 + clamp255(b)*vignette
			} else {
				// Porcelain light mode: soft airy pastel mist derived from the image
				sat := 1.12
				r = luma + (r-luma)*sat
				g = luma + (g-luma)*sat
				b = luma + (b-luma)*sat

				tintWeight := 0.30 - 0.08*math.Pow(dist/1.35, 1.3)
				mist := 244.0
				r = mist*(1-tintWeight) + clamp255(r)*tintWeight
				g = (mist+1)*(1-tintWeight) + clamp255(g)*tintWeight
				b = (mist+4)*(1-tintWeight) + clamp255(b)*tintWeight
			}
			img.Pix[off] = uint8(clamp255(r))
			img.Pix[off+1] = uint8(clamp255(g))
			img.Pix[off+2] = uint8(clamp255(b))
			img.Pix[off+3] = 255
		}
	}
}

func clamp255(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

func (v *Viewer) bumpAmbientGen() {
	v.ambientGen++
	v.releaseAmbientBackdrop()
}

func (v *Viewer) releaseAmbientBackdrop() {
	if v.ambientBmp != nil {
		v.ambientBmp.ReleasePixels()
		v.ambientBmp = nil
	}
	v.ambientBuiltGen = 0
}

func (v *Viewer) ensureAmbientBackdrop(dark bool) *ui.Bitmap {
	if v.currentImg == nil || v.bmp == nil {
		return nil
	}
	if v.ambientBmp != nil && v.ambientBuiltGen == v.ambientGen && v.ambientDark == dark {
		return v.ambientBmp
	}
	rgba := buildAmbientBackdropRGBA(v.currentImg, dark)
	if rgba == nil {
		return nil
	}
	if v.ambientBmp != nil {
		v.ambientBmp.ReleasePixels()
	}
	v.ambientBmp = ui.NewBitmap(rgba)
	v.ambientBuiltGen = v.ambientGen
	v.ambientDark = dark
	return v.ambientBmp
}

func (v *Viewer) shouldShowAmbientBackdrop() bool {
	if v.bmp == nil || v.currentImg == nil {
		return false
	}
	// When transparency checkerboard is active on an alpha image, keep the
	// backdrop neutral so alpha inspection has uncolored checkerboard contrast.
	if v.prefs.Checkerboard && v.hasAlpha {
		return false
	}
	return true
}
