# 连接配置与凭据存储 (`internal/profile`)

管理 VPN 连接配置、应用设置的持久化与校验、`key = value` 文本双向转换、连接密码加密隔离存储以及跨平台配置备份导出与导入。

## 目录结构

- `profile.go`：连接配置模型、保存入参、对外视图与内核 `fortivpn.Config` 转换。
- `validate.go`：配置字段归一化、IPv4 CIDR 补充路由校验、64 位十六进制证书指纹校验与表单、配置文本双向同步。
- `store.go`：配置与设置存取入口、关联密码维护及备份事务恢复接入。
- `persistence.go`：配置编解码、UTF-8 BOM 容错、严格版本封套校验与私有原子写入。
- `settings.go`：应用设置的合并、归一化、`config/settings.json` 原子持久化、损坏备份自愈及进程内单调修订号维护。
- `secret.go`：连接密码经 `internal/credentials` 加密存取至 `secrets/secrets.json`，防止缺密钥混写并支持备份密码读写。
- `backup.go`：备份导出、预检与合并/替换导入编排，锁外执行口令加密派生。
- `backup_archive.go`：`.zip` 归档结构契约、受管目录路径守卫、有界防 Zip Bomb 解压与配置校验。
- `backup_secrets.go`：备份加密凭据封装/解封及替换模式下基于五字段指纹的防窃密旧密码裁剪。
- `backup_commit.go`：`state/backup-restore/` 跨子域前滚 WAL 事务提交、启动幂等恢复与孤儿暂存清理。

## 开发规范

- **凭据隔离与防混写**：`config/profiles.json` 不保存密码，已保存密码不回填配置文本，对外通过 `hasPassword` 标识状态；`secrets/secrets.json` 已有其他密码且缺失 `secrets/secret.key` 时必须阻止写入。
- **格式版本与损坏分级容错**：配置、设置与密码文件均要求严格 `schemaVersion` 封套并容错 UTF-8 BOM；`config/profiles.json` 与 `secrets/` 异常严格 Fail-Closed，仅 `config/settings.json` 在 JSON 损坏或超限时备份并恢复默认，遇符号链接或未知版本仍 Fail-Closed。
- **密码保留与双文件一致性**：编辑配置且密码留空时保留原有密文，新建密码认证配置时密码必填；删除配置先提交 `config/profiles.json` 再清理密文，保存写盘失败时自动回滚密码变更；备份导入经前滚 WAL 保证 `config/` 与 `secrets/` 跨目录提交一致性，并拒绝落在受管数据目录内的外部路径。

## 验证

```bash
go test -race ./internal/profile/...
```
