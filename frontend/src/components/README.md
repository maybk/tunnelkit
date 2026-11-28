# 界面组件 (`frontend/src/components`)

按复用层级与业务领域组织的可复用 Vue 组件。

## 目录结构

- `ui/`：同步自 `shadcn-vue` 官方模板的基础 UI 控件（按 `components.json` 生成，尽量少修改以便升级维护）。
- `base/`：项目外观适配与必要的最小源码定制，不承载业务状态，不镜像官方全集。
- `common/`：跨业务复用的通用复合组件（弹窗、状态徽标、分段切换、内联提示等）。
- `update/`：独立更新窗口各阶段展示与交互组件。
- `vpn/`：VPN 连接控制、状态概览、会话摘要与二次认证弹窗。
- `profile/`：节点基础连接、认证与安全、路由与 DNS 分区及双模编辑面板。
- `logs/`：连接日志工具栏、深色终端文本容器与日志查看面板。
- `settings/`：设置分区专用侧栏导航、分组卡片与左右对齐设置项容器。

## 开发规范

- **命名与写法**：组件文件使用 `PascalCase.vue`，统一采用 `<script setup lang="ts">`，双向绑定优先使用 `defineModel()`。
- **体积与职责**：单个 `.vue` 文件（`ui/` 除外）不超过 `300` 行；草稿编排、校验与共享状态分别下沉至 `composables/`、`validate/` 与 `stores/`。
- **依赖约束**：禁止直接导入 `@/api/*`、`@bindings/*` 或 `@wailsio/runtime`；`views/`、`layouts/` 与领域子组件不直接导入 `reka-ui`。
- **分层边界**：`base/` 只依赖 `ui/`、本层与 `lib/`；`common/` 不反向依赖 `views/`、`layouts/` 或领域子组件；无定制需求直接使用 `ui/`。
