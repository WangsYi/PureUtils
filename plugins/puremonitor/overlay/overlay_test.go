package overlay

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
	"pureutils/plugins/puremonitor/collector"
)

func assertValidNonUniformImage(t *testing.T, img *image.RGBA, name string) {
	t.Helper()
	if img == nil {
		t.Fatalf("%s: image is nil", name)
	}
	b := img.Bounds()
	if b.Dx() < 20 || b.Dy() < 20 {
		t.Fatalf("%s: tiny bounds %v", name, b)
	}
	first := img.RGBAAt(b.Min.X, b.Min.Y)
	for y := b.Min.Y; y < b.Max.Y; y += 2 {
		for x := b.Min.X; x < b.Max.X; x += 2 {
			if img.RGBAAt(x, y) != first {
				return
			}
		}
	}
	t.Fatalf("%s: image is completely uniform", name)
}

func assertValidCollapsedBarImage(t *testing.T, img *image.RGBA, edge string, scale float64, name string) {
	t.Helper()
	if img == nil {
		t.Fatalf("%s: collapsed bar image is nil", name)
	}
	if scale <= 0 {
		scale = 1
	}
	b := img.Bounds()
	if edge == "top" {
		minW, maxW := int(math.Round(26*scale)), int(math.Round(38*scale))
		minH, maxH := int(math.Round(10*scale)), int(math.Round(18*scale))
		if b.Dx() < minW || b.Dx() > maxW || b.Dy() < minH || b.Dy() > maxH {
			t.Fatalf("%s: unexpected top collapsed bar bounds %v at scale=%.2f", name, b, scale)
		}
	} else {
		minW, maxW := int(math.Round(10*scale)), int(math.Round(18*scale))
		minH, maxH := int(math.Round(36*scale)), int(math.Round(52*scale))
		if b.Dx() < minW || b.Dx() > maxW || b.Dy() < minH || b.Dy() > maxH {
			t.Fatalf("%s: unexpected side collapsed bar bounds %v at scale=%.2f", name, b, scale)
		}
	}

	cx := b.Min.X + b.Dx()/2
	cy := b.Min.Y + b.Dy()/2
	bg := img.RGBAAt(cx, cy)
	if bg.A == 0 {
		t.Fatalf("%s: collapsed bar center pixel has A=0 (mouse hit-testing would fail)", name)
	}

	absDiff := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	if edge == "top" {
		countPeaksAtCol := func(x int) int {
			span := int(math.Round(4.8 * scale))
			if span < 4 {
				span = 4
			}
			y0 := max(b.Min.Y+1, cy-span)
			y1 := min(b.Max.Y-2, cy+span)
			peaks := 0
			inPeak := false
			for y := y0; y <= y1; y++ {
				px := img.RGBAAt(x, y)
				diff := absDiff(px.R, bg.R) + absDiff(px.G, bg.G) + absDiff(px.B, bg.B)
				if diff > 35 {
					if !inPeak {
						peaks++
						inPeak = true
					}
				} else {
					inPeak = false
				}
			}
			return peaks
		}
		for _, dx := range []int{-2, 0, 2} {
			if peaks := countPeaksAtCol(cx + dx); peaks != 2 {
				t.Fatalf("%s: expected 2 distinct horizontal bars at x=%d, got %d peaks", name, cx+dx, peaks)
			}
		}
		return
	}

	countPeaksAtRow := func(y int) int {
		span := int(math.Round(4.5 * scale))
		if span < 3 {
			span = 3
		}
		x0 := max(b.Min.X+1, cx-span)
		x1 := min(b.Max.X-2, cx+span)
		peaks := 0
		inPeak := false
		for x := x0; x <= x1; x++ {
			px := img.RGBAAt(x, y)
			diff := absDiff(px.R, bg.R) + absDiff(px.G, bg.G) + absDiff(px.B, bg.B)
			if diff > 35 {
				if !inPeak {
					peaks++
					inPeak = true
				}
			} else {
				inPeak = false
			}
		}
		return peaks
	}

	for _, dy := range []int{-3, 0, 3} {
		if peaks := countPeaksAtRow(cy + dy); peaks != 2 {
			t.Fatalf("%s: expected 2 distinct vertical bars at y=%d, got %d peaks", name, cy+dy, peaks)
		}
	}
}

func richOverlaySnapshot() collector.SystemSnapshot {
	return collector.SystemSnapshot{
		CPUPercent:   96, // triggers crit threshold
		CPUFreqMHz:   4900,
		CPUTempC:     85, // warn threshold
		CPUPowerW:    112,
		RAMPct:       87, // warn threshold
		RAMUsedBytes: 24 * 1024 * 1024 * 1024,
		GPUs: []collector.GPULive{
			{
				Name:         "RTX 4070",
				Vendor:       "NVIDIA",
				Load3D:       98,
				LoadVideo:    15,
				VRAMUsedMB:   10240,
				VRAMTotalMB:  12288,
				TempC:        68,
				PowerW:       210,
				FanPct:       62,
				CoreClockMHz: 2650,
			},
		},
		Disks:            []collector.DiskLive{{Index: 0, TempC: 45}},
		DiskReadBps:      120 * 1024 * 1024,
		DiskWriteBps:     45 * 1024 * 1024,
		NetDownBps:       15_000_000,
		NetUpBps:         2_500_000,
		FPSActive:        true,
		FPS:              144,
		FPSAvg:           138,
		FPS1Low:          96,
		FPS01Low:         81,
		FrameTimeMs:      28.4, // >25ms exercises warn sparkline branch
		RecentFrameTimes: []float32{8.2, 12.4, 28.0, 125.0, 9.5, 16.0},
	}
}

func TestThemePaletteAndLevelColors(t *testing.T) {
	p0 := ThemePalette(true, 0, false)
	pMax := ThemePalette(false, 2.0, true)
	if !p0.Dark || pMax.Dark || pMax.Bg.A != 205 {
		t.Fatalf("unexpected palettes: dark=%+v light=%+v", p0, pMax)
	}

	if got := levelColor(collector.StatusCrit, collector.MetricCPU, p0); got != p0.Crit {
		t.Fatalf("crit color mismatch")
	}
	if got := levelColor(collector.StatusWarn, collector.MetricCPU, p0); got != p0.Warn {
		t.Fatalf("warn color mismatch")
	}
	if got := levelColor(collector.StatusNormal, collector.MetricNetDown, p0); got != p0.NetDown {
		t.Fatalf("netDown color mismatch")
	}
	if got := levelColor(collector.StatusNormal, collector.MetricNetUp, p0); got != p0.NetUp {
		t.Fatalf("netUp color mismatch")
	}
	if got := levelColor(collector.StatusNormal, collector.MetricFPS1Low, p0); got != p0.Success {
		t.Fatalf("FPS color mismatch")
	}

	snap := richOverlaySnapshot()
	for _, id := range []collector.MetricID{collector.MetricCPU, collector.MetricRAM, collector.MetricGPU, collector.MetricVRAM} {
		if pct, ok := metricPercent(id, snap); !ok || pct <= 0 {
			t.Fatalf("metricPercent(%s) = (%v, %v)", id, pct, ok)
		}
	}
	if _, ok := metricPercent(collector.MetricNetDown, snap); ok {
		t.Fatal("metricPercent(net_down) should be false")
	}
	if _, ok := metricPercent(collector.MetricGPU, collector.SystemSnapshot{}); ok {
		t.Fatal("metricPercent(gpu) on empty snapshot should be false")
	}
}

func TestRenderAllOverlayVariantsNonBlank(t *testing.T) {
	rich := richOverlaySnapshot()
	empty := collector.SystemSnapshot{CPUFreqMHz: 3200}

	// Taskbar: 2-row vs single-row, empty metrics fallback, dark & light, scaling 0 / 1 / 1.5
	for _, tc := range []struct {
		name    string
		layout  string
		metrics []string
		dark    bool
		scale   float64
		snap    collector.SystemSnapshot
	}{
		{"tb_2row_dark", "compact_2row", []string{"cpu", "ram", "net_down", "net_up", "gpu_temp"}, true, 1.0, rich},
		{"tb_1row_light", "single_row", []string{"cpu", "cpu_temp", "fps", "net_down"}, false, 1.5, rich},
		{"tb_empty_fallback", "compact_2row", nil, true, 0, empty},
	} {
		cfg := config.DefaultPureMonitorConfig()
		cfg.TaskbarLayout = tc.layout
		cfg.TaskbarMetrics = tc.metrics
		cfg.FontSize = 8 // exercises fontPx clamp to 10
		assertValidNonUniformImage(t, RenderTaskbarImage(tc.snap, cfg, tc.dark, tc.scale), tc.name)
	}

	// Floating: collapsed two-line bars (right/left/top/undocked, dark/light, alert & HiDPI) and expanded cards
	cfg := config.DefaultPureMonitorConfig()
	cfg.FloatLocked = true
	cfg.FloatMetrics = []string{"cpu", "ram", "gpu", "vram", "gpu_temp", "disk_temp", "fps"}
	assertValidNonUniformImage(t, RenderFloatingImage(rich, cfg, true, 1.0, false), "flt_exp_dark")
	assertValidNonUniformImage(t, RenderFloatingImage(rich, cfg, false, 1.25, false), "flt_exp_light")
	cfg.FloatMetrics = nil
	warnSnap := collector.SystemSnapshot{
		CPUPercent: 90,
		GPUs:       []collector.GPULive{{Name: "GPU", TempC: 61}},
	}
	assertValidCollapsedBarImage(t, RenderFloatingImage(warnSnap, cfg, true, 1.0, true), "right", 1.0, "flt_collapsed_warn_right")
	assertValidCollapsedBarImage(t, RenderFloatingImageAt(rich, cfg, true, 1.5, true, "right"), "right", 1.5, "flt_collapsed_crit_150")
	assertValidCollapsedBarImage(t, RenderFloatingImageAt(empty, cfg, false, 0, true, "right"), "right", 1.0, "flt_collapsed_empty_light")
	assertValidCollapsedBarImage(t, RenderFloatingImageAt(empty, cfg, true, 1.0, true, "left"), "left", 1.0, "flt_collapsed_left")
	assertValidCollapsedBarImage(t, RenderFloatingImageAt(empty, cfg, true, 1.0, true, "top"), "top", 1.0, "flt_collapsed_top")
	assertValidCollapsedBarImage(t, RenderFloatingImageAt(empty, cfg, false, 1.0, true, ""), "", 1.0, "flt_collapsed_free")

	// Game HUD: compact / detailed / graph (with FPS and with FPS=0)
	for _, style := range []string{"compact", "detailed", "graph"} {
		hcfg := config.DefaultPureMonitorConfig()
		hcfg.GameHUDStyle = style
		assertValidNonUniformImage(t, RenderGameHUDImage(rich, hcfg, 1.0), "hud_"+style+"_active")
		hcfg.GameHUDMetrics = nil
		assertValidNonUniformImage(t, RenderGameHUDImage(empty, hcfg, 0), "hud_"+style+"_idle")
	}
}

func TestNetUploadDownloadDistinctMarkersRendered(t *testing.T) {
	prevPref, prevLang := i18n.Preference(), i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	hasColorNear := func(img *image.RGBA, target color.NRGBA) bool {
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				px := img.RGBAAt(x, y)
				if px.A < 80 {
					continue
				}
				dr := int(px.R) - int(target.R)
				dg := int(px.G) - int(target.G)
				db := int(px.B) - int(target.B)
				if dr*dr+dg*dg+db*db < 2200 {
					return true
				}
			}
		}
		return false
	}

	snap := richOverlaySnapshot()
	th := ThemePalette(true, 0.9, false)
	for _, loc := range []struct {
		pref string
		lang i18n.Lang
	}{
		{i18n.PrefZH, i18n.LangZH},
		{i18n.PrefEN, i18n.LangEN},
	} {
		i18n.SetPreference(loc.pref)
		i18n.Set(loc.lang)
		cfg := config.DefaultPureMonitorConfig()
		cfg.TaskbarMetrics = []string{"cpu", "net_down", "net_up"}
		cfg.FloatMetrics = []string{"cpu", "net_down", "net_up"}

		tb := RenderTaskbarImage(snap, cfg, true, 1.0)
		if !hasColorNear(tb, th.NetDown) || !hasColorNear(tb, th.NetUp) {
			t.Fatalf("taskbar (%s) missing distinct NetDown/NetUp colored arrow markers", loc.lang)
		}
		flt := RenderFloatingImage(snap, cfg, true, 1.0, false)
		if !hasColorNear(flt, th.NetDown) || !hasColorNear(flt, th.NetUp) {
			t.Fatalf("floating card (%s) missing distinct NetDown/NetUp colored arrow markers", loc.lang)
		}
	}
}

func TestCompactOverlayDimensionsAndPreviews(t *testing.T) {
	prevPref, prevLang := i18n.Preference(), i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()
	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)

	snap := richOverlaySnapshot()
	cfg := config.DefaultPureMonitorConfig()
	cfg.TaskbarMetrics = []string{"cpu", "ram", "net_down", "net_up", "cpu_temp"}

	tb5 := RenderTaskbarImage(snap, cfg, true, 1.0)
	// Old fixed layout was 3*92 + 16 = 292px wide and 38px tall; dynamic compact strip must be strictly narrower & shorter.
	if tb5.Bounds().Dx() >= 250 || tb5.Bounds().Dy() != 34 {
		t.Fatalf("expected compact 5-metric taskbar bounds <250x34, got %v", tb5.Bounds())
	}

	cfg.TaskbarLayout = "single_row"
	tb1 := RenderTaskbarImage(snap, cfg, false, 1.0)
	if tb1.Bounds().Dy() != 26 {
		t.Fatalf("expected compact single_row height=26, got %v", tb1.Bounds())
	}

	flt := RenderFloatingImage(snap, cfg, true, 1.0, false)
	if flt.Bounds().Dx() > 164 {
		t.Fatalf("expected compact floating width <=164, got %d", flt.Bounds().Dx())
	}
	fltColRight := RenderFloatingImageAt(snap, cfg, true, 1.0, true, "right")
	if fltColRight.Bounds().Dx() != 14 || fltColRight.Bounds().Dy() != 44 {
		t.Fatalf("expected minimal 14x44 collapsed right bar, got %v", fltColRight.Bounds())
	}
	fltColLeft := RenderFloatingImageAt(snap, cfg, true, 1.0, true, "left")
	if fltColLeft.Bounds() != fltColRight.Bounds() {
		t.Fatalf("expected left/right bar same bounds: %v vs %v", fltColLeft.Bounds(), fltColRight.Bounds())
	}
	fltColTop := RenderFloatingImageAt(snap, cfg, true, 1.0, true, "top")
	if fltColTop.Bounds().Dx() != 32 || fltColTop.Bounds().Dy() != 14 {
		t.Fatalf("expected minimal 32x14 collapsed top bar, got %v", fltColTop.Bounds())
	}
	fltColFree := RenderFloatingImageAt(snap, cfg, true, 1.0, true, "")
	if fltColFree.Bounds().Dx() != 14 || fltColFree.Bounds().Dy() != 44 {
		t.Fatalf("expected minimal 14x44 collapsed free bar, got %v", fltColFree.Bounds())
	}

	normSnap := collector.SystemSnapshot{CPUPercent: 24, RAMPct: 35}
	fltColNorm := RenderFloatingImageAt(normSnap, cfg, true, 1.0, true, "right")
	fltColLight := RenderFloatingImageAt(normSnap, cfg, false, 1.0, true, "right")
	assertValidCollapsedBarImage(t, fltColNorm, "right", 1.0, "flt_col_norm")
	assertValidCollapsedBarImage(t, fltColLight, "right", 1.0, "flt_col_light")
	critPx := fltColRight.RGBAAt(4, 22)
	normPx := fltColNorm.RGBAAt(4, 22)
	if int(critPx.R)-int(critPx.G) < 80 {
		t.Fatalf("expected crit bar lines tinted red, got %+v", critPx)
	}
	if int(normPx.R)-int(normPx.G) > 20 {
		t.Fatalf("expected normal bar lines neutral silver, got %+v", normPx)
	}

	if dir := os.Getenv("PUREUTILS_OVERLAY_PREVIEW_DIR"); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		cfg.TaskbarLayout = "compact_2row"
		saveOverlayPreview := func(name string, img *image.RGBA) {
			var buf bytes.Buffer
			if err := png.Encode(&buf, img); err == nil {
				_ = os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644)
			}
		}
		saveOverlayPreview("taskbar_5_dark", RenderTaskbarImage(snap, cfg, true, 1.0))
		cfg6 := cfg.Clone()
		cfg6.TaskbarMetrics = []string{"cpu", "ram", "net_down", "net_up", "cpu_temp", "gpu_temp"}
		saveOverlayPreview("taskbar_6_dark", RenderTaskbarImage(snap, cfg6, true, 1.0))
		saveOverlayPreview("taskbar_light", RenderTaskbarImage(snap, cfg, false, 1.0))
		saveOverlayPreview("float_dark", RenderFloatingImage(snap, cfg, true, 1.0, false))
		saveOverlayPreview("float_light", RenderFloatingImage(snap, cfg, false, 1.0, false))

		warnSnap := collector.SystemSnapshot{CPUPercent: 88, RAMPct: 45}
		colRightDark := RenderFloatingImageAt(normSnap, cfg, true, 1.0, true, "right")
		colRightLight := fltColLight
		colLeftDark := RenderFloatingImageAt(normSnap, cfg, true, 1.0, true, "left")
		colTopDark := RenderFloatingImageAt(normSnap, cfg, true, 1.0, true, "top")
		colFreeDark := RenderFloatingImageAt(normSnap, cfg, true, 1.0, true, "")
		colWarnDark := RenderFloatingImageAt(warnSnap, cfg, true, 1.0, true, "right")
		colCritDark := fltColRight
		colRight150 := RenderFloatingImageAt(normSnap, cfg, true, 1.5, true, "right")

		saveOverlayPreview("float_collapsed_right_dark", colRightDark)
		saveOverlayPreview("float_collapsed_right_light", colRightLight)
		saveOverlayPreview("float_collapsed_left_dark", colLeftDark)
		saveOverlayPreview("float_collapsed_top_dark", colTopDark)
		saveOverlayPreview("float_collapsed_free_dark", colFreeDark)
		saveOverlayPreview("float_collapsed_warn_dark", colWarnDark)
		saveOverlayPreview("float_collapsed_crit_dark", colCritDark)
		saveOverlayPreview("float_collapsed_right_150", colRight150)

		// Build a 4x zoomed comparison sheet on dark & light desktop backdrops for visual inspection.
		const scale4 = 4
		sheetW, sheetH := 760, 280
		sheet := image.NewRGBA(image.Rect(0, 0, sheetW, sheetH))
		fillRect := func(x0, y0, x1, y1 int, bg color.RGBA) {
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					sheet.SetRGBA(x, y, bg)
				}
			}
		}
		fillRect(0, 0, sheetW, sheetH/2, color.RGBA{R: 30, G: 41, B: 59, A: 255})
		fillRect(0, sheetH/2, sheetW, sheetH, color.RGBA{R: 226, G: 232, B: 240, A: 255})
		blit4x := func(src *image.RGBA, dstX, dstY int) {
			sb := src.Bounds()
			for sy := sb.Min.Y; sy < sb.Max.Y; sy++ {
				for sx := sb.Min.X; sx < sb.Max.X; sx++ {
					sp := src.RGBAAt(sx, sy)
					sa := float64(sp.A) / 255.0
					for dy := 0; dy < scale4; dy++ {
						for dx := 0; dx < scale4; dx++ {
							px := dstX + (sx-sb.Min.X)*scale4 + dx
							py := dstY + (sy-sb.Min.Y)*scale4 + dy
							bg := sheet.RGBAAt(px, py)
							r := uint8(math.Min(255, float64(sp.R)+float64(bg.R)*(1-sa)))
							g := uint8(math.Min(255, float64(sp.G)+float64(bg.G)*(1-sa)))
							b := uint8(math.Min(255, float64(sp.B)+float64(bg.B)*(1-sa)))
							sheet.SetRGBA(px, py, color.RGBA{R: r, G: g, B: b, A: 255})
						}
					}
				}
			}
		}
		blit4x(colLeftDark, 30, 24)
		blit4x(colRightDark, 120, 24)
		blit4x(colFreeDark, 210, 24)
		blit4x(colTopDark, 300, 40)
		blit4x(colWarnDark, 460, 24)
		blit4x(colCritDark, 550, 24)
		blit4x(colRight150, 640, 12)

		blit4x(RenderFloatingImageAt(normSnap, cfg, false, 1.0, true, "left"), 30, sheetH/2+24)
		blit4x(colRightLight, 120, sheetH/2+24)
		blit4x(RenderFloatingImageAt(normSnap, cfg, false, 1.0, true, ""), 210, sheetH/2+24)
		blit4x(RenderFloatingImageAt(normSnap, cfg, false, 1.0, true, "top"), 300, sheetH/2+40)
		blit4x(RenderFloatingImageAt(warnSnap, cfg, false, 1.0, true, "right"), 460, sheetH/2+24)
		blit4x(RenderFloatingImageAt(snap, cfg, false, 1.0, true, "right"), 550, sheetH/2+24)
		blit4x(RenderFloatingImageAt(normSnap, cfg, false, 1.5, true, "right"), 640, sheetH/2+12)
		saveOverlayPreview("float_collapsed_sheet_4x", sheet)
	}
}

func TestCollapsedBarMetricsSelection(t *testing.T) {
	def := config.DefaultPureMonitorConfig()
	if got := collapsedBarMetrics(def); len(got) != 2 || got[0] != collector.MetricCPU || got[1] != collector.MetricRAM {
		t.Fatalf("expected default [cpu, ram], got %v", got)
	}

	netOnlyFloat := def.Clone()
	netOnlyFloat.FloatMetrics = []string{"net_down", "net_up"}
	if got := collapsedBarMetrics(netOnlyFloat); len(got) != 2 || got[0] != collector.MetricNetDown || got[1] != collector.MetricNetUp {
		t.Fatalf("expected network-only FloatMetrics to adapt collapsed bar to [net_down, net_up], got %v", got)
	}

	explicit := netOnlyFloat.Clone()
	explicit.FloatCollapsedMetrics = []string{"gpu_temp", "fps"}
	if got := collapsedBarMetrics(explicit); len(got) != 2 || got[0] != collector.MetricGPUTemp || got[1] != collector.MetricFPS {
		t.Fatalf("expected explicit collapsed metrics [gpu_temp, fps], got %v", got)
	}

	single := def.Clone()
	single.FloatCollapsedMetrics = []string{"net_down"}
	if got := collapsedBarMetrics(single); len(got) != 1 || got[0] != collector.MetricNetDown {
		t.Fatalf("expected single collapsed metric [net_down], got %v", got)
	}
	img := RenderFloatingImageAt(collector.SystemSnapshot{NetDownBps: 512 * 1024}, single, true, 1.0, true, "right")
	if img == nil || img.Bounds().Dx() != 14 || img.Bounds().Dy() != 44 {
		t.Fatalf("expected valid 14x44 single-bar image, got %v", img.Bounds())
	}
}

func TestCollapsedBarDynamicTrafficLevels(t *testing.T) {
	if r := logSpeedRatio(0, 100*1024*1024); r != 0 {
		t.Fatalf("expected 0 B/s ratio = 0, got %v", r)
	}
	r10K := logSpeedRatio(10*1024, 100*1024*1024)
	r1M := logSpeedRatio(1024*1024, 100*1024*1024)
	r100M := logSpeedRatio(100*1024*1024, 100*1024*1024)
	if !(r10K > 0.15 && r10K < 0.30 && r1M > 0.50 && r1M < 0.70 && r1M > r10K && r100M == 1.0) {
		t.Fatalf("unexpected logSpeedRatio curve: 10K=%v 1M=%v 100M=%v", r10K, r1M, r100M)
	}

	cfg := config.DefaultPureMonitorConfig()
	cfg.FloatMetrics = []string{"net_down", "net_up"}
	cfg.FloatCollapsedMetrics = []string{"net_down", "net_up"}

	idleSnap := collector.SystemSnapshot{}
	lightSnap := collector.SystemSnapshot{NetDownBps: 20 * 1024, NetUpBps: 5 * 1024}
	heavySnap := collector.SystemSnapshot{NetDownBps: 30 * 1024 * 1024, NetUpBps: 10 * 1024 * 1024}

	countVivid := func(img *image.RGBA, target color.NRGBA, x0, y0, x1, y1 int) int {
		n := 0
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				px := img.RGBAAt(x, y)
				if px.A < 150 {
					continue
				}
				dr := int(px.R) - int(target.R)
				dg := int(px.G) - int(target.G)
				db := int(px.B) - int(target.B)
				if dr*dr+dg*dg+db*db < 1800 {
					n++
				}
			}
		}
		return n
	}

	for _, tc := range []struct {
		name  string
		edge  string
		dark  bool
		scale float64
	}{
		{"side_dark_1x", "right", true, 1.0},
		{"side_light_150", "right", false, 1.5},
		{"top_dark_1x", "top", true, 1.0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := ThemePalette(tc.dark, cfg.FloatOpacity, false)
			imgIdle := RenderFloatingImageAt(idleSnap, cfg, tc.dark, tc.scale, true, tc.edge)
			imgLight := RenderFloatingImageAt(lightSnap, cfg, tc.dark, tc.scale, true, tc.edge)
			imgHeavy := RenderFloatingImageAt(heavySnap, cfg, tc.dark, tc.scale, true, tc.edge)

			assertValidCollapsedBarImage(t, imgIdle, tc.edge, tc.scale, tc.name+"_idle")

			b := imgHeavy.Bounds()
			if tc.edge == "top" {
				// Top bar (green=down), bottom bar (blue=up)
				midY := b.Dy() / 2
				if g := countVivid(imgIdle, th.NetDown, 0, 0, b.Dx(), midY); g != 0 {
					t.Fatalf("expected 0 vivid green fill when idle, got %d", g)
				}
				if u := countVivid(imgIdle, th.NetUp, 0, midY, b.Dx(), b.Dy()); u != 0 {
					t.Fatalf("expected 0 vivid blue fill when idle, got %d", u)
				}
				gLight := countVivid(imgLight, th.NetDown, 0, 0, b.Dx(), midY)
				gHeavy := countVivid(imgHeavy, th.NetDown, 0, 0, b.Dx(), midY)
				uLight := countVivid(imgLight, th.NetUp, 0, midY, b.Dx(), b.Dy())
				uHeavy := countVivid(imgHeavy, th.NetUp, 0, midY, b.Dx(), b.Dy())
				if gLight == 0 || gHeavy <= gLight || uLight == 0 || uHeavy <= uLight {
					t.Fatalf("expected traffic bars to grow with throughput: down(%d->%d) up(%d->%d)", gLight, gHeavy, uLight, uHeavy)
				}
				return
			}

			// Left bar (green=down), right bar (blue=up)
			midX := b.Dx() / 2
			if g := countVivid(imgIdle, th.NetDown, 0, 0, midX, b.Dy()); g != 0 {
				t.Fatalf("expected 0 vivid green fill when idle, got %d", g)
			}
			if u := countVivid(imgIdle, th.NetUp, midX, 0, b.Dx(), b.Dy()); u != 0 {
				t.Fatalf("expected 0 vivid blue fill when idle, got %d", u)
			}
			gLight := countVivid(imgLight, th.NetDown, 0, 0, midX, b.Dy())
			gHeavy := countVivid(imgHeavy, th.NetDown, 0, 0, midX, b.Dy())
			uLight := countVivid(imgLight, th.NetUp, midX, 0, b.Dx(), b.Dy())
			uHeavy := countVivid(imgHeavy, th.NetUp, midX, 0, b.Dx(), b.Dy())
			if gLight == 0 || gHeavy <= gLight || uLight == 0 || uHeavy <= uLight {
				t.Fatalf("expected traffic bars to grow with throughput: down(%d->%d) up(%d->%d)", gLight, gHeavy, uLight, uHeavy)
			}
		})
	}
}
