package ui

import "github.com/egoist/mygo/ui"

// Palette holds PureUtils's unified Obsidian (dark) and Porcelain (light)
// design tokens alongside Fluent 2 Mica surface depth, specular highlights,
// semantic accents, and dark/light HUD glass colors.
type Palette struct {
	Dark    bool
	Vibrant bool

	Bg                 ui.Color
	BgSolid            ui.Color
	SidebarBg          ui.Color
	BgElevated         ui.Color
	BgInset            ui.Color
	CardBg             ui.Color
	CardBorder         ui.Color
	ControlBg          ui.Color
	CardHover          ui.Color
	CardActive         ui.Color
	Border             ui.Color
	BorderStrong       ui.Color
	SurfaceStroke      ui.Color
	Specular           ui.Color
	SpecularStrong     ui.Color
	SurfaceGlass       ui.Color
	SurfaceGlassBorder ui.Color
	AmbientScrim       ui.Color
	Text               ui.Color
	TextSecondary      ui.Color
	TextMuted          ui.Color

	Accent        ui.Color
	AccentEnd     ui.Color
	AccentHover   ui.Color
	AccentPressed ui.Color
	AccentText    ui.Color
	AccentSoft    ui.Color
	AccentBorder  ui.Color
	AccentGlow    ui.Color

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

	// Dark-anchored HUD tokens for screenshot/media overlays and floating pins.
	HudTint      ui.Color
	HudBorder    ui.Color
	HudText      ui.Color
	HudMuted     ui.Color
	HudHover     ui.Color
	HudPressed   ui.Color
	HudWell      ui.Color
	HudDivider   ui.Color
	HudHighlight ui.Color

	// Theme-adaptive HUD glass tokens for floating photo/media toolbars.
	HudGlassTint     ui.Color
	HudGlassBorder   ui.Color
	HudGlassSpecular ui.Color
	HudGlassText     ui.Color
	HudGlassMuted    ui.Color
	HudGlassHover    ui.Color
	HudGlassPressed  ui.Color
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
		HudPressed   ui.Color
		HudWell      ui.Color
		HudDivider   ui.Color
		HudHighlight ui.Color
	}{
		HudTint:      ui.RGBA(20, 20, 24, 0.86),
		HudBorder:    ui.RGBA(255, 255, 255, 0.13),
		HudText:      ui.RGB(246, 246, 248),
		HudMuted:     ui.RGB(166, 166, 178),
		HudHover:     ui.RGBA(255, 255, 255, 0.11),
		HudPressed:   ui.RGBA(255, 255, 255, 0.17),
		HudWell:      ui.RGBA(255, 255, 255, 0.055),
		HudDivider:   ui.RGBA(255, 255, 255, 0.11),
		HudHighlight: ui.RGBA(255, 255, 255, 0.15),
	}

	var pal Palette
	if dark {
		pal = Palette{
			Dark:               true,
			Bg:                 ui.Hex("#161619"),
			BgSolid:            ui.Hex("#1E1E22"),
			SidebarBg:          ui.Hex("#121215"),
			BgElevated:         ui.Hex("#1E1E22"),
			BgInset:            ui.Hex("#101013"),
			CardBg:             ui.Hex("#202023"),
			CardBorder:         ui.RGBA(0, 0, 0, 0.36),
			ControlBg:          ui.Hex("#28282E"),
			CardHover:          ui.Hex("#2B2B31"),
			CardActive:         ui.Hex("#33333A"),
			Border:             ui.RGBA(255, 255, 255, 0.055),
			BorderStrong:       ui.RGBA(255, 255, 255, 0.085),
			SurfaceStroke:      ui.RGBA(0, 0, 0, 0.36),
			Specular:           ui.Transparent,
			SpecularStrong:     ui.RGBA(255, 255, 255, 0.09),
			SurfaceGlass:       ui.RGBA(26, 26, 31, 0.82),
			SurfaceGlassBorder: ui.RGBA(255, 255, 255, 0.09),
			AmbientScrim:       ui.RGBA(14, 14, 17, 0.62),
			Text:               ui.Hex("#F5F5F7"),
			TextSecondary:      ui.Hex("#B8B8C2"),
			TextMuted:          ui.Hex("#82828E"),

			Accent:        ui.Hex("#5294FF"),
			AccentEnd:     ui.Hex("#3B7CE8"),
			AccentHover:   ui.Hex("#6BA6FF"),
			AccentPressed: ui.Hex("#316DD4"),
			AccentText:    ui.Hex("#FFFFFF"),
			AccentSoft:    ui.RGBA(82, 148, 255, 0.15),
			AccentBorder:  ui.RGBA(107, 166, 255, 0.28),
			AccentGlow:    ui.RGBA(82, 148, 255, 0.36),

			Success:     ui.Hex("#34C77B"),
			SuccessSoft: ui.RGBA(52, 199, 123, 0.14),
			Warning:     ui.Hex("#E8A23B"),
			WarningSoft: ui.RGBA(232, 162, 59, 0.14),
			Danger:      ui.Hex("#F06060"),
			DangerSoft:  ui.RGBA(240, 96, 96, 0.15),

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
			HudPressed:   hud.HudPressed,
			HudWell:      hud.HudWell,
			HudDivider:   hud.HudDivider,
			HudHighlight: hud.HudHighlight,

			HudGlassTint:     ui.RGBA(22, 22, 27, 0.78),
			HudGlassBorder:   ui.RGBA(255, 255, 255, 0.13),
			HudGlassSpecular: ui.RGBA(255, 255, 255, 0.13),
			HudGlassText:     ui.Hex("#F5F5F7"),
			HudGlassMuted:    ui.RGBA(255, 255, 255, 0.64),
			HudGlassHover:    ui.RGBA(255, 255, 255, 0.10),
			HudGlassPressed:  ui.RGBA(255, 255, 255, 0.16),
		}
	} else {
		pal = Palette{
			Dark:               false,
			Bg:                 ui.Hex("#F3F4F7"),
			BgSolid:            ui.Hex("#FFFFFF"),
			SidebarBg:          ui.Hex("#ECEEF2"),
			BgElevated:         ui.Hex("#FFFFFF"),
			BgInset:            ui.Hex("#E9EBF0"),
			CardBg:             ui.Hex("#FFFFFF"),
			CardBorder:         ui.RGBA(0, 0, 0, 0.06),
			ControlBg:          ui.Hex("#F1F2F6"),
			CardHover:          ui.Hex("#E7E9EF"),
			CardActive:         ui.Hex("#DDE0E8"),
			Border:             ui.RGBA(0, 0, 0, 0.06),
			BorderStrong:       ui.RGBA(0, 0, 0, 0.11),
			SurfaceStroke:      ui.RGBA(0, 0, 0, 0.06),
			Specular:           ui.Transparent,
			SpecularStrong:     ui.RGBA(255, 255, 255, 0.72),
			SurfaceGlass:       ui.RGBA(250, 251, 254, 0.82),
			SurfaceGlassBorder: ui.RGBA(0, 0, 0, 0.08),
			AmbientScrim:       ui.RGBA(244, 245, 249, 0.68),
			Text:               ui.Hex("#18181B"),
			TextSecondary:      ui.Hex("#43434C"),
			TextMuted:          ui.Hex("#6E6E78"),

			Accent:        ui.Hex("#2563EB"),
			AccentEnd:     ui.Hex("#1D54D0"),
			AccentHover:   ui.Hex("#1D54D0"),
			AccentPressed: ui.Hex("#1E40AF"),
			AccentText:    ui.Hex("#FFFFFF"),
			AccentSoft:    ui.RGBA(37, 99, 235, 0.095),
			AccentBorder:  ui.RGBA(37, 99, 235, 0.28),
			AccentGlow:    ui.RGBA(37, 99, 235, 0.26),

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
			HudPressed:   hud.HudPressed,
			HudWell:      hud.HudWell,
			HudDivider:   hud.HudDivider,
			HudHighlight: hud.HudHighlight,

			HudGlassTint:     ui.RGBA(250, 251, 254, 0.84),
			HudGlassBorder:   ui.RGBA(20, 22, 28, 0.10),
			HudGlassSpecular: ui.RGBA(255, 255, 255, 0.90),
			HudGlassText:     ui.Hex("#18181B"),
			HudGlassMuted:    ui.Hex("#5A5A66"),
			HudGlassHover:    ui.RGBA(20, 22, 28, 0.06),
			HudGlassPressed:  ui.RGBA(20, 22, 28, 0.11),
		}
	}

	if !vibrant {
		return pal
	}

	pal.Vibrant = true
	pal.Bg = ui.Transparent
	if dark {
		pal.BgSolid = ui.Hex("#1E1E22")
		pal.SidebarBg = ui.RGBA(0, 0, 0, 0.11)
		pal.BgElevated = ui.RGBA(255, 255, 255, 0.028)
		pal.BgInset = ui.RGBA(0, 0, 0, 0.22)
		pal.CardBg = ui.RGBA(255, 255, 255, 0.051)
		pal.CardBorder = ui.RGBA(0, 0, 0, 0.20)
		pal.ControlBg = ui.RGBA(255, 255, 255, 0.0605)
		pal.CardHover = ui.RGBA(255, 255, 255, 0.042)
		pal.CardActive = ui.RGBA(255, 255, 255, 0.062)
		pal.Border = ui.RGBA(255, 255, 255, 0.055)
		pal.BorderStrong = ui.RGBA(255, 255, 255, 0.085)
		pal.SurfaceStroke = ui.RGBA(0, 0, 0, 0.20)
		pal.Specular = ui.Transparent
		pal.SpecularStrong = ui.RGBA(255, 255, 255, 0.09)
		pal.SurfaceGlass = ui.RGBA(24, 24, 29, 0.72)
		pal.SurfaceGlassBorder = ui.RGBA(255, 255, 255, 0.09)
		pal.AmbientScrim = ui.RGBA(14, 14, 17, 0.56)
		pal.HudGlassTint = ui.RGBA(22, 22, 26, 0.72)
		pal.HudGlassBorder = ui.RGBA(255, 255, 255, 0.11)
		pal.HudGlassSpecular = ui.RGBA(255, 255, 255, 0.10)
		pal.Text = ui.Hex("#F6F6F8")
		pal.TextSecondary = ui.RGBA(255, 255, 255, 0.76)
		pal.TextMuted = ui.RGBA(255, 255, 255, 0.50)
	} else {
		pal.BgSolid = ui.Hex("#F7F8FA")
		pal.SidebarBg = ui.RGBA(20, 22, 28, 0.030)
		pal.BgElevated = ui.RGBA(255, 255, 255, 0.41)
		pal.BgInset = ui.RGBA(20, 22, 28, 0.042)
		pal.CardBg = ui.RGBA(255, 255, 255, 0.52)
		pal.CardBorder = ui.RGBA(0, 0, 0, 0.058)
		pal.ControlBg = ui.RGBA(255, 255, 255, 0.64)
		pal.CardHover = ui.RGBA(0, 0, 0, 0.037)
		pal.CardActive = ui.RGBA(0, 0, 0, 0.055)
		pal.Border = ui.RGBA(0, 0, 0, 0.058)
		pal.BorderStrong = ui.RGBA(0, 0, 0, 0.11)
		pal.SurfaceStroke = ui.RGBA(0, 0, 0, 0.058)
		pal.Specular = ui.Transparent
		pal.SpecularStrong = ui.RGBA(255, 255, 255, 0.72)
		pal.SurfaceGlass = ui.RGBA(248, 249, 253, 0.72)
		pal.SurfaceGlassBorder = ui.RGBA(0, 0, 0, 0.08)
		pal.AmbientScrim = ui.RGBA(244, 245, 249, 0.62)
		pal.HudGlassTint = ui.RGBA(248, 249, 253, 0.76)
		pal.HudGlassBorder = ui.RGBA(20, 22, 28, 0.105)
		pal.HudGlassSpecular = ui.RGBA(255, 255, 255, 0.88)
		pal.Text = ui.Hex("#18181B")
		pal.TextSecondary = ui.Hex("#43434C")
		pal.TextMuted = ui.Hex("#686873")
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
