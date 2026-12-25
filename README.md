<div align="center">

<img src="resources/icon.png" alt="PureUtils" width="76" height="76" />

# PureUtils

**轻快、克制的 Windows 11 Mica 原生效率套件**

**Go 1.27 + [MyGo](https://github.com/egoist/mygo) GPU 渲染** · 零 WebView · 零 JS · 零 cgo · **9 合 1 单包约 19.5 MB**

[![License: AGPL v3](https://img.shields.io/badge/License-AGPL_v3-blue.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/Windows-10%2F11_x64-0078D6?logo=windows)](installer/pureutils.iss)
[![Zero cgo](https://img.shields.io/badge/WebView%20%2F%20cgo-Zero-22C55E)](docs/ARCHITECTURE.md)
[![Website](https://img.shields.io/badge/Website-PureUtils-7C3AED)](https://wangsyi.github.io/PureUtils/)
[![Listed on Awesome MyGo](https://awesomemygo.dev/badge.svg)](https://awesomemygo.dev/apps/pureutils)

**简体中文** · [English](README.en.md) · [项目官网](https://wangsyi.github.io/PureUtils/) · [下载安装包](https://github.com/WangsYi/PureUtils/releases) · [架构设计](docs/ARCHITECTURE.md)

</div>

---

## 为什么是 PureUtils？

- **真正原生轻快**：单一原生二进制，常驻零浏览器内核；全套窗口统一深浅色自适应 **Windows 11 Mica** 材质。
- **一个入口串联一切**：`Alt+Space` 全局启动器内置 **应用秒开**（桌面 / UWP / 拼音 / 频次排序）、剪贴板与全盘文件搜索，自动感知选中上下文。
- **按需裁剪与热开关**：编译期可裁剪、安装期可勾选、设置页可实时启停并立即释放热键与内存，插件间零耦合通信。
- **本地优先 & 中英双语**：数据保存在 `%LOCALAPPDATA%\PureUtils`，无广告无强制联网，支持 `zh-CN` / `en-US` 免重启切换。

## 九大内置模块

| 模块 | 快捷键 / 入口 | 特色能力 |
|---|---|---|
| **PureShot** | `F1` / `Alt+F3` | 紧凑图标工具栏、9 种标注、**多二维码识别**、**共享取色笔**（`HEX/RGB/HSL/HSV`）、滚动长截图、离线 OCR 与平滑 `±10%` 贴图缩放 |
| **PureRecord（测试）** | `--record` | 区域 / 窗口 / 全屏 / 游戏录屏、系统与麦克风混音、WeChat GIF/MP4 预设 |
| **PureClip** | `Ctrl+Shift+V` | SQLite（WAL）隔离库、毫秒检索、**单项生成二维码**（`2048 B` 上限）、防敏忽略与旧库只读兼容 |
| **PureImage** | `Space` 预览 | 40+ 格式及 24 种 RAW、原生解码、EXIF、平滑 `±10%` 缩放与磁吸 `100%` / 适配、`P` 贴图 / `O` 识字 |
| **PureVideo** | `--video` | 内置精简 `libmpv` 硬解，21 种格式即开即播、外挂字幕、逐帧步进与倍速循环 |
| **PureZip** | `--zip` | 纯 Go 读写 `ZIP/7Z/TAR.*`、只读 `RAR v4/v5`、智能解压、AES-256 与资源管理器右键菜单 |
| **PureMonitor** | `--monitor` | 任务栏状态条、迷你悬浮胶囊、硬件传感器面板（可选 PawnIO）、ETW 游戏帧率 HUD |
| **PureFind** | `Alt+F` | NTFS MFT/USN + 只读 `mmap` 低内存全盘秒搜、拼音首字母匹配与启动器直通 |
| **PureTune** | `--tune` | Edge 141–159 优化预设、官方组策略、快照回滚与按需提权 |

## 界面预览

> 完整交互图集与高清大图请访问 [**项目官网**](https://wangsyi.github.io/PureUtils/)。

| 模块热开关与设置 | 全局启动器（`Alt+Space`） |
| :---: | :---: |
| ![系统设置](docs/screenshots/settings.png) | ![全局启动器](docs/screenshots/launcher.png) |

| 截图、扫码与取色（PureShot） | 剪贴板历史（PureClip） |
| :---: | :---: |
| ![截图与标注](docs/screenshots/overlay.png) | ![剪贴板历史](docs/screenshots/history.png) |

| 看图与缩放（PureImage） | 全盘秒搜（PureFind） |
| :---: | :---: |
| ![PureImage 看图器](docs/screenshots/viewer.png) | ![PureFind 全盘搜索](docs/screenshots/find.png) |

## 下载与安装

前往 [**GitHub Releases**](https://github.com/WangsYi/PureUtils/releases) 下载（单用户免管理员安装，可自由勾选组件与文件关联）：

- **标准安装包** `PureUtils-1.15.1-setup.exe`：轻量集成核心程序与常用原生解码/录屏引擎。
- **离线全组件大包** `PureUtils-1.15.1-setup-full.exe`：额外预装 `PP-OCRv5` 增强识别引擎与 `PawnIO` 传感器扩展，零额外下载。

## 常用快捷键

| 快捷键 | 功能 | 参数 |
|---|---|---|
| `Alt+Space` | 全局启动器（应用 / 功能 / 剪贴板 / `f 文件`） | `--launcher` |
| `F1` / `Ctrl+F1` | 区域截图 / 整屏截图 | `--capture` / `--capture-monitor` |
| `Alt+F3` / `Ctrl+Alt+X` | 剪贴板贴图 / 显隐全部贴图 | `--pin` / `--toggle-pins` |
| `Ctrl+Shift+V` | 剪贴板历史（`Ctrl+Q` 生成二维码） | `--history` |
| `Alt+F` | PureFind 全盘搜索 | `--find` |

<sub>截图/贴图内常用键：`Q` 识别二维码 · `I` 开关取色笔 · `C` 复制色值 · `Tab` 切换颜色格式 · `O` 离线识字 · `L` 滚动长截图。</sub>

## 从源码构建

环境：Windows 10/11 (x64) + **Go 1.27.3+**（打包需 Inno Setup 6/7）。

```powershell
.\build.ps1 build                        # 完整版（含 PureUtilsUSN.exe）
.\build.ps1 build -Exclude purezip,pureimage
.\build.ps1 test; .\build.ps1 ui; .\build.ps1 e2e
.\build.ps1 pack                         # 标准安装包（-Full 生成离线大包）
```

## 文档与协议

- 架构说明：[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)（[English](docs/ARCHITECTURE.en.md)）
- 个人维护项目，**不接受外部 PR**（[CONTRIBUTING.md](CONTRIBUTING.md)）；欢迎提交 Issue，安全反馈见 [SECURITY.md](SECURITY.md)。
- 协议与声明：[GNU AGPL-3.0](LICENSE) · [PRIVACY.md](PRIVACY.md) · [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)
