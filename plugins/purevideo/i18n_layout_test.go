//go:build windows

package purevideo

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unicode"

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

func checkLayoutBounds(t *testing.T, tt *ui.Tester, winW float32, shotName string, forbidHan, dark, vibrant bool) {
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
		outImg := img
		if vibrant {
			outImg = compositeOverMicaBackdrop(img, dark)
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, outImg); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, shotName+".png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func checkEnglishVideoView(t *testing.T, tt *ui.Tester, winW float32, shotName string, dark, vibrant bool) {
	t.Helper()
	checkLayoutBounds(t, tt, winW, shotName, true, dark, vibrant)
}

func TestEnglishPureVideoLayout(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)

	dir := t.TempDir()
	sample := filepath.Join(dir, "PureUtils-Showreel-4K.mp4")
	if err := os.WriteFile(sample, []byte("ftypmp42"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "02-Clip.mkv"), []byte("mkv"), 0o600)

	p := NewPlayer(config.DefaultPureVideoConfig(), PlayerCallbacks{
		Headless:       true,
		OnOpenSettings: func() {},
		BackendFactory: func(engine, _ string, _ uintptr, cb BackendCallbacks) (PlaybackBackend, string, error) {
			mb := &mockVideoBackend{
				kind: engine,
				cb:   cb,
				dur:  3*time.Minute + 45*time.Second,
				pos:  1*time.Minute + 12*time.Second,
			}
			return mb, engine, nil
		},
	})
	defer p.Shutdown()

	const winW, winH = 1080, 680
	tt := ui.NewTester(p.View, winW, winH)
	tt.SetTitleBar(ui.TitleBar{Height: topBarDIP, Right: 138})

	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		tt.SetDark(true)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		if vibrant {
			checkEnglishVideoView(t, tt, winW, "purevideo_empty_dark", true, vibrant)
		} else {
			checkEnglishVideoView(t, tt, winW, "", true, vibrant)
		}
		tt.SetDark(false)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		if vibrant {
			checkEnglishVideoView(t, tt, winW, "purevideo_empty_light", false, vibrant)
		} else {
			checkEnglishVideoView(t, tt, winW, "", false, vibrant)
		}
	}

	p.Open(sample)
	p.pos = 1*time.Minute + 12*time.Second
	p.dur = 3*time.Minute + 45*time.Second
	p.natW, p.natH = 3840, 2160
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		tt.SetDark(true)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		if vibrant {
			checkEnglishVideoView(t, tt, winW, "purevideo_playing_dark", true, vibrant)
		} else {
			checkEnglishVideoView(t, tt, winW, "", true, vibrant)
		}
		tt.SetDark(false)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		checkEnglishVideoView(t, tt, winW, "", false, vibrant)
	}

	p.setError("Unsupported codec or missing libmpv-2.dll")
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		tt.SetDark(true)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		if vibrant {
			checkEnglishVideoView(t, tt, winW, "purevideo_error_dark", true, vibrant)
		} else {
			checkEnglishVideoView(t, tt, winW, "", true, vibrant)
		}
		tt.SetDark(false)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		checkEnglishVideoView(t, tt, winW, "", false, vibrant)
	}
}

func TestChinesePureVideoLayout(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)

	dir := t.TempDir()
	sample := filepath.Join(dir, "PureUtils-Showreel-4K.mp4")
	if err := os.WriteFile(sample, []byte("ftypmp42"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "02-Clip.mkv"), []byte("mkv"), 0o600)

	p := NewPlayer(config.DefaultPureVideoConfig(), PlayerCallbacks{
		Headless:       true,
		OnOpenSettings: func() {},
		BackendFactory: func(engine, _ string, _ uintptr, cb BackendCallbacks) (PlaybackBackend, string, error) {
			mb := &mockVideoBackend{
				kind: engine,
				cb:   cb,
				dur:  3*time.Minute + 45*time.Second,
				pos:  1*time.Minute + 12*time.Second,
			}
			return mb, engine, nil
		},
	})
	defer p.Shutdown()

	const winW, winH = 1080, 680
	tt := ui.NewTester(p.View, winW, winH)
	tt.SetTitleBar(ui.TitleBar{Height: topBarDIP, Right: 138})

	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		tt.SetDark(true)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		if vibrant {
			checkLayoutBounds(t, tt, winW, "purevideo_empty_zh", false, true, vibrant)
		} else {
			checkLayoutBounds(t, tt, winW, "", false, true, vibrant)
		}
		tt.SetDark(false)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		checkLayoutBounds(t, tt, winW, "", false, false, vibrant)
	}

	p.Open(sample)
	p.pos = 1*time.Minute + 12*time.Second
	p.dur = 3*time.Minute + 45*time.Second
	p.natW, p.natH = 3840, 2160
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		tt.SetDark(true)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		if vibrant {
			checkLayoutBounds(t, tt, winW, "purevideo_playing_zh", false, true, vibrant)
		} else {
			checkLayoutBounds(t, tt, winW, "", false, true, vibrant)
		}
		tt.SetDark(false)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		checkLayoutBounds(t, tt, winW, "", false, false, vibrant)
	}
}
