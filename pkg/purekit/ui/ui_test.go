package ui

import (
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
)

func TestPaletteAndComponentsRender(t *testing.T) {
	dark := PaletteFor(true)
	light := PaletteFor(false)
	if !dark.Dark || light.Dark || dark.Bg == light.Bg {
		t.Fatalf("unexpected palette tokens: dark=%v light=%v", dark.Dark, light.Dark)
	}

	view := func(c *mygoui.Context) {
		pal := ApplyTheme(c)
		mygoui.Column(c).Children(func() {
			SettingCard(c, "常规", "说明文字", pal, func() {
				SettingRow(c, "开关项", "描述", pal, func() {
					PillBadge(c, "已启用", pal.AccentText, pal.Accent)
					Keycap(c, "Alt+Space", pal)
					IconButton(c, IconSettings, "设置", "打开设置", true, false, pal)
					FramedIconButton(c, IconPin, "贴图", "贴图", false, false, 32, pal)
					HudIconButton(c, IconCopy, "复制", "复制", false, false, false, pal)
				})
			})
			EmptyState(c, IconSearch, "暂无内容", "试试输入关键词", pal, func() {
				PillBadgeBordered(c, "操作", pal.Text, pal.CardBg, pal.Border)
			})
		})
	}

	tt := mygoui.NewTester(view, 640, 480)
	tt.Frame()
	for _, want := range []string{"常规", "开关项", "Alt+Space", "暂无内容"} {
		if !tt.HasText(want) {
			t.Fatalf("rendered UI missing %q; got %v", want, tt.Texts())
		}
	}

	icon, label, _, _ := KindVisual(core.KindImage, dark)
	if icon == nil || label != "图片" {
		t.Fatalf("KindVisual = (%v, %q)", icon, label)
	}
}

func TestWrapTextLines(t *testing.T) {
	lines, maxW, trunc := WrapTextLines("hello world foo bar baz\r\n第二行测试文本用于换行验证", 13, 120, 3)
	if len(lines) < 2 || maxW <= 0 {
		t.Fatalf("WrapTextLines = (%v, %v, %v)", lines, maxW, trunc)
	}
	if trunc {
		// Check capped output behavior
		lines2, _, trunc2 := WrapTextLines("a\nb\nc\nd\ne", 13, 200, 2)
		if !trunc2 || len(lines2) != 2 {
			t.Fatalf("expected truncation at 2 lines, got len=%d trunc=%v", len(lines2), trunc2)
		}
	} else {
		_, _, trunc2 := WrapTextLines("1\n2\n3\n4", 13, 200, 2)
		if !trunc2 {
			t.Fatal("expected truncation when lines exceed maxLines")
		}
	}
}

func TestInfoTipAndSettingTipsHover(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()
	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)

	const cardTip = "Card explanation"
	const rowTip = "Row explanation"
	const blockTip = "Block explanation"

	view := func(c *mygoui.Context) {
		pal := ApplyTheme(c)
		mygoui.Column(c).Padding(40, 20).Gap(12).Children(func() {
			SettingCardTip(c, "Card Title", cardTip, pal, func() {
				SettingRowTip(c, "Row Title", rowTip, pal, func() {
					PillBadge(c, "On", pal.AccentText, pal.Accent)
				})
				SettingBlockTip(c, "Block Title", blockTip, pal, func() {
					InfoTip(c, "", pal)
					PillBadge(c, "Option", pal.Text, pal.ControlBg)
				})
			})
		})
	}

	tt := mygoui.NewTester(view, 640, 480)
	for _, dark := range []bool{true, false} {
		tt.SetDark(dark)
		tt.Move(0, 0)
		tt.Frame()

		for _, want := range []string{"Card Title", "Row Title", "Block Title"} {
			if !tt.HasText(want) {
				t.Fatalf("dark=%v missing %q; got %v", dark, want, tt.Texts())
			}
		}
		if tt.HasText(cardTip) || tt.HasText(rowTip) || tt.HasText(blockTip) {
			t.Fatalf("dark=%v tooltip should be hidden before hover; texts=%v", dark, tt.Texts())
		}

		// Empty tip must not add an extra "Info" button; find first Info icon (next to Card Title).
		r, ok := tt.Find("Info")
		if !ok {
			t.Fatalf("dark=%v missing Info icon button", dark)
		}
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
		if !tt.HasText(cardTip) {
			t.Fatalf("dark=%v expected hover tooltip %q to show; texts=%v", dark, cardTip, tt.Texts())
		}

		// Hover row and block InfoTips beside their titles.
		if rRow, ok := tt.Find("Row Title"); ok {
			tt.Move(rRow.X+rRow.W+14, rRow.Y+rRow.H/2)
			tt.Frame()
			if !tt.HasText(rowTip) {
				t.Fatalf("dark=%v expected row hover tooltip %q to show; texts=%v", dark, rowTip, tt.Texts())
			}
		} else {
			t.Fatalf("dark=%v missing Row Title bounds", dark)
		}
		if rBlock, ok := tt.Find("Block Title"); ok {
			tt.Move(rBlock.X+rBlock.W+14, rBlock.Y+rBlock.H/2)
			tt.Frame()
			if !tt.HasText(blockTip) {
				t.Fatalf("dark=%v expected block hover tooltip %q to show; texts=%v", dark, blockTip, tt.Texts())
			}
		} else {
			t.Fatalf("dark=%v missing Block Title bounds", dark)
		}

		tt.Move(0, 0)
		tt.Frame()
		if tt.HasText(cardTip) || tt.HasText(rowTip) || tt.HasText(blockTip) {
			t.Fatalf("dark=%v expected hover tooltips to hide after pointer leaves", dark)
		}
	}
}

func TestVibrantPaletteAndWindowTitleBar(t *testing.T) {
	for _, dark := range []bool{true, false} {
		pal := PaletteForSurface(dark, true)
		if !pal.Vibrant {
			t.Fatalf("dark=%v expected Vibrant=true", dark)
		}
		if pal.Bg != mygoui.Transparent {
			t.Fatalf("dark=%v vibrant Bg = %v, want Transparent", dark, pal.Bg)
		}
		if pal.BgSolid.A != 255 {
			t.Fatalf("dark=%v vibrant BgSolid should be opaque, got A=%d", dark, pal.BgSolid.A)
		}
	}

	var gotVibrant bool
	view := func(c *mygoui.Context) {
		pal := ApplyTheme(c)
		gotVibrant = pal.Vibrant
		mygoui.Column(c).Fill().Background(pal.Bg).Children(func() {
			WindowTitleBar(c, pal, IconSettings, pal.Accent, pal.AccentEnd, "PureUtils Settings", "1.4.0", 40, nil)
			SettingCard(c, "Appearance", "", pal, func() {
				SettingRow(c, "Material", "Windows 11 Mica", pal, func() {
					PillBadge(c, "Active", pal.Accent, pal.AccentSoft)
				})
			})
		})
	}

	tt := mygoui.NewTester(view, 720, 480)
	if gotVibrant {
		t.Fatal("expected Vibrant=false before SetVibrancy(true)")
	}
	tt.SetTitleBar(mygoui.TitleBar{Height: 40, Right: 138})
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			tt.SetDark(dark)
			tt.Advance(500 * time.Millisecond)
			tt.Frame()
			if gotVibrant != vibrant {
				t.Fatalf("vibrant=%v dark=%v expected ApplyTheme Vibrant=%v, got %v", vibrant, dark, vibrant, gotVibrant)
			}
			for _, want := range []string{"PureUtils Settings", "1.4.0", "Appearance", "Material"} {
				if !tt.HasText(want) {
					t.Fatalf("vibrant=%v dark=%v view missing %q; got %v", vibrant, dark, want, tt.Texts())
				}
			}
			r, ok := tt.Find("PureUtils Settings")
			if !ok || r.X+r.W > 720-138 {
				t.Fatalf("vibrant=%v dark=%v titlebar text overlapped caption area: ok=%v rect=%+v", vibrant, dark, ok, r)
			}
		}
	}

	// Standard Windows 11 Mica surface tokens must avoid bright white washes.
	darkMica := PaletteForSurface(true, true)
	if darkMica.Bg != mygoui.Transparent {
		t.Fatalf("dark Mica Bg must be transparent, got %+v", darkMica.Bg)
	}
	if darkMica.SidebarBg.R != 0 || darkMica.SidebarBg.G != 0 || darkMica.SidebarBg.B != 0 || darkMica.SidebarBg.A == 0 {
		t.Fatalf("dark Mica SidebarBg should use a subtle dark tint, got %+v", darkMica.SidebarBg)
	}
	if darkMica.BgElevated.A > 10 {
		t.Fatalf("dark Mica BgElevated alpha too bright: %d", darkMica.BgElevated.A)
	}

	lightMica := PaletteForSurface(false, true)
	if lightMica.Bg != mygoui.Transparent {
		t.Fatalf("light Mica Bg must be transparent, got %+v", lightMica.Bg)
	}
	if lightMica.SidebarBg.R >= 128 || lightMica.BgElevated.A > 110 || lightMica.CardBg.A > 140 || lightMica.ControlBg.A > 175 {
		t.Fatalf("light Mica surface layers too bright: sidebar=%+v elevated=%+v card=%+v control=%+v",
			lightMica.SidebarBg, lightMica.BgElevated, lightMica.CardBg, lightMica.ControlBg)
	}
}

func TestFluent2TokensAndHudGlassContrast(t *testing.T) {
	for _, vibrant := range []bool{true, false} {
		dark := PaletteForSurface(true, vibrant)
		light := PaletteForSurface(false, vibrant)

		// WinUI 3 surface & stroke invariants:
		// - Cards must have zero white top Specular highlight (Specular == Transparent).
		// - SpecularStrong stays subtle and non-zero for floating glass popovers.
		// - Dark cards use a subtle dark hairline CardBorder (R=G=B=0), never bright white.
		// - BorderStrong in Dark mode stays restrained (<= ~0.09 alpha).
		for _, pal := range []Palette{dark, light} {
			if pal.Specular != mygoui.Transparent {
				t.Fatalf("dark=%v vibrant=%v Specular must be Transparent (no white top line on cards), got %+v",
					pal.Dark, pal.Vibrant, pal.Specular)
			}
			if pal.SpecularStrong.A == 0 {
				t.Fatalf("dark=%v vibrant=%v SpecularStrong must be non-zero for floating glass popovers",
					pal.Dark, pal.Vibrant)
			}
			if pal.CardBorder.A == 0 || pal.CardBorder.R != 0 || pal.CardBorder.G != 0 || pal.CardBorder.B != 0 {
				t.Fatalf("dark=%v vibrant=%v CardBorder must be a subtle dark hairline, got %+v",
					pal.Dark, pal.Vibrant, pal.CardBorder)
			}
			if pal.Dark && pal.BorderStrong.A > 25 {
				t.Fatalf("dark=%v vibrant=%v dark BorderStrong too bright: %+v",
					pal.Dark, pal.Vibrant, pal.BorderStrong)
			}
			if pal.SurfaceStroke.A == 0 || pal.SurfaceGlass.A == 0 || pal.SurfaceGlassBorder.A == 0 {
				t.Fatalf("dark=%v vibrant=%v missing surface glass tokens: stroke=%+v glass=%+v border=%+v",
					pal.Dark, pal.Vibrant, pal.SurfaceStroke, pal.SurfaceGlass, pal.SurfaceGlassBorder)
			}
			if pal.AmbientScrim.A == 0 || pal.AccentGlow.A == 0 || pal.HudPressed.A == 0 {
				t.Fatalf("dark=%v vibrant=%v missing ambient/accent/hud tokens: scrim=%+v glow=%+v pressed=%+v",
					pal.Dark, pal.Vibrant, pal.AmbientScrim, pal.AccentGlow, pal.HudPressed)
			}
			if pal.HudGlassTint.A == 0 || pal.HudGlassBorder.A == 0 || pal.HudGlassSpecular.A == 0 ||
				pal.HudGlassHover.A == 0 || pal.HudGlassPressed.A == 0 {
				t.Fatalf("dark=%v vibrant=%v missing HudGlass tokens", pal.Dark, pal.Vibrant)
			}
		}

		// Adaptive HUD glass polarity: dark mode has dark glass + bright text; light mode has bright glass + dark text.
		if dark.HudGlassTint.R > 60 || dark.HudGlassText.R < 200 {
			t.Fatalf("vibrant=%v dark HudGlass contrast inverted: tint=%+v text=%+v",
				vibrant, dark.HudGlassTint, dark.HudGlassText)
		}
		if light.HudGlassTint.R < 220 || light.HudGlassText.R > 60 {
			t.Fatalf("vibrant=%v light HudGlass contrast inverted: tint=%+v text=%+v",
				vibrant, light.HudGlassTint, light.HudGlassText)
		}
	}
}

func TestFluent2EasingAndMotionPresets(t *testing.T) {
	curves := []struct {
		name string
		fn   mygoui.Easing
	}{
		{"FluentDecelerateMax", FluentDecelerateMax},
		{"FluentDecelerate", FluentDecelerate},
		{"FluentAccelerate", FluentAccelerate},
		{"FluentEasyEase", FluentEasyEase},
	}
	for _, tc := range curves {
		if tc.fn == nil {
			t.Fatalf("%s is nil", tc.name)
		}
		if v0 := tc.fn(0); v0 < -0.001 || v0 > 0.001 {
			t.Fatalf("%s(0) = %v, want ~0", tc.name, v0)
		}
		if v1 := tc.fn(1); v1 < 0.999 || v1 > 1.001 {
			t.Fatalf("%s(1) = %v, want ~1", tc.name, v1)
		}
	}
	if FluentDecelerateMax(0.3) <= 0.3 || FluentDecelerate(0.3) <= 0.3 {
		t.Fatalf("decelerate curves should front-load motion: max=%v std=%v",
			FluentDecelerateMax(0.3), FluentDecelerate(0.3))
	}
	if FluentAccelerate(0.3) >= 0.3 {
		t.Fatalf("accelerate curve should back-load motion: accel=%v", FluentAccelerate(0.3))
	}

	// Verify spring presets and transitions render cleanly across Dark/Light Mica and opaque fallback.
	showBar := true
	showPopover := false
	clicks := 0

	view := func(c *mygoui.Context) {
		pal := ApplyTheme(c)
		mygoui.Column(c).Fill().Padding(16).Gap(10).Background(pal.Bg).Children(func() {
			if showBar {
				mygoui.Row(c.Key("floating-bar")).Padding(6, 10).Gap(6).Radius(10).
					Material(MediaHudGlass(pal)).Border(1, pal.HudGlassBorder).
					Transition(BarFadeTransition).Children(func() {
					if IconButton(c.Key("ib-std"), IconRotateCw, "Rotate", "Rotate 90", false, false, pal).Clicked() {
						clicks++
					}
					IconButton(c.Key("ib-act"), IconFlipHorizontal, "Flip H", "Flip horizontal", true, false, pal)
					IconButton(c.Key("ib-dng"), IconTrash, "Delete", "Delete item", false, true, pal)
					FramedIconButton(c.Key("fib-std"), IconZoomIn, "Zoom In", "Zoom in", false, false, 30, pal)
					FramedIconButton(c.Key("fib-act"), IconZoomOut, "Zoom Out", "Zoom out", true, false, 30, pal)
					HudIconButton(c.Key("hib-std"), IconFitScreen, "Fit", "Fit to screen", false, false, false, pal)
					HudIconButton(c.Key("hib-act"), IconGallery, "Filmstrip", "Toggle filmstrip", true, false, false, pal)
					HudIconButton(c.Key("hib-dis"), IconFlipVertical, "Flip V", "Flip vertical", false, true, false, pal)
					if AdaptiveHudIconButton(c.Key("ahib-std"), IconChevronLeft, "Previous", "Previous photo", false, false, false, pal).Clicked() {
						showPopover = !showPopover
					}
					AdaptiveHudIconButton(c.Key("ahib-act"), IconChevronRight, "Next", "Next photo", true, false, false, pal)
					AdaptiveHudIconButton(c.Key("ahib-dng"), IconTrash, "Remove", "Remove photo", false, false, true, pal)
					AdaptiveHudIconButton(c.Key("ahib-dis"), IconClose, "Disabled", "Disabled", false, true, false, pal)
				})
			}
			if showPopover {
				mygoui.Box(c.Key("popover")).Padding(10, 14).Radius(10).
					Material(SurfaceGlass(pal)).Border(1, pal.SurfaceGlassBorder).
					Transition(PopoverTransition).Children(func() {
					mygoui.Text(c, "Photo Details").FontSize(12).TextColor(pal.Text)
				})
			}
			mygoui.Box(c.Key("dialog-card")).Padding(10, 14).Radius(10).
				Background(pal.CardBg).Border(1, pal.SurfaceStroke).
				Transition(DialogTransition).Children(func() {
				mygoui.Text(c, "Fluent 2 Motion").FontSize(12).TextColor(pal.Text)
			})
		})
	}

	tt := mygoui.NewTester(view, 760, 420)
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			tt.SetDark(dark)
			tt.Advance(500 * time.Millisecond)
			tt.Frame()
			if !tt.HasText("Fluent 2 Motion") {
				t.Fatalf("vibrant=%v dark=%v missing dialog text", vibrant, dark)
			}
		}
	}

	// Exercise tactile hover/click/press scale + popover reveal.
	tt.SetVibrancy(true)
	tt.SetDark(true)
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if r, ok := tt.Find("Rotate"); ok {
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
		tt.Click("Rotate")
		tt.Advance(500 * time.Millisecond)
		tt.Frame()
		if clicks == 0 {
			t.Fatal("expected Rotate IconButton click to register")
		}
	} else {
		t.Fatal("missing Rotate button")
	}

	if _, ok := tt.Find("Previous"); ok {
		tt.Click("Previous")
		tt.Advance(500 * time.Millisecond)
		tt.Frame()
		if !tt.HasText("Photo Details") {
			t.Fatalf("expected popover to appear after clicking AdaptiveHudIconButton; texts=%v", tt.Texts())
		}
	} else {
		t.Fatal("missing Previous AdaptiveHudIconButton")
	}

	// Exercise BarFadeTransition exit cleanly.
	showBar = false
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
}

func TestWinUI3SettingsItemCardAndExpander(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()
	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)

	expSimple := false
	expRich := true
	trailingClicks := 0

	view := func(c *mygoui.Context) {
		pal := ApplyTheme(c)
		mygoui.Column(c).Fill().Padding(16).Gap(6).Background(pal.Bg).Children(func() {
			SettingsItemCard(c, IconSliders, "Appearance", "Windows 11 Mica surface", "Uses DWM Mica when available", pal, func() {
				PillBadge(c, "Mica", pal.Accent, pal.AccentSoft)
			})
			SettingsExpander(c, "exp-simple", IconSettings, "Simple Section", "Click to expand", "", &expSimple, pal, nil, func() {
				mygoui.Text(c, "Simple Body Content").FontSize(12).TextColor(pal.Text)
			})
			SettingsExpander(c, "exp-rich", IconShield, "Advanced Options", "With tip and trailing action", "Detailed expander help", &expRich, pal,
				func() {
					if mygoui.Button(c, "Action").Clicked() {
						trailingClicks++
					}
				},
				func() {
					mygoui.Text(c, "Rich Body Content").FontSize(12).TextColor(pal.Text)
				},
			)
			// Verify nil expanded pointer is handled safely without panicking.
			SettingsExpander(c, "exp-nil", nil, "Nil Safe", "", "", nil, pal, nil, func() {
				mygoui.Text(c, "Hidden Nil Body").FontSize(12).TextColor(pal.Text)
			})
		})
	}

	tt := mygoui.NewTester(view, 680, 480)
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			tt.SetDark(dark)
			tt.Advance(500 * time.Millisecond)
			tt.Frame()
			for _, want := range []string{"Appearance", "Simple Section", "Advanced Options", "Rich Body Content", "Nil Safe"} {
				if !tt.HasText(want) {
					t.Fatalf("vibrant=%v dark=%v missing %q; texts=%v", vibrant, dark, want, tt.Texts())
				}
			}
			if tt.HasText("Simple Body Content") {
				t.Fatalf("vibrant=%v dark=%v collapsed expander body should not be visible", vibrant, dark)
			}
		}
	}

	// Expand the simple expander via header click.
	tt.SetVibrancy(true)
	tt.SetDark(true)
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	tt.Click("Simple Section")
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if !expSimple || !tt.HasText("Simple Body Content") {
		t.Fatalf("expected Simple Section to expand; expSimple=%v texts=%v", expSimple, tt.Texts())
	}

	// Clicking trailing button inside rich expander must not collapse the expander.
	tt.Click("Action")
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if trailingClicks != 1 || !expRich || !tt.HasText("Rich Body Content") {
		t.Fatalf("trailing click failed or toggled expander: clicks=%d expRich=%v", trailingClicks, expRich)
	}

	// Collapse the rich expander via its header click, then re-expand via chevron.
	tt.Click("Advanced Options")
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if expRich || tt.HasText("Rich Body Content") {
		t.Fatalf("expected Advanced Options to collapse; expRich=%v texts=%v", expRich, tt.Texts())
	}
	tt.Click("Toggle section")
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if !expRich || !tt.HasText("Rich Body Content") {
		t.Fatalf("expected chevron click to re-expand Advanced Options; expRich=%v texts=%v", expRich, tt.Texts())
	}

	// Hover InfoTip on SettingsItemCard to verify tooltip overlay.
	if r, ok := tt.Find("Info"); ok {
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
		if !tt.HasText("Uses DWM Mica when available") {
			t.Fatalf("expected SettingsItemCard InfoTip hover tooltip; texts=%v", tt.Texts())
		}
	} else {
		t.Fatal("missing Info button on SettingsItemCard")
	}
}
