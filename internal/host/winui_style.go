package host

import (
	"github.com/egoist/mygo/ui"

	pureui "pureutils/pkg/purekit/ui"
)

// Local WinUI 3 / Fluent 2 SVG icons used by Settings cards and expanders.
var (
	iconWinUIPalette  = pureui.SVGStroke(`<circle cx="12" cy="12" r="9"/><circle cx="8.5" cy="10" r="1"/><circle cx="12" cy="8" r="1"/><circle cx="15.5" cy="10" r="1"/><path d="M12 21a2.5 2.5 0 0 1 0-5h2.5A4.5 4.5 0 0 0 19 11.5"/>`)
	iconWinUIGlobe    = pureui.SVGStroke(`<circle cx="12" cy="12" r="9"/><line x1="3" y1="12" x2="21" y2="12"/><path d="M12 3a13.5 13.5 0 0 1 3.5 9 13.5 13.5 0 0 1-3.5 9 13.5 13.5 0 0 1-3.5-9A13.5 13.5 0 0 1 12 3z"/>`)
	iconWinUIKeyboard = pureui.SVGStroke(`<rect x="2" y="5" width="20" height="14" rx="2"/><line x1="6" y1="9" x2="6.01" y2="9"/><line x1="10" y1="9" x2="10.01" y2="9"/><line x1="14" y1="9" x2="14.01" y2="9"/><line x1="18" y1="9" x2="18.01" y2="9"/><line x1="6" y1="13" x2="6.01" y2="13"/><line x1="18" y1="13" x2="18.01" y2="13"/><line x1="9" y1="15" x2="15" y2="15"/>`)
	iconWinUIPower    = pureui.SVGStroke(`<path d="M18.36 6.64a9 9 0 1 1-12.73 0"/><line x1="12" y1="2" x2="12" y2="12"/>`)
)

// Official WinUI 3 surface, selection, and hairline border tokens for host windows.
// Rules:
//   - Selections, nav items, list rows, tabs: strictly 0px border & 0 InsetShadow.
//   - Dark cards: subtle dark hairline border (rgba(0,0,0,0.22) vibrant / rgba(0,0,0,0.36) opaque), 0 top white InsetShadow.
//   - Light cards: subtle rgba(0,0,0,0.06) hairline border, 0 top InsetShadow.

func winUICardBorder(pal pureui.Palette) ui.Color {
	if pal.Dark {
		if pal.Vibrant {
			return ui.RGBA(0, 0, 0, 0.22)
		}
		return ui.RGBA(0, 0, 0, 0.36)
	}
	return ui.RGBA(0, 0, 0, 0.06)
}

func winUIPopupBorder(pal pureui.Palette) ui.Color {
	if pal.Dark {
		if pal.Vibrant {
			return ui.RGBA(0, 0, 0, 0.28)
		}
		return ui.RGBA(0, 0, 0, 0.42)
	}
	return ui.RGBA(0, 0, 0, 0.08)
}

func winUIDividerColor(pal pureui.Palette) ui.Color {
	return winUICardBorder(pal)
}

func winUICardBg(pal pureui.Palette) ui.Color {
	if pal.Dark {
		if pal.Vibrant {
			return ui.RGBA(255, 255, 255, 0.052)
		}
		return ui.Hex("#27272B")
	}
	if pal.Vibrant {
		return ui.RGBA(255, 255, 255, 0.70)
	}
	return ui.Hex("#FFFFFF")
}

func winUICardHoverBg(pal pureui.Palette) ui.Color {
	if pal.Dark {
		return ui.RGBA(255, 255, 255, 0.045)
	}
	return ui.RGBA(0, 0, 0, 0.025)
}

func winUIExpanderSubBg(pal pureui.Palette) ui.Color {
	if pal.Dark {
		if pal.Vibrant {
			return ui.RGBA(255, 255, 255, 0.028)
		}
		return ui.Hex("#212125")
	}
	if pal.Vibrant {
		return ui.RGBA(255, 255, 255, 0.48)
	}
	return ui.Hex("#FAFAFC")
}

func winUISelectionFill(pal pureui.Palette) ui.Color {
	if pal.Dark {
		return ui.RGBA(255, 255, 255, 0.06)
	}
	return ui.RGBA(0, 0, 0, 0.04)
}

func winUISelectionHoverFill(pal pureui.Palette) ui.Color {
	if pal.Dark {
		return ui.RGBA(255, 255, 255, 0.045)
	}
	return ui.RGBA(0, 0, 0, 0.03)
}

func winUISelectionPressedFill(pal pureui.Palette) ui.Color {
	if pal.Dark {
		return ui.RGBA(255, 255, 255, 0.035)
	}
	return ui.RGBA(0, 0, 0, 0.06)
}

func winUIAccentPillColor(pal pureui.Palette) ui.Color {
	if pal.Dark {
		return pal.AccentHover
	}
	return pal.Accent
}

func winUISearchBg(pal pureui.Palette, focused bool) ui.Color {
	if pal.Dark {
		if pal.Vibrant {
			if focused {
				return ui.RGBA(255, 255, 255, 0.09)
			}
			return ui.RGBA(255, 255, 255, 0.06)
		}
		if focused {
			return ui.Hex("#2D2D32")
		}
		return ui.Hex("#252529")
	}
	if pal.Vibrant {
		if focused {
			return ui.RGBA(255, 255, 255, 0.92)
		}
		return ui.RGBA(255, 255, 255, 0.72)
	}
	if focused {
		return ui.Hex("#FFFFFF")
	}
	return ui.Hex("#F9FAFC")
}

func winUISearchBorder(pal pureui.Palette, focused bool) ui.Color {
	if focused {
		return pal.Accent.Alpha(0.68)
	}
	return winUICardBorder(pal)
}

// winUISectionLabel renders a clean WinUI 3 Settings subsection label (like "更多选项").
func winUISectionLabel(c *ui.Context, title, tip string, pal pureui.Palette) {
	ui.Row(c).FillWidth().Padding(10, 2, 4, 2).Gap(5).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(pal.Text).Shrink(1).MinWidth(0)
		if tip != "" {
			pureui.InfoTip(c, tip, pal)
		}
	})
}

// winUISettingsCard renders a standalone official WinUI 3 SettingsCard row:
// Radius(6), dark hairline border (0 top InsetShadow), left 16px icon, title/desc, right control.
func winUISettingsCard(c *ui.Context, key string, pal pureui.Palette, icon *ui.SVG, title, desc, tip string, control func()) {
	cardCtx := c
	if key != "" {
		cardCtx = c.Key(key)
	}
	ui.Row(cardCtx).FillWidth().MinHeight(56).Padding(11, 16).Gap(14).AlignItems(ui.Center).
		Radius(6).Background(winUICardBg(pal)).Border(1, winUICardBorder(pal)).Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(16, 16).TextColor(pal.TextSecondary).Shrink(0)
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(13.5).FontWeight(500).TextColor(pal.Text).Shrink(1).MinWidth(0)
				if tip != "" {
					pureui.InfoTip(c, tip, pal)
				}
			})
			if desc != "" {
				ui.Text(c, desc).FontSize(11.5).TextColor(pal.TextMuted)
			}
		})
		if control != nil {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Shrink(0).Children(control)
		}
	})
}

// winUISettingsExpander renders an official WinUI 3 collapsible SettingsExpander container.
// Pass animate=true after the user toggles the expander so initially-expanded sections
// render settled on frame 1 while user toggles animate smoothly.
func winUISettingsExpander(
	c *ui.Context,
	key string,
	pal pureui.Palette,
	icon *ui.SVG,
	title, subtitle, tip string,
	expanded *bool,
	animate bool,
	onToggle func(),
	items func(),
) {
	isOpen := expanded != nil && *expanded
	ui.Column(c.Key(key)).FillWidth().Radius(6).Background(winUICardBg(pal)).
		Border(1, winUICardBorder(pal)).Clip().Children(func() {
		hdr := ui.ButtonBase(c.Key(key+"-hdr")).FillWidth().MinHeight(56).Padding(11, 16).Gap(14).
			AlignItems(ui.Center).Label(title).FocusRing(false).Transition(hostHoverTransition)
		hdrBg := ui.Transparent
		if hdr.Pressed() {
			hdrBg = winUISelectionPressedFill(pal)
		} else if hdr.Hovered() {
			hdrBg = winUICardHoverBg(pal)
		}
		hdr.Background(hdrBg)
		hdr.Children(func() {
			if icon != nil {
				ui.Icon(c, icon).Size(16, 16).TextColor(pal.TextSecondary).Shrink(0)
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Text(c, title).FontSize(13.5).FontWeight(500).TextColor(pal.Text).Shrink(1).MinWidth(0)
					if tip != "" {
						pureui.InfoTip(c.Key(key+"-tip"), tip, pal)
					}
				})
				if subtitle != "" {
					ui.Text(c, subtitle).FontSize(11.5).TextColor(pal.TextMuted)
				}
			})
			chev := pureui.IconChevronDown
			if isOpen {
				chev = pureui.IconChevronUp
			}
			ui.Icon(c, chev).Size(14, 14).TextColor(pal.TextSecondary).Shrink(0)
		})
		hdr.OnClick(func() {
			if expanded != nil {
				*expanded = !*expanded
			}
			if onToggle != nil {
				onToggle()
			}
		})

		if isOpen && items != nil {
			body := ui.Column(c.Key(key + "-body")).FillWidth().Background(winUIExpanderSubBg(pal))
			if animate {
				body.Transition(hostCardTransition)
			}
			body.Children(items)
		}
	})
}

// winUIExpanderDivider draws a 1px dark/subtle hairline divider between SettingsExpander rows.
func winUIExpanderDivider(c *ui.Context, pal pureui.Palette) {
	ui.Box(c).Height(1).FillWidth().Background(winUIDividerColor(pal))
}

// winUIExpanderRow renders one row inside a WinUI 3 SettingsExpander with a top hairline divider.
func winUIExpanderRow(c *ui.Context, pal pureui.Palette, title, desc, tip string, control func()) {
	winUIExpanderDivider(c, pal)
	ui.Row(c).FillWidth().MinHeight(46).Padding(10, 16, 10, 46).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(13).FontWeight(500).TextColor(pal.Text).Shrink(1).MinWidth(0)
				if tip != "" {
					pureui.InfoTip(c, tip, pal)
				}
			})
			if desc != "" {
				ui.Text(c, desc).FontSize(11.5).TextColor(pal.TextMuted)
			}
		})
		if control != nil {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Shrink(0).Children(control)
		}
	})
}
