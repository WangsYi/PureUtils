package pureshot

import (
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
)

func TestColorFormatsAndConversions(t *testing.T) {
	red := color.RGBA{R: 255, G: 0, B: 0, A: 255}
	if got := formatColor(red, colorFormatHEX); got != "#FF0000" {
		t.Fatalf("HEX(red) = %q", got)
	}
	if got := formatColor(red, colorFormatRGB); got != "rgb(255, 0, 0)" {
		t.Fatalf("RGB(red) = %q", got)
	}
	if got := formatColor(red, colorFormatHSL); got != "hsl(0, 100%, 50%)" {
		t.Fatalf("HSL(red) = %q", got)
	}
	if got := formatColor(red, colorFormatHSV); got != "hsv(0, 100%, 100%)" {
		t.Fatalf("HSV(red) = %q", got)
	}

	blue := color.RGBA{R: 59, G: 130, B: 246, A: 255}
	if got := formatColor(blue, colorFormatHEX); got != "#3B82F6" {
		t.Fatalf("HEX(blue) = %q", got)
	}
	if got := formatColor(blue, colorFormatHSL); got != "hsl(217, 91%, 60%)" {
		t.Fatalf("HSL(blue) = %q", got)
	}
	if got := formatColor(blue, colorFormatHSV); got != "hsv(217, 76%, 96%)" {
		t.Fatalf("HSV(blue) = %q", got)
	}

	// Verify gray/achromatic edge cases.
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	if got := formatColor(white, colorFormatHSL); got != "hsl(0, 0%, 100%)" {
		t.Fatalf("HSL(white) = %q", got)
	}
	if got := formatColor(white, colorFormatHSV); got != "hsv(0, 0%, 100%)" {
		t.Fatalf("HSV(white) = %q", got)
	}
}

func TestOverlayAndPinEyedropperSharedFormat(t *testing.T) {
	restoreRDP := platform.SetRemoteSessionForTest(func() bool { return false })
	defer restoreRDP()

	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	// Build a 40x40 image: left half pure red, right half pure blue.
	img := image.NewRGBA(image.Rect(0, 0, 40, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 40; x++ {
			if x < 20 {
				img.SetRGBA(x, y, color.RGBA{R: 255, G: 0, B: 0, A: 255})
			} else {
				img.SetRGBA(x, y, color.RGBA{R: 0, G: 0, B: 255, A: 255})
			}
		}
	}

	sess := newLayoutCaptureSession(p, 40, 40)
	sess.frame = img
	sess.selection = core.RectI{}
	sess.cursor = core.Point{X: 10, Y: 10}
	sess.magnifierPX = -9999
	sess.updateMagnifier(sess.cursor)
	sess.copyMagnifierColor()
	got, err := h.io.Read()
	if err != nil || got == nil || got.Text != "#FF0000" {
		t.Fatalf("overlay HEX copy = %+v (err=%v), want #FF0000", got, err)
	}

	// Cycle format in overlay -> RGB; verify pin inherits the same shared format!
	sess.cycleColorFormat()
	if p.colorFormat() != colorFormatRGB {
		t.Fatalf("expected shared format RGB, got %v", p.colorFormat())
	}
	sess.copyMagnifierColor()
	got, err = h.io.Read()
	if err != nil || got == nil || got.Text != "rgb(255, 0, 0)" {
		t.Fatalf("overlay RGB copy = %+v (err=%v), want rgb(255, 0, 0)", got, err)
	}

	// Pin eyedropper maps DIP -> pixel accurately, uses shared RGB format, and cycles to HSL.
	pin := &pinWindow{
		plugin: p,
		img:    img,
		natW:   40,
		natH:   40,
		width:  80,
		height: 80,
		scale:  1.0,
		zoom:   2.0,
	}
	pin.toggleColorPicker()
	if !pin.pickingColor {
		t.Fatalf("expected pin pickingColor true")
	}
	px, py, ok := pin.mapDIPToImagePixel(60, 40) // 60/80 * 40 = 30 -> blue half
	if !ok || px != 30 || py != 20 {
		t.Fatalf("mapDIPToImagePixel(60,40) = (%d,%d,%v), want (30,20,true)", px, py, ok)
	}
	pin.updateColorAtPixel(px, py)
	pin.copyPickedColor()
	got, err = h.io.Read()
	if err != nil || got == nil || got.Text != "rgb(0, 0, 255)" {
		t.Fatalf("pin RGB copy = %+v (err=%v), want rgb(0, 0, 255)", got, err)
	}
	pin.cyclePickedColorFormat()
	pin.copyPickedColor()
	got, err = h.io.Read()
	if err != nil || got == nil || got.Text != "hsl(240, 100%, 50%)" {
		t.Fatalf("pin HSL copy = %+v (err=%v), want hsl(240, 100%%, 50%%)", got, err)
	}

	// Turning off picker cleanly clears state.
	pin.toggleColorPicker()
	if pin.pickingColor {
		t.Fatalf("expected pin pickingColor false after toggle off")
	}
}

func TestPinColorFlyoutLayout(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	img := makeShowcaseDesktopFrame(120, 120)
	pin := &pinWindow{
		plugin:       p,
		img:          img,
		colorImg:     img,
		colorMagBuf:  image.NewRGBA(image.Rect(0, 0, magBitmapDim, magBitmapDim)),
		natW:         120,
		natH:         120,
		width:        120,
		height:       120,
		scale:        1.0,
		zoom:         1.0,
		pickingColor: true,
	}
	pin.colorMag = ui.NewBitmap(pin.colorMagBuf)
	pin.colorMag.Pixelated()
	pin.updateColorAtPixel(60, 60)

	for _, lang := range []struct {
		name      string
		pref      string
		code      i18n.Lang
		forbidHan bool
	}{
		{"en", i18n.PrefEN, i18n.LangEN, true},
		{"zh", i18n.PrefZH, i18n.LangZH, false},
	} {
		t.Run(lang.name, func(t *testing.T) {
			i18n.SetPreference(lang.pref)
			i18n.Set(lang.code)
			tt := ui.NewTester(pin.colorFlyoutView, int(magCardW), int(magCardH))
			for _, vibrant := range []bool{true, false} {
				tt.SetVibrancy(vibrant)
				for _, dark := range []bool{true, false} {
					tt.SetDark(dark)
					tt.Advance(500 * time.Millisecond)
					imgOut := tt.Image()
					assertNonBlankFrame(t, imgOut, "color_flyout_"+lang.name)
				}
			}
		})
	}
}
