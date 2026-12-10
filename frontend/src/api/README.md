# 宿主防腐适配层 (`frontend/src/api`)

封装 Wails 生成绑定与桌面运行时调用，将传输 DTO 转换为前端领域类型。

## 目录结构

- `mappers.ts`：Wails 生成 DTO 与前端领域类型双向映射器。
- `profile.ts`：连接配置增删改查、应用设置读写、`settings:changed` 订阅、证书指纹信任与配置文本转换接口。
- `backup.ts`：系统文件保存/选择对话框与配置备份归档导出、预检及导入接口。
- `vpn.ts`：VPN 连接启停、挑战应答、日志读取与 `vpn:state` 事件订阅接口。
- `system.ts`：应用元信息、数据目录、辅助组件就绪状态与官方仓库外链接口。
- `update.ts`：更新状态快照、独立更新窗口触发、检查、分阶段自更新、发布页外链与 `update:state` 事件订阅接口。
- `window.ts`：三端桌面窗口探测、最小化、最大化/还原与隐藏接口。

## 开发规范

- **防腐隔离**：仅本目录允许导入 `@bindings/*` 与 `@wailsio/runtime`，对外统一暴露 `src/types/*` 纯领域类型。
- **单向依赖**：禁止反向依赖 `stores/`、`composables/`、`components/`、`views/`、`layouts/`、`router/` 或 `presentation/`。
- **DTO 映射**：通过 `@bindings/events` 注册并订阅宿主事件，已反序列化的事件载荷直接交由 `mappers.ts` 归一化，禁止重复调用 `createFrom`。
