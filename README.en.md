<div align="center">

<img src="resources/icon.png" alt="PureUtils" width="84" height="84" />

# PureUtils

**Modular Native GPU-Rendered Desktop Utility Suite for Windows**  
Screenshot & Pinning · Screen Recording · Clipboard History · Image & Video Browser · Archive Manager · Monitor · Instant Search · Optimizer

[![License: AGPL v3](https://img.shields.io/badge/License-AGPL_v3-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](go.mod)
[![Platform](https://img.shields.io/badge/Platform-Windows_10%2F11_x64-0078D6?logo=windows)](installer/pureutils.iss)
[![Zero cgo](https://img.shields.io/badge/cgo%20%2F%20WebView2-Zero-22C55E)](docs/ARCHITECTURE.en.md)
[![Website](https://img.shields.io/badge/Website-GitHub_Pages-7C3AED)](https://wangsyi.github.io/PureUtils/?lang=en)

[简体中文](README.md) | **English** | [Website](https://wangsyi.github.io/PureUtils/?lang=en) | [Architecture](docs/ARCHITECTURE.en.md) | [Releases](https://github.com/WangsYi/PureUtils/releases)

</div>

---

**PureUtils** consolidates everyday Windows productivity tools into a single lightweight executable with **zero WebView, zero JavaScript, and zero cgo**. Powered by **Go 1.27 + [MyGo](https://github.com/egoist/mygo) native GPU UI** and the reusable **`pkg/purekit`** plugin framework, every module can be trimmed at **compile time**, toggled during **installation**, or switched live at **runtime**.

---

## Key Features

### Nine Decoupled Built-in Plugins (Zero Cross-Plugin Imports)

| Plugin | Module ID | Capabilities |
|---|---|---|
| **PureShot** | `capture` | Frozen region capture, smart window snapping, scrolling long capture (adaptive stitcher + Mica HUD), pixel magnifier (`C` silent hex copy), 9 vector annotation tools, double-click quick finish, always-on-top desktop pins, and built-in zero-bloat Windows offline OCR (`O` shortcut, optional mirror-downloaded **PP-OCRv5 + MNN** engine & local `.7z` import) |
| **PureRecord (Beta)** | `record` | Lightweight region/window/fullscreen/game screen recording, live border indicator, mic + system audio mixing, and one-click WeChat GIF/MP4 preset export |
| **PureClip** | `history` | Isolated SQLite (WAL) & SHA-1 content-addressed image blobs, instant in-memory multi-token search (`<1ms`), async thumbnail/preview decoding cache, filters/favorites, sensitive process exclusion, read-only legacy DB fallback |
| **PureImage** | `viewer` | **40+ formats** (JPG, PNG, GIF, WebP, HEIC, AVIF, JPEG XL, 24 camera RAW formats & animations), native `pureimage_codecs.dll` SIMD codecs & JPEG DCT scaling, cursor-anchored mouse-wheel / touchpad pinch zoom & drag pan, EXIF inspector, Windows Explorer **Spacebar quick preview**, `P` desktop pin & `O` offline OCR |
| **PureVideo** | `video` | Bundled Tier 1 trimmed **`libmpv` hardware decoding engine**, supporting 21 video formats (MP4, MKV, MOV, HEVC, FLV, WebM, etc.), external subtitles, frame-step, speed/loop controls, and HKCU file associations |
| **PureZip** | `zip` | Pure-Go archive manager (read/write `ZIP, 7Z, TAR, TAR.GZ, TAR.BZ2, TAR.XZ, TAR.ZST`; read `RAR v4/v5` & single-file `GZ/BZ2/XZ/ZST`), folder tree, smart extract, AES-256 / `-mhe`, codepage switcher, Explorer cascading context menu & file associations |
| **PureMonitor** | `monitor` | Taskbar strip & edge-docked collapsible floating pill (selectable metrics), full hardware & sensor dashboard (optional PawnIO/elevated helper, AMD ADL & NVML), and zero-injection ETW game FPS overlay |
| **PureFind** | `find` | Pure-Go NTFS MFT/USN + user-mode fallback indexing engine (`PureUtilsUSN.exe` resident service), read-only Windows `mmap` + tiny heap delta layer for minimal private RAM & SSD-friendly merges, full/initial Pinyin matching, Mica search window (`Alt+F`), and Launcher handoff |
| **PureTune** | `tune` | Extensible system & Edge optimizer embedded cleanly inside Unified Settings, covering **36 cleanup tweaks (46 official Microsoft Edge 141–159 Group Policies)** across sidebar & Copilot entries, New Tab promoters, preload & wallpaper, mini select menu, AI context/actions, background stay-resident, and telemetry, with Recommended/Deep presets, baseline snapshot rollback, one-time on-demand UAC elevation, and gentle Edge restart prompts |

### Platform Capabilities

- **Global Context-Aware Launcher (`Alt+Space`)**: Instantly captures selected Windows Explorer items and clipboard contents to surface relevant actions (*Smart Extract*, *Open in PureImage*, *Pin to Desktop*) alongside full plugin, clipboard history, and PureFind file search (`f <query>` to boost files, `Ctrl+1–9` quick run).
- **Live Component Hot-Toggle & Low-Level `Win+` Hotkey Takeover**: Enable/disable built-in modules cleanly in Settings without restarting—dynamically rebuilding tray items, hotkeys, launcher matchers, and Capability Bus registrations. Optional `WH_KEYBOARD_LL` takeover suppresses the Windows Start menu when rebinding `Win+...` chords.
- **Full Bilingual i18n (`zh-CN` / `en-US`)**: Supports Simplified Chinese, English, and automatic OS language detection (`Auto`) across tray menus, Launcher, Settings, and all nine plugins—applying live without restart.
- **Windows 11 Mica UI & 5-Step Onboarding Wizard**: All windows and floating toolbars use adaptive Windows 11 Mica material (Obsidian dark / Porcelain light). The first-run wizard covers appearance/language, all nine feature highlights, unified default save folders across five modules, mirror-first optional component downloads (`gh-proxy.org` → `hk.gh-proxy.org` → `ghfast.top` → `github.com`), and permissions/associations—automatically resuming the exact unfinished step across UAC elevation restarts (`--onboarding=<step>`).
- **In-App Windows 11 Mica Notification Center**: Replaces all OS toast notifications with non-focus-stealing in-app Mica cards; clicking capture, recording, or archive completion alerts directly opens the file or reveals its folder.
- **Zero-Coupling Capability Bus (`pkg/purekit`)**: Plugins interact solely via strongly typed bus contracts (`clipboard.history`, `image.preview`, `image.pin`, `image.ocr`) and source-aware clipboard events, degrading gracefully whenever a sibling module is disabled or omitted.

---

## Screenshots

### Global Launcher (`Alt+Space`) & Unified Settings
| Context-Aware Launcher | Settings & Live Component Toggles |
| :---: | :---: |
| ![Global Launcher](docs/screenshots/launcher.png) | ![Settings](docs/screenshots/settings.png) |

### Clipboard History (PureClip: Split View & Compact Popup)
| Split Inspector View | Compact Quick-Select Popup |
| :---: | :---: |
| ![PureClip History](docs/screenshots/history.png) | ![PureClip Compact](docs/screenshots/history-compact.png) |

### Screenshot & Annotation (PureShot), Image Viewer (PureImage), Archive Manager (PureZip) & Monitor (PureMonitor)
| PureShot Region & Annotations | PureImage Viewer & EXIF | PureZip Archive Manager | PureMonitor Dashboard |
| :---: | :---: | :---: | :---: |
| ![PureShot Overlay](docs/screenshots/overlay.png) | ![PureImage Viewer](docs/screenshots/viewer.png) | ![PureZip Manager](docs/screenshots/zip.png) | ![PureMonitor Dashboard](docs/screenshots/monitor.png) |

### Offline OCR, Screen Recording (PureRecord), Instant Search (PureFind), Optimizer (PureTune) & Onboarding
| Screenshot & Viewer OCR | PureRecord Screen Capture | PureFind Instant Search | PureTune System Optimizer |
| :---: | :---: | :---: | :---: |
| ![Offline OCR Window](docs/screenshots/ocr.png) | ![PureRecord Picker](docs/screenshots/record.png) | ![PureFind Search](docs/screenshots/find.png) | ![PureTune Optimizer](docs/screenshots/tune.png) |

| 5-Step Mica Onboarding |
| :---: |
| ![Onboarding Wizard](docs/screenshots/onboarding.png) |

---

## Installation

- Download the installer that fits your setup from [**GitHub Releases**](https://github.com/WangsYi/PureUtils/releases):
  - **Standard Installer** `PureUtils-1.11.4-setup.exe` — lightweight modular package bundling the core binaries, trimmed `libmpv-2.dll`, `pureimage_codecs.dll`, and `purerecord_engine.dll`.
  - **All-in-One Offline Bundle** `PureUtils-1.11.4-setup-full.exe` — zero-extra-download offline installer additionally bundling the `PP-OCRv5` enhanced OCR engine and signed `PawnIO` sensor driver + modules.
- Installs per-user (`%LOCALAPPDATA%\Programs\PureUtils`, no UAC required) with customizable components: **Full Suite / PureShot+PureClip / PureImage only / PureVideo only / PureZip only**, `PureRecord`, `PureMonitor`, `PureFind`, `PureTune`, Explorer context menus, and HKCU file associations.

---

## Building from Source

Prerequisites: Windows 10/11 (x64) + **Go 1.27.3+** (no cgo, no Node, no WebView2). Optional: Inno Setup 6/7 (`ISCC.exe`) for installer packaging.

```powershell
# Build full binary with all 9 plugins (plus PureUtilsUSN.exe)
.\build.ps1 build

# Build binary without PureImage module (-tags nofreeimage)
.\build.ps1 build -CoreOnly

# Selectively exclude specific plugins at compile time (supports pureshot, purerecord, pureclip, pureimage, purevideo, purezip, puremonitor, purefind, puretune)
.\build.ps1 build -Exclude purezip,pureimage

# Run full tests, bilingual UI/layout checks, E2E, and merged coverage report
.\build.ps1 test
.\build.ps1 test -CoreOnly
.\build.ps1 ui
.\build.ps1 e2e
.\build.ps1 coverage -MinCoverage 50

# Launch directly into a specific view
.\build.ps1 run -AppArgs --launcher

# Publish portable folders or create modular Inno Setup installer
.\build.ps1 publish
.\build.ps1 pack
# Create the All-in-One offline installer bundling all optional components
.\build.ps1 pack -Full
```

---

## Default Shortcuts & CLI Flags

| Default Shortcut | Action | CLI Flag |
|---|---|---|
| `Alt+Space` | Open Global Plugin Launcher | `--launcher` |
| `F1` | Region Capture & Annotation | `--capture` |
| `Ctrl+F1` | Capture Monitor Under Cursor | `--capture-monitor` |
| `Alt+F3` | Pin Clipboard Content to Desktop | `--pin` |
| `Ctrl+Alt+X` | Show / Hide All Desktop Pins | `--toggle-pins` |
| `Ctrl+Shift+V` | Open Clipboard History Popup | `--history` |
| `Alt+F` | Open PureFind Instant Global Search | `--find` |
| Configurable | Scrolling Long Screenshot / Capture & OCR | `--capture-scroll` / `--capture-ocr` |
| Configurable | Region / Window / Screen / Game Recording (Beta) | `--record-region` / `--record-window` / `--record-screen` / `--record-game` |
| Configurable | Open PureImage / Toggle Explorer Spacebar Preview | `--view [path]` / `--toggle-space-preview` |
| Configurable | Open PureVideo Fast Video Browser | `--video [path]` |
| Configurable | Open PureZip / Archive Operations | `--zip [path]` / `--extract-smart <file>` |
| Configurable | Open PureMonitor Hardware Dashboard | `--monitor` |
| Configurable | Open PureTune System & Edge Optimizer | `--tune` |

Additional CLI flags: `--settings`, `--onboarding`, `--onboarding=<step>`, `--toggle-monitoring`, `--extract-here`, `--extract-to`, `--extract-dialog`, `--compress`, `--compress-zip`, `--compress-7z`, `--test-archive`, `--background`, `--perf`, `--exit`, or pass an image/archive/folder path directly.

---

## Data Directory & Read-Only Legacy Support

User data is stored under `%LOCALAPPDATA%\PureUtils` (override with `PUREUTILS_HOME`):

```text
settings.json                  v2 settings (host config + plugins.<id> namespaces)
plugins\pureclip\clip.db       PureClip isolated clipboard database (SQLite WAL)
plugins\pureclip\blobs\...     PureClip SHA-1 content-addressed images
plugins\pureshot\shots.db      PureShot capture metadata database
plugins\pureshot\blobs\...     PureShot saved capture blobs
logs\                          Daily rotating logs
```

> Legacy `settings.json` (v1), `pureutils.db`, `shotclip.db`, and `images\` are surfaced in strict **read-only** fallback mode without mutating existing user files on startup.

---

## Repository Layout

```text
main.go                       MyGo single-instance entry point, modules.json loader & host wiring
cmd/pureutils-usn/            PureFind background NTFS USN indexing service (PureUtilsUSN.exe)
pkg/purekit/                  Reusable plugin SDK (Plugin/Host/Bus/Contracts, config, storage, clipboard, platform, ui, core)
plugins/
  ├─ pureshot/                Region capture, offline OCR (ocr/), scrolling capture (scroll/), vector annotation baker (annotate/), and floating pins
  ├─ purerecord/              Region/window/screen/game recording & WeChat preset export (engine/)
  ├─ pureclip/                Clipboard watcher, SQLite/blob storage, and fast search history UI
  ├─ pureimage/               40+ image/RAW codecs, EXIF, pureimage_codecs.dll native SIMD, Spacebar preview & HKCU associations
  ├─ purevideo/               Bundled libmpv hardware playback, controls & HKCU associations
  ├─ purezip/                 Pure-Go archive engine (archive/), Explorer shell integration (zipshell/)
  ├─ puremonitor/             Taskbar & floating overlays, hardware sensors & ETW game FPS HUD
  ├─ purefind/                Instant global file & app search (read-only mmap + delta NTFS MFT/USN engine, Pinyin & suite integration)
  └─ puretune/                System & Edge Group Policy optimizer, exact baseline snapshot rollback & on-demand UAC executor (engine/)
internal/host/                Thin host shell (conditional builtin_*.go bridges, tray, hotkeys, launcher, settings, Mica onboarding, in-app Mica notifications, AST tests)
installer/pureutils.iss       Inno Setup modular installer script
docs/                         GitHub Pages showcase website, bilingual architecture docs & screenshots
```

See [**docs/ARCHITECTURE.en.md**](docs/ARCHITECTURE.en.md) ([中文版](docs/ARCHITECTURE.md)) for architecture details, Capability Bus contracts, and plugin authoring instructions.

---

## Maintenance Policy & License

- **PureUtils** is maintained personally by the author and **does not accept external Pull Requests or code contributions** (see [CONTRIBUTING.md](CONTRIBUTING.md)). You are still welcome to file bug reports via GitHub Issues; please review [SECURITY.md](SECURITY.md) for vulnerability reports.
- See [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) and third-party notices in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
- See [PRIVACY.md](PRIVACY.md) for our privacy policy and [CODE_SIGNING_POLICY.md](CODE_SIGNING_POLICY.md) for code signing & release provenance details.
- Licensed under the [**GNU Affero General Public License v3.0 (AGPL-3.0)**](LICENSE).
