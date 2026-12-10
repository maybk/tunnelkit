# 本地凭据加密 (`internal/credentials`)

提供基于跨平台 256 位主密钥的本机凭据加密与基于 Argon2id + AES-256-GCM 的独立口令封包能力，分别供连接密码、会话票据与配置备份加密复用。

## 目录结构

- `sealer.go`：跨平台主密钥原子排他生成、BOM/CRLF 容错读取、内存归零与 AES-256-GCM 加解密。
- `passphrase.go`：跨平台口令加密封包（Argon2id + AES-256-GCM）、口令长度校验、防 DoS 参数边界与明文归零。

## 开发规范

- **三端通用与严格校验**：三端统一在 `secrets/secret.key` 以标准 Base64 保存 32 字节随机主密钥，由私有目录与文件权限保护（Unix `0700`/`0600`、Windows 受保护 DACL）；历史 DPAPI 密钥转换收口在 `internal/migration`，本包仅接受标准 32 字节主密钥。
- **零脏写与防混写**：只读解密路径绝不新建或删除 `secret.key`；当凭据库已有其他条目时，缺失主密钥必须显式报错阻止混写。
- **保密与依赖边界**：用后立即归零主密钥、口令与明文缓冲，严禁将密钥、口令、明文或密文写入日志与错误消息；本包仅依赖标准库、`golang.org/x/crypto` 与 `internal/storage`。

## 验证

```bash
go test -race ./internal/credentials/...
```
