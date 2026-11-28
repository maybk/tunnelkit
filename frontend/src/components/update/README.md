# 更新界面组件 (`frontend/src/components/update`)

按更新阶段拆分的纯展示子组件，由 `views/UpdaterView.vue` 组合使用。

## 目录结构

- `UpdateAvailableSection.vue`：发现新版本详情、版本对比、更新说明链接、忽略此版本与升级操作区。
- `UpdateProgressSection.vue`：下载、校验、就绪与安装阶段的进度条与分阶段操作区。

## 开发规范

- **纯粹复用**：通过 Props 与 Emits 通信，不直接依赖路由、窗口控制或调用宿主 API。
