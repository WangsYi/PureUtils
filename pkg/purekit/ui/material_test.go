package ui

import (
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
)

func TestAdaptiveGlassSoftwareFallbackThemesAndVibrancy(t *testing.T) {
	view := func(c *mygoui.Context) {
		pal := ApplyTheme(c)
		mygoui.Column(c).Fill().Padding(16).Gap(8).Children(func() {
			mygoui.Row(c).Padding(8, 12).Radius(12).
				Material(HudGlass(pal.HudTint)).
				Border(1, pal.HudBorder).
				Children(func() {
					mygoui.Text(c, "Adaptive HUD").FontSize(12).TextColor(pal.HudText)
				})
			mygoui.Box(c).Padding(8, 12).Radius(10).
				Material(HudGlass(mygoui.Transparent)).
				Children(func() {
					mygoui.Text(c, "Default Glass Fallback").FontSize(12).TextColor(pal.Text)
				})
		})
	}

	tt := mygoui.NewTester(view, 480, 320)
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			tt.SetDark(dark)
			tt.Advance(500 * time.Millisecond)
			tt.Frame()
			for _, want := range []string{"Adaptive HUD", "Default Glass Fallback"} {
				if !tt.HasText(want) {
					t.Fatalf("vibrant=%v dark=%v missing %q; texts=%v", vibrant, dark, want, tt.Texts())
				}
			}
		}
	}
}
