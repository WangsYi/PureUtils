<div align="center">

<img src="resources/icon.png" alt="PureUtils" width="84" height="84" />

# PureUtils

**Windows 原生 GPU 渲染模块化效率桌面套件**  
截图贴图 · 轻量录屏 · 剪贴板历史 · 高性能看图 · 极速视频浏览 · 压缩包管理 · 硬件监控 · 全盘搜索 · 系统优化

[![License: AGPL v3](https://img.shields.io/badge/License-AGPL_v3-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](go.mod)
[![Platform](https://img.shields.io/badge/Platform-Windows_10%2F11_x64-0078D6?logo=windows)](installer/pureutils.iss)
[![Zero cgo](https://img.shields.io/badge/cgo%20%2F%20WebView2-Zero-22C55E)](docs/ARCHITECTURE.md)
[![Website](https://img.shields.io/badge/Website-GitHub_Pages-7C3AED)](https://wangsyi.github.io/PureUtils/)

**简体中文** | [English](README.en.md) | [项目官网](https://wangsyi.github.io/PureUtils/) | [架构设计](docs/ARCHITECTURE.md) | [下载安装包](https://github.com/WangsYi/PureUtils/releases)

</div>

---

**PureUtils** 将日常高频桌面效率工具收拢在一个单可执行文件（零 WebView、零 JavaScript、零 cgo）与可复用插件底座 `pkg/purekit` 之上：由 **Go 1.27 + [MyGo](https://github.com/egoist/mygo) 原生 GPU UI** 驱动，所有组件可**编译期裁剪**、**安装期按需勾选**，并在**设置页实时热开关**。

---

## 核心特性

### 九大独立插件（零跨插件依赖）

| 插件 | 模块标识 | 核心能力 |
|---|---|---|
| **PureShot** | `capture` | 区域冻结框选、窗口智能锚点吸附、滚动长截图（自适应拼接 + Mica HUD）、取色放大镜（按 `C` 静默复制色值）、9 种矢量标注、双击快速导出、桌面悬浮贴图，以及内置零体积 Windows 离线 OCR（`O` 键识字，支持按需镜像下载 **PP-OCRv5 + MNN** 增强引擎与本地 `.7z` 导入） |
| **PureRecord（测试）** | `record` | 区域 / 窗口 / 全屏 / 游戏轻量录屏、实时录制边框提示、麦克风与系统音频混录、WeChat GIF / MP4 一键直发预设 |
| **PureClip** | `history` | 隔离 SQLite（WAL）与 SHA-1 内容寻址图片存储、内存预索引毫秒级多词即时搜索、异步缩略图与大图解码缓存、分类与收藏筛选、防敏进程忽略与回放粘贴、只读兼容旧库 |
| **PureImage** | `viewer` | 支持 **40+ 图片格式**（JPG / PNG / GIF / WebP / HEIC / AVIF / JPEG XL / 24 种相机 RAW + 动图）、`pureimage_codecs.dll` 原生 SIMD 解码与 JPEG 硬件级缩放、光标锚定鼠标滚轮 / 触控板捏合缩放与拖拽平移、EXIF 详情面板、资源管理器**空格秒开预览**、`P` 键贴图与 `O` 键离线 OCR 识字 |
| **PureVideo** | `video` | 内置精简裁剪版 **`libmpv` 硬件解码内核**，开箱支持 21 种视频格式（MP4 / MKV / MOV / HEVC / FLV / WebM 等）、外挂字幕、逐帧步进、倍速、循环播放与文件关联 |
| **PureZip** | `zip` | 纯 Go 多格式压缩与解压管理（读写 `ZIP / 7Z / TAR / TAR.GZ / TAR.BZ2 / TAR.XZ / TAR.ZST`，只读 `RAR v4/v5` 及单文件 `GZ/BZ2/XZ/ZST`）、树形导航、智能解压、多线程压缩、AES-256 / `-mhe`、资源管理器右键级联菜单与文件关联 |
| **PureMonitor** | `monitor` | 任务栏状态条与边缘收起迷你悬浮胶囊（支持自选指标）、硬件规格与实时传感器面板（含可选 PawnIO / 提权采集及 AMD ADL / NVML）以及零注入 ETW 游戏 FPS 悬浮层 |
| **PureFind** | `find` | 纯 Go 自研 NTFS MFT/USN + 用户态目录扫描兜底引擎（随附 `PureUtilsUSN.exe` 常驻服务）、基于 **Windows 只读 mmap** 与极小内存增量层（防高频写盘）压低常驻私有内存、拼音全拼/首字母毫秒检索、独立 Mica 搜索窗（`Alt+F`）与启动器联动，图片/视频/压缩包直通对应组件打开 |
| **PureTune** | `tune` | 内嵌于统一设置页的可扩展系统与浏览器优化模块，覆盖 Microsoft Edge 141–159 **36 项优化（46 个官方组策略）**（侧边栏与 Copilot 聊天入口/新标签页推广、预加载与壁纸/划词迷你菜单/AI 上下文与自动操作/后台常驻/遥测隐私），提供轻度/深度预设与逐条微调、初始基线快照精确还原、按需单次 UAC 提权执行及非侵入重启 Edge 提示 |

### 全局快捷启动器与平台能力

- **`Alt+Space` 全局快捷启动器**：毫秒级呼出并自动捕获前景 Windows 资源管理器选中文件与当前剪贴板内容，上下文直达「智能解压 / 用 PureImage 查看 / 贴到桌面」，并支持跨插件功能、PureClip 历史即时搜索与 PureFind 全盘文件检索（`f 关键词` 置顶，`Ctrl+1–9` 快捷执行）。
- **设置页实时热启停 & `Win+` 底层接管**：支持在统一设置中按模块运行时启用/停用插件并动态刷新托盘、热键、启动器与 Bus 能力代次；可选底层键盘钩子（`WH_KEYBOARD_LL`）接管 `Win+...` 组合键并抑制开始菜单弹出。
- **全套中英双语国际化（实时切换）**：支持简体中文（`zh-CN`）、英文（`en-US`）与系统语言自动识别（`Auto`），覆盖托盘菜单、启动器、设置中心与全部九大插件界面，保存后无需重启立即生效。
- **Windows 11 Mica 全界面与五步首次使用引导**：所有窗口与悬浮栏均采用 Windows 11 Mica 材质（Obsidian 深色 / Porcelain 浅色自适应）；首次使用引导覆盖外观语言、九大功能速览、五模块默认保存路径统一配置、扩展组件自动镜像加速下载（`gh-proxy.org` → `hk.gh-proxy.org` → `ghfast.top` → `github.com`）与权限/文件关联，且支持管理员提权重启后自动续接未完成步骤（`--onboarding=<step>`）。
- **应用内 Mica 通知中心全面接管**：移除全部系统弹窗通知，改由轻量免抢焦点的应用内 Mica 通知中心统一承接；截图、录屏与压缩包导出完成后，点击通知即可直接打开文件或定位所在目录。
- **跨插件零耦合协作**：通过 `pkg/purekit` Capability Bus（`clipboard.history` / `image.preview` / `image.pin` / `image.ocr`）与来源感知剪贴板总线按需联动，任意禁用或裁剪组件均自动优雅降级。

---

## 界面预览

### 全局快捷启动器（`Alt+Space`）与设置中心
| 全局快捷启动器 | 系统设置与组件热开关 |
| :---: | :---: |
| ![快捷启动器](docs/screenshots/launcher.png) | ![系统设置](docs/screenshots/settings.png) |

### 剪贴板历史（PureClip：双栏视图 & 精简浮窗）
| 双栏详情模式 | 精简快捷浮窗模式 |
| :---: | :---: |
| ![剪贴板历史双栏](docs/screenshots/history.png) | ![剪贴板精简浮窗](docs/screenshots/history-compact.png) |

### 截图与矢量标注（PureShot）、压缩管理（PureZip）、看图（PureImage）与硬件监控（PureMonitor）
| 截图选区与标注 | 看图与 EXIF 面板 | 压缩文件管理 | 硬件与传感器监控 |
| :---: | :---: | :---: | :---: |
| ![截图与标注](docs/screenshots/overlay.png) | ![PureImage 看图器](docs/screenshots/viewer.png) | ![PureZip 压缩管理](docs/screenshots/zip.png) | ![PureMonitor 硬件监控](docs/screenshots/monitor.png) |

### 离线 OCR、轻量录屏（PureRecord）、全盘检索（PureFind）、系统优化（PureTune）与首次引导
| 截图与看图离线 OCR | PureRecord 轻量录屏 | PureFind 全盘秒搜 | PureTune Edge 优化 |
| :---: | :---: | :---: | :---: |
| ![离线 OCR 窗口](docs/screenshots/ocr.png) | ![PureRecord 录屏](docs/screenshots/record.png) | ![PureFind 全盘搜索](docs/screenshots/find.png) | ![PureTune 系统优化](docs/screenshots/tune.png) |

| 五步 Mica 首次引导 |
| :---: |
| ![首次使用引导](docs/screenshots/onboarding.png) |

---

## 下载与安装

- 从 [**GitHub Releases**](https://github.com/WangsYi/PureUtils/releases) 下载对应安装包：
  - **标准安装包** `PureUtils-1.11.2-setup.exe`（轻量按需下载，内置核心程序、裁剪版 `libmpv-2.dll`、`pureimage_codecs.dll` 与 `purerecord_engine.dll`）。
  - **离线全组件大包** `PureUtils-1.11.2-setup-full.exe`（一站式离线集成，除上述核心组件外还预装 `PP-OCRv5` 增强识别引擎与 `PawnIO` 温度/硬件传感器扩展包，免额外在线下载）。
- 基于 Inno Setup 的安装包采用单用户目录安装（无需管理员权限），可自由勾选 **完整套件 / PureShot+PureClip / 仅 PureImage / 仅 PureVideo / 仅 PureZip** 以及 `PureRecord`、`PureMonitor`、`PureFind`、`PureTune`、右键菜单和文件关联；卸载或取消勾选时自动清理对应注册表、计划任务与快捷方式。

---

## 从源码构建

环境要求：Windows 10/11 (x64) + **Go 1.27.3+**（零 cgo、零 Node / WebView2）；如需打包安装程序需本机安装 Inno Setup 6/7（`ISCC.exe`）。

```powershell
# 编译完整版 PureUtils.exe（含全部九大插件及 PureUtilsUSN.exe）
.\build.ps1 build

# 编译裁剪版（排除 PureImage 看图模块）
.\build.ps1 build -CoreOnly

# 按插件名精确编译裁剪（支持 pureshot, purerecord, pureclip, pureimage, purevideo, purezip, puremonitor, purefind, puretune）
.\build.ps1 build -Exclude purezip,pureimage

# 运行全部测试（含 AST 架构/i18n 审计、无头 UI 与 UI/E2E/覆盖率门禁）
.\build.ps1 test
.\build.ps1 test -CoreOnly
.\build.ps1 ui
.\build.ps1 e2e
.\build.ps1 coverage -MinCoverage 50

# 直接运行并呼出指定模块
.\build.ps1 run -AppArgs --launcher

# 生成发行目录（artifacts\publish 与 artifacts\publish-core）或安装包
.\build.ps1 publish
.\build.ps1 pack
# 构建集成所有额外下载组件的离线全组件大包（PureUtils-<ver>-setup-full.exe）
.\build.ps1 pack -Full
```

---

## 默认快捷键与命令行

| 默认快捷键 | 动作 | 命令行参数 |
|---|---|---|
| `Alt+Space` | 呼出全局快捷启动器 | `--launcher` |
| `F1` | 区域截图与标注 | `--capture` |
| `Ctrl+F1` | 截取光标所在显示器整屏 | `--capture-monitor` |
| `Alt+F3` | 将剪贴板内容贴到桌面 | `--pin` |
| `Ctrl+Alt+X` | 隐藏 / 显示所有悬浮贴图 | `--toggle-pins` |
| `Ctrl+Shift+V` | 打开剪贴板历史面板 | `--history` |
| `Alt+F` | 打开 PureFind 全盘极速搜索 | `--find` |
| 按需配置 | 滚动长截图 / 截图文字识别 OCR | `--capture-scroll` / `--capture-ocr` |
| 按需配置 | 区域 / 窗口 / 全屏 / 游戏录屏（测试） | `--record-region` / `--record-window` / `--record-screen` / `--record-game` |
| 按需配置 | 打开 PureImage 看图 / 切换空格预览 | `--view [路径]` / `--toggle-space-preview` |
| 按需配置 | 打开 PureVideo 极速视频浏览 | `--video [路径]` |
| 按需配置 | 打开 PureZip / 压缩与解压命令 | `--zip [路径]` / `--extract-smart <文件>` |
| 按需配置 | 打开 PureMonitor 硬件与系统监控 | `--monitor` |
| 按需配置 | 打开 PureTune 系统与 Edge 优化 | `--tune` |

其他常用参数：`--settings`、`--onboarding` / `--onboarding=<step>`、`--toggle-monitoring`、`--extract-here`、`--extract-to`、`--extract-dialog`、`--compress`、`--compress-zip`、`--compress-7z`、`--test-archive`、`--background`、`--perf`、`--exit`；直接传入文件或目录路径也可自动路由打开。

---

## 数据目录与只读兼容

用户数据默认保存在 `%LOCALAPPDATA%\PureUtils`（可通过 `PUREUTILS_HOME` 环境变量覆盖）：

```text
settings.json                  v2 设置（含宿主配置与 plugins.<id> 独立分区）
plugins\pureclip\clip.db       PureClip 隔离剪贴板历史库（SQLite WAL）
plugins\pureclip\blobs\...     PureClip SHA-1 内容寻址图片缓存
plugins\pureshot\shots.db      PureShot 截图记录库
plugins\pureshot\blobs\...     PureShot 截图持久化图片
logs\                          按天滚动日志
```

> 若目录中存在旧版 `settings.json`（v1）、`pureutils.db`、`shotclip.db` 或 `images\`，各插件将以**严格只读**方式合并查询历史记录，绝不破坏或改写旧版文件。

---

## 仓库结构

```text
main.go                       MyGo 单实例入口、modules.json 读取与宿主装配
cmd/pureutils-usn/            PureFind 后台 NTFS USN 索引服务可执行入口（PureUtilsUSN.exe）
pkg/purekit/                  可复用核心插件 SDK（Plugin/Host/Bus/Contracts、config、storage、clipboard、platform、ui、core）
plugins/
  ├─ pureshot/                截图、离线 OCR（ocr/）、滚动长截图（scroll/）、9 种矢量标注（annotate/）与桌面贴图
  ├─ purerecord/              区域/窗口/全屏/游戏轻量录屏与 WeChat 预设导出（engine/）
  ├─ pureclip/                剪贴板监控、仓储与 Ditto 风格检索面板
  ├─ pureimage/               40+ 格式解码、EXIF、pureimage_codecs.dll 原生加速、空格预览与关联
  ├─ purevideo/               内置 libmpv 硬件解码播放、交互控制与关联
  ├─ purezip/                 纯 Go 压缩引擎（archive/）、右键与关联（zipshell/）
  ├─ puremonitor/             任务栏与悬浮监控、硬件传感器采集及 ETW 游戏帧率 HUD
  ├─ purefind/                全盘文件与应用极速搜索（只读 mmap + 增量 NTFS MFT/USN 引擎、拼音检索与预览联动）
  └─ puretune/                系统与 Edge 组策略精简优化、初始基线快照还原及按需提权执行器（engine/）
internal/host/                薄宿主外壳（条件编译注册桥 builtin_*.go、托盘、热键、启动器、设置、Mica 首次引导、应用内 Mica 通知中心与架构测试）
installer/pureutils.iss       Inno Setup 模块化安装脚本
docs/                         宣传主页（GitHub Pages）、中英文架构文档与截图资源
```

更多分层架构、Capability Bus 契约与新增插件教程请参阅 [**ARCHITECTURE.md**](docs/ARCHITECTURE.md)（[English Version](docs/ARCHITECTURE.en.md)）。

---

## 维护策略与开源协议

- 本项目由作者个人维护，**不接受外部 Pull Request 或代码贡献**（详见 [CONTRIBUTING.md](CONTRIBUTING.md)）；欢迎通过 Issues 反馈问题，安全漏洞请参见 [SECURITY.md](SECURITY.md)。
- 行为准则见 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)，第三方开源依赖与可选动态库说明详见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
- 隐私政策见 [PRIVACY.md](PRIVACY.md)，代码签名政策与发布溯源说明见 [CODE_SIGNING_POLICY.md](CODE_SIGNING_POLICY.md)。
- 本项目依据 [**GNU Affero General Public License v3.0 (AGPL-3.0)**](LICENSE) 开源发布。
