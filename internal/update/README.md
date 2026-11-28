# 版本检查与应用内更新 (`internal/update`)

负责多源版本更新检查、发布资产匹配、SHA-256 完整性校验、三端原地替换回滚与父子进程重启交接。

## 目录结构

- `checker.go`：多源 Release 元数据拉取、失败回退、禁止 HTTPS 降级重定向、平台资产匹配、原地更新能力判定与官方地址白名单校验。
- `state.go`：更新阶段枚举、状态机快照推导、单调修订号维护与无锁状态监听广播。
- `version.go`：语义化版本号解析、归一化与新旧版本比较。
- `updater.go`：两段式自更新状态机（下载暂存、取消控制、二次校验安装、前置与收尾维护钩子协调及资源清理）。
- `shutdown.go`：应用退出前的更新门禁，阻断新更新，取消下载并等待清理，或等待校验与安装结束。
- `download.go`：多源更新包流式下载、加速源校验失败回退官方源、字节级进度节流与 SHA-256 完整性校验。
- `archive.go`：更新归档安全解压、路径穿越防护、目标组件提取、文件 SHA-256 计算与备份回滚原语。
- `script_sh.go`：生成含受保护目录 SHA-256 二次校验的 `sh` 替换回滚脚本与 macOS 重启脚本。
- `script_cmd.go`：生成含受保护目录 SHA-256 二次校验的 `cmd.exe` 替换与回滚脚本。
- `apply_darwin.go`：macOS `.dmg` 挂载校验、`.app` 原地原子替换、失败回滚、`osascript` 提权安装与重启交接。
- `apply_linux.go`：Linux 客户端与 `tunnelkit-helper` 备份替换、失败回滚、辅助组件同步更新与 `pkexec` 提权安装。
- `apply_windows.go`：Windows 客户端与辅助进程分阶段重命名替换、失败回滚及 `TunnelKitHelper` 服务同步刷新。
- `apply_unsupported.go`：不支持平台入口。
- `apply_elevated_windows.go`：Windows 安装目录受限时的 UAC 提权更新脚本执行。
- `restart_parent.go`：更新重启参数解析，通过公共进程查询等待旧父进程退出。

## 开发规范

- **先校验后停机**：必须先完成更新包下载与 SHA-256 严格校验，再调用前置维护钩子停止活动 VPN 会话；严禁加载或打开非官方白名单域名的发布地址。
- **事务回滚与重启时序**：多组件替换任一步骤失败必须逆序还原 `.old` / `.bak` 备份，回滚仍失败则返回回滚错误并保留备份；重启交接时须在主程序最外层优先等待旧父进程退出。

## 验证

```bash
go test -race ./internal/update/...
```
