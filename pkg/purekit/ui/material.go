package ui

import (
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/platform"
)

// UseReducedEffects reports whether shader backdrops and heavy element shadows
// should fall back to crisp solid/flat equivalents (e.g. Windows VMs / WARP
// or Remote Desktop / RDP sessions).
func UseReducedEffects() bool {
	return platform.IsSoftwareOrVirtualGPU() || platform.IsRemoteSession()
}

// AdaptiveGlass wraps mygo's Liquid Glass shader material so hardware-accelerated
// GPUs render full backdrop blur/refraction while software renderers (Windows VM
// Direct3D WARP / CPU rasterizer, where Painter.Accelerated() is false) paint a
// fast translucent fill with zero multi-pass pixel shader stalls.
//
// When TopSpecular has non-zero alpha, AdaptiveGlass also draws a subtle 1px
// clipped top-edge specular sheen so floating bars and HUD pills maintain
// luminous Fluent 2 depth on both GPU and software renderers.
type AdaptiveGlass struct {
	Glass       glass.Glass
	TopSpecular ui.Color
	interactive ui.Material
}

// HudGlass constructs an AdaptiveGlass material tinted for floating HUDs and toolbars.
func HudGlass(tint ui.Color) AdaptiveGlass {
	return AdaptiveGlass{Glass: glass.Glass{Tint: tint}}
}

// ClearHudGlass constructs a clearer AdaptiveGlass material suited for floating
// bars over photos and video where ambient backdrop glow should subtly read through.
func ClearHudGlass(tint, specular ui.Color) AdaptiveGlass {
	return AdaptiveGlass{
		Glass:       glass.Glass{Style: glass.Clear, Tint: tint, Clarity: 0.35},
		TopSpecular: specular,
	}
}

// SurfaceGlass constructs a theme-adaptive Fluent 2 frosted glass material for
// floating panels, popovers, and elevated chrome.
func SurfaceGlass(pal Palette) AdaptiveGlass {
	return AdaptiveGlass{
		Glass:       glass.Glass{Style: glass.Regular, Tint: pal.SurfaceGlass, Clarity: 0.25},
		TopSpecular: pal.SpecularStrong,
	}
}

// MediaHudGlass constructs a Microsoft Photos-inspired theme-adaptive HUD glass
// material for floating photo/media toolbars with a crisp top-edge specular highlight.
func MediaHudGlass(pal Palette) AdaptiveGlass {
	return AdaptiveGlass{
		Glass:       glass.Glass{Style: glass.Regular, Tint: pal.HudGlassTint, Clarity: 0.30},
		TopSpecular: pal.HudGlassSpecular,
	}
}

// InteractiveGlass constructs a press-reactive AdaptiveGlass material for tactile
// floating pills and controls.
func InteractiveGlass(tint, specular ui.Color) AdaptiveGlass {
	return AdaptiveGlass{
		Glass:       glass.Glass{Style: glass.Regular, Tint: tint, Interactive: true},
		TopSpecular: specular,
	}
}

// BuildMaterial tracks interactive press state only when Interactive is enabled.
func (g AdaptiveGlass) BuildMaterial(e ui.Element) ui.Material {
	if !g.Glass.Interactive {
		return g
	}
	return AdaptiveGlass{
		Glass:       g.Glass,
		TopSpecular: g.TopSpecular,
		interactive: g.Glass.BuildMaterial(e),
	}
}

// PaintMaterial draws Liquid Glass on hardware GPUs or a crisp translucent solid
// fallback on software/WARP renderers, followed by an optional top-edge specular rim.
func (g AdaptiveGlass) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	r := max(max(radii[0], radii[1]), max(radii[2], radii[3]))
	if p.Accelerated() && !UseReducedEffects() {
		if g.interactive != nil {
			g.interactive.PaintMaterial(p, box, radii)
		} else {
			g.Glass.PaintMaterial(p, box, radii)
		}
		g.paintTopSpecular(p, box, r)
		return
	}

	tint := g.Glass.Tint
	if tint.A == 0 {
		th := p.Theme()
		if th != nil && !th.Dark {
			tint = ui.RGBA(250, 251, 254, 0.92)
		} else {
			tint = ui.RGBA(20, 20, 25, 0.92)
		}
	} else if tint.A < 232 {
		tint = ui.Color{R: tint.R, G: tint.G, B: tint.B, A: 232}
	}
	p.Fill(box, tint, r)
	g.paintTopSpecular(p, box, r)
}

func (g AdaptiveGlass) paintTopSpecular(p *ui.Painter, box ui.Rect, r float32) {
	if g.TopSpecular.A == 0 || box.W <= 4 || box.H <= 2 {
		return
	}
	p.Clip(box, r, func() {
		inset := min(r*0.35, box.W*0.25)
		y := box.Y + 0.5
		p.Line(box.X+inset, y, box.X+box.W-inset, y, 1, g.TopSpecular)
	})
}
