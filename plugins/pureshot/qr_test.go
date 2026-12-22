package pureshot

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/qr"
)

func TestQRWindowDecodeAndLifecycle(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	url := "https://github.com/WangsYi/PureUtils"
	qrImg, _, err := qr.Encode(url, 320)
	if err != nil {
		t.Fatal(err)
	}

	p.ShowQRWindowForImage(qrImg)
	if !p.HasOpenWindows() {
		t.Fatalf("expected HasOpenWindows() true while qrWin is open")
	}
	if p.qrWin == nil || len(p.qrWin.results) != 1 {
		t.Fatalf("expected 1 decoded QR result, got %+v", p.qrWin)
	}
	if p.qrWin.results[0].Text != url || !p.qrWin.results[0].IsURL {
		t.Fatalf("unexpected QR result: %+v", p.qrWin.results[0])
	}

	p.qrWin.copyText(p.qrWin.results[0].Text, 0, false)
	gotClip, err := h.io.Read()
	if err != nil || gotClip == nil || gotClip.Text != url {
		t.Fatalf("clipboard text = %+v (err=%v), want %q", gotClip, err, url)
	}

	// Reusing the window with a blank image clears previous results.
	blank := image.NewRGBA(image.Rect(0, 0, 180, 180))
	draw.Draw(blank, blank.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	p.ShowQRWindowForImage(blank)
	if len(p.qrWin.results) != 0 || p.qrWin.errMsg != "" {
		t.Fatalf("expected empty QR state, got results=%+v err=%q", p.qrWin.results, p.qrWin.errMsg)
	}

	p.qrWin.closeWindow()
	if p.HasOpenWindows() {
		t.Fatalf("expected HasOpenWindows() false after closing qrWin")
	}
}

func TestQRWindowLayouts(t *testing.T) {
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

	qrImg, _, err := qr.Encode("https://github.com/WangsYi/PureUtils/releases", 280)
	if err != nil {
		t.Fatal(err)
	}
	blank := image.NewRGBA(image.Rect(0, 0, 200, 160))
	draw.Draw(blank, blank.Bounds(), &image.Uniform{C: color.RGBA{R: 235, G: 239, B: 245, A: 255}}, image.Point{}, draw.Src)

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

			w := &qrWindow{
				plugin:        p,
				img:           qrImg,
				previewBitmap: ui.NewBitmap(qrImg),
				showPreview:   true,
				copiedIdx:     -1,
			}
			w.startScan()
			tt := ui.NewTester(w.view, qrWindowWidth, qrWindowHeight)
			for _, vibrant := range []bool{true, false} {
				tt.SetVibrancy(vibrant)
				for _, dark := range []bool{true, false} {
					tt.SetDark(dark)
					tt.Advance(500 * time.Millisecond)
					checkLayoutBounds(t, tt, qrWindowWidth, "", lang.forbidHan)
				}
			}

			// Verify empty/no-QR state too.
			w.setImage(blank)
			w.previewBitmap = ui.NewBitmap(blank)
			for _, vibrant := range []bool{true, false} {
				tt.SetVibrancy(vibrant)
				for _, dark := range []bool{true, false} {
					tt.SetDark(dark)
					tt.Advance(500 * time.Millisecond)
					checkLayoutBounds(t, tt, qrWindowWidth, "", lang.forbidHan)
				}
			}
		})
	}
}
