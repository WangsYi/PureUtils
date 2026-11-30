package ui

import (
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/platform"
)

// UseReducedEffects reports whether shader backdrops and heavy element shadows
// should fall back to crisp solid/flat equivalents (e.g. Windows VMs / WARP).
func UseReducedEffects() bool {
	return platform.IsSoftwareOrVirtualGPU()
}

// AdaptiveGlass wraps mygo's Liquid Glass shader material so hardware-accelerated
// GPUs render full backdrop blur/refraction while software renderers (Windows VM
// Direct3D WARP / CPU rasterizer, where Painter.Accelerated() is false) paint a
// fast translucent fill with zero multi-pass pixel shader stalls.
type AdaptiveGlass struct {
	Glass       glass.Glass
	interactive ui.Material
}

// HudGlass constructs an AdaptiveGlass material tinted for floating HUDs and toolbars.
func HudGlass(tint ui.Color) AdaptiveGlass {
	return AdaptiveGlass{Glass: glass.Glass{Tint: tint}}
}

// BuildMaterial tracks interactive press state only when Interactive is enabled.
func (g AdaptiveGlass) BuildMaterial(e ui.Element) ui.Material {
	if !g.Glass.Interactive {
		return g
	}
	return AdaptiveGlass{
		Glass:       g.Glass,
		interactive: g.Glass.BuildMaterial(e),
	}
}

// PaintMaterial draws Liquid Glass on hardware GPUs or a crisp translucent solid
// fallback on software/WARP renderers.
func (g AdaptiveGlass) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	if p.Accelerated() && !UseReducedEffects() {
		if g.interactive != nil {
			g.interactive.PaintMaterial(p, box, radii)
			return
		}
		g.Glass.PaintMaterial(p, box, radii)
		return
	}

	tint := g.Glass.Tint
	if tint.A == 0 {
		th := p.Theme()
		if th != nil && !th.Dark {
			tint = ui.RGBA(250, 251, 253, 0.92)
		} else {
			tint = ui.RGBA(14, 17, 24, 0.92)
		}
	} else if tint.A < 235 {
		tint = ui.Color{R: tint.R, G: tint.G, B: tint.B, A: 235}
	}
	r := max(max(radii[0], radii[1]), max(radii[2], radii[3]))
	p.Fill(box, tint, r)
}
