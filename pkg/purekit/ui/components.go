package ui

import (
	"time"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
)

// Fluent 2 easing curves shared across PureUtils desktop surfaces.
var (
	FluentDecelerateMax = ui.CubicBezier(0.0, 0.0, 0.0, 1.0)
	FluentDecelerate    = ui.CubicBezier(0.1, 0.9, 0.2, 1.0)
	FluentAccelerate    = ui.CubicBezier(0.7, 0.0, 1.0, 0.5)
	FluentEasyEase      = ui.CubicBezier(0.33, 0.0, 0.67, 1.0)
)

// Fluent 2 motion presets shared across PureUtils desktop windows.
var (
	HoverTransition     = ui.ElementTransition{Colors: true, Duration: 120 * time.Millisecond, Ease: FluentDecelerate}
	FastHoverTransition = ui.ElementTransition{Colors: true, Duration: 95 * time.Millisecond, Ease: FluentDecelerate}
	NavPillSpring       = ui.Animation{Spring: ui.SpringOptions{Duration: 250 * time.Millisecond, Bounce: 0.12}}
	SelectionSpring     = ui.Animation{Spring: ui.SpringOptions{Duration: 220 * time.Millisecond, Bounce: 0.10}}
	SmoothSpring        = ui.Animation{Spring: ui.SpringOptions{Duration: 300 * time.Millisecond, Bounce: 0.0}}
	PressSpring         = ui.Animation{Spring: ui.SpringOptions{Duration: 150 * time.Millisecond, Bounce: 0.08}}
	PageEnterTransition = ui.ElementTransition{Enter: &ui.Motion{Y: 12}, Animation: &ui.Animation{Duration: 240 * time.Millisecond, Ease: FluentDecelerateMax}}
	RibbonTransition    = ui.ElementTransition{Enter: &ui.Motion{Collapse: true}, Exit: &ui.Motion{Collapse: true}, Duration: 190 * time.Millisecond, Ease: FluentDecelerate}
	PopoverTransition   = ui.ElementTransition{Enter: &ui.Motion{Y: 6, Scale: 0.97}, Exit: &ui.Motion{Y: 4, Scale: 0.98}, Animation: &ui.Animation{Duration: 180 * time.Millisecond, Ease: FluentDecelerateMax}}
	DialogTransition    = ui.ElementTransition{Enter: &ui.Motion{Y: 10, Scale: 0.96}, Exit: &ui.Motion{Y: 6, Scale: 0.97}, Animation: &ui.Animation{Duration: 220 * time.Millisecond, Ease: FluentDecelerateMax}}
	BarFadeTransition   = ui.ElementTransition{Enter: &ui.Motion{Y: 4}, Exit: &ui.Motion{Y: 4}, Duration: 170 * time.Millisecond, Ease: FluentDecelerate}
	TooltipTransition   = ui.ElementTransition{Enter: &ui.Motion{Y: 4, Scale: 0.97}, Animation: &ui.Animation{Duration: 150 * time.Millisecond, Ease: FluentDecelerateMax}}
)

func applyPressScale(b ui.Element, pressedScale float32) {
	target := float32(1.0)
	if b.Pressed() {
		target = pressedScale
	}
	if s := b.AnimateTo("pureui-press-scale", target, PressSpring); s != 1.0 {
		b.Scale(s, s)
	}
}

// WindowTitleBar draws an integrated Fluent 2 title bar that clears native
// caption buttons reported by c.TitleBar() and supports window dragging.
func WindowTitleBar(c *ui.Context, pal Palette, icon *ui.SVG, gradStart, gradEnd ui.Color, title, badge string, minHeight float32, trailing func()) ui.Element {
	bar := c.TitleBar()
	if minHeight <= 0 {
		minHeight = 38
	}
	h := bar.Height
	if h < minHeight {
		h = minHeight
	}
	padLeft := bar.Left + 14
	if bar.Left <= 0 {
		padLeft = 14
	}
	padRight := bar.Right + 10
	if bar.Right <= 0 {
		padRight = 14
	}
	return ui.Row(c).Height(h).FillWidth().Shrink(0).Padding(0, padRight, 0, padLeft).Gap(8).AlignItems(ui.Center).DragWindow().Children(func() {
		if icon != nil {
			ui.Box(c).Size(20, 20).Radius(6).Gradient(gradStart, gradEnd, 135).
				Shadow(0, 1, 4, 0, gradEnd.Alpha(0.24)).
				InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.28)).Center().Shrink(0).Children(func() {
				ui.Icon(c, icon).Size(11, 11).TextColor(pal.AccentText)
			})
		}
		ui.Text(c, title).FontSize(12.5).FontWeight(600).SingleLine().TextColor(pal.Text).Shrink(1).MinWidth(0)
		if badge != "" {
			ui.Row(c).Padding(1.5, 6.5).Radius(999).Background(pal.ControlBg).Border(1, pal.Border).
				AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, badge).FontSize(10.5).FontWeight(500).SingleLine().TextColor(pal.TextMuted)
			})
		}
		ui.Spacer(c)
		if trailing != nil {
			trailing()
		}
	})
}

// KindVisual maps a ClipboardKind to its icon, localized label, foreground
// accent color and soft background tint.
func KindVisual(k core.ClipboardKind, pal Palette) (icon *ui.SVG, label string, fg, softBg ui.Color) {
	switch k {
	case core.KindText:
		return IconFileText, k.String(), pal.KindText, pal.KindTextSoft
	case core.KindRichText:
		return IconRichText, k.String(), pal.KindRich, pal.KindRichSoft
	case core.KindFiles:
		return IconFiles, k.String(), pal.KindFiles, pal.KindFilesSoft
	case core.KindImage:
		return IconImage, k.String(), pal.KindImage, pal.KindImageSoft
	default:
		return IconFileText, k.String(), pal.TextMuted, pal.CardHover
	}
}

// IconButton builds a borderless WinUI 3 subtle icon button with hover, pressed, active and danger states.
func IconButton(c *ui.Context, icon *ui.SVG, label, tooltip string, active, danger bool, pal Palette) ui.Element {
	b := ui.ButtonBase(c).Size(28, 28).Radius(6).Center().Label(label).Transition(FastHoverTransition)
	if tooltip != "" {
		b.Tooltip(tooltip)
	}
	bg := ui.Transparent
	fg := pal.TextSecondary
	pressed := b.Pressed()
	hovered := b.Hovered()
	switch {
	case active:
		bg = pal.AccentSoft
		fg = pal.Accent
		if pressed {
			bg = pal.Accent.Alpha(0.22)
		} else if hovered {
			bg = pal.Accent.Alpha(0.18)
		}
	case danger:
		if pressed {
			bg = pal.Danger.Alpha(0.22)
			fg = pal.Danger
		} else if hovered {
			bg = pal.DangerSoft
			fg = pal.Danger
		}
	default:
		if pressed {
			bg = pal.CardActive
			fg = pal.Text
		} else if hovered {
			bg = pal.CardHover
			fg = pal.Text
		}
	}
	b.Background(bg)
	applyPressScale(b, 0.94)
	b.Children(func() {
		ui.Icon(c, icon).Size(15, 15).TextColor(fg)
	})
	return b
}

// FramedIconButton builds a subtle WinUI 3 framed square action button suited for elevated toolbars.
func FramedIconButton(c *ui.Context, icon *ui.SVG, label, tooltip string, active, danger bool, size float32, pal Palette) ui.Element {
	b := ui.ButtonBase(c).Size(size, size).Radius(6).Center().Label(label).Transition(FastHoverTransition)
	if tooltip != "" {
		b.Tooltip(tooltip)
	}
	bg := pal.ControlBg
	fg := pal.TextSecondary
	pressed := b.Pressed()
	hovered := b.Hovered()
	switch {
	case active:
		bg = pal.AccentSoft
		fg = pal.Accent
		b.Border(1, pal.AccentBorder)
		if pressed {
			bg = pal.Accent.Alpha(0.22)
		} else if hovered {
			bg = pal.Accent.Alpha(0.18)
		}
	case danger:
		if pressed {
			bg = pal.Danger.Alpha(0.22)
			fg = pal.Danger
			b.Border(1, pal.Danger.Alpha(0.28))
		} else if hovered {
			bg = pal.DangerSoft
			fg = pal.Danger
			b.Border(1, pal.Danger.Alpha(0.24))
		} else {
			b.Border(1, pal.Border)
		}
	default:
		b.Border(1, pal.Border)
		if pressed {
			if pal.Dark && pal.Vibrant {
				bg = ui.RGBA(255, 255, 255, 0.035)
			} else {
				bg = pal.CardActive
			}
			fg = pal.Text
		} else if hovered {
			if pal.Dark && pal.Vibrant {
				bg = ui.RGBA(255, 255, 255, 0.084)
			} else {
				bg = pal.CardHover
			}
			fg = pal.Text
		}
	}
	b.Background(bg)
	applyPressScale(b, 0.95)
	b.Children(func() {
		ui.Icon(c, icon).Size(15, 15).TextColor(fg)
	})
	return b
}

// HudIconButton builds a compact dark-HUD icon button for overlays and pins.
func HudIconButton(c *ui.Context, icon *ui.SVG, label, tooltip string, active, disabled, danger bool, pal Palette) ui.Element {
	b := ui.ButtonBase(c).Size(28, 28).Radius(7).Center().Label(label).Disabled(disabled).Transition(FastHoverTransition)
	if tooltip != "" && !disabled {
		b.Tooltip(tooltip)
	}
	fg := pal.HudText
	switch {
	case disabled:
		fg = pal.HudMuted.Alpha(0.42)
		b.Background(ui.Transparent)
	case active:
		b.Gradient(pal.Accent, pal.AccentEnd, 135).
			Shadow(0, 2, 10, 0, pal.AccentGlow).
			InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.26))
		fg = pal.AccentText
	case danger:
		if b.Pressed() {
			b.Background(pal.Danger.Alpha(0.34))
			fg = ui.RGB(254, 180, 180)
		} else if b.Hovered() {
			b.Background(pal.Danger.Alpha(0.24))
			fg = ui.RGB(254, 165, 165)
		} else {
			b.Background(ui.Transparent)
		}
	default:
		if b.Pressed() {
			b.Background(pal.HudPressed)
		} else if b.Hovered() {
			b.Background(pal.HudHover)
		} else {
			b.Background(ui.Transparent)
		}
	}
	if !disabled {
		applyPressScale(b, 0.94)
	}
	b.Children(func() {
		ui.Icon(c, icon).Size(15, 15).TextColor(fg)
	})
	return b
}

// AdaptiveHudIconButton builds a compact theme-adaptive icon button suited for
// Microsoft Photos-style floating glass toolbars in both dark and light modes.
func AdaptiveHudIconButton(c *ui.Context, icon *ui.SVG, label, tooltip string, active, disabled, danger bool, pal Palette) ui.Element {
	b := ui.ButtonBase(c).Size(28, 28).Radius(7).Center().Label(label).Disabled(disabled).Transition(FastHoverTransition)
	if tooltip != "" && !disabled {
		b.Tooltip(tooltip)
	}
	fg := pal.HudGlassText
	switch {
	case disabled:
		fg = pal.HudGlassMuted.Alpha(0.45)
		b.Background(ui.Transparent)
	case active:
		b.Background(pal.AccentSoft).Border(1, pal.AccentBorder).
			InsetShadow(0, 1, 0, 0, pal.HudGlassSpecular)
		fg = pal.Accent
		if b.Pressed() {
			b.Background(pal.Accent.Alpha(0.24))
		} else if b.Hovered() {
			b.Background(pal.Accent.Alpha(0.20))
		}
	case danger:
		if b.Pressed() {
			b.Background(pal.Danger.Alpha(0.26))
			fg = pal.Danger
		} else if b.Hovered() {
			b.Background(pal.DangerSoft)
			fg = pal.Danger
		} else {
			b.Background(ui.Transparent)
		}
	default:
		if b.Pressed() {
			b.Background(pal.HudGlassPressed)
		} else if b.Hovered() {
			b.Background(pal.HudGlassHover)
		} else {
			b.Background(ui.Transparent)
		}
	}
	if !disabled {
		applyPressScale(b, 0.94)
	}
	b.Children(func() {
		ui.Icon(c, icon).Size(15, 15).TextColor(fg)
	})
	return b
}

// PillBadge renders a compact rounded pill badge.
func PillBadge(c *ui.Context, text string, fg, bg ui.Color) ui.Element {
	return ui.Row(c).Padding(2, 8).Radius(999).Background(bg).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, text).FontSize(10).FontWeight(600).SingleLine().TextColor(fg)
	})
}

// PillBadgeBordered renders a compact rounded pill badge with a subtle hairline border.
func PillBadgeBordered(c *ui.Context, text string, fg, bg, border ui.Color) ui.Element {
	return ui.Row(c).Padding(2, 8).Radius(999).Background(bg).Border(1, border).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, text).FontSize(10).FontWeight(600).SingleLine().TextColor(fg)
	})
}

// Keycap renders a subtle tonal keyboard shortcut badge.
func Keycap(c *ui.Context, text string, pal Palette) ui.Element {
	return ui.Box(c).Padding(2, 6).Radius(5).Background(pal.ControlBg).Border(1, pal.Border).
		Shrink(0).Children(func() {
		ui.Text(c, text).FontSize(10).FontWeight(500).SingleLine().TextColor(pal.TextMuted)
	})
}

// HudKeycap renders a translucent keyboard shortcut badge on dark HUD overlays.
func HudKeycap(c *ui.Context, text string, pal Palette) ui.Element {
	return ui.Box(c).Padding(2, 5).Radius(4).Background(ui.RGBA(255, 255, 255, 0.10)).
		Border(1, ui.RGBA(255, 255, 255, 0.14)).InsetShadow(0, 1, 0, 0, pal.HudHighlight).Shrink(0).Children(func() {
		ui.Text(c, text).FontSize(10).FontWeight(600).SingleLine().TextColor(pal.HudText)
	})
}

// InfoTip renders an inline info icon button that shows tip in a smoothly
// animated floating hover tooltip.
func InfoTip(c *ui.Context, tip string, pal Palette) ui.Element {
	if tip == "" {
		return ui.Element{}
	}
	b := ui.ButtonBase(c).Size(18, 18).Radius(9).Center().Shrink(0).
		Label(i18n.S("说明", "Info")).Description(tip).FocusRing(false).Transition(FastHoverTransition)
	hovered := b.Hovered()
	bg := ui.Transparent
	fg := pal.TextMuted
	if hovered {
		bg = pal.CardHover
		fg = pal.Accent
	}
	b.Background(bg)
	b.Children(func() {
		ui.Icon(c, IconInfo).Size(13, 13).TextColor(fg)
	})
	if hovered {
		fill := pal.BgSolid
		textCol := pal.Text
		borderCol := pal.BorderStrong
		specCol := pal.SpecularStrong
		if !pal.Dark {
			fill = ui.Hex("#1A1C22")
			textCol = ui.Hex("#F9FAFB")
			borderCol = ui.RGBA(255, 255, 255, 0.13)
			specCol = ui.RGBA(255, 255, 255, 0.14)
		}
		ui.Overlay(c, func() {
			ui.Box(c).Absolute().PassThrough().Role(ui.RoleTooltip).
				MaxWidth(320).Padding(7, 11).Radius(8).
				Background(fill).Border(1, borderCol).
				InsetShadow(0, 1, 0, 0, specCol).
				Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.28)).
				Transition(TooltipTransition).
				AttachTo(b, ui.AnchorTop, ui.AnchorBottom).Margin(0, 0, 6, 0).
				Children(func() {
					ui.Text(c, tip).FontSize(11.5).LineHeight(1.45).TextColor(textCol)
				})
		})
	}
	return b
}

func settingCardBody(c *ui.Context, pal Palette, body func()) {
	ui.Column(c).Padding(14, 18).Gap(12).Radius(6).Background(pal.CardBg).
		Border(1, pal.CardBorder).Children(body)
}

// SettingsItemCard renders a standalone Windows 11 Settings single-row card with
// an optional 18px leading icon, title, optional muted subtitle/InfoTip, and right control.
func SettingsItemCard(c *ui.Context, icon *ui.SVG, title, subtitle, tip string, pal Palette, control func()) ui.Element {
	return ui.Row(c).FillWidth().Padding(14, 16).Gap(14).Radius(6).
		Background(pal.CardBg).Border(1, pal.CardBorder).AlignItems(ui.Center).Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(18, 18).TextColor(pal.TextSecondary).Shrink(0)
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			if tip != "" {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Text(c, title).FontSize(13).FontWeight(500).TextColor(pal.Text).Shrink(1).MinWidth(0)
					InfoTip(c, tip, pal)
				})
			} else {
				ui.Text(c, title).FontSize(13).FontWeight(500).TextColor(pal.Text)
			}
			if subtitle != "" {
				ui.Text(c, subtitle).FontSize(11).TextColor(pal.TextMuted)
			}
		})
		if control != nil {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Shrink(0).Children(control)
		}
	})
}

// SettingsExpander renders a Windows 11 Settings expandable card with a clickable
// header row, chevron indicator, optional trailing controls, and a RibbonTransition
// animated body separated by a hairline CardBorder divider.
func SettingsExpander(c *ui.Context, key string, icon *ui.SVG, title, subtitle, tip string, expanded *bool, pal Palette, trailing func(), body func()) ui.Element {
	sc := c
	if key != "" {
		sc = c.Key(key)
	}
	localExpanded := false
	if expanded == nil {
		expanded = &localExpanded
	}
	isExpanded := *expanded

	return ui.Column(sc).FillWidth().Radius(6).Background(pal.CardBg).Border(1, pal.CardBorder).Clip().Children(func() {
		chevIcon := IconChevronDown
		if isExpanded {
			chevIcon = IconChevronUp
		}
		toggle := func() {
			*expanded = !*expanded
		}

		if trailing == nil && tip == "" {
			hdr := ui.ButtonBase(sc.Key("hdr")).FillWidth().Padding(14, 16).Gap(14).
				Justify(ui.Start).AlignItems(ui.Center).Label(title).FocusRing(false).Transition(FastHoverTransition)
			bg := ui.Transparent
			if hdr.Pressed() {
				bg = pal.CardActive
			} else if hdr.Hovered() {
				bg = pal.CardHover
			}
			hdr.Background(bg).OnClick(toggle).Children(func() {
				if icon != nil {
					ui.Icon(sc, icon).Size(18, 18).TextColor(pal.TextSecondary).Shrink(0)
				}
				ui.Column(sc).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(sc, title).FontSize(13).FontWeight(500).TextColor(pal.Text)
					if subtitle != "" {
						ui.Text(sc, subtitle).FontSize(11).TextColor(pal.TextMuted)
					}
				})
				ui.Icon(sc, chevIcon).Size(14, 14).TextColor(pal.TextSecondary).Shrink(0)
			})
		} else {
			hdrRow := ui.Row(sc.Key("hdr-row")).FillWidth().AlignItems(ui.Center).Padding(0, 12, 0, 0).Transition(FastHoverTransition)
			var lead, gapBtn, chevBtn ui.Element
			hdrRow.Children(func() {
				lead = ui.ButtonBase(sc.Key("hdr")).Padding(14, 8, 14, 16).Gap(14).
					Justify(ui.Start).AlignItems(ui.Center).Label(title).FocusRing(false)
				if tip == "" {
					lead.Grow(1).MinWidth(0)
				} else {
					lead.Shrink(1).MinWidth(0)
				}
				lead.OnClick(toggle).Children(func() {
					if icon != nil {
						ui.Icon(sc, icon).Size(18, 18).TextColor(pal.TextSecondary).Shrink(0)
					}
					ui.Column(sc).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(sc, title).FontSize(13).FontWeight(500).TextColor(pal.Text)
						if subtitle != "" {
							ui.Text(sc, subtitle).FontSize(11).TextColor(pal.TextMuted)
						}
					})
				})
				if tip != "" {
					InfoTip(sc, tip, pal)
					gapBtn = ui.ButtonBase(sc.Key("hdr-gap")).Grow(1).MinWidth(8).Height(36).
						FocusRing(false).OnClick(toggle)
				}
				if trailing != nil {
					ui.Row(sc).AlignItems(ui.Center).Gap(8).Padding(0, 8, 0, 4).Shrink(0).Children(trailing)
				}
				chevBtn = ui.ButtonBase(sc.Key("chev")).Size(28, 28).Radius(6).Center().Shrink(0).
					Label(i18n.S("展开或收起", "Toggle section")).FocusRing(false).OnClick(toggle)
				chevBtn.Children(func() {
					ui.Icon(sc, chevIcon).Size(14, 14).TextColor(pal.TextSecondary)
				})
			})
			bg := ui.Transparent
			if lead.Pressed() || gapBtn.Pressed() || chevBtn.Pressed() {
				bg = pal.CardActive
			} else if lead.Hovered() || gapBtn.Hovered() || chevBtn.Hovered() {
				bg = pal.CardHover
			}
			hdrRow.Background(bg)
		}

		if isExpanded && body != nil {
			ui.Column(sc.Key("body")).FillWidth().Transition(RibbonTransition).Children(func() {
				ui.Box(sc).FillWidth().Height(1).Background(pal.CardBorder)
				ui.Column(sc).FillWidth().Padding(14, 16).Gap(9).Children(body)
			})
		}
	})
}

// SettingCard renders a titled card section with soft tonal elevation.
func SettingCard(c *ui.Context, title, subtitle string, pal Palette, body func()) {
	ui.Column(c).Gap(6).Children(func() {
		ui.Column(c).Gap(2).Padding(0, 2).Children(func() {
			ui.Text(c, title).FontSize(12).FontWeight(600).TextColor(pal.TextSecondary)
			if subtitle != "" {
				ui.Text(c, subtitle).FontSize(11).TextColor(pal.TextMuted)
			}
		})
		settingCardBody(c, pal, body)
	})
}

// SettingCardTip renders a titled card section with an inline InfoTip hover tooltip.
func SettingCardTip(c *ui.Context, title, tip string, pal Palette, body func()) {
	ui.Column(c).Gap(6).Children(func() {
		ui.Row(c).Gap(5).Padding(0, 2).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(12).FontWeight(600).TextColor(pal.TextSecondary).Shrink(1).MinWidth(0)
			InfoTip(c, tip, pal)
		})
		settingCardBody(c, pal, body)
	})
}

// SettingRow renders a left-label/description + right-control setting row.
func SettingRow(c *ui.Context, title, desc string, pal Palette, control func()) {
	ui.Row(c).AlignItems(ui.Center).Gap(12).Padding(1, 0).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(13).FontWeight(500).TextColor(pal.Text)
			if desc != "" {
				ui.Text(c, desc).FontSize(11).TextColor(pal.TextMuted)
			}
		})
		ui.Row(c).AlignItems(ui.Center).Gap(8).Shrink(0).Children(control)
	})
}

// SettingRowTip renders a left-label with inline InfoTip hover tooltip + right-control setting row.
func SettingRowTip(c *ui.Context, title, tip string, pal Palette, control func()) {
	ui.Row(c).AlignItems(ui.Center).Gap(12).Padding(1, 0).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(13).FontWeight(500).TextColor(pal.Text).Shrink(1).MinWidth(0)
			InfoTip(c, tip, pal)
		})
		ui.Row(c).AlignItems(ui.Center).Gap(8).Shrink(0).Children(control)
	})
}

// SettingBlock renders a vertical setting block with title/description above a full-width control row,
// suited for multi-option segmented controls that would squeeze SettingRow labels at narrow window widths.
func SettingBlock(c *ui.Context, title, desc string, pal Palette, control func()) {
	ui.Column(c).Gap(6).Padding(1, 0).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(13).FontWeight(500).TextColor(pal.Text)
			if desc != "" {
				ui.Text(c, desc).FontSize(11).TextColor(pal.TextMuted)
			}
		})
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(control)
	})
}

// SettingBlockTip renders a vertical setting block with an inline InfoTip hover tooltip beside the title.
func SettingBlockTip(c *ui.Context, title, tip string, pal Palette, control func()) {
	ui.Column(c).Gap(6).Padding(1, 0).Children(func() {
		ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(13).FontWeight(500).TextColor(pal.Text).Shrink(1).MinWidth(0)
			InfoTip(c, tip, pal)
		})
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(control)
	})
}

// EmptyState renders a centered empty state with layered ambient badge, copy and optional action.
func EmptyState(c *ui.Context, icon *ui.SVG, title, subtitle string, pal Palette, action func()) {
	ui.Column(c).Fill().Center().Padding(24).Gap(12).Children(func() {
		ui.Box(c).Size(68, 68).Radius(34).Background(pal.AccentSoft).Center().Children(func() {
			ui.Box(c).Size(48, 48).Radius(24).Gradient(pal.Accent, pal.AccentEnd, 135).
				Shadow(0, 6, 18, 0, pal.Accent.Alpha(0.30)).
				InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.28)).
				Center().Children(func() {
				ui.Icon(c, icon).Size(22, 22).TextColor(pal.AccentText)
			})
		})
		ui.Column(c).AlignItems(ui.Center).Gap(5).Children(func() {
			ui.Text(c, title).FontSize(15).FontWeight(600).TextColor(pal.Text)
			if subtitle != "" {
				ui.Text(c, subtitle).FontSize(11.5).LineHeight(1.45).TextColor(pal.TextMuted).TextAlign(ui.Center).MaxWidth(380)
			}
		})
		if action != nil {
			ui.Box(c).Margin(4, 0, 0, 0).Children(action)
		}
	})
}
