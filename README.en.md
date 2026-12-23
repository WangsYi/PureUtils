<div align="center">

<img src="resources/icon.png" alt="PureUtils" width="76" height="76" />

# PureUtils

**A native, restrained Windows 11 Mica utility suite**

**Go 1.27 + [MyGo](https://github.com/egoist/mygo) GPU UI** · Zero WebView · Zero JS · Zero cgo · **9-in-1 (~19.5 MB)**

[![License: AGPL v3](https://img.shields.io/badge/License-AGPL_v3-blue.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/Windows-10%2F11_x64-0078D6?logo=windows)](installer/pureutils.iss)
[![Zero cgo](https://img.shields.io/badge/WebView%20%2F%20cgo-Zero-22C55E)](docs/ARCHITECTURE.en.md)
[![Website](https://img.shields.io/badge/Website-PureUtils-7C3AED)](https://wangsyi.github.io/PureUtils/?lang=en)
[![Listed on Awesome MyGo](https://awesomemygo.dev/badge.svg)](https://awesomemygo.dev/apps/pureutils)

[简体中文](README.md) · **English** · [Website](https://wangsyi.github.io/PureUtils/?lang=en) · [Releases](https://github.com/WangsYi/PureUtils/releases) · [Architecture](docs/ARCHITECTURE.en.md)

</div>

---

## Why PureUtils?

- **Genuinely Native & Light**: One GPU-rendered executable with zero browser runtime and unified adaptive **Windows 11 Mica** across every standard window.
- **One Context-Aware Hub**: `Alt+Space` launcher bundles **instant app launching** (Start Menu, UWP, Pinyin & frecency), clipboard, and whole-disk search.
- **Trimmable & Hot-Togglable**: Select at compile time, pick during install, or toggle live in Settings to release hotkeys and RAM immediately.
- **Local-First & Bilingual**: Data stays under `%LOCALAPPDATA%\PureUtils` with zero forced telemetry and live `zh-CN` / `en-US` switching.

## Nine Built-in Modules

| Module | Entry / Key | Highlights |
|---|---|---|
| **PureShot** | `F1` / `Alt+F3` | Icon-only toolbar, 9 annotations, **multi-QR decoding**, **shared color picker** (`HEX/RGB/HSL/HSV`), scrolling shot, offline OCR & smooth `±10%` pin zoom |
| **PureRecord (Beta)** | `--record` | Region / window / fullscreen / game recording, system + mic mixing, WeChat GIF/MP4 presets |
| **PureClip** | `Ctrl+Shift+V` | Isolated SQLite (WAL), instant search, **single-item QR generator** (`2048 B` cap), sensitive-app exclusion & read-only legacy fallback |
| **PureImage** | `Space` preview | 40+ image/RAW formats, native codecs, EXIF, smooth `±10%` zoom with 100%/fit snap, `P` pin & `O` OCR |
| **PureVideo** | `--video` | Bundled trimmed `libmpv` hardware decode, 21 formats, external subtitles, frame-step & speed loop |
| **PureZip** | `--zip` | Pure-Go read/write `ZIP/7Z/TAR.*`, read `RAR v4/v5`, Smart Extract, AES-256 & Explorer context menu |
| **PureMonitor** | `--monitor` | Taskbar strip, floating pill, sensor dashboard (optional PawnIO) & zero-injection ETW FPS HUD |
| **PureFind** | `Alt+F` | NTFS MFT/USN + read-only `mmap` low-RAM search, Pinyin matching & Launcher handoff |
| **PureTune** | `--tune` | Edge 141–159 presets, official policies, snapshot rollback & on-demand UAC |

## Preview

> Browse the full interactive gallery on the [**official website**](https://wangsyi.github.io/PureUtils/?lang=en).

| Live Modules & Settings | Global Launcher (`Alt+Space`) |
| :---: | :---: |
| ![Settings](docs/screenshots/settings.png) | ![Global Launcher](docs/screenshots/launcher.png) |

| Capture, QR & Color Picker (PureShot) | Clipboard History (PureClip) |
| :---: | :---: |
| ![PureShot Overlay](docs/screenshots/overlay.png) | ![PureClip History](docs/screenshots/history.png) |

| Image Viewer (PureImage) | Instant Search (PureFind) |
| :---: | :---: |
| ![PureImage Viewer](docs/screenshots/viewer.png) | ![PureFind Search](docs/screenshots/find.png) |

## Installation

Download from [**GitHub Releases**](https://github.com/WangsYi/PureUtils/releases) (per-user install, no UAC required; pick modules and file associations freely):

- **Standard Installer** `PureUtils-1.13.1-setup.exe`: lightweight core binaries plus bundled media/capture engines.
- **All-in-One Offline Bundle** `PureUtils-1.13.1-setup-full.exe`: additionally includes `PP-OCRv5` and signed `PawnIO` sensor modules.

## Default Shortcuts

| Shortcut | Action | Flag |
|---|---|---|
| `Alt+Space` | Global Launcher (Apps / Actions / Clipboard / `f files`) | `--launcher` |
| `F1` / `Ctrl+F1` | Region / Monitor Capture | `--capture` / `--capture-monitor` |
| `Alt+F3` / `Ctrl+Alt+X` | Pin Clipboard / Toggle Pins | `--pin` / `--toggle-pins` |
| `Ctrl+Shift+V` | Clipboard History (`Ctrl+Q` QR code) | `--history` |
| `Alt+F` | PureFind Instant Search | `--find` |

<sub>Inside capture/pins: `Q` scan QR · `I` toggle color picker · `C` copy color · `Tab` cycle format · `O` offline OCR · `L` scrolling shot.</sub>

## Building from Source

Requires Windows 10/11 (x64) + **Go 1.27.3+** (Inno Setup 6/7 optional for packing).

```powershell
.\build.ps1 build                        # Full build (+ PureUtilsUSN.exe)
.\build.ps1 build -Exclude purezip,pureimage
.\build.ps1 test; .\build.ps1 ui; .\build.ps1 e2e
.\build.ps1 pack                         # Standard installer (-Full for offline bundle)
```

## Docs & License

- Architecture: [docs/ARCHITECTURE.en.md](docs/ARCHITECTURE.en.md) ([中文](docs/ARCHITECTURE.md))
- Personally maintained; **external PRs are not accepted** ([CONTRIBUTING.md](CONTRIBUTING.md)). Issues welcome; security reports via [SECURITY.md](SECURITY.md).
- Policies: [GNU AGPL-3.0](LICENSE) · [PRIVACY.md](PRIVACY.md) · [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)
