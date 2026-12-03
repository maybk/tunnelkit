# 版本检查与应用内更新 (`internal/update`)

负责官方版本检查、安装形态识别、安装包校验下载与三端自更新执行。

## 目录结构

- `checker.go`：更新检查调度、并发复用与官方源白名单校验。
- `release_source.go`：GitHub Release 元数据拉取、重定向降级与 `SHA256SUMS.txt` 解析。
- `state.go`：更新阶段定义、状态快照推导与广播。
- `version.go`：语义化版本比较与按安装形态推导发布资产名。
- `install_mode.go`：安装形态定义、三端自更新准入判定与 Windows 安装器参数构造。
- `install_mode_windows.go`：Windows 运行期安装形态探测（Scoop、官方安装版与目录写权限）。
- `install_mode_other.go`：macOS / Linux 运行期安装形态判定。
- `updater.go`：两段式下载校验、安装与维护门禁编排。
- `shutdown.go`：应用退出前的更新取消与临界区等待门禁。
- `download.go`：镜像优先、官方回退的流式下载与 SHA-256 校验。
- `archive.go`：ZIP / `.tar.gz` 限额安全解压与文件摘要计算。
- `replace.go`：多组件备份替换回滚、瞬时占用重试与残留清理。
- `replace_windows.go`：Windows 替换瞬时错误识别与清理平台钩子。
- `replace_other.go`：非 Windows 平台的替换错误与清理默认实现。
- `script_sh.go`：POSIX 提权替换回滚与 macOS 重启交接脚本生成。
- `apply_darwin.go`：macOS `.dmg` 挂载校验、`.app` 原子替换与重启。
- `apply_linux.go`：Linux 归档替换、辅助组件同步与提权回退。
- `apply_windows.go`：Windows 官方安装版被动升级与可写便携版原地替换。
- `apply_unsupported.go`：不支持平台的更新占位实现。
- `restart_parent.go`：重启参数解析与等待旧父进程退出。

## 开发规范

- **官方单向信任**：元数据与 `SHA256SUMS.txt` 仅直连官方源，加速镜像仅用于下载安装包；须先完成下载校验再停用活动 VPN。
- **形态分流与提权边界**：Windows 仅官方安装版提权调用安装程序升级，可写便携版原地替换，Scoop 及只读目录仅引导手动下载；严禁特权进程清理用户临时目录。
- **原子回滚与备份保护**：替换失败须逆序还原备份，主目标缺失时保留唯一残留备份，重启与安装前须等待旧进程退出。

## 验证

```bash
go test -race ./internal/update/...
```
