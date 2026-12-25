package host

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	pureui "pureutils/pkg/purekit/ui"
)

type onboardingStepBg struct{}

type onboardingStep struct {
	id       string
	label    string
	title    string
	sub      string
	icon     *ui.SVG
	category purekit.SetupItemCategory
}

type pathDraftState struct {
	draft string
	saved string
}

type featureCardSpec struct {
	id     string
	icon   *ui.SVG
	accent ui.Color
	title  string
	desc   string
	hotkey string
	tag    string
}

type onboardingView struct {
	app *App
	win *mygo.Window

	mu                  sync.Mutex
	closed              bool
	skipCompleteOnClose bool
	step                int
	steps      []onboardingStep
	items      []purekit.SetupGuideItem
	providers  []purekit.SetupGuideProvider
	pathStates map[string]*pathDraftState
	actionErrs map[string]string
	status     string
	themeIdx   int
	langIdx    int

	refreshPending atomic.Bool
}

var (
	onboardingIconOnce sync.Once
	onboardingIconBmp  *ui.Bitmap
)

func onboardingAppIconBitmap() *ui.Bitmap {
	onboardingIconOnce.Do(func() {
		if len(iconPNG) == 0 {
			return
		}
		img, err := png.Decode(bytes.NewReader(iconPNG))
		if err != nil {
			return
		}
		rgba, ok := img.(*image.RGBA)
		if !ok {
			b := img.Bounds()
			rgba = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
			draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Src)
		}
		onboardingIconBmp = ui.NewBitmap(rgba)
	})
	return onboardingIconBmp
}

// ShouldShowFirstRunOnboarding reports whether the current config has not yet
// completed the latest onboarding guide version.
func (a *App) ShouldShowFirstRunOnboarding() bool {
	return a.HostConfig().Advanced.OnboardingVersion < config.CurrentOnboardingVersion
}

// MarkOnboardingCompleted persists completion of the current onboarding version.
func (a *App) MarkOnboardingCompleted() error {
	hc := a.HostConfig()
	if hc.Advanced.OnboardingVersion >= config.CurrentOnboardingVersion {
		return nil
	}
	hc.Advanced.OnboardingVersion = config.CurrentOnboardingVersion
	return a.SaveHostConfig(hc)
}

func (a *App) shouldAutoShowOnboarding(req core.LaunchRequest) bool {
	if !a.ShouldShowFirstRunOnboarding() {
		return false
	}
	if req.Background || req.COMServer || req.HasCommand || strings.TrimSpace(req.ViewPath) != "" || len(req.Paths) > 0 {
		return false
	}
	return true
}

// InvalidateOnboarding notifies an open Setup Guide window to refresh provider state.
func (a *App) InvalidateOnboarding() {
	if a.onboardingView != nil {
		a.onboardingView.notifyChange()
	}
}

// ShowOnboarding opens or focuses the First-Run / Setup Guide window.
func (a *App) ShowOnboarding() {
	a.ShowOnboardingStep("")
}

// ShowOnboardingStep opens or focuses the Setup Guide window directly on stepID when valid.
func (a *App) ShowOnboardingStep(stepID string) {
	if a.log != nil {
		a.log.Infof("打开使用引导窗口: reuse=%v step=%q", a.onboardingWin != nil, stepID)
	}
	if a.onboardingWin != nil {
		if a.onboardingView != nil {
			a.onboardingView.refreshForLanguageChange()
			if stepID != "" {
				a.onboardingView.selectStepByID(stepID)
			}
		}
		a.onboardingWin.Show()
		a.onboardingWin.Focus()
		if !a.headless {
			_ = platform.FocusWindow(platform.HWND(a.onboardingWin.NativeHandle()))
		}
		a.onboardingWin.Invalidate()
		return
	}
	if a.headless && a.onboardingView != nil {
		a.onboardingView.refreshForLanguageChange()
		if stepID != "" {
			a.onboardingView.selectStepByID(stepID)
		}
		return
	}

	v := newOnboardingView(a)
	if stepID != "" {
		v.selectStepByID(stepID)
	}
	a.onboardingView = v
	if a.headless {
		return
	}

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:          i18n.S("PureUtils 首次使用引导", "PureUtils Setup Guide"),
		Width:          920,
		Height:         650,
		MinWidth:       740,
		MinHeight:      540,
		StateKey:       "onboarding",
		Vibrancy:       mygo.VibrancyMica,
		TitleBarStyle:  mygo.TitleBarHidden,
		TitleBarHeight: 40,
		Content:        ui.View(v.view),
	})
	_ = win.SetIcon(iconPNG)
	v.win = win
	win.OnClose(func(_ *mygo.CloseEvent) {
		v.mu.Lock()
		v.closed = true
		skipComplete := v.skipCompleteOnClose
		v.mu.Unlock()
		v.clearPluginListeners()
		// Persist completion unless closing due to app shutdown or elevated restart.
		if !skipComplete && !a.shuttingDown.Load() {
			_ = a.MarkOnboardingCompleted()
		}
		if a.onboardingWin == win {
			a.onboardingWin = nil
			a.onboardingView = nil
		}
		a.NotifyWindowClosed()
	})
	a.onboardingWin = win
	if a.log != nil {
		a.log.Infof("使用引导窗口已创建")
	}
	win.Focus()
	_ = platform.FocusWindow(platform.HWND(win.NativeHandle()))
}

func newOnboardingView(a *App) *onboardingView {
	v := &onboardingView{
		app:        a,
		pathStates: make(map[string]*pathDraftState),
		actionErrs: make(map[string]string),
	}
	v.syncPrefsFromHost()
	v.steps = buildOnboardingSteps()
	v.refreshItems()
	return v
}

func buildOnboardingSteps() []onboardingStep {
	return []onboardingStep{
		{
			id:    "welcome",
			label: i18n.S("欢迎", "Welcome"),
			title: i18n.S("欢迎使用 PureUtils", "Welcome to PureUtils"),
			sub:   i18n.S("轻量、原生、零冗余的 Windows 11 效率工具箱", "A fast, native, bloat-free utility suite for Windows 11"),
			icon:  pureui.IconCompass,
		},
		{
			id:    "features",
			label: i18n.S("功能一览", "Features"),
			title: i18n.S("核心工具，开箱即用", "Essential Tools, Ready to Go"),
			sub:   i18n.S("按快捷键随时唤起，通知点击直达文件", "Launch via hotkeys; click notifications to open files"),
			icon:  pureui.IconLayers,
		},
		{
			id:       "paths",
			label:    i18n.S("保存路径", "Folders"),
			title:    i18n.S("设置默认保存位置", "Choose Default Save Folders"),
			sub:      i18n.S("留空项默认保存在原文件同目录", "Blank entries save beside the source file"),
			icon:     pureui.IconFolder,
			category: purekit.SetupCategoryPaths,
		},
		{
			id:       "components",
			label:    i18n.S("扩展组件", "Engines"),
			title:    i18n.S("按需获取增强组件", "Optional Enhancement Engines"),
			sub:      i18n.S("核心功能开箱即用，扩展按需下载", "Core works instantly; optional engines download on demand"),
			icon:     pureui.IconDownload,
			category: purekit.SetupCategoryComponents,
		},
		{
			id:    "integration",
			label: i18n.S("权限与集成", "System"),
			title: i18n.S("权限服务与系统集成", "Permissions & Explorer Integration"),
			sub:   i18n.S("按需开启系统集成，随时可在设置中调整", "Enable integrations on demand; adjust anytime in Settings"),
			icon:  pureui.IconShield,
		},
	}
}

func (v *onboardingView) syncPrefsFromHost() {
	hc := v.app.HostConfig()
	v.mu.Lock()
	v.themeIdx = themeIndex(hc.Appearance.Theme)
	v.langIdx = langIndex(hc.Appearance.Language)
	v.mu.Unlock()
}

func (v *onboardingView) notifyChange() {
	v.mu.Lock()
	closed := v.closed
	v.mu.Unlock()
	if closed {
		return
	}
	if v.app.headless {
		v.refreshItems()
		v.invalidate()
		return
	}
	if !v.refreshPending.CompareAndSwap(false, true) {
		return
	}
	mygo.RunOnMain(func() {
		v.refreshPending.Store(false)
		v.mu.Lock()
		isClosed := v.closed
		v.mu.Unlock()
		if isClosed {
			return
		}
		v.refreshItems()
		v.invalidate()
	})
}

func (v *onboardingView) clearPluginListeners() {
	v.mu.Lock()
	providers := append([]purekit.SetupGuideProvider(nil), v.providers...)
	v.providers = nil
	v.mu.Unlock()
	for _, prov := range providers {
		prov.SetupGuideItems(nil)
	}
}

func (v *onboardingView) syncPathStatesLocked(items []purekit.SetupGuideItem) {
	if v.pathStates == nil {
		v.pathStates = make(map[string]*pathDraftState)
	}
	for _, it := range items {
		if it.PathConfig == nil {
			continue
		}
		cur := strings.TrimSpace(it.PathConfig.Current)
		st, ok := v.pathStates[it.ID]
		if !ok {
			st = &pathDraftState{draft: cur, saved: cur}
			v.pathStates[it.ID] = st
			continue
		}
		if strings.TrimSpace(st.draft) == strings.TrimSpace(st.saved) {
			st.draft = cur
		}
		st.saved = cur
	}
}

func (v *onboardingView) refreshItems() {
	items, providers := v.app.collectSetupGuideItems(v.notifyChange)
	v.mu.Lock()
	v.items = items
	v.providers = providers
	v.syncPathStatesLocked(items)
	v.mu.Unlock()
}

func (v *onboardingView) refreshForLanguageChange() {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return
	}
	v.mu.Unlock()

	v.syncPrefsFromHost()
	steps := buildOnboardingSteps()
	items, providers := v.app.collectSetupGuideItems(v.notifyChange)

	v.mu.Lock()
	v.steps = steps
	v.items = items
	v.providers = providers
	v.syncPathStatesLocked(items)
	win := v.win
	v.mu.Unlock()

	if win != nil {
		win.SetTitle(i18n.S("PureUtils 首次使用引导", "PureUtils Setup Guide"))
		win.Invalidate()
	}
}

func (v *onboardingView) applyPathValue(item purekit.SetupGuideItem, rawDir string) error {
	if item.PathConfig == nil || item.PathConfig.Apply == nil {
		return nil
	}
	trimmed := strings.TrimSpace(rawDir)
	if trimmed == "" && !item.PathConfig.AllowEmpty {
		trimmed = strings.TrimSpace(item.PathConfig.Default)
	}
	if err := item.PathConfig.Apply(trimmed); err != nil {
		return err
	}
	v.mu.Lock()
	if st := v.pathStates[item.ID]; st != nil {
		st.saved = trimmed
		st.draft = trimmed
	}
	delete(v.actionErrs, item.ID)
	v.mu.Unlock()
	v.refreshItems()
	return nil
}

func (v *onboardingView) applyPathAndReport(item purekit.SetupGuideItem, rawDir string) {
	if err := v.applyPathValue(item, rawDir); err != nil {
		v.mu.Lock()
		v.actionErrs[item.ID] = err.Error()
		v.status = err.Error()
		v.mu.Unlock()
	} else {
		v.mu.Lock()
		v.status = i18n.S("默认保存路径已保存", "Default save path saved")
		v.mu.Unlock()
	}
	v.invalidate()
}

func (v *onboardingView) flushDirtyPathDrafts() {
	v.mu.Lock()
	var pending []struct {
		item  purekit.SetupGuideItem
		draft string
	}
	for _, it := range v.items {
		if it.PathConfig == nil {
			continue
		}
		if st := v.pathStates[it.ID]; st != nil && strings.TrimSpace(st.draft) != strings.TrimSpace(st.saved) {
			pending = append(pending, struct {
				item  purekit.SetupGuideItem
				draft string
			}{item: it, draft: st.draft})
		}
	}
	v.mu.Unlock()

	for _, p := range pending {
		_ = v.applyPathValue(p.item, p.draft)
	}
}

func (v *onboardingView) setSkipCompleteOnClose(skip bool) {
	v.mu.Lock()
	v.skipCompleteOnClose = skip
	v.mu.Unlock()
}

func (v *onboardingView) currentStepID() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.steps) == 0 || v.step < 0 || v.step >= len(v.steps) {
		return ""
	}
	return v.steps[v.step].id
}

func (v *onboardingView) selectStepByID(stepID string) bool {
	target := strings.TrimSpace(stepID)
	if target == "" {
		return false
	}
	v.mu.Lock()
	found := -1
	for i, s := range v.steps {
		if strings.EqualFold(s.id, target) {
			found = i
			break
		}
	}
	if found >= 0 {
		v.step = found
		v.status = ""
	}
	v.mu.Unlock()
	if found >= 0 {
		v.invalidate()
		return true
	}
	return false
}

func (v *onboardingView) setStep(idx int) {
	v.flushDirtyPathDrafts()
	v.mu.Lock()
	if len(v.steps) == 0 {
		v.mu.Unlock()
		return
	}
	v.step = clampInt(idx, 0, len(v.steps)-1)
	v.status = ""
	v.mu.Unlock()
	v.invalidate()
}

func (v *onboardingView) completeAndClose() {
	v.flushDirtyPathDrafts()
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return
	}
	v.closed = true
	win := v.win
	v.mu.Unlock()

	v.clearPluginListeners()
	if err := v.app.MarkOnboardingCompleted(); err != nil && v.app.log != nil {
		v.app.log.Warnf("保存引导完成状态失败: %v", err)
	}
	if win != nil {
		win.Close()
		return
	}
	if v.app.onboardingView == v {
		v.app.onboardingView = nil
	}
}

func (v *onboardingView) invalidate() {
	v.mu.Lock()
	win := v.win
	v.mu.Unlock()
	if win != nil {
		win.Invalidate()
	}
}

func (a *App) collectSetupGuideItems(onChange func()) ([]purekit.SetupGuideItem, []purekit.SetupGuideProvider) {
	hc := a.HostConfig()
	elevated := a.IsElevated()

	privState := purekit.SetupStateOptional
	privStatus := i18n.S("普通权限", "Standard")
	privDetail := i18n.S("点击“提权重启”将以管理员身份重启 PureUtils，并自动回到当前引导页继续配置。管理员模式下，聚焦高权限窗口（如任务管理器）时全局热键仍可生效。", "Restarting as admin relaunches PureUtils elevated and automatically returns to this onboarding step. Elevated mode keeps global hotkeys working inside admin windows like Task Manager.")
	if elevated {
		privState = purekit.SetupStateReady
		privStatus = i18n.S("已提权", "Admin")
		if hc.Advanced.RunElevatedOnStartup {
			privDetail = i18n.S("已以管理员身份运行，并启用管理员开机自启。", "Running elevated with elevated startup enabled.")
		} else {
			privDetail = i18n.S("当前已处于管理员权限，支持跨 UIPI 全局热键。", "Running elevated for cross-UIPI global hotkeys.")
		}
	}

	var privActions []purekit.SetupAction
	if !elevated {
		privActions = append(privActions, purekit.SetupAction{
			ID:      "restart_admin",
			Label:   i18n.S("提权重启", "Restart Admin"),
			Primary: true,
			Run: func() error {
				stepID := "integration"
				if a.onboardingView != nil {
					if cur := a.onboardingView.currentStepID(); cur != "" {
						stepID = cur
					}
				}
				return a.RestartAsAdminToOnboarding(stepID)
			},
		})
	}
	if !hc.Advanced.RunElevatedOnStartup {
		privActions = append(privActions, purekit.SetupAction{
			ID:    "elevated_startup",
			Label: i18n.S("管理员自启", "Admin Startup"),
			Run: func() error {
				next := a.HostConfig()
				next.Advanced.RunOnStartup = true
				next.Advanced.RunElevatedOnStartup = true
				return a.SaveHostConfig(next)
			},
		})
	}

	items := []purekit.SetupGuideItem{
		{
			ID:          "host.privileges",
			PluginID:    "host",
			ModuleName:  "PureUtils",
			Category:    purekit.SetupCategorySystem,
			Order:       10,
			Icon:        pureui.IconShield,
			Title:       i18n.S("管理员权限", "Admin Privileges"),
			Summary:     i18n.S("让全局热键在管理员窗口内也能生效，提权重启后自动回到此页", "Keep hotkeys working in admin apps; resumes here after restart"),
			Detail:      privDetail,
			State:       privState,
			StatusText:  privStatus,
			SettingsTab: "advanced",
			Actions:     privActions,
		},
	}

	var providers []purekit.SetupGuideProvider
	for _, p := range a.snapshotPlugins() {
		prov, ok := p.(purekit.SetupGuideProvider)
		if !ok {
			continue
		}
		providers = append(providers, prov)
		provided := prov.SetupGuideItems(onChange)
		for _, item := range provided {
			if item.ModuleName == "" {
				item.ModuleName = p.Info().Name
			}
			if item.PluginID == "" {
				item.PluginID = p.ID()
			}
			items = append(items, item)
		}
	}

	sort.SliceStable(items, func(i, j int) bool {
		ci, cj := categorySortRank(items[i].Category), categorySortRank(items[j].Category)
		if ci != cj {
			return ci < cj
		}
		if items[i].Order != items[j].Order {
			return items[i].Order < items[j].Order
		}
		return items[i].ID < items[j].ID
	})
	return items, providers
}

func categorySortRank(cat purekit.SetupItemCategory) int {
	switch cat {
	case purekit.SetupCategoryPaths:
		return 1
	case purekit.SetupCategorySystem:
		return 2
	case purekit.SetupCategoryComponents:
		return 3
	case purekit.SetupCategoryShell:
		return 4
	default:
		return 9
	}
}

func (v *onboardingView) view(c *ui.Context) {
	if c.Shortcut(0, ui.KeyEscape) {
		v.completeAndClose()
		return
	}

	pal := pureui.ApplyTheme(c)
	winW, _ := c.Size()
	if winW <= 0 {
		winW = 920
	}
	stageW := winW - 56
	if stageW > 760 {
		stageW = 760
	}
	if stageW < 320 {
		stageW = 320
	}

	v.mu.Lock()
	steps := v.steps
	stepIdx := clampInt(v.step, 0, len(steps)-1)
	items := append([]purekit.SetupGuideItem(nil), v.items...)
	actionErrs := make(map[string]string, len(v.actionErrs))
	for k, val := range v.actionErrs {
		actionErrs[k] = val
	}
	status := v.status
	v.mu.Unlock()

	cur := steps[stepIdx]
	ui.Column(c).Fill().Background(pal.Bg).Children(func() {
		pureui.WindowTitleBar(c, pal, pureui.IconCompass, pal.Accent, pal.AccentEnd,
			"PureUtils", core.ShortVersion(core.AppVersion), 40, func() {
				pureui.IconButton(c.Key("open-full-settings"), pureui.IconSettings,
					i18n.S("完整设置", "Settings"), i18n.S("打开完整设置", "Open full settings"),
					false, false, pal).Size(26, 26).OnClick(func() {
					v.flushDirtyPathDrafts()
					v.app.ShowSettings("")
				})
			})

		v.topStepperBar(c, pal, steps, stepIdx, winW)
		ui.Box(c).Height(1).FillWidth().Background(pal.Border)

		ui.Scroll(c).Grow(1).FillWidth().Children(func() {
			ui.Column(c).FillWidth().AlignItems(ui.Center).Padding(16, 24, 20, 24).Children(func() {
				ui.Column(c.Key(cur.id)).Width(stageW).Gap(14).Transition(hostPageEnterTransition).Children(func() {
					switch cur.id {
					case "welcome":
						v.renderWelcomeHero(c, pal, cur)
					case "features":
						v.renderStepHeader(c, pal, cur)
						v.renderFeaturesShowcase(c, pal)
					case "paths":
						v.renderStepHeader(c, pal, cur)
						v.renderPathsStep(c, pal, items, actionErrs)
					case "components":
						v.renderStepHeader(c, pal, cur)
						v.renderCategoryList(c, pal, purekit.SetupCategoryComponents, cur.icon, items, actionErrs)
					case "integration":
						v.renderStepHeader(c, pal, cur)
						v.renderIntegrationStep(c, pal, items, actionErrs)
					}
				})
			})
		})

		v.footerBar(c, pal, stepIdx, len(steps), items, status)
	})
}

func (v *onboardingView) topStepperBar(c *ui.Context, pal pureui.Palette, steps []onboardingStep, stepIdx int, winW float32) {
	connW := float32(18)
	pillPadX := float32(10)
	pillGap := float32(6)
	if winW < 820 {
		connW = 10
		pillPadX = 8
		pillGap = 5
	}

	ui.Row(c).FillWidth().Padding(4, 24, 12, 24).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		for i, st := range steps {
			i := i
			st := st
			active := i == stepIdx
			done := i < stepIdx

			if i > 0 {
				lineCol := pal.BorderStrong
				if i <= stepIdx {
					lineCol = pal.Accent.Alpha(0.65)
				}
				ui.Box(c.Key("step-conn-"+st.id)).Width(connW).Height(2).Radius(1).Background(lineCol).
					Transition(hostHoverTransition).Shrink(0)
			}

			btn := ui.ButtonBase(c.Key("step-"+st.id)).Height(30).Padding(0, pillPadX).Radius(15).
				Gap(pillGap).AlignItems(ui.Center).Label(st.label).FocusRing(false).
				Transition(hostHoverTransition).Shrink(0)

			bg := ui.Transparent
			labelFg := pal.TextMuted
			labelWeight := 500
			badgeBg := pal.ControlBg
			badgeFg := pal.TextMuted
			switch {
			case done:
				badgeBg = pal.Accent
				badgeFg = pal.AccentText
				labelFg = pal.TextSecondary
				if btn.Pressed() {
					bg = pal.CardActive
				} else if btn.Hovered() {
					bg = pal.CardHover
					labelFg = pal.Text
				}
			case active:
				bg = pal.AccentSoft
				btn.InsetShadow(0, 1, 0, 0, pal.Specular)
				badgeBg = pal.Accent
				badgeFg = pal.AccentText
				labelFg = pal.Text
				labelWeight = 600
				if btn.Pressed() {
					bg = pal.Accent.Alpha(0.24)
				}
			default:
				if btn.Pressed() {
					bg = pal.CardActive
					labelFg = pal.Text
				} else if btn.Hovered() {
					bg = pal.CardHover
					labelFg = pal.TextSecondary
				}
			}
			btn.Background(bg)
			btn.Children(func() {
				ui.Box(c).Size(18, 18).Radius(9).Background(badgeBg).Center().Shrink(0).
					Transition(hostHoverTransition).Children(func() {
					if done {
						ui.Icon(c, pureui.IconCheck).Size(10, 10).TextColor(badgeFg)
					} else {
						ui.Text(c, strconv.Itoa(i+1)).FontSize(10.5).FontWeight(700).SingleLine().TextColor(badgeFg)
					}
				})
				ui.Text(c, st.label).FontSize(12).FontWeight(labelWeight).SingleLine().TextColor(labelFg)
				if active {
					pillCol := pal.Accent
					if pal.Dark {
						pillCol = pal.AccentHover
					}
					ui.Box(c.Key("step-active-bar")).Absolute().Left(14).Right(14).Bottom(0).Height(2).
						Radius(1).Background(pillCol).Shadow(0, 0, 6, 0, pillCol.Alpha(0.35)).PassThrough().
						Transition(ui.ElementTransition{Match: onboardingStepBg{}, Animation: &hostSelectionSpring})
				}
			})
			btn.OnClick(func() {
				v.setStep(i)
			})
		}
	})
}

func (v *onboardingView) renderStepHeader(c *ui.Context, pal pureui.Palette, cur onboardingStep) {
	ui.Column(c).FillWidth().AlignItems(ui.Center).Gap(5).Padding(2, 0, 4, 0).Children(func() {
		ui.Text(c, cur.title).FontSize(22).FontWeight(700).TextAlign(ui.Center).TextColor(pal.Text).
			ContentTransition(ui.ContentTransition{})
		if cur.sub != "" {
			ui.Text(c, cur.sub).FontSize(12.5).LineHeight(1.45).TextAlign(ui.Center).TextColor(pal.TextSecondary)
		}
	})
}

func (v *onboardingView) renderWelcomeHero(c *ui.Context, pal pureui.Palette, cur onboardingStep) {
	outerAlpha := float32(0.11)
	innerAlpha := float32(0.16)
	if !pal.Dark {
		outerAlpha = 0.08
		innerAlpha = 0.11
	}
	outerGlow := pal.Accent.Alpha(outerAlpha)
	innerGlow := ui.Hex("#8B5CF6").Alpha(innerAlpha)

	ui.Column(c).FillWidth().AlignItems(ui.Center).Gap(18).Padding(10, 0, 4, 0).Children(func() {
		ui.Box(c).Size(104, 104).Center().Draw(func(p *ui.Painter, r ui.Rect) {
			p.Fill(r, outerGlow, r.W/2)
			inset := float32(9)
			inner := ui.Rect{X: r.X + inset, Y: r.Y + inset, W: r.W - 2*inset, H: r.H - 2*inset}
			p.Fill(inner, innerGlow, inner.W/2)
		}).Children(func() {
			ui.Box(c).Size(72, 72).Radius(20).
				Background(pal.CardBg).Border(1, pal.BorderStrong).
				Shadow(0, 10, 26, 0, pal.Accent.Alpha(0.24)).
				InsetShadow(0, 1, 0, 0, pal.Specular).
				Center().Children(func() {
				if bmp := onboardingAppIconBitmap(); bmp != nil {
					ui.Image(c, bmp).Fit(ui.Contain).Size(52, 52)
				} else {
					ui.Icon(c, pureui.IconCompass).Size(32, 32).TextColor(pal.Accent)
				}
			})
		})

		ui.Column(c).FillWidth().AlignItems(ui.Center).Gap(7).Children(func() {
			ui.Text(c, cur.title).FontSize(28).FontWeight(700).TextAlign(ui.Center).TextColor(pal.Text).
				ContentTransition(ui.ContentTransition{})
			ui.Text(c, cur.sub).FontSize(13.5).LineHeight(1.45).TextAlign(ui.Center).TextColor(pal.TextSecondary)
		})

		pillars := []struct {
			icon   *ui.SVG
			accent ui.Color
			title  string
			desc   string
		}{
			{
				icon:   pureui.IconCompass,
				accent: ui.Hex("#3B82F6"),
				title:  i18n.S("原生极速", "Native & Fast"),
				desc:   i18n.S("纯 Go 零 WebView，轻量秒开", "Pure Go, zero WebView, instant launch"),
			},
			{
				icon:   pureui.IconLayers,
				accent: ui.Hex("#8B5CF6"),
				title:  i18n.S("八合一效率", "8-in-1 Suite"),
				desc:   i18n.S("截图录屏、剪贴板、秒搜与影音", "Capture, clip, search, media & zip"),
			},
			{
				icon:   pureui.IconDownload,
				accent: ui.Hex("#10B981"),
				title:  i18n.S("按需轻量", "Slim by Design"),
				desc:   i18n.S("核心无膨胀，增强组件镜像按需下", "Tiny core, optional engines via mirror"),
			},
		}

		ui.Row(c).FillWidth().Gap(12).Children(func() {
			for idx, pl := range pillars {
				card := ui.Column(c.Key(fmt.Sprintf("pillar-%d", idx))).Grow(1).MinWidth(0).
					Padding(14, 14).Gap(8).Radius(12).
					Background(pal.CardBg).Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).
					Transition(hostStaggerCardTransition(idx))
				if !pal.Dark && !pal.Vibrant {
					card.Shadow(0, 1, 3, 0, ui.RGBA(24, 24, 27, 0.04))
				}
				card.Children(func() {
					ui.Box(c).Size(32, 32).Radius(9).Background(pl.accent.Alpha(0.16)).Center().Children(func() {
						ui.Icon(c, pl.icon).Size(16, 16).TextColor(pl.accent)
					})
					ui.Text(c, pl.title).FontSize(13.5).FontWeight(600).SingleLine().TextColor(pal.Text)
					ui.Text(c, pl.desc).FontSize(11.5).LineHeight(1.4).TextColor(pal.TextMuted)
				})
			}
		})

		ui.Row(c.Key("welcome-prefs")).FillWidth().Padding(10, 16).Gap(16).Wrap().AlignItems(ui.Center).Justify(ui.Center).
			Radius(12).Background(pal.CardBg).Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).
			Transition(hostStaggerCardTransition(3)).
			Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.S("外观", "Theme")).FontSize(12.5).FontWeight(500).SingleLine().TextColor(pal.TextSecondary)
					seg := ui.Segmented(c, &v.themeIdx, i18n.S("跟随系统", "System"), i18n.S("浅色", "Light"), i18n.S("深色", "Dark")).
						Label(i18n.S("外观", "Theme"))
					seg.Border(0, ui.Transparent)
					if seg.Changed() {
						hc := v.app.HostConfig()
						hc.Appearance.Theme = themeKeyFromIndex(v.themeIdx)
						if err := v.app.SaveHostConfig(hc); err != nil {
							v.mu.Lock()
							v.status = i18n.S("保存主题失败: ", "Failed to save theme: ") + err.Error()
							v.mu.Unlock()
						}
					}
				})
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.S("语言", "Language")).FontSize(12.5).FontWeight(500).SingleLine().TextColor(pal.TextSecondary)
					seg := ui.Segmented(c, &v.langIdx, i18n.S("跟随系统", "Auto"), "简体中文", "English").
						Label(i18n.S("语言", "Language"))
					seg.Border(0, ui.Transparent)
					if seg.Changed() {
						hc := v.app.HostConfig()
						hc.Appearance.Language = langPrefFromIndex(v.langIdx)
						if err := v.app.SaveHostConfig(hc); err != nil {
							v.mu.Lock()
							v.status = i18n.S("保存语言失败: ", "Failed to save language: ") + err.Error()
							v.mu.Unlock()
						} else {
							v.refreshForLanguageChange()
						}
					}
				})
			})
	})
}

func (v *onboardingView) buildFeatureCards() ([]featureCardSpec, string) {
	mods := v.app.CompiledModules()
	hk := v.app.HostConfig().Hotkeys
	var cards []featureCardSpec

	if mods.Capture {
		key := strings.TrimSpace(hk.CaptureRegion)
		if key == "" {
			key = "F1"
		}
		cards = append(cards, featureCardSpec{
			id:     "capture",
			icon:   pureui.IconCrop,
			accent: ui.Hex("#3B82F6"),
			title:  i18n.S("截图贴图 & OCR", "Capture, Pin & OCR"),
			desc:   i18n.S("区域/滚动长截图、矢量标注、贴图与离线文字识别", "Region/scroll shots, annotations, floating pins & offline OCR"),
			hotkey: key,
		})
	}
	if mods.History {
		key := strings.TrimSpace(hk.ShowHistory)
		if key == "" {
			key = "Ctrl+Shift+V"
		}
		cards = append(cards, featureCardSpec{
			id:     "clipboard",
			icon:   pureui.IconClipboard,
			accent: ui.Hex("#8B5CF6"),
			title:  i18n.S("剪贴板历史", "Clipboard History"),
			desc:   i18n.S("文字、图片与文件历史秒搜，收藏置顶不丢失", "Instant history search for text, images & files with pinning"),
			hotkey: key,
		})
	}
	if mods.Find {
		key := strings.TrimSpace(hk.OpenFind)
		if key == "" {
			key = "Alt+F"
		}
		cards = append(cards, featureCardSpec{
			id:     "find",
			icon:   pureui.IconSearch,
			accent: ui.Hex("#06B6D4"),
			title:  i18n.S("全盘文件秒搜", "Instant File Search"),
			desc:   i18n.S("基于 NTFS USN 的毫秒级全盘检索与拼音匹配", "Millisecond full-disk NTFS search with Pinyin matching"),
			hotkey: key,
		})
	}
	if mods.Record {
		cards = append(cards, featureCardSpec{
			id:     "record",
			icon:   pureui.IconVideoRec,
			accent: ui.Hex("#F43F5E"),
			title:  i18n.S("轻量录屏", "Screen Recorder"),
			desc:   i18n.S("窗口抗遮挡录制，一键导出微信 MP4 / 动图 GIF", "Occlusion-free window recording & instant MP4 / GIF export"),
			hotkey: strings.TrimSpace(hk.RecordRegion),
			tag:    i18n.S("MP4 / GIF", "MP4 / GIF"),
		})
	}
	if mods.Viewer {
		cards = append(cards, featureCardSpec{
			id:     "viewer",
			icon:   pureui.IconImage,
			accent: ui.Hex("#10B981"),
			title:  i18n.S("极速看图", "Fast Image Viewer"),
			desc:   i18n.S("支持 40+ 图片与 RAW 格式，资源管理器空格预览", "40+ image & RAW formats with Explorer Spacebar peek"),
			hotkey: strings.TrimSpace(hk.OpenViewer),
			tag:    i18n.S("空格预览", "Space Peek"),
		})
	}
	if mods.Video {
		cards = append(cards, featureCardSpec{
			id:     "video",
			icon:   pureui.IconFilm,
			accent: ui.Hex("#F59E0B"),
			title:  i18n.S("影音播放", "Video Player"),
			desc:   i18n.S("原生硬解、倍速字幕与逐帧无损截图", "Hardware-decoded playback, subtitles & frame snapshots"),
			hotkey: strings.TrimSpace(hk.OpenVideo),
			tag:    i18n.S("硬解播放", "HW Decode"),
		})
	}
	if mods.Zip {
		cards = append(cards, featureCardSpec{
			id:     "zip",
			icon:   pureui.IconPackage,
			accent: ui.Hex("#6366F1"),
			title:  i18n.S("现代压缩", "Archive Manager"),
			desc:   i18n.S("13 种格式极速压缩解压，原生右键菜单直达", "13 archive formats with native Explorer context menus"),
			hotkey: strings.TrimSpace(hk.OpenZip),
			tag:    i18n.S("右键直达", "Context Menu"),
		})
	}
	if mods.Monitor {
		cards = append(cards, featureCardSpec{
			id:     "monitor",
			icon:   pureui.IconActivity,
			accent: ui.Hex("#14B8A6"),
			title:  i18n.S("硬件监控 & HUD", "Hardware Monitor"),
			desc:   i18n.S("桌面轻量浮窗与游戏内实时帧率温度监控", "Desktop hardware widget & in-game FPS / temp overlay"),
			hotkey: strings.TrimSpace(hk.OpenMonitor),
			tag:    i18n.S("实时帧率", "Live FPS"),
		})
	}
	if mods.Tune {
		cards = append(cards, featureCardSpec{
			id:     "tune",
			icon:   pureui.IconSliders,
			accent: ui.Hex("#6366F1"),
			title:  i18n.S("系统与 Edge 优化", "System & Edge Optimizer"),
			desc:   i18n.S("一键清理 Edge 冗余功能、按需提权与快照精确还原", "1-click Edge cleanup, on-demand UAC & snapshot rollback"),
			hotkey: strings.TrimSpace(hk.OpenTune),
			tag:    i18n.S("一键优化", "1-Click Tune"),
		})
	}

	launcherKey := strings.TrimSpace(hk.Launcher)
	if launcherKey == "" {
		launcherKey = "Alt+Space"
	}
	return cards, launcherKey
}

func (v *onboardingView) renderFeaturesShowcase(c *ui.Context, pal pureui.Palette) {
	cards, launcherKey := v.buildFeatureCards()
	for i := 0; i < len(cards); i += 2 {
		left := cards[i]
		var right *featureCardSpec
		if i+1 < len(cards) {
			right = &cards[i+1]
		}
		ui.Row(c.Key(fmt.Sprintf("feat-row-%d", i))).FillWidth().Gap(10).Children(func() {
			v.renderFeatureCard(c, pal, left, i/2)
			if right != nil {
				v.renderFeatureCard(c, pal, *right, i/2)
			} else {
				ui.Box(c).Grow(1).MinWidth(0)
			}
		})
	}

	ui.Row(c.Key("launcher-banner")).FillWidth().Padding(11, 16).Gap(10).AlignItems(ui.Center).
		Radius(12).Background(pal.AccentSoft).Border(1, pal.AccentBorder).
		InsetShadow(0, 1, 0, 0, pal.Specular).Transition(hostStaggerCardTransition((len(cards) + 1) / 2)).Children(func() {
		ui.Box(c).Size(28, 28).Radius(8).Gradient(pal.Accent, pal.AccentEnd, 135).
			InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.25)).Center().Shrink(0).Children(func() {
			ui.Icon(c, pureui.IconCompass).Size(14, 14).TextColor(pal.AccentText)
		})
		ui.Text(c, i18n.S("随时呼出全局命令面板，快速检索所有功能、打开设置或处理选中文件",
			"Open the Command Launcher anywhere to run tools, open settings, or act on selected files")).
			FontSize(12).FontWeight(500).LineHeight(1.35).TextColor(pal.Text).Grow(1).MinWidth(0)
		pureui.Keycap(c, launcherKey, pal)
	})
}

func (v *onboardingView) renderFeatureCard(c *ui.Context, pal pureui.Palette, fc featureCardSpec, rowIdx int) {
	card := ui.Row(c.Key("feat-"+fc.id)).Grow(1).MinWidth(0).Padding(12, 14).Gap(11).AlignItems(ui.Start).
		Radius(12).Background(pal.CardBg).Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).
		Transition(hostStaggerCardTransition(rowIdx))
	if !pal.Dark && !pal.Vibrant {
		card.Shadow(0, 1, 3, 0, ui.RGBA(24, 24, 27, 0.04))
	}
	card.Children(func() {
		ui.Box(c).Size(36, 36).Radius(10).Background(fc.accent.Alpha(0.16)).Center().Shrink(0).Children(func() {
			ui.Icon(c, fc.icon).Size(17, 17).TextColor(fc.accent)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fc.title).FontSize(13).FontWeight(600).SingleLine().TextColor(pal.Text).Grow(1).MinWidth(0)
				if fc.hotkey != "" {
					pureui.Keycap(c, fc.hotkey, pal)
				} else if fc.tag != "" {
					pureui.PillBadge(c, fc.tag, fc.accent, fc.accent.Alpha(0.14))
				}
			})
			ui.Text(c, fc.desc).FontSize(11.5).LineHeight(1.4).TextColor(pal.TextMuted)
		})
	})
}

func (v *onboardingView) renderPathsStep(
	c *ui.Context,
	pal pureui.Palette,
	items []purekit.SetupGuideItem,
	actionErrs map[string]string,
) {
	var filtered []purekit.SetupGuideItem
	for _, it := range items {
		if it.Category == purekit.SetupCategoryPaths {
			filtered = append(filtered, it)
		}
	}
	if len(filtered) == 0 {
		pureui.EmptyState(c, pureui.IconFolder,
			i18n.S("暂无可配置项", "Nothing to Configure"),
			i18n.S("对应模块已关闭或未编译，可在「设置 → 高级」重新启用。", "Matching modules are disabled or excluded. Re-enable them in Settings -> Advanced."),
			pal,
			func() {
				ui.Button(c, i18n.S("打开模块设置", "Module Settings")).OnClick(func() {
					v.app.ShowSettings("advanced")
				}).Border(0, ui.Transparent)
			},
		)
		return
	}

	ui.Column(c).FillWidth().Padding(14, 18).Gap(8).Radius(14).
		Background(pal.CardBg).Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).
		Children(func() {
			for idx, item := range filtered {
				item := item
				if idx > 0 {
					ui.Divider(c)
				}
				v.renderPathItemRow(c, pal, item, actionErrs[item.ID])
			}
		})

	ui.Row(c).FillWidth().Padding(4, 6).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, pureui.IconFolder).Size(13, 13).TextColor(pal.TextMuted).Shrink(0)
		ui.Text(c, i18n.S("应用数据目录：", "App data folder: ")+v.app.Paths().Home).
			FontSize(11.5).SingleLine().TextColor(pal.TextMuted).Grow(1).MinWidth(0)
		pureui.IconButton(c.Key("open-app-data-dir"), pureui.IconFolder,
			i18n.S("打开目录", "Open Folder"), i18n.S("打开应用数据目录", "Open app data folder"),
			false, false, pal).Size(26, 26).Shrink(0).OnClick(func() {
			if !v.app.headless {
				_ = os.MkdirAll(v.app.Paths().Home, 0o755)
				_ = mygo.Shell.OpenPath(v.app.Paths().Home)
			}
		})
	})
}

func (v *onboardingView) renderCategoryList(
	c *ui.Context,
	pal pureui.Palette,
	cat purekit.SetupItemCategory,
	emptyIcon *ui.SVG,
	items []purekit.SetupGuideItem,
	actionErrs map[string]string,
) {
	var filtered []purekit.SetupGuideItem
	for _, it := range items {
		if it.Category == cat {
			filtered = append(filtered, it)
		}
	}
	if len(filtered) == 0 {
		pureui.EmptyState(c, emptyIcon,
			i18n.S("暂无可配置项", "Nothing to Configure"),
			i18n.S("对应模块已关闭或未编译，可在「设置 → 高级」重新启用。", "Matching modules are disabled or excluded. Re-enable them in Settings -> Advanced."),
			pal,
			func() {
				ui.Button(c, i18n.S("打开模块设置", "Module Settings")).OnClick(func() {
					v.app.ShowSettings("advanced")
				}).Border(0, ui.Transparent)
			},
		)
		return
	}
	for idx, item := range filtered {
		item := item
		v.renderGuideItem(c, pal, item, actionErrs[item.ID], idx)
	}
}

func (v *onboardingView) renderIntegrationStep(
	c *ui.Context,
	pal pureui.Palette,
	items []purekit.SetupGuideItem,
	actionErrs map[string]string,
) {
	var sysItems, shellItems []purekit.SetupGuideItem
	for _, it := range items {
		switch it.Category {
		case purekit.SetupCategorySystem:
			sysItems = append(sysItems, it)
		case purekit.SetupCategoryShell:
			shellItems = append(shellItems, it)
		}
	}
	if len(sysItems) == 0 && len(shellItems) == 0 {
		pureui.EmptyState(c, pureui.IconShield,
			i18n.S("暂无可配置项", "Nothing to Configure"),
			i18n.S("对应模块已关闭或未编译，可在「设置 → 高级」重新启用。", "Matching modules are disabled or excluded. Re-enable them in Settings -> Advanced."),
			pal,
			func() {
				ui.Button(c, i18n.S("打开模块设置", "Module Settings")).OnClick(func() {
					v.app.ShowSettings("advanced")
				}).Border(0, ui.Transparent)
			},
		)
		return
	}

	renderGroup := func(key, title string, cat purekit.SetupItemCategory, groupItems []purekit.SetupGuideItem) {
		if len(groupItems) == 0 {
			return
		}
		ready, total := countItemReadiness(items, cat)
		ui.Column(c.Key("grp-"+key)).FillWidth().Gap(8).Children(func() {
			ui.Row(c).FillWidth().Padding(2, 2).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(12.5).FontWeight(600).SingleLine().TextColor(pal.TextSecondary).Grow(1).MinWidth(0)
				pureui.PillBadge(c, i18n.F("已就绪 %d / %d", "%d / %d ready", ready, total), pal.TextSecondary, pal.ControlBg)
			})
			for idx, item := range groupItems {
				item := item
				v.renderGuideItem(c, pal, item, actionErrs[item.ID], idx)
			}
		})
	}

	renderGroup("system", i18n.S("权限与后台服务", "Permissions & Services"), purekit.SetupCategorySystem, sysItems)
	renderGroup("shell", i18n.S("右键菜单与打开方式", "Explorer & File Types"), purekit.SetupCategoryShell, shellItems)
}

func (v *onboardingView) renderPathItemRow(c *ui.Context, pal pureui.Palette, item purekit.SetupGuideItem, actionErr string) {
	pc := item.PathConfig
	if pc == nil {
		return
	}
	v.mu.Lock()
	st := v.pathStates[item.ID]
	v.mu.Unlock()
	if st == nil {
		return
	}

	ui.Column(c.Key(item.ID)).Gap(6).Padding(2, 0).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
			icon := item.Icon
			if icon == nil {
				icon = pureui.IconFolder
			}
			ui.Icon(c, icon).Size(15, 15).TextColor(pal.Accent).Shrink(0)
			ui.Row(c).Grow(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Text(c, item.Title).FontSize(13).FontWeight(600).SingleLine().TextColor(pal.Text).Shrink(1).MinWidth(0)
				if tip := strings.TrimSpace(item.Detail); tip != "" {
					pureui.InfoTip(c.Key(item.ID+"-tip"), tip, pal)
				}
			})
			statusText := item.StatusText
			if statusText == "" {
				statusText = defaultSetupStateLabel(item.State)
			}
			fg, bg := setupStateColors(item.State, pal)
			pureui.PillBadge(c, statusText, fg, bg)
		})

		if item.Summary != "" {
			ui.Text(c, item.Summary).FontSize(11).TextColor(pal.TextMuted)
		}

		notDefault := strings.TrimSpace(st.draft) != strings.TrimSpace(pc.Default) || strings.TrimSpace(pc.Current) != strings.TrimSpace(pc.Default)
		effDir := strings.TrimSpace(st.draft)
		if effDir == "" {
			effDir = strings.TrimSpace(pc.Default)
		}

		ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
			ti := ui.TextInput(c.Key(item.ID+"-path-input"), &st.draft).
				Grow(1).MinWidth(0).
				Label(item.Title).
				Border(0, ui.Transparent).FocusRing(false)
			if ph := strings.TrimSpace(pc.Placeholder); ph != "" {
				ti.Placeholder(ph)
			}
			pureui.IconButton(c.Key(item.ID+"-browse-path"), pureui.IconFolder,
				i18n.S("选择", "Browse"), i18n.S("选择目录", "Browse folder"),
				false, false, pal).Size(28, 28).Shrink(0).OnClick(func() {
				if v.app.headless {
					return
				}
				defPath := strings.TrimSpace(st.draft)
				if defPath == "" {
					defPath = strings.TrimSpace(pc.Default)
				}
				title := pc.DialogTitle
				if title == "" {
					title = i18n.S("选择默认保存目录", "Select Default Folder")
				}
				go func() {
					paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
						Title:       title,
						Directory:   true,
						DefaultPath: defPath,
					})
					mygo.RunOnMain(func() {
						if err != nil {
							v.mu.Lock()
							v.actionErrs[item.ID] = err.Error()
							v.status = err.Error()
							v.mu.Unlock()
							v.invalidate()
							return
						}
						if len(paths) > 0 {
							v.applyPathAndReport(item, paths[0])
						}
					})
				}()
			})
			if notDefault {
				pureui.IconButton(c.Key(item.ID+"-reset-path"), pureui.IconRotateCcw,
					i18n.S("重置", "Reset"), i18n.S("恢复默认目录", "Reset to default folder"),
					false, false, pal).Size(28, 28).Shrink(0).OnClick(func() {
					v.applyPathAndReport(item, pc.Default)
				})
			}
			if !v.app.headless && effDir != "" {
				pureui.IconButton(c.Key(item.ID+"-open-path"), pureui.IconExternalLink,
					i18n.S("打开", "Open"), i18n.S("打开目录", "Open folder"),
					false, false, pal).Size(28, 28).Shrink(0).OnClick(func() {
					_ = os.MkdirAll(effDir, 0o755)
					_ = mygo.Shell.OpenPath(effDir)
				})
			}
		})

		errText := strings.TrimSpace(item.ErrorText)
		if errText == "" {
			errText = strings.TrimSpace(actionErr)
		}
		if errText != "" {
			ui.Text(c, errText).FontSize(11).LineHeight(1.35).TextColor(pal.Danger)
		}
	})
}

func (v *onboardingView) renderGuideItem(c *ui.Context, pal pureui.Palette, item purekit.SetupGuideItem, actionErr string, idx int) {
	card := ui.Column(c.Key(item.ID)).Padding(13, 16).Gap(7).Radius(12).
		Background(pal.CardBg).Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).
		Transition(hostStaggerCardTransition(idx))
	if !pal.Dark && !pal.Vibrant {
		card.Shadow(0, 1, 3, 0, ui.RGBA(15, 23, 42, 0.04))
	}
	card.Children(func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).FillWidth().Children(func() {
			icon := item.Icon
			if icon == nil {
				icon = pureui.IconSettings
			}
			iconBg := pal.ControlBg
			iconFg := pal.TextSecondary
			switch item.State {
			case purekit.SetupStateReady:
				iconBg = pal.SuccessSoft
				iconFg = pal.Success
			case purekit.SetupStateNeedsAction:
				iconBg = pal.WarningSoft
				iconFg = pal.Warning
			case purekit.SetupStateRecommended, purekit.SetupStateBusy:
				iconBg = pal.AccentSoft
				iconFg = pal.Accent
			}
			ui.Box(c).Size(34, 34).Radius(9).Background(iconBg).Center().Shrink(0).
				Transition(hostHoverTransition).Children(func() {
				ui.Icon(c, icon).Size(16, 16).TextColor(iconFg)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Text(c, item.Title).FontSize(13.5).FontWeight(600).SingleLine().TextColor(pal.Text).Shrink(1).MinWidth(0)
					if tip := strings.TrimSpace(item.Detail); tip != "" {
						pureui.InfoTip(c.Key(item.ID+"-tip"), tip, pal)
					}
				})
				if item.Summary != "" {
					ui.Text(c, item.Summary).FontSize(11.5).LineHeight(1.35).TextColor(pal.TextMuted)
				}
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				statusText := item.StatusText
				if statusText == "" {
					statusText = defaultSetupStateLabel(item.State)
				}
				fg, bg := setupStateColors(item.State, pal)
				ui.Row(c).Padding(2, 8).Radius(999).Background(bg).AlignItems(ui.Center).Shrink(0).
					Transition(hostHoverTransition).Children(func() {
					ui.Text(c, statusText).FontSize(10).FontWeight(600).SingleLine().TextColor(fg).
						ContentTransition(ui.ContentTransition{})
				})
				for _, act := range item.Actions {
					act := act
					btnCtx := c.Key(act.ID)
					onRun := func() {
						if act.Run == nil {
							return
						}
						err := act.Run()
						v.mu.Lock()
						if err != nil {
							v.actionErrs[item.ID] = err.Error()
							v.status = err.Error()
						} else {
							delete(v.actionErrs, item.ID)
							v.status = ""
						}
						v.mu.Unlock()
						v.refreshItems()
						v.invalidate()
					}
					if act.Primary {
						ui.PrimaryButton(btnCtx, act.Label).Height(28).Padding(0, 10).Disabled(act.Disabled || act.Run == nil).OnClick(onRun)
					} else {
						ui.Button(btnCtx, act.Label).Height(28).Padding(0, 10).Disabled(act.Disabled || act.Run == nil).OnClick(onRun).Border(0, ui.Transparent)
					}
				}
			})
		})

		if item.State == purekit.SetupStateBusy || item.Progress > 0 || item.ProgressText != "" {
			pct := item.Progress
			if pct < 0 {
				pct = 0
			} else if pct > 1 {
				pct = 1
			}
			ui.Column(c.Key(item.ID+"-progress")).Gap(4).FillWidth().Transition(hostCardTransition).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					label := item.ProgressText
					if label == "" {
						label = i18n.S("处理中…", "Working…")
					}
					ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(pal.TextSecondary).Grow(1).MinWidth(0)
					if item.Progress > 0 {
						ui.Text(c, fmt.Sprintf("%.0f%%", pct*100)).FontSize(11).FontWeight(600).TextColor(pal.Accent).Shrink(0)
					}
				})
				ui.Progress(c, pct).FillWidth().Height(5).Radius(2.5)
			})
		}

		errText := strings.TrimSpace(item.ErrorText)
		if errText == "" {
			errText = strings.TrimSpace(actionErr)
		}
		if errText != "" {
			ui.Box(c.Key(item.ID+"-err")).Transition(hostCardTransition).Children(func() {
				ui.Text(c, errText).FontSize(11).LineHeight(1.35).TextColor(pal.Danger)
			})
		}
	})
}

func (v *onboardingView) footerBar(c *ui.Context, pal pureui.Palette, stepIdx, stepCount int, items []purekit.SetupGuideItem, status string) {
	footerBg := pal.SidebarBg
	if pal.Vibrant {
		footerBg = ui.Transparent
	}
	ui.Box(c).Height(1).FillWidth().Background(pal.Border)
	ui.Row(c).Padding(12, 24).Gap(8).AlignItems(ui.Center).Background(footerBg).Children(func() {
		readyCount, totalCount := countItemReadiness(items, "")
		ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			if status != "" {
				ui.Text(c, status).FontSize(11.5).SingleLine().TextColor(pal.TextSecondary).ContentTransition(ui.ContentTransition{})
			} else {
				ui.Text(c, i18n.F("已就绪 %d / %d", "%d / %d ready", readyCount, totalCount)).
					FontSize(11.5).SingleLine().TextColor(pal.TextMuted).
					Tooltip(i18n.S("可随时在托盘重新打开", "Reopen anytime from tray")).
					ContentTransition(ui.ContentTransition{})
			}
		})

		if stepIdx >= 2 {
			pureui.IconButton(c.Key("footer-refresh"), pureui.IconRefreshCw,
				i18n.S("刷新", "Refresh"), i18n.S("刷新状态", "Refresh status"),
				false, false, pal).Size(28, 28).Shrink(0).OnClick(func() {
				v.refreshItems()
				v.mu.Lock()
				v.status = i18n.S("已刷新", "Refreshed")
				v.mu.Unlock()
				v.invalidate()
			})
		}

		if stepIdx == 0 {
			ui.Button(c.Key("footer-skip"), i18n.S("跳过引导", "Skip")).Shrink(0).OnClick(func() {
				v.completeAndClose()
			}).Border(0, ui.Transparent)
			ui.PrimaryButton(c.Key("footer-start"), i18n.S("开始体验", "Get Started")).Shrink(0).OnClick(func() {
				v.setStep(1)
			})
		} else if stepIdx < stepCount-1 {
			ui.Button(c.Key("footer-back"), i18n.S("上一步", "Back")).Shrink(0).OnClick(func() {
				v.setStep(stepIdx - 1)
			}).Border(0, ui.Transparent)
			ui.PrimaryButton(c.Key("footer-next"), i18n.S("下一步", "Next")).Shrink(0).OnClick(func() {
				v.setStep(stepIdx + 1)
			})
		} else {
			ui.Button(c.Key("footer-back"), i18n.S("上一步", "Back")).Shrink(0).OnClick(func() {
				v.setStep(stepIdx - 1)
			}).Border(0, ui.Transparent)
			ui.PrimaryButton(c.Key("footer-finish"), i18n.S("开始使用 PureUtils", "Start Using PureUtils")).Shrink(0).OnClick(func() {
				v.completeAndClose()
			})
		}
	})
}

func countItemReadiness(items []purekit.SetupGuideItem, cat purekit.SetupItemCategory) (ready, total int) {
	for _, it := range items {
		if cat != "" && it.Category != cat {
			continue
		}
		total++
		if it.State == purekit.SetupStateReady {
			ready++
		}
	}
	return ready, total
}

func setupStateColors(state purekit.SetupItemState, pal pureui.Palette) (fg, bg ui.Color) {
	switch state {
	case purekit.SetupStateReady:
		return pal.Success, pal.SuccessSoft
	case purekit.SetupStateNeedsAction:
		return pal.Warning, pal.WarningSoft
	case purekit.SetupStateRecommended, purekit.SetupStateBusy:
		return pal.Accent, pal.AccentSoft
	default:
		return pal.TextSecondary, pal.ControlBg
	}
}

func defaultSetupStateLabel(state purekit.SetupItemState) string {
	switch state {
	case purekit.SetupStateReady:
		return i18n.S("已就绪", "Ready")
	case purekit.SetupStateRecommended:
		return i18n.S("推荐配置", "Recommended")
	case purekit.SetupStateNeedsAction:
		return i18n.S("需要操作", "Needs Action")
	case purekit.SetupStateBusy:
		return i18n.S("进行中", "In Progress")
	default:
		return i18n.S("可选", "Optional")
	}
}
