# Code Signing Policy / 代码签名政策

Free code signing provided by [SignPath.io](https://signpath.io), certificate by [SignPath Foundation](https://signpath.org).

本项目拟采用由 [SignPath.io](https://signpath.io) 提供的免费开源代码签名服务，代码签名证书由 [SignPath Foundation](https://signpath.org) 签发。

---

## Scope of Signed Artifacts / 签名产物范围

This policy covers first-party Windows (x64) binaries built directly from source in the [`WangsYi/PureUtils`](https://github.com/WangsYi/PureUtils) repository:

- **`PureUtils.exe`** — The unified Windows desktop executable built cleanly from pure Go source (`CGO_ENABLED=0`).
- **`PureUtils-v*-setup.exe`** (including the generated Inno Setup uninstaller) — The Windows installer packaging **PureUtils**.

### Third-Party Open-Source Native Libraries / 第三方开源原生动态库说明

Full **PureUtils** distributions optionally bundle two open-source C/C++ runtime DLLs (`libs/codecs/pureimage_codecs.dll` for extended image decoding in **PureImage**, and `libs/mpv/libmpv-2.dll` for hardware-accelerated playback in **PureVideo**):

- Both DLLs are compiled exclusively from upstream open-source dependencies in public GitHub Actions workflows (see [`.github/workflows/build-pureimage-codecs.yml`](.github/workflows/build-pureimage-codecs.yml) and [`.github/workflows/build-libmpv.yml`](.github/workflows/build-libmpv.yml)) and verified by SHA-256 checksums.
- Their upstream projects and open-source licenses are fully documented in [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md).
- They are **not** proprietary binaries and are **not** submitted for signing as first-party code under SignPath Foundation.
- Optional extensions that may be downloaded manually on user demand inside **Settings** (such as the upstream [`PawnIO`](https://github.com/namazso/PawnIO.Setup) kernel sensor driver for **PureMonitor**) retain their upstream distribution and signatures untouched.

---

## Roles & Approval Process / 团队角色与审批机制

To satisfy SignPath Foundation security requirements and preserve build integrity:

- **Authors**: [`WangsYi`](https://github.com/WangsYi) (sole project maintainer; external Pull Requests and third-party code submissions are disabled per [`CONTRIBUTING.md`](CONTRIBUTING.md)).
- **Reviewers**: [`WangsYi`](https://github.com/WangsYi).
- **Approvers**: [`WangsYi`](https://github.com/WangsYi).

Security safeguards enforced by the maintainer:
- Multi-Factor Authentication (MFA) is enabled on both the GitHub maintainer account and SignPath account.
- Signed release artifacts are triggered strictly from immutable release tags / verified commits in the public repository.
- All release signing requests require explicit manual maintainer approval before the signing job executes.

---

## Build Environment & Provenance / 构建环境与可信溯源

- Official signed builds are produced **exclusively** on clean, ephemeral **GitHub-hosted runners** (`windows-latest`) via [`.github/workflows/release.yml`](.github/workflows/release.yml), accompanied by automated static checks and headless tests in [`.github/workflows/ci.yml`](.github/workflows/ci.yml).
- Developer workstation builds are **never** uploaded or submitted for official release signing.
- Every official release publishes corresponding `SHA256SUMS.txt` checksums alongside the GitHub Release assets for independent verification.

---

## Source Code, Privacy & Security / 源码、隐私与安全联系

- **License**: **GNU Affero General Public License v3.0 (AGPL-3.0)** — see [`LICENSE`](LICENSE).
- **Privacy Policy**: See [`PRIVACY.md`](PRIVACY.md).
- **Vulnerability Disclosure**: See [`SECURITY.md`](SECURITY.md).
