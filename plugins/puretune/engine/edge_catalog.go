package engine

import (
	"strings"

	"pureutils/pkg/purekit/i18n"
)

const (
	// EdgePolicyKeyPath is Microsoft Edge's official Windows Group Policy registry path.
	EdgePolicyKeyPath = `SOFTWARE\Policies\Microsoft\Edge`

	// CategoryEdge identifies the Microsoft Edge cleanup and optimization category.
	CategoryEdge = "edge"
)

var allowedKeyPrefixes = []string{
	EdgePolicyKeyPath,
}

// IsAllowedKeyPath enforces a strict allowlist on registry paths writable by PureTune
// and its elevated helper CLI (--tune-apply).
func IsAllowedKeyPath(keyPath string) bool {
	if strings.ContainsAny(keyPath, "\x00\r\n") {
		return false
	}
	clean := normalizeKeyPath(keyPath)
	if clean == "" {
		return false
	}
	for _, seg := range strings.Split(clean, `\`) {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	lower := strings.ToLower(clean)
	for _, prefix := range allowedKeyPrefixes {
		lp := strings.ToLower(prefix)
		if lower == lp || strings.HasPrefix(lower, lp+`\`) {
			return true
		}
	}
	return false
}

// DefaultRegistry builds the built-in declarative optimization catalog.
func DefaultRegistry() *Catalog {
	c := NewCatalog()

	c.RegisterCategory(CategorySpec{
		ID: CategoryEdge,
		Title: func() string {
			return i18n.S("Microsoft Edge", "Microsoft Edge")
		},
		Subtitle: func() string {
			return i18n.S("通过微软官方组策略关闭 Edge 侧边栏、推广资讯、AI 附加组件、后台常驻与遥测上报", "Disable Edge sidebar, promotional feeds, AI add-ons, background stay-resident, and telemetry via official Microsoft Group Policy")
		},
		Notice: func() string {
			return i18n.S("写入官方组策略后，Edge 菜单会提示“由你的组织管理”，属于正常现象；一键全部还原后该提示会自动消失。", "Writing official Group Policies causes Edge to display \"Managed by your organization\". This is normal and disappears automatically after Restore All.")
		},
	})

	// Groups
	c.RegisterGroup(GroupSpec{
		ID:         "ui",
		CategoryID: CategoryEdge,
		Title:      func() string { return i18n.S("界面与侧边栏", "UI & Sidebar") },
	})
	c.RegisterGroup(GroupSpec{
		ID:         "ntp",
		CategoryID: CategoryEdge,
		Title:      func() string { return i18n.S("新标签页与推广", "New Tab & Promotions") },
	})
	c.RegisterGroup(GroupSpec{
		ID:         "ai",
		CategoryID: CategoryEdge,
		Title:      func() string { return i18n.S("AI 与 Copilot", "AI & Copilot") },
	})
	c.RegisterGroup(GroupSpec{
		ID:         "perf",
		CategoryID: CategoryEdge,
		Title:      func() string { return i18n.S("后台与内存性能", "Background & Performance") },
	})
	c.RegisterGroup(GroupSpec{
		ID:         "privacy",
		CategoryID: CategoryEdge,
		Title:      func() string { return i18n.S("遥测与隐私", "Telemetry & Privacy") },
	})

	// Presets
	c.RegisterPreset(PresetSpec{
		ID:         PresetRecommended,
		CategoryID: CategoryEdge,
		Title:      func() string { return i18n.S("轻度精简（推荐）", "Recommended") },
		Summary: func() string {
			return i18n.S("保留同步、扩展、密码与常用快捷键，清理侧边栏、购物提示、资讯流、新标签页网站导航广告、AI 写作弹窗与推荐广告。", "Keeps sync, extensions, and passwords while disabling sidebar clutter, shopping promos, news feeds, New Tab promo links, inline AI prompts, and ad personalization.")
		},
	})
	c.RegisterPreset(PresetSpec{
		ID:         PresetDeep,
		CategoryID: CategoryEdge,
		Title:      func() string { return i18n.S("深度精简", "Deep Clean") },
		Summary: func() string {
			return i18n.S("启用全部 36 项清理策略，进一步关闭启动增强、关窗后台驻留、本地 AI 模型下载、Drop、工作区、必应每日壁纸与遥测诊断。", "Enables all 36 cleanup policies including Startup Boost, Background Mode, local GenAI model downloads, Drop, Workspaces, New Tab wallpapers, and diagnostic telemetry.")
		},
	})

	edgeRestart := func() string {
		return i18n.S("重启 Microsoft Edge 后生效", "Takes effect after restarting Microsoft Edge")
	}
	edgeDWORD := func(valueName string, val uint32) []RegOp {
		return []RegOp{{
			Hive:      HiveHKLM,
			KeyPath:   EdgePolicyKeyPath,
			ValueName: valueName,
			Action:    RegSet,
			Type:      RegDWORD,
			DWORD:     val,
		}}
	}
	edgeZero := func(valueNames ...string) []RegOp {
		ops := make([]RegOp, len(valueNames))
		for i, name := range valueNames {
			ops[i] = RegOp{
				Hive:      HiveHKLM,
				KeyPath:   EdgePolicyKeyPath,
				ValueName: name,
				Action:    RegSet,
				Type:      RegDWORD,
				DWORD:     0,
			}
		}
		return ops
	}

	recDeep := []PresetID{PresetRecommended, PresetDeep}
	deepOnly := []PresetID{PresetDeep}

	// Group: ui (10 tweaks, 15 ops)
	c.RegisterTweak(TweakSpec{
		ID: "edge.sidebar", CategoryID: CategoryEdge, GroupID: "ui",
		Title:         func() string { return i18n.S("关闭右侧边栏与 Copilot 入口", "Disable Hubs Sidebar & Copilot") },
		Description:   func() string { return i18n.S("隐藏右侧边栏、桌面独立侧边栏、自定义按钮与企业版工具栏 Copilot 聊天图标（HubsSidebarEnabled / Microsoft365CopilotChatIconEnabled / StandaloneHubsSidebarEnabled / EdgeSidebarCustomizeEnabled = 0）。Edge 141+ 未登录或个人账号若工具栏仍显示 Copilot 聊天按钮，可在该按钮上右键隐藏。", "Hides the Edge sidebar, standalone sidebar, customize control, and M365 Copilot Chat toolbar icon (HubsSidebarEnabled / Microsoft365CopilotChatIconEnabled / StandaloneHubsSidebarEnabled / EdgeSidebarCustomizeEnabled = 0). On Edge 141+ personal or signed-out profiles, right-click the toolbar Copilot button to hide it if still visible.") },
		PolicyKey:     "HubsSidebarEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeZero("HubsSidebarEnabled", "Microsoft365CopilotChatIconEnabled", "StandaloneHubsSidebarEnabled", "EdgeSidebarCustomizeEnabled"),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.open_in_sidebar", CategoryID: CategoryEdge, GroupID: "ui",
		Title:         func() string { return i18n.S("关闭“在侧边栏中打开”与侧边栏搜索", "Disable Open & Search in Sidebar") },
		Description:   func() string { return i18n.S("禁止网页、右键菜单在侧边栏打开链接或从侧边栏发起搜索（EdgeOpenInSidebarEnabled / SearchInSidebarEnabled = 0）。", "Blocks opening links or searching inside the Edge sidebar pane (EdgeOpenInSidebarEnabled / SearchInSidebarEnabled = 0).") },
		PolicyKey:     "EdgeOpenInSidebarEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeZero("EdgeOpenInSidebarEnabled", "SearchInSidebarEnabled"),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.shopping", CategoryID: CategoryEdge, GroupID: "ui",
		Title:         func() string { return i18n.S("关闭购物比价与优惠券助手", "Disable Shopping Assistant") },
		Description:   func() string { return i18n.S("禁止访问电商网页时弹出价格比较、返现与优惠券条幅（EdgeShoppingAssistantEnabled = 0）。", "Stops automatic coupon and price-comparison banners on retail sites (EdgeShoppingAssistantEnabled = 0).") },
		PolicyKey:     "EdgeShoppingAssistantEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("EdgeShoppingAssistantEnabled", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.rewards", CategoryID: CategoryEdge, GroupID: "ui",
		Title:         func() string { return i18n.S("隐藏 Microsoft Rewards 积分提醒", "Hide Microsoft Rewards") },
		Description:   func() string { return i18n.S("在地址栏、设置与新标签页中隐藏 Rewards 积分入口与提示（ShowMicrosoftRewards = 0）。", "Hides Microsoft Rewards badges and notifications (ShowMicrosoftRewards = 0).") },
		PolicyKey:     "ShowMicrosoftRewards",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("ShowMicrosoftRewards", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.visual_search", CategoryID: CategoryEdge, GroupID: "ui",
		Title:         func() string { return i18n.S("关闭图片悬停可视搜索按钮", "Disable Visual Search Overlay") },
		Description:   func() string { return i18n.S("取消鼠标悬停网页图片时浮现的以图搜图按钮与右键可视搜索（VisualSearchEnabled = 0）。", "Removes image hover visual search icons and search actions (VisualSearchEnabled = 0).") },
		PolicyKey:     "VisualSearchEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("VisualSearchEnabled", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.acrobat_upsell", CategoryID: CategoryEdge, GroupID: "ui",
		Title:         func() string { return i18n.S("关闭 PDF 阅读器推广与默认打开提醒", "Hide PDF Upsells & Prompts") },
		Description:   func() string { return i18n.S("隐藏内置 PDF 阅读器工具栏的 Acrobat 付费推广与设为默认 PDF 阅读器提示（ShowAcrobatSubscriptionButton / ShowPDFDefaultRecommendationsEnabled = 0）。", "Hides the Acrobat subscription upsell and default PDF reader prompts inside Edge (ShowAcrobatSubscriptionButton / ShowPDFDefaultRecommendationsEnabled = 0).") },
		PolicyKey:     "ShowAcrobatSubscriptionButton",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeZero("ShowAcrobatSubscriptionButton", "ShowPDFDefaultRecommendationsEnabled"),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.quick_search_menu", CategoryID: CategoryEdge, GroupID: "ui",
		Title:         func() string { return i18n.S("关闭划词悬浮迷你菜单", "Disable Mini Menu on Text Select") },
		Description:   func() string { return i18n.S("选中网页或 PDF 文字时不弹出复制/搜索/Copilot 迷你悬浮条（QuickSearchShowMiniMenu = 0）。", "Hides the floating mini action menu when selecting text on web pages or PDFs (QuickSearchShowMiniMenu = 0).") },
		PolicyKey:     "QuickSearchShowMiniMenu",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeZero("QuickSearchShowMiniMenu"),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.favorites_apps", CategoryID: CategoryEdge, GroupID: "ui",
		Title:         func() string { return i18n.S("隐藏收藏夹栏应用快捷图标", "Hide Favorites Bar Apps Icon") },
		Description:   func() string { return i18n.S("移除收藏夹栏最左侧的多余“应用”快捷图标（ShowAppsShortcutInFavoritesBar = 0）。", "Removes the extra Apps shortcut icon on the left side of the Favorites bar (ShowAppsShortcutInFavoritesBar = 0).") },
		PolicyKey:     "ShowAppsShortcutInFavoritesBar",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeZero("ShowAppsShortcutInFavoritesBar"),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.drop", CategoryID: CategoryEdge, GroupID: "ui",
		Title:         func() string { return i18n.S("关闭 Drop 跨设备文件快传", "Disable Edge Drop") },
		Description:   func() string { return i18n.S("禁用 Edge 内置 Drop 笔记与跨设备文件传输功能（EdgeEDropEnabled = 0）。", "Disables the built-in Drop file and note sharing feature (EdgeEDropEnabled = 0).") },
		PolicyKey:     "EdgeEDropEnabled",
		Presets:       deepOnly,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("EdgeEDropEnabled", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.workspaces", CategoryID: CategoryEdge, GroupID: "ui",
		Title:         func() string { return i18n.S("关闭 Edge Workspaces 共享工作区", "Disable Edge Workspaces") },
		Description:   func() string { return i18n.S("隐藏标题栏左上角的 Workspaces 协同标签工作区入口（EdgeWorkspacesEnabled = 0）。", "Disables and hides shared Edge Workspaces from the title bar (EdgeWorkspacesEnabled = 0).") },
		PolicyKey:     "EdgeWorkspacesEnabled",
		Presets:       deepOnly,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("EdgeWorkspacesEnabled", 0),
	})

	// Group: ntp (11 tweaks, 12 ops)
	c.RegisterTweak(TweakSpec{
		ID: "edge.ntp_content", CategoryID: CategoryEdge, GroupID: "ntp",
		Title:         func() string { return i18n.S("关闭新标签页 MSN 资讯与信息流", "Disable New Tab MSN Feed") },
		Description:   func() string { return i18n.S("隐藏新建标签页中的新闻资讯流与 Microsoft 推广卡片（NewTabPageContentEnabled = 0）。", "Hides Microsoft News feed and sponsored cards on the New Tab page (NewTabPageContentEnabled = 0).") },
		PolicyKey:     "NewTabPageContentEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("NewTabPageContentEnabled", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.ntp_app_launcher", CategoryID: CategoryEdge, GroupID: "ntp",
		Title:         func() string { return i18n.S("隐藏新标签页左上角应用启动器", "Hide New Tab App Launcher") },
		Description:   func() string { return i18n.S("关闭新标签页左上角 Microsoft 365 九宫格应用启动器图标（NewTabPageAppLauncherEnabled = 0）。", "Hides the Microsoft 365 nine-dot app launcher icon in the top-left corner of the New Tab page (NewTabPageAppLauncherEnabled = 0).") },
		PolicyKey:     "NewTabPageAppLauncherEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeZero("NewTabPageAppLauncherEnabled"),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.ntp_bing_chat", CategoryID: CategoryEdge, GroupID: "ntp",
		Title:         func() string { return i18n.S("关闭新标签页 Copilot 与 Bing 聊天", "Disable New Tab Copilot & Bing Chat") },
		Description:   func() string { return i18n.S("移除新标签页搜索框与页面上的 Copilot / Bing 聊天入口及新标签页模式（NewTabPageBingChatEnabled / CopilotNewTabPageEnabled = 0）。", "Removes Copilot and Bing Chat entry points and workspace modes on the New Tab page (NewTabPageBingChatEnabled / CopilotNewTabPageEnabled = 0).") },
		PolicyKey:     "NewTabPageBingChatEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeZero("NewTabPageBingChatEnabled", "CopilotNewTabPageEnabled"),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.addressbar_trending", CategoryID: CategoryEdge, GroupID: "ntp",
		Title:         func() string { return i18n.S("关闭地址栏热门搜索建议", "Disable Address Bar Trending Search") },
		Description:   func() string { return i18n.S("在新标签页聚焦地址栏时不下拉展示必应热搜词条（AddressBarTrendingSuggestEnabled = 0）。", "Stops Bing trending search suggestions from appearing in the New Tab address bar dropdown (AddressBarTrendingSuggestEnabled = 0).") },
		PolicyKey:     "AddressBarTrendingSuggestEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeZero("AddressBarTrendingSuggestEnabled"),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.recommendations", CategoryID: CategoryEdge, GroupID: "ntp",
		Title:         func() string { return i18n.S("关闭浏览器功能推荐与弹窗", "Disable Browser Recommendations") },
		Description:   func() string { return i18n.S("拦截推荐默认浏览器、建议垂直标签等内置推广横幅和气泡提示（ShowRecommendationsEnabled = 0）。", "Blocks built-in Edge feature tips, banners, and promotional popups (ShowRecommendationsEnabled = 0).") },
		PolicyKey:     "ShowRecommendationsEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("ShowRecommendationsEnabled", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.spotlight", CategoryID: CategoryEdge, GroupID: "ntp",
		Title:         func() string { return i18n.S("关闭 Microsoft 服务提示与 Spotlight", "Disable Spotlight Prompts") },
		Description:   func() string { return i18n.S("禁用来自 Microsoft 服务的背景图提示、广告文案与推荐通知（SpotlightExperiencesAndRecommendationsEnabled = 0）。", "Disables Microsoft Spotlight background text, suggestions, and notifications (SpotlightExperiencesAndRecommendationsEnabled = 0).") },
		PolicyKey:     "SpotlightExperiencesAndRecommendationsEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("SpotlightExperiencesAndRecommendationsEnabled", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.insider_promo", CategoryID: CategoryEdge, GroupID: "ntp",
		Title:         func() string { return i18n.S("关闭 Edge Insider 预览版推广", "Disable Insider Promotions") },
		Description:   func() string { return i18n.S("隐藏“关于 Microsoft Edge”等页面中的 Insider 频道推广信息（MicrosoftEdgeInsiderPromotionEnabled = 0）。", "Hides Microsoft Edge Insider channel promotions in browser pages (MicrosoftEdgeInsiderPromotionEnabled = 0).") },
		PolicyKey:     "MicrosoftEdgeInsiderPromotionEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("MicrosoftEdgeInsiderPromotionEnabled", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.first_run", CategoryID: CategoryEdge, GroupID: "ntp",
		Title:         func() string { return i18n.S("跳过首次启动欢迎引导页", "Hide First-Run Welcome Wizard") },
		Description:   func() string { return i18n.S("新建配置文件或重装后跳过繁琐的欢迎设置向导直接进入主页（HideFirstRunExperience = 1）。", "Skips the first-run onboarding splash and import wizard for new profiles (HideFirstRunExperience = 1).") },
		PolicyKey:     "HideFirstRunExperience",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("HideFirstRunExperience", 1),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.ntp_top_sites", CategoryID: CategoryEdge, GroupID: "ntp",
		Title:         func() string { return i18n.S("隐藏新标签页默认预置网站磁贴", "Hide Default Top Sites") },
		Description:   func() string { return i18n.S("移除新标签页中微软预设的导航推广站点图标（NewTabPageHideDefaultTopSites = 1）。", "Hides Microsoft default sponsored site shortcuts on the New Tab page (NewTabPageHideDefaultTopSites = 1).") },
		PolicyKey:     "NewTabPageHideDefaultTopSites",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("NewTabPageHideDefaultTopSites", 1),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.ntp_quick_links", CategoryID: CategoryEdge, GroupID: "ntp",
		Title:         func() string { return i18n.S("隐藏新标签页快捷链接与网站导航广告", "Hide New Tab Quick Links & Promo Sites") },
		Description:   func() string { return i18n.S("关闭新标签页快捷链接栏并隐藏国内版“网站导航”广告卡片（NewTabPageQuickLinksEnabled = 0）。若遇微软国内版新标签页缓存 bug 导致卡片仍偶现，点卡片右侧“...”→“关闭”即可永久隐藏。", "Hides the New Tab quick-links row and disables the sponsored recommended-sites card (NewTabPageQuickLinksEnabled = 0). If an MSN China SSR cache bug still shows the card, click its \"...\" menu and choose Off once.") },
		PolicyKey:     "NewTabPageQuickLinksEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("NewTabPageQuickLinksEnabled", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.ntp_bg", CategoryID: CategoryEdge, GroupID: "ntp",
		Title:         func() string { return i18n.S("关闭新标签页每日必应壁纸", "Disable New Tab Daily Wallpaper") },
		Description:   func() string { return i18n.S("禁止新标签页加载每日必应背景图与自定义背景渲染（NewTabPageAllowedBackgroundTypes = 3）。", "Disables daily Bing background images and custom backgrounds on the New Tab page (NewTabPageAllowedBackgroundTypes = 3).") },
		PolicyKey:     "NewTabPageAllowedBackgroundTypes",
		Presets:       deepOnly,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("NewTabPageAllowedBackgroundTypes", 3),
	})

	// Group: ai (7 tweaks, 11 ops)
	c.RegisterTweak(TweakSpec{
		ID: "edge.copilot_addressbar", CategoryID: CategoryEdge, GroupID: "ai",
		Title:         func() string { return i18n.S("关闭地址栏 Copilot 对话建议", "Disable Address Bar Copilot Suggestions") },
		Description:   func() string { return i18n.S("输入网址或关键词时禁止在地址栏下拉框插入 Copilot 提问建议（CopilotAddressBarSuggestionsEnabled = 0）。", "Blocks Copilot chat suggestions inside the Edge address bar dropdown (CopilotAddressBarSuggestionsEnabled = 0).") },
		PolicyKey:     "CopilotAddressBarSuggestionsEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeZero("CopilotAddressBarSuggestionsEnabled"),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.copilot_context", CategoryID: CategoryEdge, GroupID: "ai",
		Title:         func() string { return i18n.S("禁止 Copilot 读取网页内容与历史", "Block Copilot Page Context & History") },
		Description:   func() string { return i18n.S("禁止 Copilot 读取当前打开网页、PDF 内容及共享浏览历史（CopilotPageContext / CopilotPageContextEnabled / EdgeEntraCopilotPageContext / ShareBrowsingHistoryWithCopilotSearchAllowed = 0）。", "Prevents Copilot from reading active web/PDF content or sharing browsing history (CopilotPageContext / CopilotPageContextEnabled / EdgeEntraCopilotPageContext / ShareBrowsingHistoryWithCopilotSearchAllowed = 0).") },
		PolicyKey:     "CopilotPageContext",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeZero("CopilotPageContext", "CopilotPageContextEnabled", "EdgeEntraCopilotPageContext", "ShareBrowsingHistoryWithCopilotSearchAllowed"),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.compose_inline", CategoryID: CategoryEdge, GroupID: "ai",
		Title:         func() string { return i18n.S("关闭输入框内联 AI 写作提示", "Disable Inline AI Compose") },
		Description:   func() string { return i18n.S("禁用网页文本框聚焦时弹出的 Copilot / AI 改写浮标（ComposeInlineEnabled = 0）。", "Disables inline AI writing prompts inside web text inputs (ComposeInlineEnabled = 0).") },
		PolicyKey:     "ComposeInlineEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("ComposeInlineEnabled", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.ai_themes", CategoryID: CategoryEdge, GroupID: "ai",
		Title:         func() string { return i18n.S("关闭 AI 生成浏览器主题", "Disable AI Theme Generator") },
		Description:   func() string { return i18n.S("禁用外观设置中基于 DALL-E 的 AI 主题创建入口（AIGenThemesEnabled = 0）。", "Disables the AI-generated browser theme creator (AIGenThemesEnabled = 0).") },
		PolicyKey:     "AIGenThemesEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("AIGenThemesEnabled", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.copilot_actions", CategoryID: CategoryEdge, GroupID: "ai",
		Title:         func() string { return i18n.S("禁止 Copilot 跨标签页与自动操作", "Disable Copilot Multitab & Actions") },
		Description:   func() string { return i18n.S("禁止 Copilot 跨多个标签页收集上下文及代表用户自动执行网页操作（CopilotMultitabEnabled / CopilotCoworkToolActionsEnabled = 0）。", "Blocks Copilot cross-tab context access and automated Cowork browser tool actions (CopilotMultitabEnabled / CopilotCoworkToolActionsEnabled = 0).") },
		PolicyKey:     "CopilotMultitabEnabled",
		Presets:       deepOnly,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeZero("CopilotMultitabEnabled", "CopilotCoworkToolActionsEnabled"),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.history_ai", CategoryID: CategoryEdge, GroupID: "ai",
		Title:         func() string { return i18n.S("关闭历史记录 AI 语义搜索", "Disable AI History Search") },
		Description:   func() string { return i18n.S("禁用历史记录自然语言 AI 索引搜索，仅保留传统精确匹配（EdgeHistoryAISearchEnabled = 0）。", "Restricts history search to standard exact matching without AI indexing (EdgeHistoryAISearchEnabled = 0).") },
		PolicyKey:     "EdgeHistoryAISearchEnabled",
		Presets:       deepOnly,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("EdgeHistoryAISearchEnabled", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.local_genai_model", CategoryID: CategoryEdge, GroupID: "ai",
		Title:         func() string { return i18n.S("禁止自动下载本地生成式 AI 大模型", "Block Local GenAI Model Download") },
		Description:   func() string { return i18n.S("禁止 Edge 在后台静默下载并占用磁盘的端侧基础大模型（GenAILocalFoundationalModelSettings = 1）。", "Prevents Edge from downloading on-device foundational GenAI models in the background (GenAILocalFoundationalModelSettings = 1).") },
		PolicyKey:     "GenAILocalFoundationalModelSettings",
		Presets:       deepOnly,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("GenAILocalFoundationalModelSettings", 1),
	})

	// Group: perf (4 tweaks, 4 ops)
	c.RegisterTweak(TweakSpec{
		ID: "edge.startup_boost", CategoryID: CategoryEdge, GroupID: "perf",
		Title:         func() string { return i18n.S("关闭启动增强预加载（Startup Boost）", "Disable Startup Boost") },
		Description:   func() string { return i18n.S("禁止开机登录后在后台预驻留 Edge 进程，减少平时内存占用（StartupBoostEnabled = 0）。", "Stops Edge from pre-launching background processes at Windows sign-in (StartupBoostEnabled = 0).") },
		PolicyKey:     "StartupBoostEnabled",
		Presets:       deepOnly,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("StartupBoostEnabled", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.background_mode", CategoryID: CategoryEdge, GroupID: "perf",
		Title:         func() string { return i18n.S("关闭窗口退出后继续后台运行", "Disable Background Resident Mode") },
		Description:   func() string { return i18n.S("关闭最后一个浏览器窗口时彻底退出所有 Edge 后台进程与扩展（BackgroundModeEnabled = 0）。", "Exits all Edge processes immediately when the last window closes (BackgroundModeEnabled = 0).") },
		PolicyKey:     "BackgroundModeEnabled",
		Presets:       deepOnly,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("BackgroundModeEnabled", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.ntp_prerender", CategoryID: CategoryEdge, GroupID: "perf",
		Title:         func() string { return i18n.S("关闭新标签页后台预加载", "Disable New Tab Page Preload") },
		Description:   func() string { return i18n.S("禁止 Edge 在后台预先加载并渲染空白新标签页，降低常驻内存与后台网络占用（NewTabPagePrerenderEnabled = 0）。", "Stops Edge from preloading and pre-rendering New Tab pages in the background to reduce memory and network usage (NewTabPagePrerenderEnabled = 0).") },
		PolicyKey:     "NewTabPagePrerenderEnabled",
		Presets:       deepOnly,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeZero("NewTabPagePrerenderEnabled"),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.desktop_searchbar", CategoryID: CategoryEdge, GroupID: "perf",
		Title:         func() string { return i18n.S("禁用 Edge 桌面悬浮搜索栏", "Disable Desktop Search Bar") },
		Description:   func() string { return i18n.S("禁用并隐藏可在 Windows 桌面常驻显示的 Edge 悬浮搜索条（SearchbarAllowed = 0）。", "Disables the floating Edge desktop search bar widget (SearchbarAllowed = 0).") },
		PolicyKey:     "SearchbarAllowed",
		Presets:       deepOnly,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeZero("SearchbarAllowed"),
	})

	// Group: privacy (4 tweaks)
	c.RegisterTweak(TweakSpec{
		ID: "edge.personalization", CategoryID: CategoryEdge, GroupID: "privacy",
		Title:         func() string { return i18n.S("关闭浏览历史个性化广告与内容上报", "Disable Personalization Reporting") },
		Description:   func() string { return i18n.S("禁止上报浏览历史与收藏以用于广告、搜索和新闻个性化推荐（PersonalizationReportingEnabled = 0）。", "Stops sharing browsing data for Microsoft ad, search, and news personalization (PersonalizationReportingEnabled = 0).") },
		PolicyKey:     "PersonalizationReportingEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("PersonalizationReportingEnabled", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.diagnostic_data", CategoryID: CategoryEdge, GroupID: "privacy",
		Title:         func() string { return i18n.S("关闭浏览器使用诊断数据发送", "Disable Diagnostic Data Telemetry") },
		Description:   func() string { return i18n.S("将 Edge 必选与可选使用诊断遥测数据发送设为关闭（DiagnosticData = 0）。", "Disables required and optional browser usage diagnostic reporting (DiagnosticData = 0).") },
		PolicyKey:     "DiagnosticData",
		Presets:       deepOnly,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("DiagnosticData", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.alternate_error", CategoryID: CategoryEdge, GroupID: "privacy",
		Title:         func() string { return i18n.S("关闭错误页面在线相似网页建议", "Disable Alternate Error Pages") },
		Description:   func() string { return i18n.S("访问失效网址时不连接云端服务请求搜索或相似页面推荐（AlternateErrorPagesEnabled = 0）。", "Prevents Edge from querying Microsoft web services when a page fails to load (AlternateErrorPagesEnabled = 0).") },
		PolicyKey:     "AlternateErrorPagesEnabled",
		Presets:       deepOnly,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("AlternateErrorPagesEnabled", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.user_feedback", CategoryID: CategoryEdge, GroupID: "privacy",
		Title:         func() string { return i18n.S("禁止使用内置反馈与截图上报", "Disable Built-in User Feedback") },
		Description:   func() string { return i18n.S("关闭并隐藏 Edge 菜单中的“帮助和反馈 -> 发送反馈”功能入口（UserFeedbackAllowed = 0）。", "Disables Edge's built-in feedback reporter (UserFeedbackAllowed = 0).") },
		PolicyKey:     "UserFeedbackAllowed",
		Presets:       deepOnly,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("UserFeedbackAllowed", 0),
	})

	return c
}
