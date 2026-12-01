# 构建与发版脚本 (`scripts`)

存放跨平台驱动准备、安装包制作、版本提取、Release 说明渲染及配套自检脚本。

## 目录结构

- `extract_pending_version.sh`：从 `CHANGELOG.md` 顶部提取待发布版本号（`## [X.Y.Z] - 未发布`）。
- `extract_release_notes.sh`：从 `CHANGELOG.md` 提取指定版本的更新内容。
- `render_release_notes.sh`：渲染正式版与 Rolling 预览版的 GitHub Release 说明与下载表。
- `prepare_release.sh`：发版前统一更新 `build/config.yml` 版本号与 `CHANGELOG.md` 正式版本标题及日期。
- `package_macos_dmg.sh`：基于 `dmgbuild` 与 `build/darwin/dmg/` 资产打包 macOS `.dmg` 安装镜像。
- `verify_macos_bundle.sh`：校验 macOS `.app` 的清单版本、架构切片与目标系统版本。
- `prepare_windows_wintun.ps1`：下载固定版本官方 Wintun 驱动压缩包、校验 SHA-256 并按目标架构提取 `wintun.dll`。
- `smoke_windows_helper.ps1`：静默安装与卸载 Windows 安装包，校验系统服务与本地 IPC 会话。
- `test_extract_pending_version.sh`：`extract_pending_version.sh` 的边界回归测试。
- `test_extract_release_notes.sh`：`extract_release_notes.sh`、`render_release_notes.sh` 与 `CHANGELOG.md` 格式守卫测试。
- `test_prepare_release.sh`：`prepare_release.sh` 的版本同步与幂等性回归测试。
- `test_ci_config.sh`：校验 CI/Release 工作流、平台安装包配置、工具链版本对齐与锁文件安全约束。
- `test_rolling_release_config.sh`：校验滚动预发布与正式发版工作流编排契约。

## 开发规范

- **单一版本源**：版本号权威来源固定为 `build/config.yml` 的 `info.version`；未明确执行正式发布前，`CHANGELOG.md` 顶部必须保持 `## [X.Y.Z] - 未发布` 标题。
- **脚本健壮性**：Shell 脚本须开启 `set -euo pipefail`，PowerShell 脚本须同时启用 `$ErrorActionPreference = "Stop"` 与 `$PSNativeCommandUseErrorActionPreference = $true`；测试脚本使用 `mktemp -d` 并在 `EXIT` trap 中清理临时目录，不污染工作区。

## 验证

```bash
bash scripts/test_extract_pending_version.sh
bash scripts/test_extract_release_notes.sh
bash scripts/test_prepare_release.sh
bash scripts/test_ci_config.sh
bash scripts/test_rolling_release_config.sh
```
