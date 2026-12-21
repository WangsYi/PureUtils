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
