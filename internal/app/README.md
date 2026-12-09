# 窗口、顶栏与菜单栏集成 (`internal/app`)

负责 Wails 桌面应用装配、平台顶栏配置、系统菜单栏（Tray）常驻及前后端状态同步。

## 目录结构

- `app.go`：应用依赖装配、启动期目录加固与无感迁移协调、Wails 服务注册、旧更新备份清理、会话恢复与 `vpn:state` / `update:state` / `settings:changed` 事件推送。
- `csp.go`：桌面 WebView 静态资源 `Content-Security-Policy` 与 `X-Content-Type-Options` 响应头中间件。
- `window.go`：主窗口尺寸、三端标题栏样式与关闭窗口隐藏至菜单栏钩子。
- `updater_window.go`：三端无边框独立更新窗口配置、按需创建与关闭销毁单例管理及锁定态关闭拦截。
- `dock_darwin.go`：macOS 窗口隐藏或恢复时同步切换 Dock 栏图标显隐，并提供不改变 Dock 策略的应用前置激活。
- `dock_other.go`：Windows 与 Linux 平台下 Dock 显隐与应用激活钩子的空实现。
- `tray.go`：系统菜单栏图标、快捷菜单渲染与连接/更新状态同步。
- `tray_update.go`：托盘动态更新菜单项文案、可用态、点击动作与短暂回执映射。
- `quit.go`：三端统一退出守卫，异步停止活动会话并等待网络恢复，自动合并重复退出请求。
- `updater.go`：自更新检查器装配、`update:state` 桥接与托盘去重刷新、托盘/启动静默检查及重启退出协调。

## 开发规范

- **职责边界**：仅负责桌面宿主装配、窗口/托盘交互与事件桥接，不承载连接状态机或配置校验逻辑。
- **退出与更新安全**：正常退出须经 `quit.go` 先协调更新收尾（取消下载并等待清理，或等待校验与安装结束），再停止活动 VPN 会话并确认网络恢复；自更新重启前须先停机并恢复宿主网络。

## 验证

```bash
go test -race ./internal/app/...
```
