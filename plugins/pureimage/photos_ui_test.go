package pureimage

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
)

func compositeOverMicaBackdrop(fg *image.RGBA, dark bool) *image.RGBA {
	b := fg.Bounds()
	out := image.NewRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		ty := float64(y-b.Min.Y) / float64(max(1, b.Dy()-1))
		for x := b.Min.X; x < b.Max.X; x++ {
			tx := float64(x-b.Min.X) / float64(max(1, b.Dx()-1))
			if dark {
				r := uint8(24 + 14*tx + 6*ty)
				g := uint8(28 + 16*tx + 8*ty)
				bl := uint8(38 + 24*tx + 12*ty)
				out.SetRGBA(x, y, color.RGBA{R: r, G: g, B: bl, A: 255})
			} else {
				r := uint8(232 + 12*(1-tx) + 6*(1-ty))
				g := uint8(238 + 10*(1-tx) + 6*(1-ty))
				bl := uint8(248 + 6*(1-tx))
				out.SetRGBA(x, y, color.RGBA{R: r, G: g, B: bl, A: 255})
			}
		}
	}
	draw.Draw(out, b, fg, b.Min, draw.Over)
	return out
}

func renderShowcasePortrait(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		ty := float64(y) / float64(h)
		for x := 0; x < w; x++ {
			tx := float64(x) / float64(w)

			// Left warm architectural wooden lattice screen + right cool slate gallery wall
			var r, g, b float64
			if tx < 0.54 {
				// Crisp vertical wooden frame panels & latticework
				r, g, b = 114, 78, 48
				grain := math.Sin(tx*140+math.Sin(ty*18)*2.0)*9 + math.Sin(ty*45)*4
				r += grain
				g += grain * 0.72
				b += grain * 0.48
				// Inner recessed dark slate pane behind lattice
				inPane := tx > 0.08 && tx < 0.46 && ty > 0.06 && ty < 0.62
				if inPane {
					// Crisp geometric lattice bars
					barX := math.Mod(tx*26, 1.0)
					barY := math.Mod(ty*34, 1.0)
					if barX > 0.14 && barX < 0.86 && barY > 0.14 && barY < 0.86 {
						r, g, b = 52, 62, 68
						// Subtle warm sunlit edge on right of each opening
						r += (1 - ty) * 14
						g += (1 - ty) * 16
						b += (1 - ty) * 18
					} else {
						r, g, b = 132, 92, 56
					}
				}
				// Crisp dark vertical trim border at x = 0.54
				if tx > 0.50 {
					r, g, b = 94, 64, 38
				}
			} else {
				// Textured cool slate-teal studio plaster wall
				tex := math.Sin(tx*65)*math.Cos(ty*52)*5 + math.Sin((tx+ty)*110)*3
				r = 76 + (1-ty)*18 + tex
				g = 98 + (1-ty)*16 + tex
				b = 104 + (1-ty)*14 + tex
			}

			// Crisp ivory circular hand-fan / moon medallion in upper-center
			fx := (tx - 0.48) * float64(w)
			fy := (ty - 0.42) * float64(h)
			fdist := math.Sqrt(fx*fx + fy*fy)
			rad := float64(w) * 0.21
			if fdist < rad {
				// Soft silk fan surface with delicate radial ribs
				angle := math.Atan2(fy, fx)
				rib := math.Pow(math.Abs(math.Sin(angle*12)), 14) * 18
				r = 236 - rib - (fdist/rad)*16
				g = 228 - rib - (fdist/rad)*18
				b = 208 - rib - (fdist/rad)*20
				if fdist > rad-5 {
					// Crisp dark bamboo rim
					r, g, b = 88, 62, 40
				}
			}

			// Crisp stylized botanical leaves & sapphire hydrangea clusters in foreground
			drawCluster := func(cx, cy, radius, cr, cg, cb float64) {
				dx := (tx - cx) * float64(w)
				dy := (ty - cy) * float64(h)
				d := math.Sqrt(dx*dx + dy*dy)
				if d < radius {
					petal := 0.82 + 0.18*math.Sin(dx*0.35)*math.Cos(dy*0.35)
					shade := 1.0 - 0.35*(d/radius)
					r = cr * petal * shade
					g = cg * petal * shade
					b = cb * petal * shade
				}
			}
			// Emerald leaves
			drawCluster(0.14, 0.78, float64(w)*0.18, 42, 108, 68)
			drawCluster(0.28, 0.86, float64(w)*0.16, 36, 94, 62)
			drawCluster(0.68, 0.72, float64(w)*0.17, 46, 114, 74)
			drawCluster(0.86, 0.78, float64(w)*0.15, 34, 92, 58)
			// Sapphire & sky-blue hydrangea petals
			drawCluster(0.76, 0.82, float64(w)*0.16, 112, 174, 248)
			drawCluster(0.84, 0.89, float64(w)*0.13, 86, 148, 238)
			drawCluster(0.64, 0.88, float64(w)*0.12, 128, 190, 252)
			drawCluster(0.20, 0.88, float64(w)*0.11, 96, 162, 244)

			img.SetRGBA(x, y, color.RGBA{
				R: uint8(clamp255(r)),
				G: uint8(clamp255(g)),
				B: uint8(clamp255(b)),
				A: 255,
			})
		}
	}
	return img
}

func TestAmbientBackdropGenerationAndCache(t *testing.T) {
	src := renderShowcasePortrait(480, 720)

	darkBg := buildAmbientBackdropRGBA(src, true)
	if darkBg == nil {
		t.Fatal("buildAmbientBackdropRGBA(dark=true) returned nil")
	}
	db := darkBg.Bounds()
	if db.Dx() > ambientBackdropMaxDim || db.Dy() > ambientBackdropMaxDim || db.Dx() < 16 || db.Dy() < 16 {
		t.Fatalf("unexpected dark ambient dims: %dx%d", db.Dx(), db.Dy())
	}

	lightBg := buildAmbientBackdropRGBA(src, false)
	if lightBg == nil {
		t.Fatal("buildAmbientBackdropRGBA(dark=false) returned nil")
	}

	// Dark ambient must remain low-key; light ambient must remain airy & bright.
	var darkLuma, lightLuma float64
	n := float64(db.Dx() * db.Dy())
	for y := 0; y < db.Dy(); y++ {
		for x := 0; x < db.Dx(); x++ {
			dc := darkBg.RGBAAt(x, y)
			lc := lightBg.RGBAAt(x, y)
			darkLuma += 0.299*float64(dc.R) + 0.587*float64(dc.G) + 0.114*float64(dc.B)
			lightLuma += 0.299*float64(lc.R) + 0.587*float64(lc.G) + 0.114*float64(lc.B)
		}
	}
	darkLuma /= n
	lightLuma /= n
	if darkLuma >= 120 {
		t.Fatalf("dark ambient backdrop too bright: avg luma=%.1f", darkLuma)
	}
	if lightLuma <= 185 {
		t.Fatalf("light ambient backdrop too dark: avg luma=%.1f", lightLuma)
	}

	// Verify Viewer caches the ambient bitmap across frames (zero per-frame regen)
	// and falls back gracefully when checkerboard is toggled on an alpha image.
	dir := t.TempDir()
	alphaImg := image.NewNRGBA(image.Rect(0, 0, 120, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 120; x++ {
			if x < 60 {
				alphaImg.SetNRGBA(x, y, color.NRGBA{R: 220, G: 80, B: 60, A: 255})
			} else {
				alphaImg.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: 0})
			}
		}
	}
	alphaPath := filepath.Join(dir, "transparent.png")
	var buf bytes.Buffer
	if err := png.Encode(&buf, alphaImg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(alphaPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	prefs := config.DefaultPureImageConfig()
	prefs.Checkerboard = false
	v := New(prefs, Callbacks{Headless: true})
	defer v.Shutdown()

	tt := ui.NewTester(v.View, 1000, 680)
	v.Open(alphaPath)
	tt.SetDark(true)
	tt.SetVibrancy(true)
	tt.Frame()

	firstBmp := v.ambientBmp
	if firstBmp == nil || !v.shouldShowAmbientBackdrop() {
		t.Fatal("expected ambient backdrop bitmap cached on first frame")
	}
	tt.Frame()
	if v.ambientBmp != firstBmp {
		t.Fatal("ambient backdrop bitmap was regenerated unnecessarily on identical frame")
	}

	// Switching dark -> light regenerates the cached backdrop for light mode.
	tt.SetDark(false)
	tt.Frame()
	if v.ambientBmp == nil || v.ambientBmp == firstBmp || v.ambientDark {
		t.Fatal("expected ambient backdrop to adapt when switching to light theme")
	}

	// Enabling checkerboard on an alpha image disables ambient backdrop cleanly.
	v.prefs.Checkerboard = true
	if v.shouldShowAmbientBackdrop() {
		t.Fatal("expected ambient backdrop to yield to checkerboard on transparent image")
	}
}

func TestSmoothZoomRotateAndNavMotionSettling(t *testing.T) {
	dir := t.TempDir()
	p1 := filepath.Join(dir, "01_portrait.png")
	p2 := filepath.Join(dir, "02_landscape.png")
	writeTestPNG(t, p1, 300, 450, color.RGBA{R: 180, G: 90, B: 60, A: 255})
	writeTestPNG(t, p2, 480, 320, color.RGBA{R: 60, G: 130, B: 210, A: 255})

	v := New(config.DefaultPureImageConfig(), Callbacks{Headless: true})
	defer v.Shutdown()

	tt := ui.NewTester(v.View, 1000, 680)
	tt.SetDark(true)
	tt.SetVibrancy(true)
	v.Open(p1)
	tt.Frame()
	tt.Advance(500 * time.Millisecond)

	fitZ := v.currentZoom()
	if !v.isMotionSettled() || math.Abs(float64(v.effectiveDisplayZoom()-fitZ)) > 1e-3 {
		t.Fatalf("expected settled initial zoom: settled=%v disp=%v target=%v", v.isMotionSettled(), v.effectiveDisplayZoom(), fitZ)
	}

	// 1. Trigger center-anchored zoom with an off-center pointer (420, 280):
	// displayZoom animates smoothly toward targetZoom while staying centered on viewport center.
	v.zoomAt(420, 280, 2.0)
	targetZ := v.currentZoom()
	if v.off != (ui.Point{}) {
		t.Fatalf("expected center-anchored zoom from fit to keep off=(0,0), got %+v", v.off)
	}
	tt.Frame()
	if v.isMotionSettled() {
		t.Fatal("expected zoom animation to still be in flight immediately after zoomAt")
	}
	if !tt.FramePending() {
		t.Fatal("expected AnimationFrame to be scheduled while zoom is animating")
	}

	// Mid-flight step (~40ms): displayZoom should be strictly between fitZ and targetZ,
	// and center stays dead-centered.
	tt.Advance(40 * time.Millisecond)
	midZ := v.effectiveDisplayZoom()
	midOff := v.effectiveDisplayOff()
	if midZ <= fitZ+0.01 || midZ >= targetZ-0.01 {
		t.Fatalf("expected mid-flight displayZoom between %v and %v, got %v", fitZ, targetZ, midZ)
	}
	if math.Abs(float64(midOff.X)) > 0.05 || math.Abs(float64(midOff.Y)) > 0.05 {
		t.Fatalf("expected center-anchored mid-flight offset ~(0,0), got %+v", midOff)
	}

	// After 500ms total advance, zoom & offset converge completely.
	tt.Advance(500 * time.Millisecond)
	if !v.isMotionSettled() {
		t.Fatalf("zoom motion failed to settle after 500ms: dispZ=%v targetZ=%v dispOff=%+v targetOff=%+v",
			v.motion.displayZoom, targetZ, v.motion.displayOff, v.off)
	}
	if math.Abs(float64(v.effectiveDisplayZoom()-targetZ)) > 1e-3 {
		t.Fatalf("settled displayZoom=%v, want %v", v.effectiveDisplayZoom(), targetZ)
	}

	// 1b. When panned off-center, center-anchored zoom keeps the viewport center pixel
	// mathematically locked throughout exponential damping (ignoring cursor coords).
	v.off = ui.Point{X: 40, Y: -30}
	v.motion.displayOff = v.off
	panZ := v.currentZoom()
	centerPxX := -v.off.X / panZ
	centerPxY := -v.off.Y / panZ
	v.zoomAt(120, 90, 1.5)
	tt.Frame()
	tt.Advance(40 * time.Millisecond)
	pMidZ := v.effectiveDisplayZoom()
	pMidOff := v.effectiveDisplayOff()
	gotCenterPxX := -pMidOff.X / pMidZ
	gotCenterPxY := -pMidOff.Y / pMidZ
	if math.Abs(float64(gotCenterPxX-centerPxX)) > 0.05 || math.Abs(float64(gotCenterPxY-centerPxY)) > 0.05 {
		t.Fatalf("panned viewport-center anchor drifted mid-animation: want=(%.3f,%.3f) got=(%.3f,%.3f)",
			centerPxX, centerPxY, gotCenterPxX, gotCenterPxY)
	}
	tt.Advance(500 * time.Millisecond)

	// 2. Smooth rotation interpolation settles cleanly after 500ms.
	v.rotate()
	if math.Abs(float64(v.motion.rotAnimDeg)) < 45 {
		t.Fatalf("expected non-zero rotAnimDeg after rotate, got %v", v.motion.rotAnimDeg)
	}
	tt.Frame()
	tt.Advance(500 * time.Millisecond)
	if math.Abs(float64(v.motion.rotAnimDeg)) > motionRotEps {
		t.Fatalf("rotation animation failed to settle: rotAnimDeg=%v", v.motion.rotAnimDeg)
	}

	// 3. Prev/Next image navigation creates a crossfade/slide transition and releases
	// transPrevBmp automatically upon settling.
	v.next()
	if v.motion.transPrevBmp == nil || v.motion.transProgress >= 1 || v.motion.transDir != 1 {
		t.Fatalf("expected active next-image transition: prevBmp=%v progress=%v dir=%v",
			v.motion.transPrevBmp != nil, v.motion.transProgress, v.motion.transDir)
	}
	tt.Frame()
	tt.Advance(500 * time.Millisecond)
	if v.motion.transPrevBmp != nil || v.motion.transProgress < 0.99 {
		t.Fatalf("navigation transition failed to settle/release: prevBmp=%v progress=%v",
			v.motion.transPrevBmp != nil, v.motion.transProgress)
	}
}

func TestZoomSliderAndFilmstripInteraction(t *testing.T) {
	// Verify logarithmic mapping round-trip
	for _, z := range []float32{0.10, 0.25, 0.50, 1.0, 2.0, 4.0, 8.0} {
		pos := zoomToSliderPos(z)
		back := sliderPosToZoom(pos)
		if math.Abs(float64(back-z)) > 0.01 {
			t.Fatalf("slider round-trip(%v): pos=%v back=%v", z, pos, back)
		}
	}

	dir := t.TempDir()
	p1 := filepath.Join(dir, "a.png")
	p2 := filepath.Join(dir, "b.png")
	p3 := filepath.Join(dir, "c.png")
	writeTestPNG(t, p1, 240, 360, color.RGBA{R: 220, G: 80, B: 80, A: 255})
	writeTestPNG(t, p2, 360, 240, color.RGBA{R: 80, G: 200, B: 110, A: 255})
	writeTestPNG(t, p3, 300, 300, color.RGBA{R: 70, G: 130, B: 230, A: 255})

	v := New(config.DefaultPureImageConfig(), Callbacks{Headless: true})
	defer v.Shutdown()

	tt := ui.NewTester(v.View, 1100, 720)
	tt.SetDark(true)
	tt.SetVibrancy(true)
	v.Open(p1)
	tt.Frame()
	tt.Advance(500 * time.Millisecond)

	if v.zoomSliderRect.W <= 0 || v.zoomSliderRect.H <= 0 {
		t.Fatalf("expected non-empty zoomSliderRect, got %+v", v.zoomSliderRect)
	}

	// Press and drag near right end of zoom slider -> zoom increases substantially.
	r := v.zoomSliderRect
	startX := r.X + r.W*0.5
	endX := r.X + r.W*0.88
	midY := r.Y + r.H*0.5
	tt.Press(startX, midY)
	tt.Move(endX, midY)
	tt.Release(endX, midY)
	tt.Advance(500 * time.Millisecond)

	if v.fit || v.currentZoom() < 2.5 {
		t.Fatalf("expected dragging slider right to zoom in >=250%%, got fit=%v zoom=%v", v.fit, v.currentZoom())
	}
	if !v.isMotionSettled() {
		t.Fatal("expected slider zoom animation to settle after 500ms")
	}

	// Toggle filmstrip drawer and click a thumbnail to jump cleanly.
	v.toggleFilmstrip()
	tt.Frame()
	if !v.filmstripOpen {
		t.Fatal("expected filmstripOpen=true")
	}
	if err := tt.Click("c.png"); err != nil {
		t.Fatalf("click filmstrip tile c.png: %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	if filepath.Base(v.path) != "c.png" {
		t.Fatalf("expected clicking filmstrip tile to open c.png, got %q", v.path)
	}
}

func TestViewerMicaAndFallbackVibrancyRender(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()
	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)

	dir := t.TempDir()
	portraitPath := filepath.Join(dir, "sample-portrait.png")
	var pbuf bytes.Buffer
	if err := png.Encode(&pbuf, renderShowcasePortrait(588, 880)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(portraitPath, pbuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestPNG(t, filepath.Join(dir, "second-photo.png"), 640, 420, color.RGBA{R: 70, G: 130, B: 220, A: 255})

	prefs := config.DefaultPureImageConfig()
	prefs.ShowDetails = false
	v := New(prefs, Callbacks{
		Headless:   true,
		CanPin:     func() bool { return true },
		OnPinImage: func(image.Image) {},
		CanOCR:     func() bool { return true },
		OnOCRImage: func(image.Image) {},
	})
	defer v.Shutdown()

	const winW, winH = 1280, 760
	tt := ui.NewTester(v.View, winW, winH)
	tt.SetTitleBar(ui.TitleBar{Height: 44, Right: 138})
	v.Open(portraitPath)
	v.showHUD()

	// Verify fit-to-window keeps portrait cleanly inset between top and bottom chrome bars
	// (and shifts up cleanly when filmstrip opens, while filling full canvas in fullscreen).
	topInset, botInset := v.fitInsets()
	if topInset < topBarMinH || botInset < bottomBarH {
		t.Fatalf("expected windowed chrome fit insets >= (%v,%v), got (%v,%v)", topBarMinH, bottomBarH, topInset, botInset)
	}
	fitH := float32(v.srcH) * v.fitScale()
	if fitH > winH-topInset-botInset+0.5 {
		t.Fatalf("fitted portrait height %v exceeds chrome-inset area %v", fitH, winH-topInset-botInset)
	}
	v.filmstripOpen = true
	_, fsBot := v.fitInsets()
	if fsBot <= botInset || v.targetOffset().Y >= 0 {
		t.Fatalf("expected open filmstrip to expand bottom inset (%v->%v) and lift center Y (%v)", botInset, fsBot, v.targetOffset().Y)
	}
	v.filmstripOpen = false
	v.fullscreen = true
	fsTop, fsBottom := v.fitInsets()
	if fsTop != 0 || fsBottom != 0 {
		t.Fatalf("expected fullscreen fitInsets=(0,0), got (%v,%v)", fsTop, fsBottom)
	}
	v.fullscreen = false

	cases := []struct {
		name    string
		dark    bool
		vibrant bool
		file    string
	}{
		{"dark_mica", true, true, "pureimage_dark_mica.png"},
		{"light_mica", false, true, "pureimage_light_mica.png"},
		{"dark_fallback", true, false, "pureimage_dark_fallback.png"},
		{"light_fallback", false, false, "pureimage_light_fallback.png"},
	}

	shotDir := os.Getenv("PUREIMAGE_SHOT_DIR")
	for _, tc := range cases {
		tt.SetDark(tc.dark)
		tt.SetVibrancy(tc.vibrant)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		checkEnglishImageView(t, tt, winW, "")

		if shotDir != "" {
			if err := os.MkdirAll(shotDir, 0o755); err != nil {
				t.Fatal(err)
			}
			outImg := tt.Image()
			if tc.vibrant {
				outImg = compositeOverMicaBackdrop(outImg, tc.dark)
			}
			var out bytes.Buffer
			if err := png.Encode(&out, outImg); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(shotDir, tc.file), out.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}
