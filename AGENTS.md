# PureUtils Project Rules & Engineering Standards

## 1. Mandatory UI & Windows 11 Mica Requirement

All UI windows, dialogs, floating toolbars, settings views, and panels across PureUtils (`internal/host` and `plugins/*`) **MUST implement Windows 11 Mica material (`mygo.VibrancyMica`)** with full Obsidian (Dark) and Porcelain (Light) theme adaptability:

- **Standard App Windows / Dialogs**:
  - Set `Vibrancy: mygo.VibrancyMica`, `TitleBarStyle: mygo.TitleBarHidden`, and render `pureui.WindowTitleBar(...)` so native window controls integrate over Mica.
- **Frameless Floating Windows / Toolbars / Panels** (`Frameless: true` or `Panel: true`):
  - Set `Transparent: true`, `Vibrancy: mygo.VibrancyMica`, `CornerRadius: 8`, and `BackgroundColor: "#00000000"`.
  - When opening an interactive floating bar/panel, show and focus cleanly (`win.Show()` + `win.Focus()`) so active Windows 11 Mica compositing engages immediately.
- **View Styling & Theme Tokens**:
  - Always obtain colors via `pal := pureui.ApplyTheme(c)`.
  - When `pal.Vibrant` is `true`, set the root shell container background to `ui.Transparent` (`Radius(8)`, `Border(1, pal.BorderStrong)`, `InsetShadow(0, 1, 0, 0, pal.Specular)`, `Clip()`) — **never** paint an opaque background over the translucent Mica surface.
  - When `pal.Vibrant` is `false` (Windows 10 / reduced transparency fallback), fall back cleanly using `pal.BgElevated` / `pal.Bg`.
  - Use adaptive `pal.*` tokens (`pal.Text`, `pal.TextSecondary`, `pal.TextMuted`, `pal.ControlBg`, `pal.CardBg`, `pal.CardHover`, `pal.BgInset`, `pal.Border`, `pal.BorderStrong`, `pal.Accent`, `pal.AccentSoft`, etc.) everywhere inside standard UI components so Dark Mica and Light Mica both maintain crisp contrast.
- **Scoped Exceptions**:
  - Full-screen frozen screen-capture / picker overlays (`PureShot` overlay, `PureRecord` region/window picker) and pure raw media/pin canvases may keep opaque media/dim canvases, while all independent tool windows, floating bars, dialogs, and panels must use Mica.
- **UI & Layout Testing**:
  - Every UI layout test must cover both `tt.SetVibrancy(true)` (Dark & Light Mica) and `tt.SetVibrancy(false)`, calling `tt.Advance(500 * time.Millisecond)` after theme/state transitions when rendering or asserting visual screenshots.
- **Icon-First & Low Cognitive Load (All UI Surfaces)**:
  - Control representation priority: **Pure Icon > Icon + Tooltip > Icon + Text > Text**. Prefer icon buttons (with accessible `.Label(...)` and concise `.Tooltip(...)` including shortcuts) for standard/toolbar/action controls; reserve text labels for genuinely ambiguous actions or primary commit CTAs.
  - Across **every** UI surface (not just primary views — also settings tabs, dialogs, cards, and popovers), keep visible text concise and focused on what matters most. Detailed descriptions must always live in a secondary layer (such as `Tooltip` / `SettingRowTip` / `SettingBlockTip` / `InfoTip` / expandable details) and appear only when the concise UI alone cannot make the meaning clear.

## 2. Architecture, Build & Safety Constraints

- **Pure Go (`CGO_ENABLED=0`)**: No cgo, no WebView, no Node.js. Native DLLs (`purerecord_engine.dll`, `pureimage_codecs.dll`, `libmpv-2.dll`) load strictly via `syscall.LazyDLL` / `LoadLibrary`.
- **Strict Import Boundaries** (enforced by `internal/host/arch_test.go`):
  - `pkg/purekit/...` must never import `internal/*` or `plugins/*`.
  - `plugins/<name>/...` must never import `internal/*` or sibling `plugins/<other>/...`. Inter-plugin features communicate only via typed contracts on `purekit.Bus`.
  - `internal/host/*.go` must never import `plugins/*`, except conditional `builtin_*.go` build bridges (`!no<plugin>` / `no<plugin>`).
- **Bilingual i18n Audit**: Every user-visible UI string must use `i18n.S` / `i18n.F` (zero Han characters permitted in EN layout tests).
- **Inno Setup & Installer**: Keep `installer/pureutils.iss` compatible with both Inno Setup `6.7.1` (CI) and `7.1.1` (local), preserving `#if VER >= 0x07000000` guards and `zip` extension/context-menu entries checked by `plugins/purezip/zipshell`.
- **PowerShell 5.1 & File Encoding**: Chain commands with `; if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }` (never `&&`); preserve UTF-8 BOM on `.ps1` files containing Chinese text (`build.ps1`) and LF line endings on `.sh` build scripts.
- **Live Environment Protection**: Never run real installers or smoke tests against `%LOCALAPPDATA%\Programs\PureUtils` or disrupt a running `PureUtils.exe` instance.

## 3. Release Notes Style

Keep `release-notes/v*.md` concise and user-focused (for both GitHub Releases and the in-app update summary card):

- One short line per item (`- **Short title**: One crisp sentence on user-visible change.`), grouped cleanly under `<!-- zh:start -->` / `<!-- zh:end -->` and `<!-- en:start -->` / `<!-- en:end -->`.
- Highlight core new features, improvements, and bug fixes only; omit internal package paths, struct/helper names, buffer sizes, and repetitive implementation details.
- Target roughly 3–6 bullets total, max ~30–40 Chinese characters (or ~15 English words) of description per bullet.
