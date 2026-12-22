<div align="center">

<img src="resources/icon.png" alt="PureUtils" width="84" height="84" />

# PureUtils

**Modular Native GPU-Rendered Utility Suite for Windows**  
Capture · Record · Clipboard · Image · Video · Archive · Monitor · Search · Optimizer

[![License: AGPL v3](https://img.shields.io/badge/License-AGPL_v3-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](go.mod)
[![Platform](https://img.shields.io/badge/Platform-Windows_10%2F11_x64-0078D6?logo=windows)](installer/pureutils.iss)
[![Zero cgo](https://img.shields.io/badge/cgo%20%2F%20WebView2-Zero-22C55E)](docs/ARCHITECTURE.en.md)
[![Website](https://img.shields.io/badge/Website-GitHub_Pages-7C3AED)](https://wangsyi.github.io/PureUtils/?lang=en)

[简体中文](README.md) | **English** | [Website](https://wangsyi.github.io/PureUtils/?lang=en) | [Architecture](docs/ARCHITECTURE.en.md) | [Releases](https://github.com/WangsYi/PureUtils/releases)

</div>

---

**PureUtils** packs 9 everyday desktop utilities into one lightweight native executable: **Go 1.27 + [MyGo](https://github.com/egoist/mygo) GPU UI**, **zero WebView, zero JS, zero cgo**—trimmable at **compile time**, selectable during **install**, and hot-togglable at **runtime**.

## Nine Built-in Modules

| Module | ID | Highlights |
|---|---|---|
| **PureShot** | `capture` | Region/scrolling capture, window snap, magnifier, 9 annotation tools, desktop pins, offline OCR (optional PP-OCRv5) |
| **PureRecord (Beta)** | `record` | Region/window/fullscreen/game recording, system + mic mixing, WeChat GIF/MP4 presets |
| **PureClip** | `history` | Isolated SQLite (WAL), instant multi-token search, filters/favorites, sensitive-app exclusion, read-only legacy fallback |
| **PureImage** | `viewer` | 40+ image/RAW/animation formats, native SIMD codecs, EXIF, Explorer **Spacebar preview**, `P` pin & `O` OCR |
| **PureVideo** | `video` | Bundled trimmed `libmpv` hardware decoding, 21 formats, external subtitles, frame-step & speed controls |
| **PureZip** | `zip` | Pure-Go read/write `ZIP/7Z/TAR.*`, read `RAR v4/v5`, smart extract, AES-256, Explorer menu & associations |
| **PureMonitor** | `monitor` | Taskbar strip, floating pill, sensor dashboard (optional PawnIO), zero-injection ETW game FPS overlay |
| **PureFind** | `find` | NTFS MFT/USN + read-only `mmap` low-RAM engine, Pinyin search, `Alt+F` window & Launcher handoff |
| **PureTune** | `tune` | Edge 141–159 optimizer (36 tweaks / 46 policies), presets, baseline snapshot rollback & on-demand UAC |

## Key Highlights

- **`Alt+Space` Global Launcher**: Captures Explorer selection and clipboard context; searches actions, clipboard, and files (`f <query>` boosts files, `Ctrl+1–9` quick run). File results support `Enter` open, `Alt+Enter`/right-click actions menu, `Ctrl+Enter` reveal, and `Ctrl+Shift+C` copy path.
- **Standard Windows 11 Mica**: Adaptive Obsidian (dark) and Porcelain (light) Mica across all standard UI windows, with a non-focus-stealing in-app notification center and 5-step onboarding wizard (resumes across UAC restarts).
- **Decoupled & Hot-Togglable**: Zero cross-plugin imports—plugins communicate solely over `pkg/purekit` Capability Bus, rebuild tray/hotkeys/bus live on toggle, and support optional `WH_KEYBOARD_LL` `Win+` takeover.
- **Bilingual & Local-First**: Live `zh-CN` / `en-US` / `Auto` switching; data stays under `%LOCALAPPDATA%\PureUtils` (`PUREUTILS_HOME` override) with strict read-only legacy DB fallback.

## Screenshots

| Global Launcher (`Alt+Space`) | Unified Settings & Hot-Toggles |
| :---: | :---: |
| ![Global Launcher](docs/screenshots/launcher.png) | ![Settings](docs/screenshots/settings.png) |

| PureClip Split View | PureClip Compact Popup |
| :---: | :---: |
| ![PureClip History](docs/screenshots/history.png) | ![PureClip Compact](docs/screenshots/history-compact.png) |

| PureShot Overlay | PureImage Viewer | PureZip Manager | PureMonitor Dashboard |
| :---: | :---: | :---: | :---: |
| ![PureShot Overlay](docs/screenshots/overlay.png) | ![PureImage Viewer](docs/screenshots/viewer.png) | ![PureZip Manager](docs/screenshots/zip.png) | ![PureMonitor Dashboard](docs/screenshots/monitor.png) |

| Offline OCR | PureRecord | PureFind Search | PureTune Optimizer |
| :---: | :---: | :---: | :---: |
| ![Offline OCR Window](docs/screenshots/ocr.png) | ![PureRecord Picker](docs/screenshots/record.png) | ![PureFind Search](docs/screenshots/find.png) | ![PureTune Optimizer](docs/screenshots/tune.png) |

| 5-Step Mica Onboarding |
| :---: |
| ![Onboarding Wizard](docs/screenshots/onboarding.png) |

## Installation

Download from [**GitHub Releases**](https://github.com/WangsYi/PureUtils/releases) (per-user install, no UAC required; pick modules, context menus, and associations):

- **Standard Installer** `PureUtils-1.13.1-setup.exe`: core binaries plus bundled `libmpv-2.dll`, `pureimage_codecs.dll`, and `purerecord_engine.dll`.
- **All-in-One Offline Bundle** `PureUtils-1.13.1-setup-full.exe`: additionally bundles `PP-OCRv5` and signed `PawnIO` sensor modules.

## Default Shortcuts

| Shortcut | Action | CLI Flag |
|---|---|---|
| `Alt+Space` | Global Launcher | `--launcher` |
| `F1` / `Ctrl+F1` | Region / Monitor Capture | `--capture` / `--capture-monitor` |
| `Alt+F3` / `Ctrl+Alt+X` | Pin Clipboard / Toggle Pins | `--pin` / `--toggle-pins` |
| `Ctrl+Shift+V` | Clipboard History | `--history` |
| `Alt+F` | PureFind Instant Search | `--find` |

More flags: `--settings`, `--view [path]`, `--video [path]`, `--zip [path]`, `--monitor`, `--tune`, `--capture-scroll`, `--capture-ocr`, `--record-*`, `--extract-*`, `--compress*`, `--toggle-space-preview`, `--background`, `--exit`.

## Building from Source

Requires Windows 10/11 (x64) + **Go 1.27.3+** (Inno Setup 6/7 optional for packing).

```powershell
.\build.ps1 build                        # Full build (+ PureUtilsUSN.exe)
.\build.ps1 build -CoreOnly              # Exclude PureImage
.\build.ps1 build -Exclude purezip,pureimage
.\build.ps1 test; .\build.ps1 ui; .\build.ps1 e2e
.\build.ps1 pack                         # Standard installer
.\build.ps1 pack -Full                   # All-in-One offline bundle
```

## Layout & Docs

- `main.go` / `cmd/pureutils-usn/`: single-instance entry point & NTFS USN service
- `pkg/purekit/`: core plugin SDK (Plugin / Host / Bus / Config / Storage / UI)
- `plugins/`: 9 decoupled plugin packages
- `internal/host/`: thin host shell (tray, hotkeys, launcher, settings, notifications, AST tests)
- `installer/pureutils.iss` / `docs/`: installer script, Pages site & architecture docs

See [**docs/ARCHITECTURE.en.md**](docs/ARCHITECTURE.en.md) ([中文](docs/ARCHITECTURE.md)).

## Maintenance & License

- Personally maintained; **external PRs are not accepted** ([CONTRIBUTING.md](CONTRIBUTING.md)). Issues are welcome; security reports go through [SECURITY.md](SECURITY.md).
- Policies: [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) · [PRIVACY.md](PRIVACY.md) · [CODE_SIGNING_POLICY.md](CODE_SIGNING_POLICY.md) · [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)
- License: [**GNU AGPL-3.0**](LICENSE)
