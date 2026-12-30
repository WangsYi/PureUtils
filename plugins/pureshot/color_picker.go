package pureshot

import (
	"fmt"
	"image"
	"image/color"
	"math"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
)

type colorFormat int

const (
	colorFormatHEX colorFormat = iota
	colorFormatRGB
	colorFormatHSL
	colorFormatHSV
	colorFormatCount
)

const (
	magBitmapDim  = 120
	magSampleSpan = 31
	magRadius     = magSampleSpan / 2

	magCardW   = float32(192)
	magCardH   = float32(238)
	magImgSize = float32(152)
)

func (f colorFormat) Label() string {
	switch f {
	case colorFormatRGB:
		return "RGB"
	case colorFormatHSL:
		return "HSL"
	case colorFormatHSV:
		return "HSV"
	default:
		return "HEX"
	}
}

func (f colorFormat) Next() colorFormat {
	return colorFormat((int(f) + 1) % int(colorFormatCount))
}

func formatColor(c color.RGBA, f colorFormat) string {
	switch f {
	case colorFormatRGB:
		return fmt.Sprintf("rgb(%d, %d, %d)", c.R, c.G, c.B)
	case colorFormatHSL:
		h, s, l := rgbToHSL(c.R, c.G, c.B)
		return fmt.Sprintf("hsl(%d, %d%%, %d%%)", h, s, l)
	case colorFormatHSV:
		h, s, v := rgbToHSV(c.R, c.G, c.B)
		return fmt.Sprintf("hsv(%d, %d%%, %d%%)", h, s, v)
	default:
		return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
	}
}

func rgbToHSL(r, g, b uint8) (int, int, int) {
	rf := float64(r) / 255
	gf := float64(g) / 255
	bf := float64(b) / 255
	maxC := math.Max(rf, math.Max(gf, bf))
	minC := math.Min(rf, math.Min(gf, bf))
	d := maxC - minC
	l := (maxC + minC) / 2
	var h, s float64
	if d > 0 {
		if l > 0.5 {
			s = d / (2 - maxC - minC)
		} else {
			s = d / (maxC + minC)
		}
		switch maxC {
		case rf:
			h = (gf - bf) / d
			if gf < bf {
				h += 6
			}
		case gf:
			h = (bf-rf)/d + 2
		default:
			h = (rf-gf)/d + 4
		}
		h *= 60
	}
	return int(math.Round(h)) % 360, int(math.Round(s * 100)), int(math.Round(l * 100))
}

func rgbToHSV(r, g, b uint8) (int, int, int) {
	rf := float64(r) / 255
	gf := float64(g) / 255
	bf := float64(b) / 255
	maxC := math.Max(rf, math.Max(gf, bf))
	minC := math.Min(rf, math.Min(gf, bf))
	d := maxC - minC
	v := maxC
	var h, s float64
	if maxC > 0 {
		s = d / maxC
	}
	if d > 0 {
		switch maxC {
		case rf:
			h = (gf - bf) / d
			if gf < bf {
				h += 6
			}
		case gf:
			h = (bf-rf)/d + 2
		default:
			h = (rf-gf)/d + 4
		}
		h *= 60
	}
	return int(math.Round(h)) % 360, int(math.Round(s * 100)), int(math.Round(v * 100))
}

// colorFormat returns the active shared eyedropper color format.
func (p *Plugin) colorFormat() colorFormat {
	if p == nil {
		return colorFormatHEX
	}
	p.mu.RLock()
	f := p.colorFmt
	p.mu.RUnlock()
	if f < 0 || f >= colorFormatCount {
		return colorFormatHEX
	}
	return f
}

// cycleColorFormat advances the shared eyedropper format and returns the new value.
func (p *Plugin) cycleColorFormat() colorFormat {
	if p == nil {
		return colorFormatHEX
	}
	p.mu.Lock()
	next := p.colorFmt.Next()
	p.colorFmt = next
	p.mu.Unlock()
	return next
}

// fillMagnifierBuffer copies a 31x31 pixel neighborhood around (cx, cy) from src
// into the 120x120 dst buffer using nearest-neighbor scaling and returns the exact
// pixel color at (cx, cy).
func fillMagnifierBuffer(src *image.RGBA, dst *image.RGBA, cx, cy int) color.RGBA {
	if src == nil {
		return color.RGBA{}
	}
	b := src.Bounds()
	var center color.RGBA
	if cx >= b.Min.X && cx < b.Max.X && cy >= b.Min.Y && cy < b.Max.Y {
		si := src.PixOffset(cx, cy)
		pix := src.Pix
		center = color.RGBA{R: pix[si], G: pix[si+1], B: pix[si+2], A: pix[si+3]}
	}
	if dst == nil {
		return center
	}
	if cx-magRadius >= b.Max.X || cx+magRadius < b.Min.X || cy-magRadius >= b.Max.Y || cy+magRadius < b.Min.Y {
		clear(dst.Pix)
		return center
	}
	var sxLUT [magBitmapDim]int
	for dx := 0; dx < magBitmapDim; dx++ {
		sxLUT[dx] = cx - magRadius + (dx*magSampleSpan)/magBitmapDim
	}
	srcPix := src.Pix
	dstPix := dst.Pix
	dstStride := dst.Stride
	prevSY := b.Min.Y - 1000
	for dy := 0; dy < magBitmapDim; dy++ {
		sy := cy - magRadius + (dy*magSampleSpan)/magBitmapDim
		dstOff := dy * dstStride
		if dy > 0 && sy == prevSY {
			copy(dstPix[dstOff:dstOff+magBitmapDim*4], dstPix[(dy-1)*dstStride:(dy-1)*dstStride+magBitmapDim*4])
			continue
		}
		prevSY = sy
		if sy < b.Min.Y || sy >= b.Max.Y {
			clear(dstPix[dstOff : dstOff+magBitmapDim*4])
			continue
		}
		for dx := 0; dx < magBitmapDim; dx++ {
			sx := sxLUT[dx]
			di := dstOff + dx*4
			if sx < b.Min.X || sx >= b.Max.X {
				dstPix[di] = 0
				dstPix[di+1] = 0
				dstPix[di+2] = 0
				dstPix[di+3] = 0
				continue
			}
			si := src.PixOffset(sx, sy)
			dstPix[di] = srcPix[si]
			dstPix[di+1] = srcPix[si+1]
			dstPix[di+2] = srcPix[si+2]
			dstPix[di+3] = srcPix[si+3]
		}
	}
	return center
}

// drawMagnifierCard renders the shared pixel magnifier + color readout card at (x, y).
func drawMagnifierCard(p *ui.Painter, x, y float32, mag *ui.Bitmap, c color.RGBA, f colorFormat, px, py int, copiedText string) {
	card := ui.Rect{X: x, Y: y, W: magCardW, H: magCardH}
	if p.Accelerated() && !pureui.UseReducedEffects() {
		p.Shadow(card, 12, 0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.50))
	}
	p.Fill(card, ui.RGBA(14, 17, 24, 0.94), 12)
	p.Stroke(card, ui.RGBA(255, 255, 255, 0.16), 12, 1)
	p.Line(card.X+12, card.Y+1, card.X+card.W-12, card.Y+1, 1, ui.RGBA(255, 255, 255, 0.14))

	imgRect := ui.Rect{X: x + (magCardW-magImgSize)/2, Y: y + 8, W: magImgSize, H: magImgSize}
	cell := magImgSize / float32(magSampleSpan)
	midX := imgRect.X + magImgSize/2 - cell/2
	midY := imgRect.Y + magImgSize/2 - cell/2
	p.Clip(imgRect, 10, func() {
		if mag != nil {
			p.Image(mag, imgRect, ui.FillBox)
		} else {
			p.Fill(imgRect, ui.RGB(20, 24, 34), 0)
		}
		if p.Accelerated() && !pureui.UseReducedEffects() {
			gridCol := ui.RGBA(255, 255, 255, 0.08)
			for i := 1; i < magSampleSpan; i++ {
				off := float32(i) * cell
				p.Line(imgRect.X+off, imgRect.Y, imgRect.X+off, imgRect.Y+magImgSize, 0.75, gridCol)
				p.Line(imgRect.X, imgRect.Y+off, imgRect.X+magImgSize, imgRect.Y+off, 0.75, gridCol)
			}
		}
		axisCol := ui.RGBA(96, 165, 250, 0.52)
		cyLine := midY + cell/2
		cxLine := midX + cell/2
		p.Line(imgRect.X, cyLine, midX-1, cyLine, 1, axisCol)
		p.Line(midX+cell+1, cyLine, imgRect.X+magImgSize, cyLine, 1, axisCol)
		p.Line(cxLine, imgRect.Y, cxLine, midY-1, 1, axisCol)
		p.Line(cxLine, midY+cell+1, cxLine, imgRect.Y+magImgSize, 1, axisCol)

		p.Stroke(ui.Rect{X: midX - 1, Y: midY - 1, W: cell + 2, H: cell + 2}, ui.RGBA(0, 0, 0, 0.90), 1, 1.2)
		p.Stroke(ui.Rect{X: midX, Y: midY, W: cell, H: cell}, ui.RGB(255, 255, 255), 1, 1.4)
	})
	p.Stroke(imgRect, ui.RGBA(255, 255, 255, 0.16), 10, 1)

	// Row 1: Swatch + active formatted color string.
	valText := formatColor(c, f)
	row1Y := y + magImgSize + 16
	swatch := ui.Rect{X: x + 10, Y: row1Y, W: 18, H: 18}
	p.Fill(swatch, ui.RGB(c.R, c.G, c.B), 6)
	p.Stroke(swatch, ui.RGBA(0, 0, 0, 0.45), 6, 1)
	p.Stroke(ui.Rect{X: swatch.X + 1, Y: swatch.Y + 1, W: swatch.W - 2, H: swatch.H - 2}, ui.RGBA(255, 255, 255, 0.55), 5, 1)

	valSize := float32(12)
	if len(valText) > 12 {
		valSize = 10.8
	}
	_, valH := p.MeasureText(0, ui.Span{Text: valText, Size: valSize})
	p.Text(x+34, row1Y+(18-valH)/2, valText, valSize, ui.RGB(245, 247, 250))

	// Row 2: Active format badge + pixel coordinates.
	row2Y := row1Y + 24
	fmtLabel := f.Label()
	fw, fh := p.MeasureText(0, ui.Span{Text: fmtLabel, Size: 9.5})
	badgeW, badgeH := fw+10, float32(16)
	badgeRect := ui.Rect{X: x + 10, Y: row2Y, W: badgeW, H: badgeH}
	p.Fill(badgeRect, ui.RGBA(59, 130, 246, 0.22), 4)
	p.Stroke(badgeRect, ui.RGBA(96, 165, 250, 0.42), 4, 1)
	p.Text(badgeRect.X+5, badgeRect.Y+(badgeH-fh)/2, fmtLabel, 9.5, ui.RGB(147, 197, 253))

	posText := fmt.Sprintf("(%d,%d)", px, py)
	posW, posH := p.MeasureText(0, ui.Span{Text: posText, Size: 10})
	p.Text(x+magCardW-10-posW, row2Y+(badgeH-posH)/2, posText, 10, ui.RGB(156, 163, 175))

	// Row 3: Hairline + shortcut / copied feedback.
	sepY := row2Y + 21
	p.Line(x+10, sepY, x+magCardW-10, sepY, 1, ui.RGBA(255, 255, 255, 0.08))
	hintText := i18n.S("C 复制 · Tab 切换格式", "C Copy · Tab Format")
	hintCol := ui.RGB(156, 163, 175)
	if copiedText != "" {
		hintText = i18n.F("已复制 %s", "Copied %s", copiedText)
		hintCol = ui.RGB(74, 222, 128)
	}
	_, hh := p.MeasureText(0, ui.Span{Text: hintText, Size: 9.5})
	p.Text(x+10, sepY+4+(14-hh)/2, hintText, 9.5, hintCol)
}
