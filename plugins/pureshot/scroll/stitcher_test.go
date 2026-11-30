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
