package pureimage

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	pureui "pureutils/pkg/purekit/ui"
)

const (
	topBarMinH    float32 = 44
	bottomBarH    float32 = 44
	zoomSliderW   float32 = 108
	zoomSliderH   float32 = 28
	zoomSliderPad float32 = 8

	sliderMinZoom float64 = 0.10
	sliderMaxZoom float64 = 8.00

	zoomMenuW     float32 = 152
	zoomMenuH     float32 = 228
	openWithMenuW float32 = 220
	openWithMenuH float32 = 258
)

// zoomToSliderPos maps a zoom factor logarithmically into [0, 1].
func zoomToSliderPos(z float32) float32 {
	if z <= 0 {
		return 0
	}
	lo := math.Log(sliderMinZoom)
	hi := math.Log(sliderMaxZoom)
	v := (math.Log(float64(z)) - lo) / (hi - lo)
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return float32(v)
}

// sliderPosToZoom maps a normalized [0, 1] slider position logarithmically back to zoom.
func sliderPosToZoom(pos float32) float32 {
	if pos <= 0 {
		return float32(sliderMinZoom)
	}
	if pos >= 1 {
		return float32(sliderMaxZoom)
	}
	lo := math.Log(sliderMinZoom)
	hi := math.Log(sliderMaxZoom)
	return float32(math.Exp(lo + float64(pos)*(hi-lo)))
}

func (v *Viewer) setZoomFromSlider(z float32) {
	if v.bmp == nil || v.srcW <= 0 || v.srcH <= 0 {
		return
	}
	z = max(0.05, min(32, z))
	fit := v.fitScale()
	// Gentle magnetic snap to 100% or fitScale when sliding close to them.
	if math.Abs(float64(z-1.0)) <= 0.03 {
		z = 1.0
	} else if fit > 0.05 && math.Abs(float64(z-fit))/float64(fit) <= 0.03 {
		v.fitView()
		return
	}
	old := v.currentZoom()
	if old <= 0 {
		old = 1
	}
	// Preserve current viewport center anchor while scaling smoothly.
	oldOff := v.targetOffset()
	scaleRatio := z / old
	v.fit = false
	v.zoom = z
	v.off.X = oldOff.X * scaleRatio
	v.off.Y = oldOff.Y * scaleRatio
	v.clampZoomOffset(z, z < old)
	v.showHUD()
}

func (v *Viewer) formatTag() string {
	if v.path == "" {
		return "IMG"
	}
	ext := strings.TrimPrefix(strings.ToUpper(filepath.Ext(v.path)), ".")
	if ext == "" {
		return "IMG"
	}
	if ext == "JPEG" {
		return "JPG"
	}
	return ext
}

// chromeColors provides adaptive dark/light Mica colors for the floating Photos chrome.
type chromeColors struct {
	text         ui.Color
	textMuted    ui.Color
	iconFg       ui.Color
	iconDisabled ui.Color
	btnHover     ui.Color
	btnPressed   ui.Color
	pillBg       ui.Color
	pillBorder   ui.Color
	divider      ui.Color
	scrimStart   ui.Color
	scrimEnd     ui.Color
	menuBg       ui.Color
	menuBorder   ui.Color
	menuHover    ui.Color
	menuPressed  ui.Color
	menuSep      ui.Color
	navBtnBg     ui.Color
	navBtnHover  ui.Color
	trackBg      ui.Color
}

func chromeColorsFor(pal pureui.Palette) chromeColors {
	if pal.Dark {
		return chromeColors{
			text:         ui.RGB(246, 247, 250),
			textMuted:    ui.RGBA(230, 233, 240, 0.72),
			iconFg:       ui.RGB(244, 246, 250),
			iconDisabled: ui.RGBA(200, 206, 218, 0.34),
			btnHover:     ui.RGBA(255, 255, 255, 0.09),
			btnPressed:   ui.RGBA(255, 255, 255, 0.14),
			pillBg:       ui.RGBA(255, 255, 255, 0.065),
			pillBorder:   ui.RGBA(255, 255, 255, 0.055),
			divider:      ui.RGBA(255, 255, 255, 0.10),
			scrimStart:   ui.RGBA(14, 15, 19, 0.36),
			scrimEnd:     ui.RGBA(14, 15, 19, 0.0),
			menuBg:       ui.RGBA(26, 28, 34, 0.94),
			menuBorder:   ui.RGBA(255, 255, 255, 0.075),
			menuHover:    ui.RGBA(255, 255, 255, 0.08),
			menuPressed:  ui.RGBA(255, 255, 255, 0.13),
			menuSep:      ui.RGBA(255, 255, 255, 0.065),
			navBtnBg:     ui.RGBA(22, 24, 30, 0.56),
			navBtnHover:  ui.RGBA(34, 38, 48, 0.82),
			trackBg:      ui.RGBA(255, 255, 255, 0.22),
		}
	}
	return chromeColors{
		text:         ui.Hex("#18181B"),
		textMuted:    ui.RGBA(24, 24, 27, 0.68),
		iconFg:       ui.Hex("#1F2024"),
		iconDisabled: ui.RGBA(24, 24, 27, 0.30),
		btnHover:     ui.RGBA(24, 24, 27, 0.065),
		btnPressed:   ui.RGBA(24, 24, 27, 0.11),
		pillBg:       ui.RGBA(255, 255, 255, 0.68),
		pillBorder:   ui.RGBA(24, 24, 27, 0.075),
		divider:      ui.RGBA(24, 24, 27, 0.11),
		scrimStart:   ui.RGBA(248, 249, 252, 0.50),
		scrimEnd:     ui.RGBA(248, 249, 252, 0.0),
		menuBg:       ui.RGBA(252, 252, 254, 0.96),
		menuBorder:   ui.RGBA(24, 24, 27, 0.085),
		menuHover:    ui.RGBA(24, 24, 27, 0.055),
		menuPressed:  ui.RGBA(24, 24, 27, 0.095),
		menuSep:      ui.RGBA(24, 24, 27, 0.065),
		navBtnBg:     ui.RGBA(255, 255, 255, 0.72),
		navBtnHover:  ui.RGBA(255, 255, 255, 0.94),
		trackBg:      ui.RGBA(24, 24, 27, 0.18),
	}
}

func (v *Viewer) chromeIconButton(c *ui.Context, pal pureui.Palette, cc chromeColors, key string, icon *ui.SVG, label, tooltip string, active, disabled bool, fn func()) ui.Element {
	if tooltip == "" {
		tooltip = label
	}
	btn := ui.ButtonBase(c.Key(key)).
		Size(30, 30).
		Radius(6).
		Center().
		Label(label).
		Tooltip(tooltip).
		Disabled(disabled).
		Transition(pureui.HoverTransition)

	fg := cc.iconFg
	bg := ui.Transparent
	switch {
	case disabled:
		fg = cc.iconDisabled
	case active:
		bg = pal.AccentSoft
		fg = pal.Accent
	default:
		hovered := v.elemHovered(btn)
		if v.elemPressed(btn, hovered) {
			bg = cc.btnPressed
		} else if hovered {
			bg = cc.btnHover
		}
	}
	btn.Background(bg)
	btn.Children(func() {
		ui.Icon(c, icon).Size(15, 15).TextColor(fg)
	})
	if !disabled && btn.Clicked() {
		v.showHUD()
		fn()
	}
	return btn
}

func (v *Viewer) drawEmptyTitleBar(c *ui.Context, pal pureui.Palette) {
	bar := c.TitleBar()
	h := max(topBarMinH, bar.Height)
	padLeft := max(float32(14), bar.Left+12)
	padRight := max(float32(14), bar.Right+10)

	ui.Overlay(c, func() {
		ui.Row(c.Key("viewer-empty-titlebar")).
			Absolute().Top(0).Left(0).Right(0).
			Height(h).
			Padding(0, padRight, 0, padLeft).
			Gap(8).
			AlignItems(ui.Center).
			DragWindow().
			Children(func() {
				ui.Box(c).Size(20, 20).Radius(6).Gradient(pal.Accent, pal.AccentEnd, 135).
					Center().Shrink(0).Children(func() {
					ui.Icon(c, pureui.IconImage).Size(11, 11).TextColor(pal.AccentText)
				})
				ui.Text(c, "PureImage").FontSize(12).FontWeight(600).SingleLine().TextColor(pal.Text)
				ui.Spacer(c)
			})
	})
}

func (v *Viewer) drawTopBar(c *ui.Context, pal pureui.Palette, hudAlpha float32) {
	if hudAlpha <= 0.01 {
		return
	}
	lang := v.prefs.Language
	cc := chromeColorsFor(pal)
	hasFile := v.path != ""
	bar := c.TitleBar()
	h := max(topBarMinH, bar.Height)
	v.chromeTopH = h
	padLeft := max(float32(10), bar.Left+10)
	padRight := max(float32(12), bar.Right+8)

	ui.Overlay(c, func() {
		topBar := ui.Box(c.Key("viewer-topbar")).
			Absolute().Top(0).Left(0).Right(0).
			Height(h + 10).
			Opacity(hudAlpha).
			Gradient(cc.scrimStart, cc.scrimEnd, 180).
			HandleInput(v.handleTopBarInput)

		topBar.Children(func() {
			// Main draggable title bar row (left icons + right Open-With pill)
			ui.Row(c.Key("viewer-topbar-row")).
				Absolute().Top(0).Left(0).Right(0).
				Height(h).
				Padding(0, padRight, 0, padLeft).
				Gap(2).
				AlignItems(ui.Center).
				DragWindow().
				Children(func() {
					// Left icon action cluster (Icon-First, borderless translucent hover)
					v.chromeIconButton(c, pal, cc, "top-rotate", iconRotate, tr(lang, "rotate"), tr(lang, "rotate")+" (R)", false, false, v.rotate)
					v.chromeIconButton(c, pal, cc, "top-flip", iconFlip, tr(lang, "flip"), tr(lang, "flip")+" (H)", v.flipH, false, v.flip)
					v.chromeIconButton(c, pal, cc, "top-copy", iconCopy, tr(lang, "copyImage"), tr(lang, "copyImage")+" (Ctrl+C)", false, false, v.copyImage)
					if v.canPin() {
						v.chromeIconButton(c, pal, cc, "top-pin", iconPin, tr(lang, "pinToScreen"), tr(lang, "pinToScreen")+" (P)", false, false, v.pinCurrent)
					}
					if v.canOCR() {
						v.chromeIconButton(c, pal, cc, "top-ocr", pureui.IconScanText, tr(lang, "extractText"), tr(lang, "extractText")+" (O)", false, false, v.ocrCurrent)
					}
					v.chromeIconButton(c, pal, cc, "top-delete", iconTrash, tr(lang, "delete"), tr(lang, "delete")+" (Del)", false, !hasFile, v.deleteCurrent)
					moreBtn := v.chromeIconButton(c, pal, cc, "top-more", pureui.IconMoreHorizontal, tr(lang, "settings"), tr(lang, "settings")+" (Ctrl+,)", v.settingsOpen, false, func() {
						open := !v.settingsOpen
						v.closeMenus()
						v.settingsOpen = open
						if open {
							v.menuOpenedAt = time.Now()
						}
					})
					v.settingsAnchor = moreBtn.Bounds()

					ui.Spacer(c)

					// Right subtle "Open with ⌄" translucent pill (before native window controls)
					owBtn := ui.ButtonBase(c.Key("top-open-with")).
						Height(28).
						Padding(0, 10).
						Gap(5).
						Radius(6).
						AlignItems(ui.Center).
						Background(cc.pillBg).
						Border(1, cc.pillBorder).
						Label(tr(lang, "openWith")).
						Tooltip(tr(lang, "openWith")).
						Transition(pureui.HoverTransition)
					if v.openWithOpen {
						owBtn.Background(pal.AccentSoft).Border(0, ui.Transparent)
					} else {
						hovered := v.elemHovered(owBtn)
						if v.elemPressed(owBtn, hovered) {
							owBtn.Background(cc.btnPressed)
						} else if hovered {
							owBtn.Background(cc.btnHover)
						}
					}
					owBtn.Children(func() {
						ui.Text(c, tr(lang, "openWith")).FontSize(11.5).FontWeight(500).SingleLine().TextColor(cc.text)
						ui.Icon(c, iconChevronDown).Size(11, 11).TextColor(cc.textMuted)
					})
					if owBtn.Clicked() {
						open := !v.openWithOpen
						v.closeMenus()
						v.openWithOpen = open
						if open {
							v.menuOpenedAt = time.Now()
						}
					}
					v.openWithAnchor = owBtn.Bounds()
				})

			// Quiet centered filename overlay (pass-through so DragWindow works underneath)
			sideClear := max(float32(240), padRight+110)
			if v.viewW > sideClear*2+80 {
				ui.Row(c.Key("viewer-topbar-title")).
					Absolute().Top(0).Left(sideClear).Right(sideClear).
					Height(h).
					Justify(ui.Center).
					AlignItems(ui.Center).
					Gap(8).
					IgnoreInput(true).
					Children(func() {
						title := v.displayLabel()
						if title != "" {
							ui.Text(c, title).
								FontSize(12.5).
								FontWeight(500).
								SingleLine().
								TextColor(cc.text).
								Shrink(1).
								MinWidth(0)
						}
						if v.path != "" && len(v.items) > 1 {
							ui.Text(c, fmt.Sprintf("%d/%d", v.idx+1, len(v.items))).
								FontSize(11).
								SingleLine().
								TextColor(cc.textMuted).
								Shrink(0)
						}
					})
			}
		})
		v.topBarRect = topBar.Bounds()
	})
}

func (v *Viewer) drawNavArrows(c *ui.Context, pal pureui.Palette, hudAlpha float32) {
	if len(v.items) < 2 || hudAlpha <= 0.01 {
		return
	}
	lang := v.prefs.Language
	cc := chromeColorsFor(pal)

	ui.Overlay(c, func() {
		makeArrow := func(key string, icon *ui.SVG, label string, leftSide bool, fn func()) {
			row := ui.Box(c.Key(key+"-wrap")).
				Absolute().Top(topBarMinH + 16).Bottom(bottomBarH + 16).
				Width(52).
				Center().
				Opacity(hudAlpha).
				PassThrough()
			if leftSide {
				row.Left(10)
			} else {
				row.Right(10)
			}
			row.Children(func() {
				btn := ui.ButtonBase(c.Key(key)).
					Size(36, 44).
					Radius(10).
					Center().
					Background(cc.navBtnBg).
					Label(label).
					Tooltip(label).
					Transition(pureui.HoverTransition)
				hovered := v.elemHovered(btn)
				if v.elemPressed(btn, hovered) {
					btn.Background(cc.btnPressed)
				} else if hovered {
					btn.Background(cc.navBtnHover)
				}
				btn.Children(func() {
					ui.Icon(c, icon).Size(18, 18).TextColor(cc.iconFg)
				})
				if btn.Clicked() {
					fn()
				}
			})
		}

		makeArrow("nav-prev", iconPrev, tr(lang, "prev"), true, v.prev)
		makeArrow("nav-next", iconNext, tr(lang, "next"), false, v.next)
	})
}

func (v *Viewer) drawBottomBar(c *ui.Context, pal pureui.Palette, hudAlpha float32) {
	if hudAlpha <= 0.01 {
		return
	}
	lang := v.prefs.Language
	cc := chromeColorsFor(pal)
	multi := len(v.items) > 1
	zoomPct := int(math.Round(float64(v.effectiveDisplayZoom() * 100)))
	if zoomPct < 1 {
		zoomPct = 1
	}

	ui.Overlay(c, func() {
		barWrap := ui.Box(c.Key("viewer-bottombar")).
			Absolute().Bottom(0).Left(0).Right(0).
			Height(bottomBarH + 8).
			Opacity(hudAlpha).
			Gradient(cc.scrimEnd, cc.scrimStart, 180).
			HandleInput(v.handleBottomBarInput)

		barWrap.Children(func() {
			row := ui.Row(c.Key("viewer-bottombar-row")).
				Absolute().Bottom(0).Left(0).Right(0).
				Height(bottomBarH).
				Padding(0, 12).
				Gap(6).
				AlignItems(ui.Center)

			row.Children(func() {
				// Left cluster: filmstrip toggle + slideshow + sort + quiet icon-prefixed metadata
				ui.Row(c.Key("bottom-left")).Gap(2).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
					v.chromeIconButton(c, pal, cc, "bot-filmstrip", iconFilmstrip, tr(lang, "filmstrip"), tr(lang, "filmstrip"), v.filmstripOpen, !multi, v.toggleFilmstrip)
					playIcon := iconPlay
					if v.slideshow {
						playIcon = iconPause
					}
					v.chromeIconButton(c, pal, cc, "bot-slideshow", playIcon, tr(lang, "slideshow"), tr(lang, "slideshow")+" (S)", v.slideshow, !multi, v.toggleSlideshow)
					sortBtn := v.chromeIconButton(c, pal, cc, "bot-sort", iconSort, tr(lang, "sort"), tr(lang, "sort"), v.sortOpen, false, func() {
						open := !v.sortOpen
						v.closeMenus()
						v.sortOpen = open
						if open {
							v.menuOpenedAt = time.Now()
						}
					})
					v.sortAnchor = sortBtn.Bounds()

					// Hair divider + metadata
					ui.Box(c).Width(1).Height(14).Margin(0, 6).Background(cc.divider).Shrink(0)

					ui.Row(c.Key("bottom-meta")).Gap(8).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
						ui.Text(c, v.formatTag()).FontSize(11.5).FontWeight(500).SingleLine().TextColor(cc.textMuted).Shrink(0)
						if v.srcW > 0 && v.srcH > 0 {
							ui.Box(c).Width(1).Height(11).Background(cc.divider).Shrink(0)
							ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Icon(c, iconDimensions).Size(12, 12).TextColor(cc.textMuted)
								ui.Text(c, fmt.Sprintf("%d×%d", v.srcW, v.srcH)).FontSize(11.5).SingleLine().TextColor(cc.textMuted)
							})
						}
						if v.sizeBytes > 0 && v.viewW >= 760 {
							ui.Box(c).Width(1).Height(11).Background(cc.divider).Shrink(0)
							ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Icon(c, iconFileSize).Size(12, 12).TextColor(cc.textMuted)
								ui.Text(c, FormatBytes(v.sizeBytes)).FontSize(11.5).SingleLine().TextColor(cc.textMuted)
							})
						}
						if v.isAnimated() {
							ui.Box(c).Width(1).Height(11).Background(cc.divider).Shrink(0)
							animIcon := iconPlay
							animTip := tr(lang, "animPlay")
							if v.animPlaying {
								animIcon = iconPause
								animTip = tr(lang, "animPause")
							}
							v.chromeIconButton(c, pal, cc, "bot-anim", animIcon, animTip, animTip+" (Space)", v.animPlaying, false, v.toggleAnimPlay)
						}
					})
				})

				ui.Spacer(c)

				// Center-inline fallback when window is narrow (< 860px)
				if v.viewW < 860 {
					v.drawBottomCenterControls(c, pal, cc)
					ui.Spacer(c)
				}

				// Right cluster: fit-to-window + zoom % pill + zoom-out + glowing zoom slider + zoom-in + fullscreen
				ui.Row(c.Key("bottom-right")).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
					v.chromeIconButton(c, pal, cc, "bot-fit", iconFit, tr(lang, "fit"), tr(lang, "fit")+" (0)", false, false, v.fitView)

					// Zoom percentage dropdown pill ("80% ⌄")
					zoomPill := ui.ButtonBase(c.Key("bot-zoom-pill")).
						Height(26).
						MinWidth(58).
						Padding(0, 8).
						Gap(4).
						Radius(6).
						AlignItems(ui.Center).
						Justify(ui.Center).
						Background(cc.pillBg).
						Border(1, cc.pillBorder).
						Label(tr(lang, "zoomPresets")).
						Tooltip(tr(lang, "zoomPresets")).
						Transition(pureui.HoverTransition)
					if v.zoomMenuOpen {
						zoomPill.Background(pal.AccentSoft).Border(0, ui.Transparent)
					} else {
						hovered := v.elemHovered(zoomPill)
						if v.elemPressed(zoomPill, hovered) {
							zoomPill.Background(cc.btnPressed)
						} else if hovered {
							zoomPill.Background(cc.btnHover)
						}
					}
					zoomPill.Children(func() {
						ui.Text(c, fmt.Sprintf("%d%%", zoomPct)).FontSize(11.5).FontWeight(500).SingleLine().TextColor(cc.text)
						ui.Icon(c, iconChevronDown).Size(10, 10).TextColor(cc.textMuted)
					})
					if zoomPill.Clicked() {
						open := !v.zoomMenuOpen
						v.closeMenus()
						v.zoomMenuOpen = open
						if open {
							v.menuOpenedAt = time.Now()
						}
					}
					v.zoomAnchor = zoomPill.Bounds()

					v.chromeIconButton(c, pal, cc, "bot-zoom-out", iconZoomOut, tr(lang, "zoomOut"), tr(lang, "zoomOut")+" (-)", false, false, func() {
						v.zoomBy(1 / viewerZoomStep)
					})

					v.drawZoomSlider(c, pal, cc)

					v.chromeIconButton(c, pal, cc, "bot-zoom-in", iconZoomIn, tr(lang, "zoomIn"), tr(lang, "zoomIn")+" (+)", false, false, func() {
						v.zoomBy(viewerZoomStep)
					})

					fsIcon := iconFullscreen
					fsTip := tr(lang, "fullscreen") + " (F11)"
					if v.fullscreen {
						fsIcon = iconExitFullscreen
						fsTip = tr(lang, "exitFullscreen") + " (F11)"
					}
					v.chromeIconButton(c, pal, cc, "bot-fullscreen", fsIcon, tr(lang, "fullscreen"), fsTip, v.fullscreen, false, v.toggleFullscreen)
				})
			})

			// True centered bottom info/details cluster on wider viewports (matches Microsoft Photos)
			if v.viewW >= 860 {
				ui.Row(c.Key("bottom-center-overlay")).
					Absolute().Bottom(0).Left(0).Right(0).
					Height(bottomBarH).
					Justify(ui.Center).
					AlignItems(ui.Center).
					PassThrough().
					Children(func() {
						v.drawBottomCenterControls(c, pal, cc)
					})
			}
		})
		v.toolbarRect = barWrap.Bounds()
	})
}

func (v *Viewer) drawBottomCenterControls(c *ui.Context, pal pureui.Palette, cc chromeColors) {
	lang := v.prefs.Language
	ui.Row(c.Key("bottom-center-icons")).Gap(4).AlignItems(ui.Center).Children(func() {
		v.chromeIconButton(c, pal, cc, "bot-details", iconInfo, tr(lang, "details"), tr(lang, "details")+" (I)", v.prefs.ShowDetails, false, func() {
			before := v.prefs
			v.prefs.ShowDetails = !v.prefs.ShowDetails
			v.applyPrefsDiff(before, true)
		})
		v.chromeIconButton(c, pal, cc, "bot-checker", iconCheckerboard, tr(lang, "checkerboard"), tr(lang, "checkerboard"), v.prefs.Checkerboard && v.hasAlpha, false, func() {
			before := v.prefs
			v.prefs.Checkerboard = !v.prefs.Checkerboard
			v.applyPrefsDiff(before, true)
		})
	})
}

func (v *Viewer) sliderPosFromLocalX(x, w float32) float32 {
	usable := w - zoomSliderPad*2
	if usable <= 1 {
		return 0
	}
	t := (x - zoomSliderPad) / usable
	if t < 0 {
		return 0
	}
	if t > 1 {
		return 1
	}
	return t
}

func (v *Viewer) drawZoomSlider(c *ui.Context, pal pureui.Palette, cc chromeColors) {
	lang := v.prefs.Language
	slider := ui.Box(c.Key("viewer-zoom-slider")).
		Size(zoomSliderW, zoomSliderH).
		Label(tr(lang, "zoomSlider")).
		Tooltip(tr(lang, "zoomSlider")).
		Cursor(ui.CursorPointer).
		HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputScroll || ev.Kind == ui.InputZoom {
				return v.handleBottomBarInput(ev)
			}
			switch ev.Kind {
			case ui.InputPointerDown:
				if ev.Button != 0 {
					return false
				}
				if ev.Clicks >= 2 {
					v.sliderDragging = false
					v.fitView()
					return true
				}
				v.sliderDragging = true
				w := v.zoomSliderRect.W
				if w <= 0 {
					w = zoomSliderW
				}
				pos := v.sliderPosFromLocalX(ev.X, w)
				v.setZoomFromSlider(sliderPosToZoom(pos))
				return true
			case ui.InputPointerMove:
				if !v.sliderDragging {
					return false
				}
				w := v.zoomSliderRect.W
				if w <= 0 {
					w = zoomSliderW
				}
				pos := v.sliderPosFromLocalX(ev.X, w)
				v.setZoomFromSlider(sliderPosToZoom(pos))
				return true
			case ui.InputPointerUp:
				if ev.Button == 0 && v.sliderDragging {
					v.sliderDragging = false
					v.showHUD()
					return true
				}
			}
			return false
		})

	hovered := v.elemHovered(slider)
	dragging := v.sliderDragging
	z := v.effectiveDisplayZoom()
	pos := zoomToSliderPos(z)

	slider.Draw(func(p *ui.Painter, r ui.Rect) {
		v.zoomSliderRect = r
		if r.W <= zoomSliderPad*2 || r.H <= 0 {
			return
		}
		trackX := r.X + zoomSliderPad
		trackW := r.W - zoomSliderPad*2
		cy := r.Y + r.H/2
		trackH := float32(3.5)
		trackY := cy - trackH/2

		thumbX := trackX + pos*trackW

		// Inactive track
		p.Fill(ui.Rect{X: trackX, Y: trackY, W: trackW, H: trackH}, cc.trackBg, trackH/2)

		// Active glowing accent fill
		fillW := thumbX - trackX
		if fillW > 1 {
			p.Fill(ui.Rect{X: trackX, Y: trackY, W: fillW, H: trackH}, pal.Accent, trackH/2)
		}

		// Soft outer glow around the accent thumb (Microsoft Photos signature look)
		glowR := float32(8.5)
		glowAlpha := float32(0.24)
		if dragging {
			glowR = 11.5
			glowAlpha = 0.42
		} else if hovered {
			glowR = 10.0
			glowAlpha = 0.34
		}
		p.Fill(ui.Rect{X: thumbX - glowR, Y: cy - glowR, W: glowR * 2, H: glowR * 2}, pal.Accent.Alpha(glowAlpha), glowR)

		// Fluent outer thumb ring
		outerR := float32(6.2)
		if dragging {
			outerR = 6.8
		}
		ringFill := ui.RGB(52, 58, 70)
		ringStroke := ui.RGBA(0, 0, 0, 0.28)
		if !pal.Dark {
			ringFill = ui.RGB(255, 255, 255)
			ringStroke = ui.RGBA(24, 24, 27, 0.14)
		}
		outerRect := ui.Rect{X: thumbX - outerR, Y: cy - outerR, W: outerR * 2, H: outerR * 2}
		p.Fill(outerRect, ringFill, outerR)
		p.Stroke(outerRect, ringStroke, outerR, 1)

		// Glowing accent inner core (expands on hover/press like WinUI 3 Slider)
		innerR := float32(3.8)
		if dragging {
			innerR = 3.2
		} else if hovered {
			innerR = 4.6
		}
		innerCol := pal.Accent
		if pal.Dark {
			innerCol = pal.AccentHover
		}
		p.Fill(ui.Rect{X: thumbX - innerR, Y: cy - innerR, W: innerR * 2, H: innerR * 2}, innerCol, innerR)
	})

	v.zoomSliderRect = slider.Bounds()
}

func (v *Viewer) drawDetailsCard(c *ui.Context, pal pureui.Palette, hudAlpha float32) {
	if !v.prefs.ShowDetails || hudAlpha <= 0.01 {
		return
	}
	lines := v.detailsLines()
	if len(lines) == 0 {
		return
	}
	cc := chromeColorsFor(pal)
	bottomOffset := bottomBarH + 14
	if v.filmstripOpen && len(v.items) > 1 {
		bottomOffset += filmstripBarH + 8
	}

	ui.Overlay(c, func() {
		card := ui.Column(c.Key("viewer-details-card")).
			Absolute().Left(14).Bottom(bottomOffset).
			Padding(10, 14).
			MaxWidth(440).
			Opacity(hudAlpha).
			Material(pureui.HudGlass(cc.menuBg)).
			Border(1, cc.menuBorder).
			Radius(10).
			Gap(3).
			IgnoreInput(true)
		if !pureui.UseReducedEffects() {
			card.Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.28))
		}
		card.Children(func() {
			if name := v.displayLabel(); name != "" {
				ui.Text(c, name).FontSize(12).FontWeight(600).SingleLine().TextColor(cc.text)
			}
			for _, line := range lines {
				ui.Text(c, line).
					FontSize(11.5).
					LineHeight(1.4).
					TextColor(cc.textMuted)
			}
		})
	})
}

func (v *Viewer) drawZoomMenu(c *ui.Context, pal pureui.Palette) {
	lang := v.prefs.Language
	sx, sy := v.menuPosition(v.zoomAnchor, zoomMenuW, zoomMenuH, v.viewW-240)
	curZoom := v.currentZoom()
	v.menuPanel(c, pal, sx, sy, zoomMenuW, func() {
		v.menuRow(c, pal, tr(lang, "fit"), v.fit, false, false, func(float32) {
			v.fitView()
			v.closeMenus()
		})
		v.menuSep(c, pal)
		for _, p := range []struct {
			label string
			scale float32
		}{
			{"50%", 0.5},
			{"100%", 1.0},
			{"150%", 1.5},
			{"200%", 2.0},
			{"400%", 4.0},
			{"800%", 8.0},
		} {
			p := p
			checked := !v.fit && math.Abs(float64(curZoom-p.scale)) < 0.02
			v.menuRow(c, pal, p.label, checked, false, false, func(float32) {
				v.setZoom(p.scale)
				v.closeMenus()
			})
		}
	})
}

func (v *Viewer) drawOpenWithMenu(c *ui.Context, pal pureui.Palette) {
	lang := v.prefs.Language
	hasFile := v.path != ""
	hasImage := v.bmp != nil
	sx, sy := v.menuPositionBelow(v.openWithAnchor, openWithMenuW, openWithMenuH, v.viewW-openWithMenuW-20)
	v.menuPanel(c, pal, sx, sy, openWithMenuW, func() {
		v.menuRow(c, pal, tr(lang, "openExternal"), false, !hasFile, false, func(float32) {
			v.openExternal()
			v.closeMenus()
		})
		v.menuRow(c, pal, tr(lang, "reveal")+" (E)", false, !hasFile, false, func(float32) {
			v.reveal()
			v.closeMenus()
		})
		v.menuRow(c, pal, tr(lang, "properties"), false, !hasFile, false, func(float32) {
			v.showProperties()
			v.closeMenus()
		})
		v.menuSep(c, pal)
		v.menuRow(c, pal, tr(lang, "open")+" (Ctrl+O)", false, false, false, func(float32) {
			v.closeMenus()
			v.openDialog()
		})
		v.menuRow(c, pal, tr(lang, "openFolder"), false, false, false, func(float32) {
			v.closeMenus()
			v.openFolderDialog()
		})
		v.menuRow(c, pal, tr(lang, "saveAs")+" (Ctrl+S)", false, !hasImage, false, func(float32) {
			v.closeMenus()
			v.saveAs()
		})
		v.menuSep(c, pal)
		v.menuRow(c, pal, tr(lang, "setWallpaper"), false, !hasImage, false, func(float32) {
			v.setAsWallpaper()
			v.closeMenus()
		})
		v.menuRow(c, pal, tr(lang, "quickPreview"), false, !hasImage, false, func(float32) {
			v.ToggleQuickPreview()
			v.closeMenus()
		})
	})
}

func (v *Viewer) menuPositionBelow(anchor ui.Rect, w, h, fallbackX float32) (float32, float32) {
	x := anchor.X + anchor.W - w
	if anchor.W <= 0 {
		x = fallbackX
	}
	if x < 8 {
		x = 8
	}
	if x+w > v.viewW-8 {
		x = v.viewW - w - 8
	}
	y := anchor.Y + anchor.H + 6
	if anchor.H <= 0 {
		y = topBarMinH + 6
	}
	if y+h > v.viewH-8 {
		y = v.viewH - h - 8
	}
	if y < 8 {
		y = 8
	}
	return x, y
}

func (v *Viewer) handleTopBarInput(ev ui.InputEvent) bool {
	if ev.Kind != ui.InputScroll && ev.Kind != ui.InputZoom {
		return false
	}
	x, y := v.viewW/2, topBarMinH/2
	if v.topBarRect.W > 0 {
		x = v.topBarRect.X + ev.X
		y = v.topBarRect.Y + ev.Y
	}
	return v.handleWheelEvent(x, y, ev)
}

func (v *Viewer) handleBottomBarInput(ev ui.InputEvent) bool {
	if ev.Kind != ui.InputScroll && ev.Kind != ui.InputZoom {
		return false
	}
	x, y := v.viewW/2, v.viewH-bottomBarH/2
	if v.toolbarRect.W > 0 {
		x = v.toolbarRect.X + ev.X
		y = v.toolbarRect.Y + ev.Y
	}
	return v.handleWheelEvent(x, y, ev)
}

// paintCanvas draws the ambient blurred backdrop, optional transparency checkerboard,
// outgoing navigation transition image, and the active image with silky animated
// zoom, pan, rotation, and crossfade/slide transitions.
func (v *Viewer) paintCanvas(p *ui.Painter, r ui.Rect, pal pureui.Palette) {
	// 1. Ambient Blurred Photo Backdrop (blended over deep Mica or solid fallback)
	if v.shouldShowAmbientBackdrop() {
		if amb := v.ensureAmbientBackdrop(pal.Dark); amb != nil {
			abw, abh := amb.Size()
			if abw > 0 && abh > 0 {
				scale := max(r.W/float32(abw), r.H/float32(abh))
				// Slight overscan (1.06x) prevents any edge-clamping artifacts
				scale *= 1.06
				dw := float32(abw) * scale
				dh := float32(abh) * scale
				dst := ui.Rect{
					X: r.X + (r.W-dw)/2,
					Y: r.Y + (r.H-dh)/2,
					W: dw,
					H: dh,
				}
				src := ui.Rect{X: 0, Y: 0, W: float32(abw), H: float32(abh)}
				alpha := float32(0.95)
				if pal.Vibrant {
					// Rich Microsoft Photos ambient depth while letting Windows 11 Mica breathe softly.
					if pal.Dark {
						alpha = 0.88
					} else {
						alpha = 0.84
					}
				} else if !pal.Dark {
					alpha = 0.90
				}
				p.Clip(r, 0, func() {
					p.ImageRegion(amb, src, dst, ui.ImageOptions{
						Tint: ui.RGBA(255, 255, 255, alpha),
					})
				})
			}
		}
	}

	if v.bmp == nil || v.srcW <= 0 || v.srcH <= 0 {
		return
	}

	dispZ := v.effectiveDisplayZoom()
	dispOff := v.effectiveDisplayOff()
	dw, dh := v.displayDims()
	iw, ih := float32(dw)*dispZ, float32(dh)*dispZ
	x0 := r.X + (r.W-iw)/2 + dispOff.X
	y0 := r.Y + (r.H-ih)/2 + dispOff.Y

	// 2. Transparency checkerboard (only when toggled & image has alpha)
	if v.prefs.Checkerboard && v.hasAlpha {
		w, h := int(iw), int(ih)
		if w > 0 && h > 0 {
			cw, ch := min(w, int(v.viewW)), min(h, int(v.viewH))
			if cw > 0 && ch > 0 {
				if v.checkerBmp == nil || v.checkerW != cw || v.checkerH != ch {
					if v.checkerBmp != nil {
						v.checkerBmp.ReleasePixels()
					}
					v.checkerBmp = checkerBitmap(cw, ch)
					v.checkerW, v.checkerH = cw, ch
				}
				p.Image(v.checkerBmp, ui.Rect{X: x0, Y: y0, W: iw, H: ih}, ui.FillBox)
			}
		}
	}

	// 3. Outgoing crossfade/slide photo during prev/next transitions
	transT := v.motion.transProgress
	if transT < 1 && v.motion.transPrevBmp != nil && v.motion.transPrevW > 0 && v.motion.transPrevH > 0 {
		outAlpha := max(float32(0), 1-transT)
		if outAlpha > 0.01 {
			pw := float32(v.motion.transPrevW) * v.motion.transPrevZoom
			ph := float32(v.motion.transPrevH) * v.motion.transPrevZoom
			slideOut := -v.motion.transDir * 28 * transT
			ox := r.X + (r.W-pw)/2 + v.motion.transPrevOff.X + slideOut
			oy := r.Y + (r.H-ph)/2 + v.motion.transPrevOff.Y
			bw, bh := v.motion.transPrevBmp.Size()
			if bw > 0 && bh > 0 {
				p.ImageRegion(
					v.motion.transPrevBmp,
					ui.Rect{X: 0, Y: 0, W: float32(bw), H: float32(bh)},
					ui.Rect{X: ox, Y: oy, W: pw, H: ph},
					ui.ImageOptions{Tint: ui.RGBA(255, 255, 255, outAlpha)},
				)
			}
		}
	}

	// 4. Active photo with silky animated zoom, pan, rotation, and subtle entrance slide/fade
	inAlpha := float32(1)
	slideIn := float32(0)
	if transT < 1 {
		inAlpha = max(float32(0.05), transT)
		slideIn = v.motion.transDir * 28 * (1 - transT)
	}
	dst := ui.Rect{X: x0 + slideIn, Y: y0, W: iw, H: ih}
	opts := ui.ImageOptions{}
	if inAlpha < 0.999 {
		opts.Tint = ui.RGBA(255, 255, 255, inAlpha)
	}

	drawActive := func() {
		if v.fullTiles != nil {
			v.fullTiles.paint(p, r, dst, v.motion.rotAnimDeg, opts)
			return
		}
		bw, bh := v.bmp.Size()
		if bw <= 0 || bh <= 0 {
			return
		}
		src := ui.Rect{X: 0, Y: 0, W: float32(bw), H: float32(bh)}
		p.ImageRegion(v.bmp, src, dst, opts)
	}

	if math.Abs(float64(v.motion.rotAnimDeg)) > motionRotEps {
		cx := dst.X + dst.W/2
		cy := dst.Y + dst.H/2
		p.Transform(ui.Rotation(v.motion.rotAnimDeg), cx, cy, drawActive)
	} else {
		drawActive()
	}
}
