# 桌面服务入口 (`internal/api`)

向 Wails 暴露桌面服务接口，仅做参数转发与跨包编排，不承载领域逻辑或 I/O 实现。

## 目录结构

- `vpn.go`：VPN 连接启停、交互挑战应答与取消、状态查询及连接日志读写接口。
- `profile.go`：连接配置增删改查、应用偏好设置读写及表单、配置文本双向转换接口。
- `backup.go`：配置备份归档导出、预检与带运行态门禁的导入接口。
- `system.go`：应用版本、运行平台、数据目录与内置辅助程序就绪状态只读接口。
- `update.go`：版本更新状态快照、独立更新窗口触发与检查、下载、取消及安装更新接口。

## 开发规范

- **职责边界**：通过注入的 `vpn`、`profile`、`update` 子包完成业务操作，保持单文件 `<= 160` 行薄适配层，严禁直接执行文件 I/O、控制虚拟网卡、修改宿主网络或导入 `fortivpn/engine`。
- **契约同步**：导出方法或 DTO 结构变更后，须执行 `wails3 generate bindings -clean=true -ts` 更新前端 TypeScript 绑定。

## 验证

```bash
go test -race ./internal/api/...
```
