//go:build windows

package purerecord

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	"pureutils/plugins/purerecord/engine"
)

func assertNonBlankFrame(t *testing.T, img *image.RGBA, shotName string) {
	t.Helper()
	if img == nil {
		t.Fatalf("%s: rendered frame image is nil", shotName)
	}
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		t.Fatalf("%s: invalid frame bounds %v", shotName, b)
	}
	first := img.RGBAAt(b.Min.X, b.Min.Y)
	for y := b.Min.Y; y < b.Max.Y; y += 4 {
		for x := b.Min.X; x < b.Max.X; x += 4 {
			if img.RGBAAt(x, y) != first {
				return
			}
		}
	}
	t.Errorf("%s: rendered frame appears completely blank/uniform (%+v)", shotName, first)
}

func checkLayoutBounds(t *testing.T, tt *ui.Tester, winW float32, shotName string, forbidHan bool) {
	t.Helper()
	texts := tt.Texts()
	if len(texts) == 0 {
		t.Errorf("%s: rendered view has no text elements", shotName)
	}
	img := tt.Image()
	assertNonBlankFrame(t, img, shotName)

	for _, txt := range texts {
		if forbidHan {
			for _, r := range txt {
				if unicode.Is(unicode.Han, r) {
					t.Errorf("%s: unexpected Han text %q in English UI", shotName, txt)
					break
				}
			}
		}
		if rect, ok := tt.Find(txt); ok && rect.W > 0 && rect.H > 0 {
			if rect.X < -2 || rect.X+rect.W > winW+2 {
				t.Errorf("%s: text %q horizontally out of bounds: rect=%+v winW=%.0f", shotName, txt, rect, winW)
			}
			if txt != "Divider" && rect.W > 4 && rect.W < 45 && rect.H > 55 {
				t.Errorf("%s: text %q crushed narrow column: rect=%+v", shotName, txt, rect)
			}
		}
	}
	envVar := "PUREUTILS_ZH_SHOT_DIR"
	if forbidHan {
		envVar = "PUREUTILS_EN_SHOT_DIR"
	}
	if dir := os.Getenv(envVar); dir != "" && shotName != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, shotName+".png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func makeShowcaseDesktop(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(18 + (x*40)/max(1, w)),
				G: uint8(28 + (y*55)/max(1, h)),
				B: uint8(58 + ((x+y)*70)/max(1, w+h)),
				A: 255,
			})
		}
	}
	return img
}

func newLayoutPicker(p *Plugin, w, h int) *pickerSession {
	frame := makeShowcaseDesktop(w, h)
	win := platform.CapturableWindow{
		HWND:    99,
		PID:     100,
		Title:   "PureRecord Target Window",
		ExeName: "demo",
		Bounds:  core.RectI{X: 220, Y: 140, W: 760, H: 460},
	}
	return &pickerSession{
		plugin:        p,
		frame:         frame,
		backdrop:      ui.NewBitmap(frame),
		monitor:       platform.Monitor{Bounds: core.RectI{X: 0, Y: 0, W: w, H: h}, Scale: 1},
		monitors:      []platform.Monitor{{Bounds: core.RectI{X: 0, Y: 0, W: w, H: h}, Scale: 1, Primary: true}},
		contentW:      float64(w),
		contentH:      float64(h),
		cursor:        core.Point{X: 480, Y: 320},
		mode:          pickerModeWindow,
		windows:       []platform.CapturableWindow{win},
		hoveredWindow: &win,
	}
}

func newLayoutSession(p *Plugin, st recordState, drawer barDrawer) *recordSession {
	cfg := p.Config()
	mode := uint32(engine.SourceRegion)
	var wins []platform.CapturableWindow
	var title string
	var d3dWarn bool
	if drawer == drawerWindows {
		mode = engine.SourceWindow
		wins = []platform.CapturableWindow{
			{HWND: 101, PID: 2001, Title: "Studio Preview App", ExeName: "studio", Bounds: core.RectI{X: 120, Y: 80, W: 1280, H: 720}, D3DFullscreen: true},
			{HWND: 102, PID: 2002, Title: "Browser Documentation Tab", ExeName: "chrome", Bounds: core.RectI{X: 40, Y: 40, W: 1440, H: 900}},
		}
		title = wins[0].Title
		d3dWarn = true
	}
	s := &recordSession{
		plugin:              p,
		mode:                mode,
		drawer:              drawer,
		rect:                core.RectI{X: 100, Y: 100, W: 1280, H: 720},
		scale:               1,
		targetTitle:         title,
		windows:             wins,
		selectedWinIdx:      0,
		d3dExclusiveWarning: d3dWarn,
		cfg:                 cfg,
		presetID:            config.RecordPresetWeChatVideo24M,
		systemAudio:         true,
		includeCursor:       true,
		state:               st,
		backend:             fakeBackend{},
		stopPollCh:          make(chan struct{}),
		stats: engine.LiveStats{
			ElapsedMs:     14000,
			BytesWritten:  3400000,
			FramesEncoded: 420,
			Active:        true,
			CaptureMethod: "WGC",
		},
	}
	if st == recordStateDone {
		s.exportRes = &engine.ExportResult{
			OutputPath:        "PureRecord_20261129_120000.mp4",
			PresetID:          config.RecordPresetWeChatVideo24M,
			Format:            "mp4",
			SizeBytes:         12 * 1024 * 1024,
			Width:             1280,
			Height:            720,
			CopiedToClipboard: true,
			EngineName:        "Native WGC/DXGI",
		}
	}
	return s
}

func checkBarStatesLayout(t *testing.T, p *Plugin, suffix string, forbidHan bool) {
	t.Helper()
	cases := []struct {
		name   string
		st     recordState
		drawer barDrawer
	}{
		{"purerecord_bar_ready", recordStateReady, drawerNone},
		{"purerecord_bar_presets", recordStateReady, drawerPresets},
		{"purerecord_bar_windows", recordStateReady, drawerWindows},
		{"purerecord_bar_live", recordStateRecording, drawerNone},
		{"purerecord_bar_done", recordStateDone, drawerNone},
	}
	for _, tc := range cases {
		s := newLayoutSession(p, tc.st, tc.drawer)
		w, h := computeDesiredBarDIPSize(tc.st, tc.drawer, true, false, len(s.windows), s.d3dExclusiveWarning)
		tt := ui.NewTester(s.view, w, h)
		tt.SetVibrancy(false)
		tt.SetDark(true)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		checkLayoutBounds(t, tt, float32(w), tc.name+suffix, forbidHan)

		tt.SetDark(false)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		checkLayoutBounds(t, tt, float32(w), tc.name+suffix+"_light", forbidHan)

		// Also validate Windows 11 Mica vibrant mode in both Dark and Light.
		tt.SetVibrancy(true)
		tt.SetDark(true)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		checkLayoutBounds(t, tt, float32(w), "", forbidHan)
		saveMicaPreview(t, tt.Image(), true, tc.name+suffix+"_mica_dark", forbidHan)

		tt.SetDark(false)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		checkLayoutBounds(t, tt, float32(w), "", forbidHan)
		saveMicaPreview(t, tt.Image(), false, tc.name+suffix+"_mica_light", forbidHan)
	}
}

func saveMicaPreview(t *testing.T, fg *image.RGBA, dark bool, shotName string, forbidHan bool) {
	t.Helper()
	if fg == nil || shotName == "" {
		return
	}
	envVar := "PUREUTILS_ZH_SHOT_DIR"
	if forbidHan {
		envVar = "PUREUTILS_EN_SHOT_DIR"
	}
	dir := os.Getenv(envVar)
	if dir == "" {
		return
	}
	b := fg.Bounds()
	comp := image.NewRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		ty := float64(y-b.Min.Y) / float64(max(1, b.Dy()-1))
		for x := b.Min.X; x < b.Max.X; x++ {
			tx := float64(x-b.Min.X) / float64(max(1, b.Dx()-1))
			var br, bg, bb float64
			if dark {
				br = 22 + 16*tx + 8*ty
				bg = 28 + 14*tx + 18*ty
				bb = 46 + 22*tx + 20*ty
			} else {
				br = 224 + 18*tx + 6*ty
				bg = 232 + 12*tx + 8*ty
				bb = 246 - 4*tx + 6*ty
			}
			px := fg.RGBAAt(x, y)
			fa := float64(px.A) / 255.0
			inv := 1.0 - fa
			// PureUtils premultiplies UI alpha over transparent canvas.
			r := uint8(min(255, int(float64(px.R)+br*inv)))
			g := uint8(min(255, int(float64(px.G)+bg*inv)))
			bl := uint8(min(255, int(float64(px.B)+bb*inv)))
			comp.SetRGBA(x, y, color.RGBA{R: r, G: g, B: bl, A: 255})
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, comp); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, shotName+".png"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEnglishPureRecordLayout(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)

	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	pk := newLayoutPicker(p, 1280, 720)
	pt := ui.NewTester(pk.view, 1280, 720)
	pt.SetDark(true)
	pt.Frame()
	checkLayoutBounds(t, pt, 1280, "purerecord_picker", true)
	pt.SetDark(false)
	pt.Frame()
	checkLayoutBounds(t, pt, 1280, "", true)

	checkBarStatesLayout(t, p, "", true)
}

func TestChinesePureRecordLayout(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)

	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	pk := newLayoutPicker(p, 1280, 720)
	pt := ui.NewTester(pk.view, 1280, 720)
	pt.SetDark(true)
	pt.Frame()
	checkLayoutBounds(t, pt, 1280, "purerecord_picker_zh", false)
	pt.SetDark(false)
	pt.Frame()
	checkLayoutBounds(t, pt, 1280, "", false)

	checkBarStatesLayout(t, p, "_zh", false)
}
