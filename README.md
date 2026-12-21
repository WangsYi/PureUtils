<div align="center">

<img src="resources/icon.png" alt="PureUtils" width="84" height="84" />

# PureUtils

**Windows 原生 GPU 渲染模块化效率套件**  
截图贴图 · 录屏 · 剪贴板 · 看图 · 视频 · 压缩 · 监控 · 全盘搜索 · Edge 优化

[![License: AGPL v3](https://img.shields.io/badge/License-AGPL_v3-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](go.mod)
[![Platform](https://img.shields.io/badge/Platform-Windows_10%2F11_x64-0078D6?logo=windows)](installer/pureutils.iss)
[![Zero cgo](https://img.shields.io/badge/cgo%20%2F%20WebView2-Zero-22C55E)](docs/ARCHITECTURE.md)
[![Website](https://img.shields.io/badge/Website-GitHub_Pages-7C3AED)](https://wangsyi.github.io/PureUtils/)

**简体中文** | [English](README.en.md) | [项目官网](https://wangsyi.github.io/PureUtils/) | [架构设计](docs/ARCHITECTURE.md) | [下载安装包](https://github.com/WangsYi/PureUtils/releases)

</div>

---

**PureUtils** 将 9 款高频桌面工具整合在一个轻量原生程序中：**Go 1.27 + [MyGo](https://github.com/egoist/mygo) GPU 渲染**，**零 WebView、零 JS、零 cgo**；支持**编译期裁剪**、**安装期勾选**与**设置页实时热开关**。

## 九大内置模块

| 模块 | 标识 | 核心能力 |
|---|---|---|
| **PureShot** | `capture` | 区域/滚动长截图、窗口吸附、取色器、9 种标注、悬浮贴图、离线 OCR（支持按需下载 PP-OCRv5） |
| **PureRecord（测试）** | `record` | 区域/窗口/全屏/游戏录屏、系统+麦克风混音、WeChat GIF/MP4 预设 |
| **PureClip** | `history` | SQLite（WAL）本地隔离库、毫秒级多词搜索、分类收藏、防敏忽略、旧库只读兼容 |
| **PureImage** | `viewer` | 40+ 图片/动图及 24 种 RAW、原生 SIMD 解码、EXIF、资源管理器**空格秒开预览**、`P` 贴图 / `O` 识字 |
| **PureVideo** | `video` | 内置精简 `libmpv` 硬解，21 种视频格式、外挂字幕、逐帧步进与倍速循环 |
| **PureZip** | `zip` | 纯 Go 读写 `ZIP/7Z/TAR.*`、只读 `RAR v4/v5`、智能解压、AES-256、右键菜单与关联 |
| **PureMonitor** | `monitor` | 任务栏状态条、迷你悬浮胶囊、硬件传感器面板（可选 PawnIO）、ETW 游戏 FPS 悬浮层 |
| **PureFind** | `find` | NTFS MFT/USN + 只读 `mmap` 低内存引擎、拼音检索、`Alt+F` 搜索窗与启动器直通 |
| **PureTune** | `tune` | Edge 141–159 优化（36 项 / 46 个官方组策略）、轻度/深度预设、基线回滚与按需提权 |

## 核心亮点

- **`Alt+Space` 全局启动器**：自动感知资源管理器选中文件与剪贴板，支持功能/剪贴板/全盘文件检索（`f 关键词` 置顶，`Ctrl+1–9` 快捷执行）；文件结果支持 `Enter` 打开、`Alt+Enter`/右键操作菜单、`Ctrl+Enter` 定位、`Ctrl+Shift+C` 复制路径。
- **标准 Windows 11 Mica**：全套窗口与浮窗统一深浅色自适应 Mica 材质，搭配应用内免抢焦点通知中心与五步首次引导（支持提权后续接）。
- **零耦合与热开关**：插件间仅通过 `pkg/purekit` Capability Bus 通信，无跨插件依赖；设置页实时启停并动态刷新托盘、热键与能力注册，可选 `WH_KEYBOARD_LL` 接管 `Win+` 快捷键。
- **中英双语 & 本地优先**：支持 `zh-CN` / `en-US` / 自动识别并即时切换；数据默认存于 `%LOCALAPPDATA%\PureUtils`（`PUREUTILS_HOME` 可覆盖），旧库严格只读兼容。

## 界面预览

| 全局快捷启动器（`Alt+Space`） | 统一设置与模块热开关 |
| :---: | :---: |
| ![快捷启动器](docs/screenshots/launcher.png) | ![系统设置](docs/screenshots/settings.png) |

| 剪贴板双栏视图 | 剪贴板精简浮窗 |
| :---: | :---: |
| ![剪贴板历史双栏](docs/screenshots/history.png) | ![剪贴板精简浮窗](docs/screenshots/history-compact.png) |

| 截图与标注（PureShot） | 看图与 EXIF（PureImage） | 压缩管理（PureZip） | 硬件监控（PureMonitor） |
| :---: | :---: | :---: | :---: |
| ![截图与标注](docs/screenshots/overlay.png) | ![PureImage 看图器](docs/screenshots/viewer.png) | ![PureZip 压缩管理](docs/screenshots/zip.png) | ![PureMonitor 硬件监控](docs/screenshots/monitor.png) |

| 离线 OCR | 轻量录屏（PureRecord） | 全盘秒搜（PureFind） | Edge 优化（PureTune） |
| :---: | :---: | :---: | :---: |
| ![离线 OCR 窗口](docs/screenshots/ocr.png) | ![PureRecord 录屏](docs/screenshots/record.png) | ![PureFind 全盘搜索](docs/screenshots/find.png) | ![PureTune 系统优化](docs/screenshots/tune.png) |

| 五步 Mica 首次引导 |
| :---: |
| ![首次使用引导](docs/screenshots/onboarding.png) |

## 下载与安装

前往 [**GitHub Releases**](https://github.com/WangsYi/PureUtils/releases) 下载（单用户免管理员安装，可自由勾选组件、右键菜单与文件关联）：

- **标准安装包** `PureUtils-1.12.0-setup.exe`：轻量打包核心程序、`libmpv-2.dll`、`pureimage_codecs.dll` 与 `purerecord_engine.dll`。
- **离线全组件大包** `PureUtils-1.12.0-setup-full.exe`：额外预装 `PP-OCRv5` 增强识别引擎与 `PawnIO` 传感器扩展，免额外下载。

## 默认快捷键

| 快捷键 | 功能 | 参数 |
|---|---|---|
| `Alt+Space` | 全局快捷启动器 | `--launcher` |
| `F1` / `Ctrl+F1` | 区域截图 / 整屏截图 | `--capture` / `--capture-monitor` |
| `Alt+F3` / `Ctrl+Alt+X` | 剪贴板贴图 / 显隐全部贴图 | `--pin` / `--toggle-pins` |
| `Ctrl+Shift+V` | 剪贴板历史 | `--history` |
| `Alt+F` | PureFind 全盘搜索 | `--find` |

其余常用参数：`--settings`、`--view [路径]`、`--video [路径]`、`--zip [路径]`、`--monitor`、`--tune`、`--capture-scroll`、`--capture-ocr`、`--record-*`、`--extract-*`、`--compress*`、`--toggle-space-preview`、`--background`、`--exit`。

## 从源码构建

环境：Windows 10/11 (x64) + **Go 1.27.3+**（打包需 Inno Setup 6/7）。

```powershell
.\build.ps1 build                        # 完整版（含 PureUtilsUSN.exe）
.\build.ps1 build -CoreOnly              # 排除 PureImage
.\build.ps1 build -Exclude purezip,pureimage
.\build.ps1 test; .\build.ps1 ui; .\build.ps1 e2e
.\build.ps1 pack                         # 标准安装包
.\build.ps1 pack -Full                   # 离线全组件大包
```

## 结构与文档

- `main.go` / `cmd/pureutils-usn/`：单实例入口与 NTFS USN 后台服务
- `pkg/purekit/`：核心插件 SDK（Plugin / Host / Bus / Config / Storage / UI）
- `plugins/`：9 个独立插件目录（零跨插件依赖）
- `internal/host/`：薄宿主外壳（托盘、热键、启动器、设置、通知中心、架构测试）
- `installer/pureutils.iss` / `docs/`：安装脚本、官网与架构文档

详见 [**ARCHITECTURE.md**](docs/ARCHITECTURE.md)（[English](docs/ARCHITECTURE.en.md)）。

## 维护与协议

- 个人维护项目，**不接受外部 PR**（见 [CONTRIBUTING.md](CONTRIBUTING.md)）；欢迎提交 Issue，安全问题见 [SECURITY.md](SECURITY.md)。
- 相关说明：[CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) · [PRIVACY.md](PRIVACY.md) · [CODE_SIGNING_POLICY.md](CODE_SIGNING_POLICY.md) · [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)
- 开源协议：[**GNU AGPL-3.0**](LICENSE)
