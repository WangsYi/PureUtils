//go:build windows

package puremonitor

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

	"pureutils/pkg/purekit/i18n"
	"pureutils/plugins/puremonitor/collector"
)

func TestGeneratePureMonitorScreenshots(t *testing.T) {
	genDocs := os.Getenv("PUREUTILS_GEN_SHOTS") == "1"
	winuiDir := os.Getenv("PUREUTILS_WINUI_SHOT_DIR")
	if !genDocs && winuiDir == "" {
		t.Skip("set PUREUTILS_GEN_SHOTS=1 or PUREUTILS_WINUI_SHOT_DIR to generate screenshots")
	}

	prevPref, prevLang := i18n.Preference(), i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()
	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)

	h := newMockMonitorHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer p.Stop()

	inv := sampleTestInventory()
	snap := sampleTestSnapshot()
	p.SetSyntheticData(inv, snap)

	hist := p.engine.History()
	for i := 0; i < 24; i++ {
		s := snap
		ph := float64(i) * 0.42
		s.CPUPercent = 28 + 14*math.Sin(ph) + float64(i%3)*2.5
		s.RAMPct = 39 + 4*math.Sin(ph*0.5)
		if len(s.GPUs) > 0 {
			gpus := append([]collector.GPULive(nil), s.GPUs...)
			gpus[0].Load3D = 54 + 18*math.Cos(ph*0.8)
			s.GPUs = gpus
		}
		s.NetDownBps = (5.0 + 4.2*math.Sin(ph*0.9)) * 1024 * 1024
		hist.RecordSnapshot(s)
	}
	hist.RecordSnapshot(snap)

	cfg := p.Config()
	cfg.ShowFloating = true
	_ = p.ApplyConfig(cfg)

	dash := p.Dashboard()
	dash.SetTab(0)
	if genDocs {
		tt := ui.NewTester(dash.View, 920, 620)
		tt.SetDark(true)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)

		out := filepath.Join("..", "..", "docs", "screenshots", "monitor.png")
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if winuiDir != "" {
		vt := ui.NewTester(dash.View, 920, 660)
		vt.SetVibrancy(true)
		vt.SetTitleBar(ui.TitleBar{Height: 40, Right: 138})
		vt.SetDark(true)
		vt.Frame()
		vt.Advance(500 * time.Millisecond)
		comp := compositeOverMicaBackdrop(vt.Image(), true)
		var pbuf bytes.Buffer
		if err := png.Encode(&pbuf, comp); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(winuiDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(winuiDir, "winui_puremonitor_dark.png"), pbuf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if prevDir := os.Getenv("PUREUTILS_PM_PREVIEW_DIR"); prevDir != "" {
		vt := ui.NewTester(dash.View, 920, 660)
		vt.SetVibrancy(true)
		vt.SetTitleBar(ui.TitleBar{Height: 40, Right: 138})
		for _, spec := range []struct {
			dark bool
			name string
		}{
			{true, "preview_puremonitor_fluent_dark.png"},
			{false, "preview_puremonitor_fluent_light.png"},
		} {
			vt.SetDark(spec.dark)
			vt.Frame()
			vt.Advance(500 * time.Millisecond)
			comp := compositeOverMicaBackdrop(vt.Image(), spec.dark)
			var pbuf bytes.Buffer
			if err := png.Encode(&pbuf, comp); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(prevDir, spec.name), pbuf.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}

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
