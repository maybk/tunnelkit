# 版本检查与应用内更新 (`internal/update`)

负责官方版本检查、平台安装包匹配、SHA-256 校验、三端原地替换回滚与进程重启交接。

## 目录结构

- `checker.go`：更新检查器装配、并发请求复用、HTTPS 防降级、更新检查调度与官方地址白名单校验。
- `release_source.go`：官方 GitHub Release 接口拉取、接口异常重定向降级、平台安装包匹配与官方 `SHA256SUMS.txt` 校验和获取。
- `state.go`：更新阶段枚举、状态快照推导、单调修订号维护与无锁状态广播。
- `version.go`：语义化版本号解析、归一化与新旧比较。
- `updater.go`：两段式应用内更新状态机（下载暂存、取消控制、二次校验安装、维护钩子协调与资源清理）。
- `shutdown.go`：退出前更新门禁，阻断新更新，取消下载或等待校验与安装结束。
- `download.go`：安装包候选源生成与流式下载（加速镜像优先、校验失败回退官方源）、进度节流与 SHA-256 校验。
- `archive.go`：ZIP / `.tar.gz` 归档安全解压、受限体积写入与文件 SHA-256 计算。
- `replace.go`：原地更新环境判定、备份与暂存产物清理、多组件备份替换回滚及瞬时占用退避重试。
- `replace_windows.go`：Windows 文件替换瞬时占用错误识别。
- `replace_other.go`：非 Windows 平台的瞬时替换错误默认桩。
- `script_sh.go`：生成含受保护目录二次校验与备份保护的 `sh` 替换回滚及 macOS 重启脚本。
- `script_cmd.go`：生成含受保护目录二次校验与备份保护的 `cmd.exe` 替换与回滚脚本。
- `apply_darwin.go`：macOS `.dmg` 挂载校验、`.app` 原子替换、失败回滚、`osascript` 提权与重启交接。
- `apply_linux.go`：Linux 客户端与 `tunnelkit-helper` 备份替换、失败回滚、辅助组件同步与 `pkexec` 提权。
- `apply_windows.go`：Windows 客户端与辅助程序分阶段替换、失败回滚及服务同步刷新。
- `apply_unsupported.go`：不支持平台入口。
- `apply_elevated_windows.go`：Windows 受限安装目录的 UAC 提权脚本执行。
- `restart_parent.go`：重启参数解析，等待旧父进程退出后再继续启动。

## 开发规范

- **官方单向信任与先校验后停机**：版本元数据与 `SHA256SUMS.txt` 仅直连官方源（接口异常自动降级官方重定向），加速镜像仅用于下载安装包且校验失败自动回退官方源；须先完成下载与 SHA-256 校验，再停止活动 VPN 会话。
- **事务回滚与备份保护**：任一步骤失败须逆序还原 `.old` / `.bak` 备份；主目标缺失时不得删除唯一残留备份；重启交接须在主程序入口优先等待旧父进程退出。

## 验证

```bash
go test -race ./internal/update/...
```
