# 状态管理 (`frontend/src/stores`)

基于 Pinia Setup Store 管理前端全局响应式状态、事件流订阅与后端写操作。

## 目录结构

- `useNoticeStore.ts`：全局通知提示队列、去重覆盖与自动消失计时。
- `useAppearanceStore.ts`：三态主题模式（`system / light / dark`）首屏缓存同步与 DOM `.dark` 类名切换。
- `useSettingsStore.ts`：应用级偏好设置读取、串行乐观保存、失败回滚、跨窗口 `settings:changed` 同步与外观主题联动。
- `useBackupStore.ts`：配置备份导出/导入阶段状态机、系统文件选择、更新锁检查与导入后列表、设置及连接状态联动刷新。
- `useDesktopWindowStore.ts`：三端桌面平台探测与窗口控制动作。
- `useProfilesStore.ts`：VPN 节点列表、当前选中节点、工作区标签页与配置增删改查。
- `useVpnStore.ts`：VPN 实时状态、`vpn:state` 事件订阅、连接切换确认、挑战应答与证书信任重连。
- `useLogsStore.ts`：节点日志快照、在途读取去重、清空后的旧快照失效与剪贴板脱敏复制；轮询生命周期由日志面板管理。
- `useSystemStore.ts`：应用版本与运行环境元信息读取及开源仓库安全跳转。
- `useUpdateStore.ts`：镜像后端 `update:state` 状态快照，承接内联检查、自更新动作、忽略版本持久化与独立更新窗口调度。

## 开发规范

- **防腐调用**：所有宿主交互统一通过 `src/api/*` 完成，禁止直接导入 `@bindings/*`、`@wailsio/runtime` 或视图组件。
- **操作状态**：`busyAction` 保留到 API 返回；`pendingAction` 在对应事件确认后清除，避免终态重新显示加载图标。
- **状态顺序**：按 `revision` 接收查询与推送；应答、取消及请求状态与挑战 ID 关联。
