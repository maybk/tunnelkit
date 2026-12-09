# 启动期本地存储无感迁移 (`internal/migration`)

提供一次性启动期本地存储无感升级适配层，隔离历史版本目录布局与静态格式演进包袱，确保常态运行包只面向当前四域与标准格式。

## 目录结构

- `migration.go`：统一升级入口与执行摘要结构，按固定顺序串联布局搬迁、旧主密钥转换与旧封套升级。
- `layout.go`：旧版扁平目录至四域的防链接同卷原子搬迁、凭据对冲突保护与空 `run/` 清理。
- `dpapi.go`：Windows 旧版 DPAPI 主密钥向跨平台 32 字节 Base64 转换的通用编排与并发写复核。
- `dpapi_windows.go`：Windows 平台 Win32 DPAPI 解封与明文缓冲区归零释放。
- `dpapi_other.go`：非 Windows 平台的 DPAPI 解封空实现。
- `envelope.go`：历史无 `schemaVersion` 封套的合法 `config/profiles.json` 与 `secrets/secrets.json` 主动补齐版本封套。

## 开发规范

- **单点调用与可退役边界**：仅允许 `internal/app` 在应用启动最早期调用，严禁任何其他包反向导入本包；本包仅依赖 Go 标准库、Windows 系统调用原语与 `internal/storage`，未来大版本停止旧版直升时可直接整包移除。
- **幂等与安全不变量**：空安装零写入零建目录；拒绝迁移符号链接与重解析点；凭据对（`secret.key` 与 `secrets.json`）冲突时整体跳过，绝不造成新旧密钥错配；损坏数据与未来版本文件原样保留。

## 验证

```bash
go test -race ./internal/migration/...
```
