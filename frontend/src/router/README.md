# 客户端路由 (`frontend/src/router`)

管理工作区、新建节点、设置分区与独立更新窗口的声明式路由配置。

## 目录结构

- `routes.ts`：路由名称常量、设置子导航项配置与路由表定义（`/workspace`、`/profiles/new`、`/settings/*` 与独立更新窗口 `/updater`）。
- `index.ts`：基于 `createWebHashHistory()` 的 Vue Router 实例及设置分区会话路由记忆（排除独立更新窗口）。

## 开发规范

- **按需加载**：路由页面统一采用动态 `import()` 懒加载，避免与视图组件产生循环求值。
