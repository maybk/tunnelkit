# 本地文件存储基础设施 (`internal/storage`)

统一管理 `~/.tunnelkit` 数据目录路径布局、跨平台原子文件替换、私有权限收紧与脱敏日志读写。

## 目录结构

- `paths.go`：数据根目录、`profiles.json`、`settings.json`、`secrets.json`、`secret.key`、会话票据 `run/session.json`、旧版网络恢复记录及连接日志目录的标准路径解析。
- `atomic.go`：私有目录准备、临时文件原子替换、重命名前置钩子与私有文件落盘。
- `fsops_windows.go`：Windows 持久原子替换、瞬时锁退避重试与目录免索引标记。
- `fsops_other.go`：类 Unix 原子重命名与父目录刷盘。
- `acl_windows.go`：Windows 句柄级私有文件与目录受保护 DACL 收紧、宽权限检测与只读位清理（不跟随重解析点）。
- `acl_other.go`：类 Unix 句柄级私有文件（`0600`）与目录（`0700`）权限收紧及宽权限检测（不跟随符号链接）。
- `regular.go`：常规文件不跟随打开、符号链接与重解析点拒绝、有界读取及返回前关闭句柄原语。
- `regular_unix.go`：Unix 非阻塞、不跟随符号链接的读写打开实现。
- `regular_windows.go`：Windows 不跟随重解析点的读写打开实现。
- `regular_other.go`：其他平台的常规文件读写打开兜底实现。
- `document.go`：UTF-8 BOM 剥离与版本化 JSON 封套编解码；版本由调用模块指定，拒绝未知版本与缺失载荷。
- `tail.go`：私有日志追加打开、清空与有界尾部脱敏读取原语，拒绝符号链接与重解析点并丢弃截断首行片段。

## 开发规范

- **原子落盘与私有权限**：配置、加密凭据与会话票据写入须经 `atomic.go`（替换前收紧 Unix `0600` / Windows 受保护 DACL），严禁截断覆写；日志追加与清空须经 `tail.go`；读写均拒绝符号链接与重解析点，内部读取严禁无界读取。
- **依赖边界**：本包仅依赖 Go 标准库、系统调用原语与 `internal/redact`，严禁导入上层业务包或 Wails；日志读取的兜底脱敏不替代写入前的实时脱敏。

## 验证

```bash
go test -race ./internal/storage/...
```
