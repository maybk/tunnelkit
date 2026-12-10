# 设置页组件 (`frontend/src/components/settings`)

提供设置分区的专用左侧导航栏、分组卡片、设置行容器及数据备份导出与导入弹窗。

## 目录结构

- `SettingsSidebar.vue`：设置分区左侧导航栏，提供返回入口与二级菜单切换。
- `SettingCard.vue`：设置分组卡片容器，统一渲染分组标题、表面阴影与行间分隔线。
- `SettingRow.vue`：单条设置行容器，左侧展示标题与说明，右侧承载表单控件。
- `PassphraseInput.vue`：带明文可见性切换与无障碍错误绑定的备份口令输入框。
- `BackupModeOption.vue`：带图标、徽标与语义强调边框的单选模式卡片项。
- `BackupSummaryCard.vue`：备份归档预检摘要卡片，展示文件名、导出时间、加密状态与配置统计。
- `BackupExportDialog.vue`：配置备份导出弹窗，支持仅配置导出与口令加密密码导出。
- `BackupImportDialog.vue`：配置备份导入弹窗，支持合并/替换双模式、加密密码恢复与活跃连接断开确认。

## 开发规范

- **视觉一致**：`views/settings/` 下的全部子视图统一复用本目录容器，保持行距与分隔线密度一致。
