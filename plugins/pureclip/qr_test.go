package pureclip

import (
	"bytes"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/qr"
)

func TestQRWindowEncodeAndLimits(t *testing.T) {
	h := newTestHost(t, nil)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	// Valid text record encodes cleanly and round-trips through qr.Decode.
	textRec := &Record{ID: 1, Kind: core.KindText, Body: "https://github.com/WangsYi/PureUtils"}
	p.ShowQRWindowForRecord(textRec)
	if !p.HasOpenWindows() {
		t.Fatalf("expected HasOpenWindows() true while qrWin is open")
	}
	if p.qrWin == nil || p.qrWin.errMsg != "" || len(p.qrWin.pngBytes) == 0 {
		t.Fatalf("expected valid QR code, got err=%q len=%d", p.qrWin.errMsg, len(p.qrWin.pngBytes))
	}
	decodedImg, err := png.Decode(bytes.NewReader(p.qrWin.pngBytes))
	if err != nil {
		t.Fatalf("invalid generated QR PNG: %v", err)
	}
	res, err := qr.Decode(decodedImg)
	if err != nil || len(res) != 1 || res[0].Text != textRec.Body {
		t.Fatalf("round-trip decode failed: res=%+v err=%v", res, err)
	}

	// Copy image writes PNG bytes to clipboard without self-capture error.
	p.qrWin.copyImage()
	if p.qrWin.statusIsErr {
		t.Fatalf("copyImage failed: %s", p.qrWin.status)
	}

	// Files record encodes newline-joined paths.
	fileRec := &Record{ID: 2, Kind: core.KindFiles, PayloadJSON: `{"files":["D:\\a.txt","D:\\b.txt"]}`}
	p.ShowQRWindowForRecord(fileRec)
	if p.qrWin.errMsg != "" || p.qrWin.content != "D:\\a.txt\nD:\\b.txt" {
		t.Fatalf("unexpected file QR state: content=%q err=%q", p.qrWin.content, p.qrWin.errMsg)
	}

	// Oversized record is rejected with explicit limit message.
	overRec := &Record{ID: 3, Kind: core.KindText, Body: strings.Repeat("x", qr.MaxEncodeBytes+10)}
	p.ShowQRWindowForRecord(overRec)
	if p.qrWin.errMsg == "" || len(p.qrWin.pngBytes) != 0 {
		t.Fatalf("expected oversized rejection, got err=%q len=%d", p.qrWin.errMsg, len(p.qrWin.pngBytes))
	}

	// Truncated record is rejected explicitly.
	truncRec := &Record{ID: 4, Kind: core.KindText, Body: "truncated prefix", BodyTruncated: true}
	p.ShowQRWindowForRecord(truncRec)
	if p.qrWin.errMsg == "" || len(p.qrWin.pngBytes) != 0 {
		t.Fatalf("expected truncated rejection, got err=%q len=%d", p.qrWin.errMsg, len(p.qrWin.pngBytes))
	}

	// Image record is rejected cleanly.
	imgRec := &Record{ID: 5, Kind: core.KindImage}
	p.ShowQRWindowForRecord(imgRec)
	if p.qrWin.errMsg == "" || len(p.qrWin.pngBytes) != 0 {
		t.Fatalf("expected image rejection, got err=%q len=%d", p.qrWin.errMsg, len(p.qrWin.pngBytes))
	}

	p.qrWin.closeWindow()
	if p.HasOpenWindows() {
		t.Fatalf("expected HasOpenWindows() false after close")
	}
}

func TestQRWindowLayouts(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	h := newTestHost(t, nil)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	validRec := &Record{ID: 1, Kind: core.KindText, Body: "https://github.com/WangsYi/PureUtils/releases"}
	overRec := &Record{ID: 2, Kind: core.KindText, Body: strings.Repeat("Z", qr.MaxEncodeBytes+128)}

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

			w := &qrWindow{plugin: p}
			w.setRecord(validRec)
			if w.img != nil {
				w.bitmap = ui.NewBitmap(w.img)
				w.bitmap.Pixelated()
			}
			tt := ui.NewTester(w.view, qrWindowWidth, qrWindowHeight)
			for _, vibrant := range []bool{true, false} {
				tt.SetVibrancy(vibrant)
				for _, dark := range []bool{true, false} {
					tt.SetDark(dark)
					tt.Advance(500 * time.Millisecond)
					checkLayoutBounds(t, tt, qrWindowWidth, "", lang.forbidHan)
				}
			}

			w.setRecord(overRec)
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
