# Privacy Policy / 隐私政策

This program will not transfer any information to other networked systems unless specifically requested by the user or the person installing or operating it.

除非用户、安装者或操作者明确请求，本程序不会向任何其他网络系统传输任何信息。

---

## Summary / 隐私原则摘要

**PureUtils** is a local-first Windows desktop utility suite (screenshot & pinning, clipboard manager, image viewer, video player, archive manager, and hardware monitor).

- **No telemetry or analytics**: PureUtils contains no analytics SDKs, usage tracking, advertising identifiers, or automated crash/diagnostic reporting.
- **No cloud accounts or remote storage**: Screenshots, clipboard history, archives, media files, and hardware readings stay strictly on your local computer (under your local profile / configured directories).
- **Open-source transparency**: All network requests are publicly auditable in the repository source code under [`LICENSE`](LICENSE) (AGPL-3.0).

---

## User-Initiated or User-Configured Network Requests / 由用户配置或触发的网络请求

PureUtils performs network requests **only** in the following user-controlled scenarios, using read-only HTTPS `GET` requests with zero user data, device identifiers, or usage telemetry attached:

1. **Software Update Checks & Downloads (User-Configurable)**
   - Users can toggle automatic update checking on or off at any time under **Settings → General → Update** (`update.autoCheck` in local configuration) or initiate a manual check via **Check for Updates**.
   - When enabled or manually triggered, PureUtils sends a read-only HTTPS `GET` request to GitHub Releases (`https://api.github.com/repos/WangsYi/PureUtils/releases/latest` or `https://github.com/WangsYi/PureUtils/releases/latest`, or the GitHub Release download proxy explicitly selected by the user in Settings, such as `gh-proxy.org` or `ghfast.top`) to read the latest public release metadata (`tag_name`).
   - Installer payloads and `SHA256SUMS` are downloaded **only** after the user explicitly chooses to download/install an update, and are verified against published SHA-256 checksums prior to execution.

2. **Optional Third-Party Component Downloads (Explicit Button Click Only)**
   - **PureShot Optional Enhanced OCR Engine** (`pureocr_engine.dll` + PP-OCRv5 Mobile `.mnn` models): Built-in screenshot OCR uses local Windows native `Windows.Media.Ocr` with zero downloads or network traffic. The optional PP-OCRv5 enhanced engine is downloaded **only** when the user explicitly clicks to download it in PureShot settings or the OCR result window, fetching from `PureUtils` GitHub Releases (`pureocr-engine` tag, or user-chosen mirror) and verifying SHA-256 before extraction.
   - **PureImage Extended Codecs** (`pureimage_codecs.dll`): Downloaded only if the user triggers the update/download action for extended codecs from `PureUtils` GitHub Releases (`pureimage-codecs` tag, or user-chosen mirror).
   - **PureVideo Player Backend** (`libmpv-2.dll`): Downloaded/updated only if the user clicks to fetch `libmpv` from upstream [`shinchiro/mpv-winbuild-cmake`](https://github.com/shinchiro/mpv-winbuild-cmake) GitHub Releases or SourceForge (or user-chosen mirror).
   - **PureMonitor Optional CPU Sensor Driver** (`PawnIO`): Never downloaded or installed automatically. Downloaded/installed **only** when the user explicitly clicks **Download & Install PawnIO** in PureMonitor settings, fetching the signed upstream release from [`namazso/PawnIO.Setup`](https://github.com/namazso/PawnIO.Setup) and [`namazso/PawnIO.Modules`](https://github.com/namazso/PawnIO.Modules).

3. **Clipboard Content Protection / 剪贴板数据保护**
   - Clipboard history (text, rich data, image blobs) is persisted solely in a local SQLite database (`modernc.org/sqlite`) and local attachment directory on the user's machine. It is never uploaded, indexed remotely, or shared across networks by PureUtils.

---

## Contact & Security Reports / 联系方式与安全反馈

If you have questions about privacy or discover a security issue, please contact the maintainer via [`SECURITY.md`](SECURITY.md) or [GitHub Issues](https://github.com/WangsYi/PureUtils/issues).
