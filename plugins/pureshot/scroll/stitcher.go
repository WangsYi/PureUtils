// Package scroll implements pure-Go vertical image stitching for PureShot
// scrolling long screenshots, handling sticky headers/footers and scrollbars.
package scroll

import (
	"image"
	"image/draw"
	"math"
	"sort"

	xdraw "golang.org/x/image/draw"
)

// Options tunes stitching accuracy and limits.
type Options struct {
	MaxHeight           int
	MinOverlapPx        int
	MaxFixedRatio       float64
	RightMarginIgnorePx int
	MatchThreshold      float64
}

// DefaultOptions returns balanced defaults for desktop UI and document scrolling.
func DefaultOptions() Options {
	return Options{
		MaxHeight:           16000,
		MinOverlapPx:        32,
		MaxFixedRatio:       0.35,
		RightMarginIgnorePx: 20,
		MatchThreshold:      0.085,
	}
}

func (o Options) normalized() Options {
	d := DefaultOptions()
	if o.MaxHeight <= 0 {
		o.MaxHeight = d.MaxHeight
	}
	if o.MinOverlapPx <= 0 {
		o.MinOverlapPx = d.MinOverlapPx
	}
	if o.MaxFixedRatio <= 0 || o.MaxFixedRatio > 0.45 {
		o.MaxFixedRatio = d.MaxFixedRatio
	}
	if o.RightMarginIgnorePx < 0 {
		o.RightMarginIgnorePx = 0
	}
	if o.MatchThreshold <= 0 {
		o.MatchThreshold = d.MatchThreshold
	}
	return o
}

// StepStatus classifies the outcome of feeding one frame into Stitcher.
type StepStatus int

const (
	StepInitial StepStatus = iota
	StepAppended
	StepUnchanged
	StepNoMatch
	StepMaxHeight
)

// StepResult describes the outcome of AddFrame.
type StepResult struct {
	Status      StepStatus
	DeltaY      int
	TotalHeight int
	MatchScore  float64
	FixedTop    int
	FixedBottom int
}

// Stitcher incrementally appends scrolled frames onto a single vertical RGBA canvas.
type Stitcher struct {
	opts         Options
	width        int
	frameH       int
	frameCount   int
	unchangedRun int

	firstFrame   *image.RGBA
	lastFrame    *image.RGBA
	fixedLocked  bool
	fixedTop     int
	fixedBottom  int
	fixedTopPix  []byte
	bodyPix      []byte // flat tightly-packed rows: rowStride = width * 4
	bodyRows     int
}

// NewStitcher constructs a vertical scrolling stitcher with opts.
func NewStitcher(opts Options) *Stitcher {
	return &Stitcher{opts: opts.normalized()}
}

func (s *Stitcher) Width() int          { return s.width }
func (s *Stitcher) FrameCount() int     { return s.frameCount }
func (s *Stitcher) UnchangedCount() int { return s.unchangedRun }

// CurrentHeight returns the current stitched height in physical pixels.
func (s *Stitcher) CurrentHeight() int {
	if s.firstFrame == nil {
		return 0
	}
	if !s.fixedLocked {
		return s.frameH
	}
	return s.fixedTop + s.bodyRows + s.fixedBottom
}

// AddFrame compares frame against the previous accepted frame and appends any
// newly exposed bottom rows while preserving sticky header/footer regions once.
func (s *Stitcher) AddFrame(frame *image.RGBA) StepResult {
	norm := normalizeRGBA(frame)
	if norm == nil {
		return StepResult{Status: StepNoMatch, TotalHeight: s.CurrentHeight()}
	}
	w, h := norm.Bounds().Dx(), norm.Bounds().Dy()
	if w < 40 || h < 40 {
		return StepResult{Status: StepNoMatch, TotalHeight: s.CurrentHeight()}
	}

	if s.firstFrame == nil {
		s.width, s.frameH = w, h
		s.firstFrame = cloneRGBA(norm)
		s.lastFrame = cloneRGBA(norm)
		s.frameCount = 1
		return StepResult{
			Status:      StepInitial,
			TotalHeight: h,
		}
	}
	if w != s.width || h != s.frameH {
		return StepResult{
			Status:      StepNoMatch,
			TotalHeight: s.CurrentHeight(),
			FixedTop:    s.fixedTop,
			FixedBottom: s.fixedBottom,
		}
	}
	if s.fixedLocked && s.CurrentHeight() >= s.opts.MaxHeight {
		return StepResult{
			Status:      StepMaxHeight,
			TotalHeight: s.CurrentHeight(),
			FixedTop:    s.fixedTop,
			FixedBottom: s.fixedBottom,
		}
	}

	usableW := w - min(s.opts.RightMarginIgnorePx, w/10)
	if usableW < 24 {
		usableW = w
	}

	if framesUnchanged(s.lastFrame, norm, usableW) {
		s.unchangedRun++
		return StepResult{
			Status:      StepUnchanged,
			TotalHeight: s.CurrentHeight(),
			FixedTop:    s.fixedTop,
			FixedBottom: s.fixedBottom,
		}
	}

	if !s.fixedLocked {
		top, bot := detectFixedBands(s.lastFrame, norm, usableW, s.opts.MaxFixedRatio)
		s.fixedTop = top
		s.fixedBottom = bot
		s.fixedLocked = true
		rowStride := w * 4
		if top > 0 {
			s.fixedTopPix = make([]byte, top*rowStride)
			copy(s.fixedTopPix, s.firstFrame.Pix[:top*rowStride])
		}
		initRows := h - top - bot
		s.bodyPix = make([]byte, initRows*rowStride)
		copy(s.bodyPix, s.firstFrame.Pix[top*rowStride:(top+initRows)*rowStride])
		s.bodyRows = initRows
	}

	dynTop := s.fixedTop
	dynBot := h - s.fixedBottom
	dynH := dynBot - dynTop
	if dynH < s.opts.MinOverlapPx+8 {
		return StepResult{
			Status:      StepNoMatch,
			TotalHeight: s.CurrentHeight(),
			FixedTop:    s.fixedTop,
			FixedBottom: s.fixedBottom,
		}
	}

	dy, score, ok := matchScrollOffset(s.lastFrame, norm, usableW, dynTop, dynBot, s.opts.MinOverlapPx, s.opts.MatchThreshold)
	if !ok || dy < 2 {
		return StepResult{
			Status:      StepNoMatch,
			MatchScore:  score,
			TotalHeight: s.CurrentHeight(),
			FixedTop:    s.fixedTop,
			FixedBottom: s.fixedBottom,
		}
	}

	remaining := s.opts.MaxHeight - s.fixedTop - s.fixedBottom - s.bodyRows
	appendRows := min(dy, remaining)
	if appendRows <= 0 {
		s.lastFrame = cloneRGBA(norm)
		return StepResult{
			Status:      StepMaxHeight,
			DeltaY:      0,
			MatchScore:  score,
			TotalHeight: s.CurrentHeight(),
			FixedTop:    s.fixedTop,
			FixedBottom: s.fixedBottom,
		}
	}

	srcStartY := dynBot - dy
	rowStride := w * 4
	s.bodyPix = append(s.bodyPix, norm.Pix[srcStartY*rowStride:(srcStartY+appendRows)*rowStride]...)
	s.bodyRows += appendRows
	s.lastFrame = cloneRGBA(norm)
	s.frameCount++
	s.unchangedRun = 0

	status := StepAppended
	if s.CurrentHeight() >= s.opts.MaxHeight {
		status = StepMaxHeight
	}
	return StepResult{
		Status:      status,
		DeltaY:      appendRows,
		TotalHeight: s.CurrentHeight(),
		MatchScore:  score,
		FixedTop:    s.fixedTop,
		FixedBottom: s.fixedBottom,
	}
}

// Result assembles and returns the final stitched image.
func (s *Stitcher) Result() *image.RGBA {
	if s.firstFrame == nil {
		return nil
	}
	if !s.fixedLocked {
		return cloneRGBA(s.firstFrame)
	}
	rowStride := s.width * 4
	totalH := s.CurrentHeight()
	out := image.NewRGBA(image.Rect(0, 0, s.width, totalH))
	offset := 0
	if s.fixedTop > 0 {
		n := s.fixedTop * rowStride
		copy(out.Pix[offset:offset+n], s.fixedTopPix)
		offset += n
	}
	if s.bodyRows > 0 {
		n := s.bodyRows * rowStride
		copy(out.Pix[offset:offset+n], s.bodyPix)
		offset += n
	}
	if s.fixedBottom > 0 {
		srcY := s.frameH - s.fixedBottom
		n := s.fixedBottom * rowStride
		copy(out.Pix[offset:offset+n], s.lastFrame.Pix[srcY*rowStride:srcY*rowStride+n])
	}
	return out
}

// PreviewThumbnail returns an aspect-friendly downscaled preview (fitting inside maxW x maxH)
// showing either the full stitched image or its newly appended lower slice for very tall pages.
func (s *Stitcher) PreviewThumbnail(maxW, maxH int) *image.RGBA {
	if maxW <= 0 || maxH <= 0 {
		return nil
	}
	full := s.Result()
	if full == nil {
		return nil
	}
	src := full
	w, h := full.Bounds().Dx(), full.Bounds().Dy()
	maxCropRatio := float64(maxH) / float64(maxW) * 2.4
	if maxCropRatio < 1.2 {
		maxCropRatio = 1.2
	}
	maxSrcH := int(math.Round(float64(w) * maxCropRatio))
	if maxSrcH > 40 && h > maxSrcH {
		y0 := h - maxSrcH
		cropped := image.NewRGBA(image.Rect(0, 0, w, maxSrcH))
		rowStride := w * 4
		copy(cropped.Pix, full.Pix[y0*rowStride:])
		src = cropped
		h = maxSrcH
	}

	scale := math.Min(float64(maxW)/float64(w), float64(maxH)/float64(h))
	if scale > 1 {
		scale = 1
	}
	dstW := max(1, int(math.Round(float64(w)*scale)))
	dstH := max(1, int(math.Round(float64(h)*scale)))
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	return dst
}

func normalizeRGBA(src *image.RGBA) *image.RGBA {
	if src == nil || src.Bounds().Empty() {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if b.Min.X == 0 && b.Min.Y == 0 && src.Stride == w*4 && len(src.Pix) >= h*src.Stride {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}

func cloneRGBA(src *image.RGBA) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	copy(dst.Pix, src.Pix)
	return dst
}

func framesUnchanged(a, b *image.RGBA, usableW int) bool {
	h := a.Bounds().Dy()
	var totalDiff, equalSamples, samples int
	for y := 0; y < h; y += 2 {
		rowA := y * a.Stride
		rowB := y * b.Stride
		for x := 0; x < usableW; x += 2 {
			pa := rowA + x*4
			pb := rowB + x*4
			d := absDiff3(a.Pix[pa:pa+3], b.Pix[pb:pb+3])
			totalDiff += d
			if d <= 12 {
				equalSamples++
			}
			samples++
		}
	}
	if samples == 0 {
		return true
	}
	meanChan := float64(totalDiff) / float64(samples*3)
	fracSame := float64(equalSamples) / float64(samples)
	return meanChan < 1.5 && fracSame >= 0.985
}

func detectFixedBands(prev, curr *image.RGBA, usableW int, maxFixedRatio float64) (top, bottom int) {
	h := prev.Bounds().Dy()
	maxBand := int(float64(h) * maxFixedRatio)
	xStep := max(1, usableW/160)

	rowDiff := make([]float64, h)
	for y := 0; y < h; y++ {
		ra := y * prev.Stride
		rb := y * curr.Stride
		var sum, cnt int
		for x := 0; x < usableW; x += xStep {
			pa := ra + x*4
			pb := rb + x*4
			sum += absDiff3(prev.Pix[pa:pa+3], curr.Pix[pb:pb+3])
			cnt++
		}
		if cnt > 0 {
			rowDiff[y] = float64(sum) / float64(cnt*3)
		}
	}

	candTop := 0
	for candTop < maxBand && rowDiff[candTop] < 1.8 {
		candTop++
	}
	candBot := 0
	for candBot < maxBand && rowDiff[h-1-candBot] < 1.8 {
		candBot++
	}
	if candTop <= 2 {
		candTop = 0
	}
	if candBot <= 2 {
		candBot = 0
	}
	if h-candTop-candBot < max(64, h/3) {
		return 0, 0
	}
	return candTop, candBot
}

type dyCandidate struct {
	dy    int
	score float64
}

func matchScrollOffset(prev, curr *image.RGBA, usableW, dynTop, dynBot, minOverlap int, threshold float64) (int, float64, bool) {
	dynH := dynBot - dynTop
	stripH := clampInt(dynH/5, 28, 72)
	if stripH >= dynH-minOverlap {
		stripH = max(12, (dynH-minOverlap)/2)
	}

	y0 := selectAnchorY(prev, usableW, dynTop, dynBot, minOverlap, stripH)
	maxDy := min(y0-dynTop, dynH-minOverlap)
	if maxDy < 4 {
		return 0, 1, false
	}

	// Stage 1: Coarse scan over dy step 2, 4x horizontal stride, 2x vertical stride.
	coarse := make([]dyCandidate, 0, maxDy/2+1)
	for dy := 4; dy <= maxDy; dy += 2 {
		errVal := bandError(prev, y0, curr, y0-dy, stripH, usableW, 4, 2)
		coarse = append(coarse, dyCandidate{dy: dy, score: errVal})
	}
	sort.Slice(coarse, func(i, j int) bool {
		if coarse[i].score != coarse[j].score {
			return coarse[i].score < coarse[j].score
		}
		return coarse[i].dy < coarse[j].dy
	})

	peaks := make([]int, 0, 5)
	for _, c := range coarse {
		farEnough := true
		for _, p := range peaks {
			if absInt(p-c.dy) < 6 {
				farEnough = false
				break
			}
		}
		if farEnough {
			peaks = append(peaks, c.dy)
			if len(peaks) == 5 {
				break
			}
		}
	}

	// Stage 2: Fine pixel refinement around top candidates + full-overlap scoring.
	bestDy := 0
	bestScore := math.Inf(1)
	seen := make(map[int]bool, len(peaks)*7)
	for _, peak := range peaks {
		for off := -3; off <= 3; off++ {
			dy := peak + off
			if dy < 2 || dy > maxDy || seen[dy] {
				continue
			}
			seen[dy] = true
			anchorErr := bandError(prev, y0, curr, y0-dy, stripH, usableW, 2, 1)
			ovErr := overlapError(prev, curr, dynTop, dynBot, dy, usableW)
			combined := 0.45*anchorErr + 0.55*ovErr
			if combined+0.0004 < bestScore || (math.Abs(combined-bestScore) <= 0.0004 && (bestDy == 0 || dy < bestDy)) {
				bestScore = combined
				bestDy = dy
			}
		}
	}

	if bestDy < 2 || bestScore > threshold {
		return 0, bestScore, false
	}
	return bestDy, bestScore, true
}

func selectAnchorY(img *image.RGBA, usableW, dynTop, dynBot, minOverlap, stripH int) int {
	minY := dynTop + max(minOverlap, dynHThird(dynTop, dynBot))
	maxY := dynBot - stripH - 2
	if minY > maxY {
		return dynTop + max(4, (dynBot-dynTop-stripH)/2)
	}
	bestY := maxY
	bestEnergy := -1.0
	for y0 := maxY; y0 >= minY; y0 -= 8 {
		e := stripEdgeEnergy(img, y0, stripH, usableW)
		if e >= 10.0 {
			return y0
		}
		if e > bestEnergy {
			bestEnergy = e
			bestY = y0
		}
	}
	return bestY
}

func dynHThird(dynTop, dynBot int) int {
	return (dynBot - dynTop) / 3
}

func stripEdgeEnergy(img *image.RGBA, y0, stripH, usableW int) float64 {
	var sum, cnt int
	for y := y0; y+2 < y0+stripH; y += 2 {
		r0 := y * img.Stride
		r1 := (y + 2) * img.Stride
		for x := 0; x+4 < usableW; x += 4 {
			p := r0 + x*4
			pxNext := r0 + (x+4)*4
			pyNext := r1 + x*4
			sum += absDiff3(img.Pix[p:p+3], img.Pix[pxNext:pxNext+3])
			sum += absDiff3(img.Pix[p:p+3], img.Pix[pyNext:pyNext+3])
			cnt += 2
		}
	}
	if cnt == 0 {
		return 0
	}
	return float64(sum) / float64(cnt*3)
}

func bandError(a *image.RGBA, ya int, b *image.RGBA, yb int, rows, usableW, xStep, yStep int) float64 {
	var sum, cnt int
	for y := 0; y < rows; y += yStep {
		ra := (ya + y) * a.Stride
		rb := (yb + y) * b.Stride
		for x := 0; x < usableW; x += xStep {
			pa := ra + x*4
			pb := rb + x*4
			sum += absDiff3(a.Pix[pa:pa+3], b.Pix[pb:pb+3])
			cnt++
		}
	}
	if cnt == 0 {
		return 1
	}
	return float64(sum) / float64(cnt*3*255)
}

func overlapError(prev, curr *image.RGBA, dynTop, dynBot, dy, usableW int) float64 {
	ovH := (dynBot - dynTop) - dy
	if ovH <= 0 {
		return 1
	}
	samples := 24
	stepY := max(1, ovH/samples)
	var sum, cnt int
	for y := 0; y < ovH; y += stepY {
		ra := (dynTop + dy + y) * prev.Stride
		rb := (dynTop + y) * curr.Stride
		for x := 0; x < usableW; x += 4 {
			pa := ra + x*4
			pb := rb + x*4
			sum += absDiff3(prev.Pix[pa:pa+3], curr.Pix[pb:pb+3])
			cnt++
		}
	}
	if cnt == 0 {
		return 1
	}
	return float64(sum) / float64(cnt*3*255)
}

func absDiff3(a, b []byte) int {
	return absInt(int(a[0])-int(b[0])) + absInt(int(a[1])-int(b[1])) + absInt(int(a[2])-int(b[2]))
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
