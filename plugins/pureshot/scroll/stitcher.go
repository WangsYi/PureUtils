// Package scroll implements pure-Go vertical image stitching for PureShot
// scrolling long screenshots, handling sticky headers/footers, sidebars, and scrollbars.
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
		MatchThreshold:      0.055,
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
	Confidence  float64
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

	firstFrame  *image.RGBA
	lastFrame   *image.RGBA
	fixedLocked bool
	fixedTop    int
	fixedBottom int
	activeX0    int
	activeX1    int
	lastDy      int
	fixedTopPix []byte
	bodyPix     []byte // flat tightly-packed rows: rowStride = width * 4
	bodyRows    int
}

// NewStitcher constructs a vertical scrolling stitcher with opts.
func NewStitcher(opts Options) *Stitcher {
	return &Stitcher{opts: opts.normalized()}
}

func (s *Stitcher) Width() int          { return s.width }
func (s *Stitcher) FrameCount() int     { return s.frameCount }
func (s *Stitcher) UnchangedCount() int { return s.unchangedRun }

// FixedBands returns the locked sticky header and footer heights in physical pixels.
func (s *Stitcher) FixedBands() (top, bottom int) {
	return s.fixedTop, s.fixedBottom
}

// ActiveSpan returns the detected horizontal column span [x0, x1) used for scroll matching.
func (s *Stitcher) ActiveSpan() (x0, x1 int) {
	if s.activeX1 > s.activeX0 {
		return s.activeX0, s.activeX1
	}
	return 0, s.width
}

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

// FramesNearlyEqual reports whether two captured viewport frames are visually identical
// (ignoring the rightmost scrollbar margin).
func FramesNearlyEqual(a, b *image.RGBA) bool {
	na := normalizeRGBA(a)
	nb := normalizeRGBA(b)
	if na == nil || nb == nil {
		return false
	}
	w, h := na.Bounds().Dx(), na.Bounds().Dy()
	if nb.Bounds().Dx() != w || nb.Bounds().Dy() != h || w == 0 || h == 0 {
		return false
	}
	usableW := w - min(20, w/10)
	if usableW < 24 {
		usableW = w
	}
	return framesUnchanged(na, nb, usableW)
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
		s.activeX0, s.activeX1 = 0, w
		return StepResult{
			Status:      StepInitial,
			TotalHeight: h,
			Confidence:  1,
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
			Confidence:  1,
			FixedTop:    s.fixedTop,
			FixedBottom: s.fixedBottom,
		}
	}

	x0, x1 := detectActiveXSpan(s.lastFrame, norm, usableW)

	var (
		dy, topBand, botBand int
		score, conf          float64
		ok                   bool
	)

	if !s.fixedLocked {
		candTop, candBot := detectProvisionalFixedBands(s.lastFrame, norm, x0, x1, s.opts.MaxFixedRatio)
		dy, score, conf, ok = matchScrollOffset(s.lastFrame, norm, x0, x1, candTop, h-candBot, s.opts.MinOverlapPx, s.opts.MatchThreshold, s.lastDy)
		if ok {
			topBand, botBand = refineFixedBandsWithShiftProof(s.lastFrame, norm, x0, x1, candTop, candBot, dy)
			if topBand != candTop || botBand != candBot {
				if rDy, rScore, rConf, rOk := matchScrollOffset(s.lastFrame, norm, x0, x1, topBand, h-botBand, s.opts.MinOverlapPx, s.opts.MatchThreshold, s.lastDy); rOk {
					dy, score, conf = rDy, rScore, rConf
				} else {
					topBand, botBand = candTop, candBot
				}
			}
		} else if candTop > 0 || candBot > 0 {
			dy, score, conf, ok = matchScrollOffset(s.lastFrame, norm, x0, x1, 0, h, s.opts.MinOverlapPx, s.opts.MatchThreshold, s.lastDy)
			if ok {
				topBand, botBand = 0, 0
			}
		}
		if !ok || dy < 2 {
			return StepResult{
				Status:      StepNoMatch,
				MatchScore:  score,
				Confidence:  conf,
				TotalHeight: s.CurrentHeight(),
			}
		}

		// Commit fixed bands and seed body buffer only after the first scroll match succeeds.
		s.fixedTop = topBand
		s.fixedBottom = botBand
		s.fixedLocked = true
		rowStride := w * 4
		if topBand > 0 {
			s.fixedTopPix = make([]byte, topBand*rowStride)
			copy(s.fixedTopPix, s.firstFrame.Pix[:topBand*rowStride])
		}
		initRows := h - topBand - botBand
		s.bodyPix = make([]byte, initRows*rowStride)
		copy(s.bodyPix, s.firstFrame.Pix[topBand*rowStride:(topBand+initRows)*rowStride])
		s.bodyRows = initRows
	} else {
		dynTop := s.fixedTop
		dynBot := h - s.fixedBottom
		if dynBot-dynTop < max(40, s.opts.MinOverlapPx+8) {
			return StepResult{
				Status:      StepNoMatch,
				TotalHeight: s.CurrentHeight(),
				FixedTop:    s.fixedTop,
				FixedBottom: s.fixedBottom,
			}
		}
		dy, score, conf, ok = matchScrollOffset(s.lastFrame, norm, x0, x1, dynTop, dynBot, s.opts.MinOverlapPx, s.opts.MatchThreshold, s.lastDy)
		if !ok || dy < 2 {
			return StepResult{
				Status:      StepNoMatch,
				MatchScore:  score,
				Confidence:  conf,
				TotalHeight: s.CurrentHeight(),
				FixedTop:    s.fixedTop,
				FixedBottom: s.fixedBottom,
			}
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
			Confidence:  conf,
			TotalHeight: s.CurrentHeight(),
			FixedTop:    s.fixedTop,
			FixedBottom: s.fixedBottom,
		}
	}

	dynTop := s.fixedTop
	dynBot := h - s.fixedBottom
	dynH := dynBot - dynTop
	srcStartY := dynBot - dy
	rowStride := w * 4

	// Refresh seamMargin rows just above srcStartY using norm so any bottom-bar shadow
	// baked at the bottom of the previous frame is cleanly replaced by scrolled-up pixels.
	if s.fixedBottom > 0 && appendRows == dy {
		seamMargin := min(12, (dynH-dy)/4)
		if seamMargin > 0 && s.bodyRows >= seamMargin && srcStartY >= dynTop+seamMargin {
			dstStart := len(s.bodyPix) - seamMargin*rowStride
			srcOff := (srcStartY - seamMargin) * rowStride
			copy(s.bodyPix[dstStart:], norm.Pix[srcOff:srcOff+seamMargin*rowStride])
		}
	}

	s.bodyPix = append(s.bodyPix, norm.Pix[srcStartY*rowStride:(srcStartY+appendRows)*rowStride]...)
	s.bodyRows += appendRows
	s.lastFrame = cloneRGBA(norm)
	s.activeX0, s.activeX1 = x0, x1
	s.lastDy = dy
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
		Confidence:  conf,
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

func detectActiveXSpan(prev, curr *image.RGBA, usableW int) (int, int) {
	if usableW < 64 {
		return 0, usableW
	}
	const binW = 16
	numBins := (usableW + binW - 1) / binW
	if numBins <= 1 {
		return 0, usableW
	}

	h := prev.Bounds().Dy()
	yStart, yEnd := 0, h
	if h >= 120 {
		margin := (h * 8) / 100
		yStart, yEnd = margin, h-margin
	}
	yStep := max(1, (yEnd-yStart)/80)

	binDiff := make([]float64, numBins)
	maxBinDiff := 0.0
	for b := 0; b < numBins; b++ {
		bx0 := b * binW
		bx1 := min(usableW, bx0+binW)
		var sum, cnt int
		for y := yStart; y < yEnd; y += yStep {
			ra := y * prev.Stride
			rb := y * curr.Stride
			for x := bx0; x < bx1; x += 2 {
				pa := ra + x*4
				pb := rb + x*4
				sum += absDiff3(prev.Pix[pa:pa+3], curr.Pix[pb:pb+3])
				cnt++
			}
		}
		if cnt > 0 {
			d := float64(sum) / float64(cnt*3)
			binDiff[b] = d
			if d > maxBinDiff {
				maxBinDiff = d
			}
		}
	}

	if maxBinDiff < 3.0 {
		return 0, usableW
	}

	thresh := math.Max(1.8, maxBinDiff*0.12)
	active := make([]bool, numBins)
	for b := 0; b < numBins; b++ {
		active[b] = binDiff[b] >= thresh
	}
	// Bridge isolated 1-bin gaps flanked by active columns (e.g., narrow column gut/gutter padding).
	bridged := append([]bool(nil), active...)
	for b := 1; b+1 < numBins; b++ {
		if !active[b] && active[b-1] && active[b+1] {
			bridged[b] = true
		}
	}

	bestStart, bestEnd := 0, 0
	for i := 0; i < numBins; {
		if !bridged[i] {
			i++
			continue
		}
		j := i + 1
		for j < numBins && bridged[j] {
			j++
		}
		if j-i > bestEnd-bestStart {
			bestStart, bestEnd = i, j
		}
		i = j
	}

	x0 := bestStart * binW
	x1 := min(usableW, bestEnd*binW)
	if x1-x0 < max(48, usableW/4) {
		return 0, usableW
	}
	return x0, x1
}

func detectProvisionalFixedBands(prev, curr *image.RGBA, x0, x1 int, maxFixedRatio float64) (top, bottom int) {
	h := prev.Bounds().Dy()
	maxBand := int(float64(h) * maxFixedRatio)
	spanW := max(1, x1-x0)
	xStep := max(1, spanW/120)

	rowDiff := make([]float64, h)
	rowEdge := make([]float64, h)
	rowMeanLuma := make([]float64, h)

	for y := 0; y < h; y++ {
		ra := y * prev.Stride
		rb := y * curr.Stride
		var sumDiff, sumEdge, sumLuma, cnt, edgeCnt int
		for x := x0; x < x1; x += xStep {
			pa := ra + x*4
			pb := rb + x*4
			sumDiff += absDiff3(prev.Pix[pa:pa+3], curr.Pix[pb:pb+3])
			la := rgbLuma(prev.Pix[pa : pa+3])
			lb := rgbLuma(curr.Pix[pb : pb+3])
			sumLuma += (la + lb) / 2
			cnt++
			if x+xStep < x1 {
				pa2 := ra + (x+xStep)*4
				pb2 := rb + (x+xStep)*4
				ea := absInt(la - rgbLuma(prev.Pix[pa2:pa2+3]))
				eb := absInt(lb - rgbLuma(curr.Pix[pb2:pb2+3]))
				if ea > eb {
					sumEdge += ea
				} else {
					sumEdge += eb
				}
				edgeCnt++
			}
		}
		if cnt > 0 {
			rowDiff[y] = float64(sumDiff) / float64(cnt*3)
			rowMeanLuma[y] = float64(sumLuma) / float64(cnt)
		}
		if edgeCnt > 0 {
			rowEdge[y] = float64(sumEdge) / float64(edgeCnt)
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

	// Estimate body median luma so uniform white/dark blank padding doesn't false-lock.
	medLo, medHi := candTop, h-candBot
	if medHi-medLo < 32 {
		medLo, medHi = 0, h
	}
	bodyMedian := histogramMedian(rowMeanLuma[medLo:medHi])
	isTexturedChrome := func(y int) bool {
		return rowEdge[y] >= 2.2 || math.Abs(rowMeanLuma[y]-bodyMedian) >= 6.0
	}

	for candTop > 0 && !isTexturedChrome(candTop-1) {
		candTop--
	}
	for candBot > 0 && !isTexturedChrome(h-candBot) {
		candBot--
	}

	if candTop <= 2 {
		candTop = 0
	}
	if candBot <= 2 {
		candBot = 0
	}
	if h-candTop-candBot < max(96, h/3) {
		return 0, 0
	}
	return candTop, candBot
}

func refineFixedBandsWithShiftProof(prev, curr *image.RGBA, x0, x1, candTop, candBot, dy int) (top, bottom int) {
	h := prev.Bounds().Dy()
	top, bottom = candTop, candBot
	for top > 0 && top+dy < h && rowMeanDiffX(curr, top-1, prev, top-1+dy, x0, x1) < 2.5 {
		top--
	}
	for bottom > 0 && h-bottom-dy >= 0 && rowMeanDiffX(prev, h-bottom, curr, h-bottom-dy, x0, x1) < 2.5 {
		bottom--
	}
	if top <= 2 {
		top = 0
	}
	if bottom <= 2 {
		bottom = 0
	}
	if h-top-bottom < max(96, h/3) {
		return 0, 0
	}
	return top, bottom
}

func rowMeanDiffX(a *image.RGBA, ya int, b *image.RGBA, yb int, x0, x1 int) float64 {
	xStep := max(1, (x1-x0)/120)
	ra := ya * a.Stride
	rb := yb * b.Stride
	var sum, cnt int
	for x := x0; x < x1; x += xStep {
		pa := ra + x*4
		pb := rb + x*4
		sum += absDiff3(a.Pix[pa:pa+3], b.Pix[pb:pb+3])
		cnt++
	}
	if cnt == 0 {
		return 0
	}
	return float64(sum) / float64(cnt*3)
}

func histogramMedian(vals []float64) float64 {
	if len(vals) == 0 {
		return 255
	}
	var hist [256]int
	for _, v := range vals {
		idx := clampInt(int(math.Round(v)), 0, 255)
		hist[idx]++
	}
	target := len(vals) / 2
	acc := 0
	for i := 0; i < 256; i++ {
		acc += hist[i]
		if acc > target {
			return float64(i)
		}
	}
	return 255
}

type dyCandidate struct {
	dy    int
	score float64
}

func matchScrollOffset(prev, curr *image.RGBA, x0, x1, dynTop, dynBot, minOverlap int, threshold float64, lastDy int) (dy int, score float64, confidence float64, ok bool) {
	dynH := dynBot - dynTop
	if dynH < 40 {
		return 0, 1, 0, false
	}
	effMinOverlap := clampInt(dynH/6, min(minOverlap, dynH/3), 80)
	maxDy := dynH - effMinOverlap
	if maxDy < 4 {
		return 0, 1, 0, false
	}

	const sigK = 64
	spanW := max(1, x1-x0)
	var cols [sigK]int
	for k := 0; k < sigK; k++ {
		cols[k] = x0 + (k*spanW)/sigK
		if cols[k] >= x1 {
			cols[k] = x1 - 1
		}
	}

	prevSig := make([][sigK]uint8, dynH)
	currSig := make([][sigK]uint8, dynH)
	rowEnergy := make([]int, dynH)
	for r := 0; r < dynH; r++ {
		y := dynTop + r
		rp := y * prev.Stride
		rc := y * curr.Stride
		e := 0
		var prevL, currL int
		for k := 0; k < sigK; k++ {
			pp := rp + cols[k]*4
			pc := rc + cols[k]*4
			lp := rgbLuma(prev.Pix[pp : pp+3])
			lc := rgbLuma(curr.Pix[pc : pc+3])
			prevSig[r][k] = uint8(lp)
			currSig[r][k] = uint8(lc)
			if k > 0 {
				e += absInt(lp-prevL) + absInt(lc-currL)
			}
			prevL, currL = lp, lc
		}
		rowEnergy[r] = e
	}

	// Stage 1: Exhaustive coarse scan across all dy in [2..maxDy] using up to 32 high-energy strata rows.
	coarse := make([]dyCandidate, 0, maxDy/2+2)
	for candDy := 2; candDy <= maxDy; candDy += 2 {
		cErr := coarseMatchScore(prevSig, currSig, rowEnergy, dynH, candDy)
		coarse = append(coarse, dyCandidate{dy: candDy, score: cErr})
	}
	sort.Slice(coarse, func(i, j int) bool {
		if coarse[i].score != coarse[j].score {
			return coarse[i].score < coarse[j].score
		}
		return coarse[i].dy < coarse[j].dy
	})

	peaks := make([]int, 0, 10)
	for _, c := range coarse {
		farEnough := true
		for _, p := range peaks {
			if absInt(p-c.dy) < 4 {
				farEnough = false
				break
			}
		}
		if farEnough {
			peaks = append(peaks, c.dy)
			if len(peaks) == 10 {
				break
			}
		}
	}

	// Stage 2: Fine pixel refinement around top peaks with ZNCC, foreground agreement, and seam L1.
	bestDy := 0
	bestScore := math.Inf(1)
	seen := make(map[int]bool, len(peaks)*7+12)
	xStep := max(1, spanW/112)

	consider := func(candDy, maxRows int) {
		if candDy < 2 || candDy > maxDy || seen[candDy] {
			return
		}
		seen[candDy] = true
		candScore, valid := fineVerifyCandidate(prev, curr, x0, x1, xStep, dynTop, dynBot, candDy, maxRows, threshold)
		if !valid {
			return
		}
		if bestDy == 0 {
			bestDy, bestScore = candDy, candScore
			return
		}
		diff := candScore - bestScore
		if diff < -0.0002 {
			bestDy, bestScore = candDy, candScore
		} else if math.Abs(diff) <= 0.0002 {
			if lastDy >= 32 {
				dNew := absInt(candDy - lastDy)
				dBest := absInt(bestDy - lastDy)
				if dNew < dBest || (dNew == dBest && candDy < bestDy) {
					bestDy, bestScore = candDy, candScore
				}
			} else if candDy < bestDy {
				bestDy, bestScore = candDy, candScore
			}
		}
	}

	for _, peak := range peaks {
		for off := -3; off <= 3; off++ {
			consider(peak+off, 160)
		}
	}

	// Stage 3: Dense row-by-row (maxRows = ovH) polish around winning offset to eliminate any grid aliasing.
	if bestDy >= 2 {
		center := bestDy
		bestDy, bestScore = 0, math.Inf(1)
		clear(seen)
		for off := -5; off <= 5; off++ {
			candDy := center + off
			if candDy >= 2 && candDy <= maxDy {
				consider(candDy, dynH)
			}
		}
	}

	if bestDy < 2 || math.IsInf(bestScore, 1) {
		return 0, bestScore, 0, false
	}
	conf := clampFloat(1.0-bestScore/math.Max(threshold, 0.055), 0, 1)
	return bestDy, bestScore, conf, true
}

func coarseMatchScore(prevSig, currSig [][64]uint8, rowEnergy []int, dynH, dy int) float64 {
	ovH := dynH - dy
	if ovH <= 0 {
		return 2
	}
	buckets := min(48, ovH)
	var sumP, sumC, sumPP, sumCC, sumPC, l1Sum float64
	var samples int

	for b := 0; b < buckets; b++ {
		rStart := (b * ovH) / buckets
		rEnd := ((b + 1) * ovH) / buckets
		bestR := (rStart + rEnd) / 2
		bestE := -1
		for r := rStart; r < rEnd; r++ {
			e := rowEnergy[dy+r] + rowEnergy[r]
			if e > bestE {
				bestE = e
				bestR = r
			}
		}

		sp := &prevSig[dy+bestR]
		sc := &currSig[bestR]
		for k := 0; k < 64; k++ {
			vp := float64(sp[k])
			vc := float64(sc[k])
			sumP += vp
			sumC += vc
			sumPP += vp * vp
			sumCC += vc * vc
			sumPC += vp * vc
			l1Sum += math.Abs(vp - vc)
			samples++
		}
	}

	if samples == 0 {
		return 2
	}
	n := float64(samples)
	l1 := l1Sum / (n * 255.0)
	varP := sumPP - (sumP*sumP)/n
	varC := sumCC - (sumC*sumC)/n
	var ncc float64
	if varP > n*4.0 && varC > n*4.0 {
		denom := math.Sqrt(varP * varC)
		if denom > 1e-6 {
			ncc = (sumPC - (sumP*sumC)/n) / denom
		}
	} else {
		// Low-variance content: reward near-zero L1 difference directly.
		ncc = clampFloat(1.0-l1*12.0, 0, 1)
	}
	ncc = clampFloat(ncc, 0, 1)
	return (1.0-ncc)*0.6 + l1*2.5
}

func fineVerifyCandidate(prev, curr *image.RGBA, x0, x1, xStep, dynTop, dynBot, dy, maxRows int, threshold float64) (float64, bool) {
	ovH := (dynBot - dynTop) - dy
	if ovH <= 0 {
		return 1, false
	}

	if maxRows <= 0 {
		maxRows = 160
	}
	rows := min(maxRows, ovH)
	var (
		rgbSum, fgTotal, fgMatch, samples int
		sumP, sumC, sumPP, sumCC, sumPC   float64
	)

	for i := 0; i < rows; i++ {
		r := (i * ovH) / rows
		ya := dynTop + dy + r
		yb := dynTop + r
		ra := ya * prev.Stride
		rb := yb * curr.Stride
		prevLP, prevLC := 0, 0
		firstX := true
		for x := x0; x < x1; x += xStep {
			pa := ra + x*4
			pb := rb + x*4
			d := absDiff3(prev.Pix[pa:pa+3], curr.Pix[pb:pb+3])
			rgbSum += d

			lp := rgbLuma(prev.Pix[pa : pa+3])
			lc := rgbLuma(curr.Pix[pb : pb+3])
			fp := float64(lp)
			fc := float64(lc)
			sumP += fp
			sumC += fc
			sumPP += fp * fp
			sumCC += fc * fc
			sumPC += fp * fc
			samples++

			if !firstX {
				if absInt(lp-prevLP) >= 10 || absInt(lc-prevLC) >= 10 {
					fgTotal++
					if d <= 24*3 {
						fgMatch++
					}
				}
			}
			prevLP, prevLC = lp, lc
			firstX = false
		}
	}

	if samples == 0 {
		return 1, false
	}
	n := float64(samples)
	rgbL1 := float64(rgbSum) / (n * 3.0 * 255.0)
	if rgbL1 > threshold {
		return 1, false
	}

	seamH := min(28, ovH)
	seamL1 := overlapSeamError(prev, curr, dynTop, dynBot, dy, seamH, x0, x1, xStep)
	seamLimit := math.Max(threshold*1.35, 0.075)
	if seamL1 > seamLimit {
		return 1, false
	}

	meanP := sumP / n
	meanC := sumC / n
	varP := math.Max(0, sumPP/n-meanP*meanP)
	varC := math.Max(0, sumCC/n-meanC*meanC)
	stdP := math.Sqrt(varP)
	stdC := math.Sqrt(varC)

	var zncc float64
	if stdP >= 4.0 && stdC >= 4.0 {
		cov := sumPC/n - meanP*meanC
		zncc = cov / (stdP * stdC)
		if zncc < 0.86 {
			return 1, false
		}
		if rgbL1 > 0.012 {
			fgAgree := 1.0
			if fgTotal >= 12 {
				fgAgree = float64(fgMatch) / float64(fgTotal)
			}
			if zncc < 0.90 || fgAgree < 0.72 {
				return 1, false
			}
		}
	} else {
		if rgbL1 > 0.004 || seamL1 > 0.004 {
			return 1, false
		}
		zncc = clampFloat(1.0-rgbL1*20.0, 0, 1)
	}

	znccClamped := clampFloat(zncc, 0, 1)
	score := 0.55*rgbL1 + 0.25*seamL1 + 0.20*(1.0-znccClamped)
	return score, true
}

func overlapSeamError(prev, curr *image.RGBA, dynTop, dynBot, dy, seamH, x0, x1, xStep int) float64 {
	if seamH <= 0 {
		return 1
	}
	stepY := max(1, seamH/14)
	var sum, cnt int
	for y := 0; y < seamH; y += stepY {
		ya := (dynBot - seamH) + y
		yb := (dynBot - dy - seamH) + y
		if ya < dynTop || yb < dynTop {
			continue
		}
		ra := ya * prev.Stride
		rb := yb * curr.Stride
		for x := x0; x < x1; x += xStep {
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

func rgbLuma(p []byte) int {
	return (int(p[0])*77 + int(p[1])*150 + int(p[2])*29) >> 8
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

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
