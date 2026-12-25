package ui

import "github.com/egoist/mygo/ui"

// Palette holds PureUtils's unified Obsidian (dark) and Porcelain (light)
// design tokens alongside semantic and HUD colors.
type Palette struct {
	Dark    bool
	Vibrant bool

	Bg            ui.Color
	BgSolid       ui.Color
	SidebarBg     ui.Color
	BgElevated    ui.Color
	BgInset       ui.Color
	CardBg        ui.Color
	ControlBg     ui.Color
	CardHover     ui.Color
	CardActive    ui.Color
	Border        ui.Color
	BorderStrong  ui.Color
	Specular      ui.Color
	Text          ui.Color
	TextSecondary ui.Color
	TextMuted     ui.Color

	Accent        ui.Color
	AccentEnd     ui.Color
	AccentHover   ui.Color
	AccentPressed ui.Color
	AccentText    ui.Color
	AccentSoft    ui.Color
	AccentBorder  ui.Color

	Success     ui.Color
	SuccessSoft ui.Color
	Warning     ui.Color
	WarningSoft ui.Color
	Danger      ui.Color
	DangerSoft  ui.Color

	KindText      ui.Color
	KindTextSoft  ui.Color
	KindRich      ui.Color
	KindRichSoft  ui.Color
	KindImage     ui.Color
	KindImageSoft ui.Color
	KindFiles     ui.Color
	KindFilesSoft ui.Color
	Favorite      ui.Color

	HudTint      ui.Color
	HudBorder    ui.Color
	HudText      ui.Color
	HudMuted     ui.Color
	HudHover     ui.Color
	HudWell      ui.Color
	HudDivider   ui.Color
	HudHighlight ui.Color
}

// PaletteFor returns the opaque light or dark design-token palette.
func PaletteFor(dark bool) Palette {
	return PaletteForSurface(dark, false)
}

// PaletteForSurface returns light or dark design tokens tuned either for an
// opaque window surface or a translucent Windows 11 Mica backdrop.
func PaletteForSurface(dark, vibrant bool) Palette {
	hud := struct {
		HudTint      ui.Color
		HudBorder    ui.Color
		HudText      ui.Color
		HudMuted     ui.Color
		HudHover     ui.Color
		HudWell      ui.Color
		HudDivider   ui.Color
		HudHighlight ui.Color
	}{
		HudTint:      ui.RGBA(18, 18, 21, 0.88),
		HudBorder:    ui.RGBA(255, 255, 255, 0.14),
		HudText:      ui.RGB(244, 244, 246),
		HudMuted:     ui.RGB(162, 162, 172),
		HudHover:     ui.RGBA(255, 255, 255, 0.11),
		HudWell:      ui.RGBA(255, 255, 255, 0.05),
		HudDivider:   ui.RGBA(255, 255, 255, 0.10),
		HudHighlight: ui.RGBA(255, 255, 255, 0.13),
	}

	var pal Palette
	if dark {
		pal = Palette{
			Dark:          true,
			Bg:            ui.Hex("#141416"),
			BgSolid:       ui.Hex("#1C1C1F"),
			SidebarBg:     ui.Hex("#111113"),
			BgElevated:    ui.Hex("#1B1B1E"),
			BgInset:       ui.Hex("#0F0F11"),
			CardBg:        ui.Hex("#1B1B1F"),
			ControlBg:     ui.Hex("#242429"),
			CardHover:     ui.Hex("#2A2A30"),
			CardActive:    ui.Hex("#323239"),
			Border:        ui.RGBA(255, 255, 255, 0.055),
			BorderStrong:  ui.RGBA(255, 255, 255, 0.11),
			Specular:      ui.RGBA(255, 255, 255, 0.055),
			Text:          ui.Hex("#F4F4F5"),
			TextSecondary: ui.Hex("#B4B4BC"),
			TextMuted:     ui.Hex("#7E7E88"),

			Accent:        ui.Hex("#4F8FF7"),
			AccentEnd:     ui.Hex("#3B79E5"),
			AccentHover:   ui.Hex("#6CA4FA"),
			AccentPressed: ui.Hex("#2F69D1"),
			AccentText:    ui.Hex("#FFFFFF"),
			AccentSoft:    ui.RGBA(79, 143, 247, 0.14),
			AccentBorder:  ui.RGBA(108, 164, 250, 0.24),

			Success:     ui.Hex("#34C77B"),
			SuccessSoft: ui.RGBA(52, 199, 123, 0.13),
			Warning:     ui.Hex("#E8A23B"),
			WarningSoft: ui.RGBA(232, 162, 59, 0.13),
			Danger:      ui.Hex("#EE5D5D"),
			DangerSoft:  ui.RGBA(238, 93, 93, 0.14),

			KindText:      ui.Hex("#6CA4FA"),
			KindTextSoft:  ui.RGBA(79, 143, 247, 0.14),
			KindRich:      ui.Hex("#B98EFF"),
			KindRichSoft:  ui.RGBA(185, 142, 255, 0.14),
			KindImage:     ui.Hex("#4AD295"),
			KindImageSoft: ui.RGBA(74, 210, 149, 0.14),
			KindFiles:     ui.Hex("#EBB352"),
			KindFilesSoft: ui.RGBA(235, 179, 82, 0.14),
			Favorite:      ui.Hex("#EBB352"),

			HudTint:      hud.HudTint,
			HudBorder:    hud.HudBorder,
			HudText:      hud.HudText,
			HudMuted:     hud.HudMuted,
			HudHover:     hud.HudHover,
			HudWell:      hud.HudWell,
			HudDivider:   hud.HudDivider,
			HudHighlight: hud.HudHighlight,
		}
	} else {
		pal = Palette{
			Dark:          false,
			Bg:            ui.Hex("#F5F5F7"),
			BgSolid:       ui.Hex("#FFFFFF"),
			SidebarBg:     ui.Hex("#EFEFF2"),
			BgElevated:    ui.Hex("#FFFFFF"),
			BgInset:       ui.Hex("#ECECF0"),
			CardBg:        ui.Hex("#FFFFFF"),
			ControlBg:     ui.Hex("#F0F0F3"),
			CardHover:     ui.Hex("#E7E7EC"),
			CardActive:    ui.Hex("#DDDDE4"),
			Border:        ui.RGBA(24, 24, 27, 0.06),
			BorderStrong:  ui.RGBA(24, 24, 27, 0.12),
			Specular:      ui.RGBA(255, 255, 255, 0.85),
			Text:          ui.Hex("#18181B"),
			TextSecondary: ui.Hex("#44444C"),
			TextMuted:     ui.Hex("#71717A"),

			Accent:        ui.Hex("#2563EB"),
			AccentEnd:     ui.Hex("#1D56D4"),
			AccentHover:   ui.Hex("#1D56D4"),
			AccentPressed: ui.Hex("#1E40AF"),
			AccentText:    ui.Hex("#FFFFFF"),
			AccentSoft:    ui.RGBA(37, 99, 235, 0.09),
			AccentBorder:  ui.RGBA(37, 99, 235, 0.30),

			Success:     ui.Hex("#16A34A"),
			SuccessSoft: ui.RGBA(22, 163, 74, 0.11),
			Warning:     ui.Hex("#D97706"),
			WarningSoft: ui.RGBA(217, 119, 6, 0.11),
			Danger:      ui.Hex("#DC2626"),
			DangerSoft:  ui.RGBA(220, 38, 38, 0.10),

			KindText:      ui.Hex("#2563EB"),
			KindTextSoft:  ui.RGBA(37, 99, 235, 0.10),
			KindRich:      ui.Hex("#9333EA"),
			KindRichSoft:  ui.RGBA(147, 51, 234, 0.10),
			KindImage:     ui.Hex("#059669"),
			KindImageSoft: ui.RGBA(5, 150, 105, 0.10),
			KindFiles:     ui.Hex("#D97706"),
			KindFilesSoft: ui.RGBA(217, 119, 6, 0.11),
			Favorite:      ui.Hex("#D97706"),

			HudTint:      hud.HudTint,
			HudBorder:    hud.HudBorder,
			HudText:      hud.HudText,
			HudMuted:     hud.HudMuted,
			HudHover:     hud.HudHover,
			HudWell:      hud.HudWell,
			HudDivider:   hud.HudDivider,
			HudHighlight: hud.HudHighlight,
		}
	}

	if !vibrant {
		return pal
	}

	pal.Vibrant = true
	pal.Bg = ui.Transparent
	if dark {
		pal.BgSolid = ui.Hex("#1B1B1F")
		pal.SidebarBg = ui.RGBA(0, 0, 0, 0.10)
		pal.BgElevated = ui.RGBA(255, 255, 255, 0.022)
		pal.BgInset = ui.RGBA(0, 0, 0, 0.20)
		pal.CardBg = ui.RGBA(255, 255, 255, 0.042)
		pal.ControlBg = ui.RGBA(255, 255, 255, 0.058)
		pal.CardHover = ui.RGBA(255, 255, 255, 0.072)
		pal.CardActive = ui.RGBA(255, 255, 255, 0.105)
		pal.Border = ui.RGBA(255, 255, 255, 0.062)
		pal.BorderStrong = ui.RGBA(255, 255, 255, 0.105)
		pal.Specular = ui.RGBA(255, 255, 255, 0.06)
		pal.Text = ui.Hex("#F5F5F7")
		pal.TextSecondary = ui.RGBA(255, 255, 255, 0.74)
		pal.TextMuted = ui.RGBA(255, 255, 255, 0.48)
	} else {
		pal.BgSolid = ui.Hex("#F8F8FA")
		pal.SidebarBg = ui.RGBA(24, 24, 27, 0.028)
		pal.BgElevated = ui.RGBA(255, 255, 255, 0.40)
		pal.BgInset = ui.RGBA(24, 24, 27, 0.040)
		pal.CardBg = ui.RGBA(255, 255, 255, 0.52)
		pal.ControlBg = ui.RGBA(255, 255, 255, 0.64)
		pal.CardHover = ui.RGBA(24, 24, 27, 0.045)
		pal.CardActive = ui.RGBA(24, 24, 27, 0.075)
		pal.Border = ui.RGBA(24, 24, 27, 0.064)
		pal.BorderStrong = ui.RGBA(24, 24, 27, 0.115)
		pal.Specular = ui.RGBA(255, 255, 255, 0.78)
		pal.Text = ui.Hex("#18181B")
		pal.TextSecondary = ui.Hex("#44444C")
		pal.TextMuted = ui.Hex("#6B6B74")
	}
	return pal
}

// ApplyTheme builds and applies PureUtils's customized MyGo Theme derived from
// the current light/dark mode and window vibrancy so system/manual theme
// changes, Mica surfaces, and tests all work seamlessly.
func ApplyTheme(c *ui.Context) Palette {
	cur := c.Theme()
	dark := cur != nil && cur.Dark
	vibrant := c.Vibrancy()
	pal := PaletteForSurface(dark, vibrant)

	var base *ui.Theme
	if dark {
		base = ui.DarkTheme()
	} else {
		base = ui.LightTheme()
	}
	t := *base
	t.Dark = dark
	if vibrant {
		t.Background = pal.BgSolid
	} else {
		t.Background = pal.Bg
	}
	t.Surface = pal.ControlBg
	t.SurfaceHover = pal.CardHover
	t.SurfacePressed = pal.CardActive
	t.Border = pal.Border
	t.Text = pal.Text
	t.TextMuted = pal.TextMuted
	t.Accent = pal.Accent
	t.AccentHover = pal.AccentHover
	t.AccentPressed = pal.AccentPressed
	t.AccentText = pal.AccentText
	t.Danger = pal.Danger
	t.Warning = pal.Warning
	t.Success = pal.Success
	t.Selection = pal.AccentSoft
	t.Focus = pal.Accent.Alpha(0.32)
	t.Radius = 8
	t.Spacing = 4
	t.ScrollbarWidth = 6
	if dark {
		t.Inverse = ui.Hex("#27272C")
		t.InverseText = pal.Text
		t.Scrollbar = ui.RGBA(255, 255, 255, 0.22)
	} else {
		t.Inverse = ui.Hex("#18181B")
		t.InverseText = ui.Hex("#F9FAFB")
		t.Scrollbar = ui.RGBA(24, 24, 27, 0.22)
	}
	c.SetTheme(&t)
	if vibrant {
		// Leave the root surface clear after SetTheme so DWM Mica shows through.
		c.Root().Background(ui.Transparent)
	}
	return pal
}
