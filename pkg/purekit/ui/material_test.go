package ui

import (
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/platform"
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
			mygoui.Row(c).Padding(8, 12).Radius(12).
				Material(MediaHudGlass(pal)).
				Border(1, pal.HudGlassBorder).
				Children(func() {
					mygoui.Text(c, "Media HUD Glass").FontSize(12).TextColor(pal.HudGlassText)
				})
			mygoui.Row(c).Padding(8, 12).Radius(10).
				Material(SurfaceGlass(pal)).
				Border(1, pal.SurfaceGlassBorder).
				Children(func() {
					mygoui.Text(c, "Surface Glass").FontSize(12).TextColor(pal.Text)
				})
			mygoui.Row(c).Padding(8, 12).Radius(10).
				Material(ClearHudGlass(pal.HudGlassTint, pal.HudGlassSpecular)).
				Children(func() {
					mygoui.Text(c, "Clear HUD Glass").FontSize(12).TextColor(pal.HudGlassText)
				})
			mygoui.Row(c).Padding(8, 12).Radius(10).
				Material(InteractiveGlass(pal.SurfaceGlass, pal.SpecularStrong)).
				Children(func() {
					mygoui.Text(c, "Interactive Glass").FontSize(12).TextColor(pal.Text)
				})
			mygoui.Box(c).Padding(8, 12).Radius(10).
				Material(HudGlass(mygoui.Transparent)).
				Children(func() {
					mygoui.Text(c, "Default Glass Fallback").FontSize(12).TextColor(pal.Text)
				})
		})
	}

	tt := mygoui.NewTester(view, 480, 420)
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			tt.SetDark(dark)
			tt.Advance(500 * time.Millisecond)
			tt.Frame()
			for _, want := range []string{
				"Adaptive HUD",
				"Media HUD Glass",
				"Surface Glass",
				"Clear HUD Glass",
				"Interactive Glass",
				"Default Glass Fallback",
			} {
				if !tt.HasText(want) {
					t.Fatalf("vibrant=%v dark=%v missing %q; texts=%v", vibrant, dark, want, tt.Texts())
				}
			}
		}
	}

	darkPal := PaletteForSurface(true, true)
	if MediaHudGlass(darkPal).TopSpecular.A == 0 || SurfaceGlass(darkPal).TopSpecular.A == 0 {
		t.Fatal("expected MediaHudGlass and SurfaceGlass to include top specular highlights")
	}
}

func TestUseReducedEffectsReflectsRemoteSession(t *testing.T) {
	t.Setenv("PUREUTILS_GPU", "1")
	t.Setenv("MYGO_GPU", "")

	remote := false
	restore := platform.SetRemoteSessionForTest(func() bool { return remote })
	defer restore()

	if UseReducedEffects() {
		t.Fatal("expected UseReducedEffects() == false on local GPU session")
	}
	remote = true
	if !UseReducedEffects() {
		t.Fatal("expected UseReducedEffects() == true dynamically during RDP session")
	}
	remote = false
	if UseReducedEffects() {
		t.Fatal("expected UseReducedEffects() == false after returning to local session")
	}
}
