package scroll

import (
	"image"
	"image/color"
	"math"
	"testing"
)

func makeRichDocument(w, totalH, seed int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, totalH))
	for y := 0; y < totalH; y++ {
		band := y / 28
		bg := uint8(244)
		if band%2 == 1 {
			bg = 236
		}
		for x := 0; x < w; x++ {
			r, g, b := bg, bg+2, uint8(min(255, int(bg)+5))
			// Distinct asymmetric vertical+horizontal pattern blocks per row so every offset has unique signature.
			if x >= 18 && x < w-30 {
				if y%28 >= 6 && y%28 <= 20 {
					sig := (band*37 + x*7 + seed*13) % 97
					if sig < 26 && x%11 < 7 {
						r = uint8(35 + (band*29)%140)
						g = uint8(60 + (band*53)%150)
						b = uint8(130 + (band*71)%120)
					}
				}
				// Progress bar / badge every 70px whose width varies uniquely by row band
				if y%70 >= 22 && y%70 <= 36 {
					barLen := 40 + ((band * 61) % (w - 110))
					if x >= 24 && x < 24+barLen {
						r, g, b = 59, 130, 246
					}
				}
			}
			if y%28 == 0 {
				r, g, b = 210, 214, 224
			}
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	return img
}

func cropViewport(doc *image.RGBA, scrollY, viewH, stickyTop, stickyBot int, scrollbar bool) *image.RGBA {
	w := doc.Bounds().Dx()
	out := image.NewRGBA(image.Rect(0, 0, w, viewH))
	for y := 0; y < viewH; y++ {
		for x := 0; x < w; x++ {
			if stickyTop > 0 && y < stickyTop {
				// Fixed dark navigation bar with text-like accent pills
				c := color.RGBA{R: 22, G: 26, B: 36, A: 255}
				if y >= stickyTop-2 {
					c = color.RGBA{R: 59, G: 130, B: 246, A: 255}
				} else if x >= 20 && x < 110 && y >= 16 && y <= stickyTop-16 {
					c = color.RGBA{R: 226, G: 232, B: 240, A: 255}
				}
				out.SetRGBA(x, y, c)
				continue
			}
			if stickyBot > 0 && y >= viewH-stickyBot {
				c := color.RGBA{R: 26, G: 31, B: 42, A: 255}
				if y <= viewH-stickyBot+1 {
					c = color.RGBA{R: 100, G: 116, B: 139, A: 255}
				} else if x >= w-120 && x < w-24 && y >= viewH-stickyBot+10 && y < viewH-10 {
					c = color.RGBA{R: 59, G: 130, B: 246, A: 255}
				}
				out.SetRGBA(x, y, c)
				continue
			}
			if scrollbar && x >= w-14 {
				// Simulate a moving scrollbar thumb on the right margin
				thumbTop := stickyTop + int(float64(scrollY)/float64(max(1, doc.Bounds().Dy()-viewH))*float64(viewH-stickyTop-stickyBot-50))
				c := color.RGBA{R: 230, G: 232, B: 238, A: 255}
				if y >= thumbTop && y < thumbTop+50 {
					c = color.RGBA{R: 148, G: 163, B: 184, A: 255}
				}
				out.SetRGBA(x, y, c)
				continue
			}
			srcY := scrollY + y
			if srcY < doc.Bounds().Dy() {
				out.SetRGBA(x, y, doc.RGBAAt(x, srcY))
			}
		}
	}
	return out
}

func meanAbsChannelDiff(a, b *image.RGBA, usableW int) float64 {
	if a == nil || b == nil || a.Bounds().Dx() != b.Bounds().Dx() || a.Bounds().Dy() != b.Bounds().Dy() {
		return math.Inf(1)
	}
	var sum, cnt int
	for y := 0; y < a.Bounds().Dy(); y++ {
		for x := 0; x < usableW; x++ {
			ca := a.RGBAAt(x, y)
			cb := b.RGBAAt(x, y)
			sum += absInt(int(ca.R)-int(cb.R)) + absInt(int(ca.G)-int(cb.G)) + absInt(int(ca.B)-int(cb.B))
			cnt += 3
		}
	}
	return float64(sum) / float64(cnt)
}

func TestStitcherSyntheticTallPage(t *testing.T) {
	const w, totalH, viewH = 480, 2400, 520
	doc := makeRichDocument(w, totalH, 1)

	st := NewStitcher(DefaultOptions())
	scrollY := 0
	res0 := st.AddFrame(cropViewport(doc, scrollY, viewH, 0, 0, false))
	if res0.Status != StepInitial || res0.TotalHeight != viewH {
		t.Fatalf("initial frame = %+v", res0)
	}

	steps := []int{110, 175, 95, 210, 140, 185, 130, 165, 200, 190, 160, 120}
	for _, delta := range steps {
		if scrollY >= totalH-viewH {
			break
		}
		scrollY = min(totalH-viewH, scrollY+delta)
		res := st.AddFrame(cropViewport(doc, scrollY, viewH, 0, 0, false))
		if res.Status != StepAppended {
			t.Fatalf("scrollY=%d expected StepAppended, got %+v", scrollY, res)
		}
	}

	got := st.Result()
	if got == nil || got.Bounds().Dy() != totalH {
		t.Fatalf("stitched height = %d, want %d", got.Bounds().Dy(), totalH)
	}
	diff := meanAbsChannelDiff(got, doc, w)
	if diff > 0.5 {
		t.Fatalf("mean pixel diff = %.3f, want <= 0.5", diff)
	}
}

func TestStitcherStickyHeaderFooterAndScrollbar(t *testing.T) {
	const w, totalH, viewH = 480, 2000, 520
	const stickyTop, stickyBot = 56, 48
	doc := makeRichDocument(w, totalH, 7)

	st := NewStitcher(DefaultOptions())
	scrollY := 0
	st.AddFrame(cropViewport(doc, scrollY, viewH, stickyTop, stickyBot, true))

	for scrollY < totalH-viewH {
		scrollY = min(totalH-viewH, scrollY+145)
		res := st.AddFrame(cropViewport(doc, scrollY, viewH, stickyTop, stickyBot, true))
		if res.Status != StepAppended {
			t.Fatalf("scrollY=%d expected StepAppended, got %+v", scrollY, res)
		}
		if res.FixedTop != stickyTop || res.FixedBottom != stickyBot {
			t.Fatalf("detected fixedTop=%d fixedBottom=%d, want %d/%d", res.FixedTop, res.FixedBottom, stickyTop, stickyBot)
		}
	}

	got := st.Result()
	if got == nil || got.Bounds().Dy() != totalH {
		t.Fatalf("stitched height = %d, want %d", got.Bounds().Dy(), totalH)
	}
	// Body area [stickyTop .. totalH-stickyBot) excluding right scrollbar margin should match doc identically.
	var bodyDiff, cnt int
	for y := stickyTop; y < totalH-stickyBot; y++ {
		for x := 0; x < w-20; x++ {
			ca := got.RGBAAt(x, y)
			cb := doc.RGBAAt(x, y)
			bodyDiff += absInt(int(ca.R)-int(cb.R)) + absInt(int(ca.G)-int(cb.G)) + absInt(int(ca.B)-int(cb.B))
			cnt += 3
		}
	}
	meanBodyDiff := float64(bodyDiff) / float64(cnt)
	if meanBodyDiff > 0.5 {
		t.Fatalf("sticky stitched body diff = %.3f, want <= 0.5", meanBodyDiff)
	}
}

func TestStitcherBottomDetectionAndMaxHeight(t *testing.T) {
	const w, totalH, viewH = 400, 1100, 480
	doc := makeRichDocument(w, totalH, 3)

	st := NewStitcher(DefaultOptions())
	st.AddFrame(cropViewport(doc, 0, viewH, 0, 0, false))
	st.AddFrame(cropViewport(doc, 160, viewH, 0, 0, false))
	st.AddFrame(cropViewport(doc, 320, viewH, 0, 0, false))
	last := cropViewport(doc, totalH-viewH, viewH, 0, 0, false)
	st.AddFrame(last)

	for i := 1; i <= 3; i++ {
		res := st.AddFrame(last)
		if res.Status != StepUnchanged {
			t.Fatalf("duplicate frame %d status = %v, want StepUnchanged", i, res.Status)
		}
		if st.UnchangedCount() != i {
			t.Fatalf("UnchangedCount = %d, want %d", st.UnchangedCount(), i)
		}
	}

	// Test MaxHeight cap
	opts := DefaultOptions()
	opts.MaxHeight = 700
	capped := NewStitcher(opts)
	capped.AddFrame(cropViewport(doc, 0, viewH, 0, 0, false))
	capped.AddFrame(cropViewport(doc, 150, viewH, 0, 0, false))
	r2 := capped.AddFrame(cropViewport(doc, 300, viewH, 0, 0, false))
	if r2.Status != StepMaxHeight || capped.CurrentHeight() != 700 {
		t.Fatalf("MaxHeight enforcement: status=%v height=%d", r2.Status, capped.CurrentHeight())
	}
}

func TestStitcherRepeatingRowsAndNoise(t *testing.T) {
	const w, totalH, viewH = 420, 1500, 460
	doc := makeRichDocument(w, totalH, 11)

	// Add subtle 1-2 LSB compression/font anti-aliasing noise to every frame.
	noisyViewport := func(scrollY int, salt int) *image.RGBA {
		f := cropViewport(doc, scrollY, viewH, 0, 0, false)
		for y := 0; y < viewH; y += 3 {
			for x := 0; x < w-20; x += 5 {
				c := f.RGBAAt(x, y)
				if (x+y+salt)%2 == 0 && c.R < 252 {
					c.R += 2
				}
				f.SetRGBA(x, y, c)
			}
		}
		return f
	}

	st := NewStitcher(DefaultOptions())
	scrollY := 0
	st.AddFrame(noisyViewport(scrollY, 0))
	for i := 1; scrollY < totalH-viewH; i++ {
		scrollY = min(totalH-viewH, scrollY+118)
		res := st.AddFrame(noisyViewport(scrollY, i))
		if res.Status != StepAppended {
			t.Fatalf("noisy step %d status=%v score=%.4f", i, res.Status, res.MatchScore)
		}
	}
	if st.CurrentHeight() != totalH {
		t.Fatalf("noisy height = %d, want %d", st.CurrentHeight(), totalH)
	}
}

func TestStitcherPreviewThumbnail(t *testing.T) {
	doc := makeRichDocument(640, 2400, 5)
	st := NewStitcher(DefaultOptions())
	st.AddFrame(cropViewport(doc, 0, 500, 0, 0, false))
	st.AddFrame(cropViewport(doc, 220, 500, 0, 0, false))
	st.AddFrame(cropViewport(doc, 440, 500, 0, 0, false))

	thumb := st.PreviewThumbnail(240, 190)
	if thumb == nil {
		t.Fatal("PreviewThumbnail returned nil")
	}
	if thumb.Bounds().Dx() > 240 || thumb.Bounds().Dy() > 190 || thumb.Bounds().Dx() < 20 || thumb.Bounds().Dy() < 20 {
		t.Fatalf("unexpected thumbnail size: %v", thumb.Bounds())
	}
}

func makeWhiteTextDoc(w, totalH, seed int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, totalH))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i+0] = 250
		img.Pix[i+1] = 252
		img.Pix[i+2] = 255
		img.Pix[i+3] = 255
	}
	const lineH = 22
	numLines := totalH / lineH
	for line := 0; line < numLines; line++ {
		if line%9 == 0 {
			// Paragraph spacing
			continue
		}
		y0 := line*lineH + 6
		y1 := min(totalH, y0+9)
		lineSpan := 140 + ((line*67 + seed*31) % max(40, w-190))
		x := 28
		for word := 0; x < 28+lineSpan && x < w-28; word++ {
			wordW := 14 + ((line*29 + word*43 + seed*17) % 34)
			gapW := 7 + ((line*13 + word*11) % 8)
			ink := color.RGBA{R: 34, G: 38, B: 46, A: 255}
			if (line*7+word+seed)%19 == 0 {
				ink = color.RGBA{R: 37, G: 99, B: 235, A: 255}
			}
			for y := y0; y < y1; y++ {
				for xx := x; xx < min(w-24, x+wordW); xx++ {
					img.SetRGBA(xx, y, ink)
				}
			}
			x += wordW + gapW
		}
	}
	return img
}

func TestStitcherWhiteTextPageRejectsFalseMatch(t *testing.T) {
	const w, totalH, viewH = 560, 2600, 520
	doc := makeWhiteTextDoc(w, totalH, 3)

	st := NewStitcher(DefaultOptions())
	scrollY := 0
	st.AddFrame(cropViewport(doc, scrollY, viewH, 0, 0, false))

	steps := []int{90, 190, int(0.75 * viewH), 160, 240, 390, 280}
	for _, delta := range steps {
		if scrollY >= totalH-viewH {
			break
		}
		scrollY = min(totalH-viewH, scrollY+delta)
		res := st.AddFrame(cropViewport(doc, scrollY, viewH, 0, 0, false))
		if res.Status != StepAppended {
			t.Fatalf("white text scrollY=%d delta=%d expected StepAppended, got %+v", scrollY, delta, res)
		}
	}

	gotH := st.CurrentHeight()
	gotCount := st.FrameCount()

	// Unrelated white-text screen with similar ink density MUST be rejected.
	unrelated := makeWhiteTextDoc(w, 900, 777)
	badRes := st.AddFrame(cropViewport(unrelated, 120, viewH, 0, 0, false))
	if badRes.Status != StepNoMatch {
		t.Fatalf("expected unrelated white text page to return StepNoMatch, got %+v", badRes)
	}
	if st.CurrentHeight() != gotH || st.FrameCount() != gotCount {
		t.Fatalf("Stitcher state mutated after StepNoMatch: height=%d->%d count=%d->%d",
			gotH, st.CurrentHeight(), gotCount, st.FrameCount())
	}

	// Disjoint jump with zero overlap on same doc must also return StepNoMatch.
	st2 := NewStitcher(DefaultOptions())
	st2.AddFrame(cropViewport(doc, 0, viewH, 0, 0, false))
	if jumpRes := st2.AddFrame(cropViewport(doc, totalH-viewH, viewH, 0, 0, false)); jumpRes.Status != StepNoMatch {
		t.Fatalf("expected zero-overlap jump to return StepNoMatch, got %+v", jumpRes)
	}
}

func TestStitcherDarkIDEWithStaticLeftSidebar(t *testing.T) {
	const w, totalH, viewH = 720, 2200, 540
	const sidebarW, stickyTop = 216, 44

	// Scrolling dark code editor buffer on right side [sidebarW..w).
	codeDoc := image.NewRGBA(image.Rect(0, 0, w, totalH))
	for y := 0; y < totalH; y++ {
		for x := 0; x < w; x++ {
			codeDoc.SetRGBA(x, y, color.RGBA{R: 15, G: 20, B: 28, A: 255})
		}
	}
	for line := 0; line < totalH/20; line++ {
		y0 := line*20 + 5
		y1 := min(totalH, y0+9)
		indent := sidebarW + 24 + ((line*23)%4)*18
		for seg := 0; seg < 4; seg++ {
			segW := 28 + ((line*19 + seg*41) % 72)
			col := color.RGBA{R: 125, G: 211, B: 252, A: 255}
			switch (line + seg) % 3 {
			case 1:
				col = color.RGBA{R: 196, G: 181, B: 253, A: 255}
			case 2:
				col = color.RGBA{R: 134, G: 239, B: 172, A: 255}
			}
			for y := y0; y < y1; y++ {
				for x := indent; x < min(w-32, indent+segW); x++ {
					codeDoc.SetRGBA(x, y, col)
				}
			}
			indent += segW + 12
		}
	}

	makeIDEFrame := func(scrollY int) *image.RGBA {
		out := cropViewport(codeDoc, scrollY, viewH, stickyTop, 0, true)
		// Paint static 30%-width left explorer sidebar below top bar.
		for y := stickyTop; y < viewH; y++ {
			for x := 0; x < sidebarW; x++ {
				c := color.RGBA{R: 24, G: 29, B: 39, A: 255}
				if x == sidebarW-1 {
					c = color.RGBA{R: 48, G: 56, B: 70, A: 255}
				} else if y%24 >= 8 && y%24 <= 14 && x >= 18 && x < 70+((y/24*37)%110) {
					c = color.RGBA{R: 148, G: 163, B: 184, A: 255}
				}
				out.SetRGBA(x, y, c)
			}
		}
		return out
	}

	st := NewStitcher(DefaultOptions())
	scrollY := 0
	st.AddFrame(makeIDEFrame(scrollY))
	for scrollY < totalH-viewH {
		scrollY = min(totalH-viewH, scrollY+180)
		res := st.AddFrame(makeIDEFrame(scrollY))
		if res.Status != StepAppended {
			t.Fatalf("IDE scrollY=%d expected StepAppended, got %+v", scrollY, res)
		}
	}

	ax0, _ := st.ActiveSpan()
	if ax0 < sidebarW-16 {
		t.Fatalf("expected ActiveSpan to skip 30%% static sidebar (%dpx), got x0=%d", sidebarW, ax0)
	}
	fixTop, _ := st.FixedBands()
	if fixTop != stickyTop {
		t.Fatalf("expected FixedBands top=%d, got %d", stickyTop, fixTop)
	}
	got := st.Result()
	if got == nil || got.Bounds().Dy() != totalH {
		t.Fatalf("IDE stitched height = %d, want %d", got.Bounds().Dy(), totalH)
	}
	var diff, cnt int
	for y := stickyTop; y < totalH; y++ {
		for x := sidebarW + 4; x < w-22; x++ {
			ca := got.RGBAAt(x, y)
			cb := codeDoc.RGBAAt(x, y)
			diff += absInt(int(ca.R)-int(cb.R)) + absInt(int(ca.G)-int(cb.G)) + absInt(int(ca.B)-int(cb.B))
			cnt += 3
		}
	}
	if mean := float64(diff) / float64(cnt); mean > 0.5 {
		t.Fatalf("IDE right-pane body mean diff = %.3f, want <= 0.5", mean)
	}
}

func TestStitcherBlankTopAndBottomMarginsDoNotFalseLock(t *testing.T) {
	const w, viewH, totalH = 500, 520, 1900
	base := makeWhiteTextDoc(w, totalH, 19)
	// Clear 0..160 (top margin across Frames 1-2) and 380..560 (bottom margin across Frames 1-2).
	clearBand := func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := 0; x < w; x++ {
				base.SetRGBA(x, y, color.RGBA{R: 250, G: 252, B: 255, A: 255})
			}
		}
	}
	clearBand(0, 160)
	clearBand(380, 560)

	st := NewStitcher(DefaultOptions())
	st.AddFrame(cropViewport(base, 0, viewH, 0, 0, false))
	r1 := st.AddFrame(cropViewport(base, 18, viewH, 0, 0, false))
	if r1.Status != StepAppended || r1.DeltaY != 18 {
		t.Fatalf("step 1 status = %+v, want DeltaY=18", r1)
	}
	fixTop, fixBot := st.FixedBands()
	if fixTop != 0 || fixBot != 0 {
		t.Fatalf("blank uniform top/bottom margins false-locked as fixed=(%d,%d), want (0,0)", fixTop, fixBot)
	}
	scrollY := 18
	for scrollY < totalH-viewH {
		nextY := min(totalH-viewH, scrollY+170)
		wantDy := nextY - scrollY
		res := st.AddFrame(cropViewport(base, nextY, viewH, 0, 0, false))
		if res.Status != StepAppended || res.DeltaY != wantDy {
			t.Fatalf("scrollY=%d->%d (wantDy=%d) got %+v", scrollY, nextY, wantDy, res)
		}
		scrollY = nextY
	}
	got := st.Result()
	if got == nil || got.Bounds().Dy() != totalH {
		t.Fatalf("stitched height = %d, want %d", got.Bounds().Dy(), totalH)
	}
	if d := meanAbsChannelDiff(got, base, w); d > 0.5 {
		t.Fatalf("blank margins stitch mean diff = %.3f, want <= 0.5", d)
	}
}

func TestStitcherLargeScrollStepAndOvershootBacktrackRecovery(t *testing.T) {
	const w, viewH, totalH = 520, 600, 2200
	doc := makeWhiteTextDoc(w, totalH, 42)

	// Single 78%-viewport scroll step must succeed directly.
	st := NewStitcher(DefaultOptions())
	st.AddFrame(cropViewport(doc, 0, viewH, 0, 0, false))
	bigStep := int(0.78 * viewH) // 468px out of 600px
	res := st.AddFrame(cropViewport(doc, bigStep, viewH, 0, 0, false))
	if res.Status != StepAppended || res.DeltaY != bigStep {
		t.Fatalf("78%% viewport jump expected StepAppended dy=%d, got %+v", bigStep, res)
	}

	// Pre-lock overshoot beyond viewport -> StepNoMatch without locking -> backtrack succeeds.
	st2 := NewStitcher(DefaultOptions())
	st2.AddFrame(cropViewport(doc, 0, 500, 0, 0, false))
	overRes := st2.AddFrame(cropViewport(doc, 680, 500, 0, 0, false))
	if overRes.Status != StepNoMatch || st2.CurrentHeight() != 500 {
		t.Fatalf("overshoot before lock = %+v (height=%d), want StepNoMatch & height=500", overRes, st2.CurrentHeight())
	}
	backRes := st2.AddFrame(cropViewport(doc, 310, 500, 0, 0, false))
	if backRes.Status != StepAppended || backRes.TotalHeight != 810 {
		t.Fatalf("backtrack recovery = %+v, want StepAppended totalH=810", backRes)
	}
	nextRes := st2.AddFrame(cropViewport(doc, 620, 500, 0, 0, false))
	if nextRes.Status != StepAppended || nextRes.TotalHeight != 1120 {
		t.Fatalf("post-recovery continue = %+v, want totalH=1120", nextRes)
	}
}
