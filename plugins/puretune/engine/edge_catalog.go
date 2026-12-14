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
		Title:      func() string { return i18n.S("AI 附加组件", "AI Add-ons") },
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
			return i18n.S("保留同步、扩展、密码与常用快捷键，清理侧边栏、购物提示、资讯流、AI 写作弹窗与推荐广告。", "Keeps sync, extensions, and passwords while disabling sidebar clutter, shopping promos, news feeds, inline AI prompts, and ad personalization.")
		},
	})
	c.RegisterPreset(PresetSpec{
		ID:         PresetDeep,
		CategoryID: CategoryEdge,
		Title:      func() string { return i18n.S("深度精简", "Deep Clean") },
		Summary: func() string {
			return i18n.S("启用全部 25 项清理策略，进一步关闭启动增强、关窗后台驻留、本地 AI 模型下载、Drop、工作区与遥测诊断。", "Enables all 25 cleanup policies including Startup Boost, Background Mode, local GenAI model downloads, Drop, Workspaces, and diagnostic telemetry.")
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

	recDeep := []PresetID{PresetRecommended, PresetDeep}
	deepOnly := []PresetID{PresetDeep}

	// Group: ui (8 tweaks)
	c.RegisterTweak(TweakSpec{
		ID: "edge.sidebar", CategoryID: CategoryEdge, GroupID: "ui",
		Title:         func() string { return i18n.S("关闭右侧边栏与 Copilot 入口", "Disable Hubs Sidebar & Copilot") },
		Description:   func() string { return i18n.S("隐藏浏览器右侧边栏工具栏（HubsSidebarEnabled = 0），释放网页可视宽度。", "Hides the Edge right sidebar (HubsSidebarEnabled = 0) to reclaim page space.") },
		PolicyKey:     "HubsSidebarEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("HubsSidebarEnabled", 0),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.open_in_sidebar", CategoryID: CategoryEdge, GroupID: "ui",
		Title:         func() string { return i18n.S("关闭“在侧边栏中打开”", "Disable Open in Sidebar") },
		Description:   func() string { return i18n.S("禁止网页与右键菜单在侧边栏中分屏打开链接（EdgeOpenInSidebarEnabled = 0）。", "Prevents opening links inside the sidebar pane (EdgeOpenInSidebarEnabled = 0).") },
		PolicyKey:     "EdgeOpenInSidebarEnabled",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("EdgeOpenInSidebarEnabled", 0),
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
		Title:         func() string { return i18n.S("关闭 PDF 阅读器 Acrobat 订阅推广", "Hide Acrobat PDF Upsell") },
		Description:   func() string { return i18n.S("隐藏内置 PDF 阅读器工具栏上的 Adobe Acrobat 付费推广按钮（ShowAcrobatSubscriptionButton = 0）。", "Hides the Adobe Acrobat subscription promotion inside the PDF viewer (ShowAcrobatSubscriptionButton = 0).") },
		PolicyKey:     "ShowAcrobatSubscriptionButton",
		Presets:       recDeep,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("ShowAcrobatSubscriptionButton", 0),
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

	// Group: ntp (7 tweaks)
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
		Presets:       deepOnly,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("NewTabPageHideDefaultTopSites", 1),
	})
	c.RegisterTweak(TweakSpec{
		ID: "edge.ntp_quick_links", CategoryID: CategoryEdge, GroupID: "ntp",
		Title:         func() string { return i18n.S("彻底隐藏新标签页快捷链接栏", "Hide All New Tab Quick Links") },
		Description:   func() string { return i18n.S("关闭新标签页整行常用网站快捷方式以获得极简空白首页（NewTabPageQuickLinksEnabled = 0）。", "Removes the entire quick-links row from the New Tab page for a clean blank canvas (NewTabPageQuickLinksEnabled = 0).") },
		PolicyKey:     "NewTabPageQuickLinksEnabled",
		Presets:       deepOnly,
		RequiresAdmin: true,
		RestartHint:   edgeRestart,
		Ops:           edgeDWORD("NewTabPageQuickLinksEnabled", 0),
	})

	// Group: ai (4 tweaks)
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

	// Group: perf (2 tweaks)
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
