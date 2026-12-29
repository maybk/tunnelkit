package app

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"runtime"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"tunnelkit/internal/profile"
	"tunnelkit/internal/update"
	"tunnelkit/internal/vpn"
)

// iconSet 汇总内嵌至二进制的应用与托盘运行时图标。
type iconSet struct {
	appIcon          []byte
	trayTemplateIcon []byte // macOS 菜单栏模板图像（单色 + Alpha）
	trayWindowsIcon  []byte // Windows 彩色多帧 ICO，按 SM_CXSMICON 选帧
	trayColorIcon    []byte // Linux StatusNotifierItem 彩色 PNG
}

// trayPlatformConfig 描述单个平台的托盘图标、展示标识与点击交互策略。
type trayPlatformConfig struct {
	icon             []byte
	template         bool   // 仅 macOS：交由 AppKit 按菜单栏外观着色
	label            string // Linux StatusNotifierItem 用作 D-Bus Title/Id 及 ToolTip 主标题
	tooltip          string // 非 Linux 悬停提示；Linux 已由 label 作为主标题，留空避免重复两行
	clickShowsWindow bool   // Windows/Linux 左键唤起主窗口；macOS 留空走原生左/右键弹出菜单
}

func loadIcons(assets fs.FS) (iconSet, error) {
	var icons iconSet
	files := []struct {
		path  string
		label string
		dst   *[]byte
	}{
		{"assets/icons/app-icon.png", "应用图标", &icons.appIcon},
		{"assets/icons/tray-icon.png", "菜单栏模板图标", &icons.trayTemplateIcon},
		{"assets/icons/tray-icon-windows.ico", "Windows 托盘图标", &icons.trayWindowsIcon},
		{"assets/icons/tray-icon-color.png", "托盘彩色图标", &icons.trayColorIcon},
	}
	for _, f := range files {
		data, err := fs.ReadFile(assets, f.path)
		if err != nil {
			return iconSet{}, fmt.Errorf("读取%s失败: %w", f.label, err)
		}
		*f.dst = data
	}
	return icons, nil
}

func (s iconSet) trayConfigForPlatform(goos string) trayPlatformConfig {
	switch goos {
	case "darwin":
		return trayPlatformConfig{
			icon:     s.trayTemplateIcon,
			template: true,
			tooltip:  ApplicationName,
		}
	case "windows":
		return trayPlatformConfig{
			icon:             s.trayWindowsIcon,
			tooltip:          ApplicationName,
			clickShowsWindow: true,
		}
	default:
		// Wails v3.2+ Linux StatusNotifierItem 以 label 作为 D-Bus Title/Id 及 ToolTip 主标题（未设置时默认回退 "Wails"），
		// tooltip 会作为副描述展示在主标题下方，因此留空以避免悬停出现两行重复应用名。
		return trayPlatformConfig{
			icon:             s.trayColorIcon,
			label:            ApplicationName,
			clickShowsWindow: true,
		}
	}
}

// trayController 维护菜单栏图标与菜单；在 Wails 主线程事件循环就绪前不会调用 InvokeAsync，
// 启动阶段与运行期并发收到的 refresh 请求都会串行合并执行，避免旧快照覆盖新状态。
type trayController struct {
	mu                sync.Mutex
	ready             bool
	pending           bool
	running           bool
	selectedProfileID string
	rebuild           func()
}

func (t *trayController) setSelectedProfileID(id string) {
	t.mu.Lock()
	t.selectedProfileID = id
	t.mu.Unlock()
}

func (t *trayController) syncSelectedProfileID(state vpn.State, profiles []profile.Profile) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.selectedProfileID = resolveSelectedProfileID(state, profiles, t.selectedProfileID)
	return t.selectedProfileID
}

func (t *trayController) refresh() {
	t.mu.Lock()
	if !t.ready || t.rebuild == nil || t.running {
		t.pending = true
		t.mu.Unlock()
		return
	}
	t.pending = false
	t.running = true
	t.mu.Unlock()
	go t.runLoop()
}

func (t *trayController) markReady() {
	t.mu.Lock()
	t.ready = true
	if !t.pending || t.rebuild == nil || t.running {
		t.mu.Unlock()
		return
	}
	t.pending = false
	t.running = true
	t.mu.Unlock()
	go t.runLoop()
}

func (t *trayController) runLoop() {
	for {
		t.mu.Lock()
		fn := t.rebuild
		t.mu.Unlock()
		if fn != nil {
			fn()
		}
		t.mu.Lock()
		if !t.pending || !t.ready || t.rebuild == nil {
			t.running = false
			t.mu.Unlock()
			return
		}
		t.pending = false
		t.mu.Unlock()
	}
}

type trayDeps struct {
	app             *application.App
	mainWindow      application.Window
	vpnService      *vpn.Service
	profileStore    *profile.Store
	icons           iconSet
	getUpdateState  func() update.State
	getUpdateNotice func() trayCheckNotice
	checkUpdate     func()
	openUpdater     func()
}

func (t *trayController) init(deps trayDeps) {
	wailsApp := deps.app
	mainWindow := deps.mainWindow
	vpnService := deps.vpnService
	profileStore := deps.profileStore
	icons := deps.icons
	getUpdateState := deps.getUpdateState
	getUpdateNotice := deps.getUpdateNotice
	checkUpdate := deps.checkUpdate
	openUpdater := deps.openUpdater
	tray := wailsApp.SystemTray.New()
	cfg := icons.trayConfigForPlatform(runtime.GOOS)
	if cfg.template {
		tray.SetTemplateIcon(cfg.icon)
	} else {
		tray.SetIcon(cfg.icon)
	}
	if cfg.tooltip != "" {
		tray.SetTooltip(cfg.tooltip)
	}
	if cfg.label != "" {
		tray.SetLabel(cfg.label)
	}

	showWindow := func() { showMainWindow(mainWindow, icons.appIcon) }
	if cfg.clickShowsWindow {
		tray.OnClick(showWindow)
	}
	runAsync := func(name string, fn func(context.Context) error) {
		go func() {
			if err := fn(context.Background()); err != nil {
				slog.Warn("菜单栏操作失败", "action", name, "error", err)
				t.refresh()
			}
		}()
	}

	applyMenu := func(
		state vpn.State,
		profiles []profile.Profile,
		selectedID string,
		updState update.State,
		skippedVersion string,
		updNotice trayCheckNotice,
	) {
		menu := wailsApp.NewMenu()
		menu.Add("仪表板").OnClick(func(*application.Context) { showWindow() })
		menu.AddSeparator()

		nodeMenu := menu.AddSubmenu("节点")
		if len(profiles) == 0 {
			nodeMenu.Add("暂无节点").SetEnabled(false)
		} else {
			for _, p := range profiles {
				item := nodeMenu.AddRadio(p.Name, p.ID == selectedID)
				item.SetEnabled(state.Status != vpn.StatusDisconnecting)
				profileID := p.ID
				item.OnClick(func(*application.Context) {
					t.setSelectedProfileID(profileID)
					if state.Status == vpn.StatusDisconnected || state.ProfileID != profileID {
						runAsync("connect", func(ctx context.Context) error {
							return vpnService.Connect(ctx, profileID)
						})
					}
				})
			}
		}

		connectedChecked, connectEnabled := trayConnectState(state, selectedID)
		connectItem := menu.AddCheckbox("连接", connectedChecked)
		connectItem.SetEnabled(connectEnabled)
		connectItem.OnClick(func(*application.Context) {
			switch state.Status {
			case vpn.StatusConnected:
				runAsync("disconnect", vpnService.Disconnect)
			case vpn.StatusConnecting:
				runAsync("cancel", func(context.Context) error { return vpnService.Cancel() })
			case vpn.StatusDisconnected:
				if selectedID != "" {
					runAsync("connect", func(ctx context.Context) error {
						return vpnService.Connect(ctx, selectedID)
					})
				}
			}
		})

		menu.AddSeparator()
		updMenuItem := buildTrayUpdateMenuItem(updState, skippedVersion, updNotice)
		updateItem := menu.Add(updMenuItem.label)
		updateItem.SetEnabled(updMenuItem.enabled)
		switch updMenuItem.action {
		case trayActionCheck:
			updateItem.OnClick(func(*application.Context) {
				if checkUpdate != nil {
					checkUpdate()
				}
			})
		case trayActionOpen:
			updateItem.OnClick(func(*application.Context) {
				if openUpdater != nil {
					openUpdater()
				}
			})
		}
		quitItem := menu.Add("退出")
		quitItem.SetAccelerator("CmdOrCtrl+q")
		quitItem.OnClick(func(*application.Context) { wailsApp.Quit() })
		tray.SetMenu(menu)
	}

	loadSnapshot := func() (vpn.State, []profile.Profile, string, update.State, string, trayCheckNotice) {
		state := vpnService.State()
		profiles, err := profileStore.List()
		if err != nil {
			slog.Warn("菜单栏读取连接配置失败", "error", err)
		}
		selectedID := t.syncSelectedProfileID(state, profiles)
		var updState update.State
		if getUpdateState != nil {
			updState = getUpdateState()
		}
		skippedVersion := ""
		if settings, err := profileStore.GetSettings(); err == nil {
			skippedVersion = settings.SkippedUpdateVersion
		}
		updNotice := trayNoticeNone
		if getUpdateNotice != nil {
			updNotice = getUpdateNotice()
		}
		return state, profiles, selectedID, updState, skippedVersion, updNotice
	}

	t.mu.Lock()
	t.rebuild = func() {
		state, profiles, selectedID, updState, skippedVersion, updNotice := loadSnapshot()
		application.InvokeAsync(func() {
			applyMenu(state, profiles, selectedID, updState, skippedVersion, updNotice)
		})
	}
	t.mu.Unlock()

	// 事件循环尚未启动，首次构建需同步执行；待平台事件循环启动后再开放异步派发。
	state, profiles, selectedID, updState, skippedVersion, updNotice := loadSnapshot()
	applyMenu(state, profiles, selectedID, updState, skippedVersion, updNotice)

	wailsApp.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		t.markReady()
	})
}

func resolveSelectedProfileID(state vpn.State, profiles []profile.Profile, currentID string) string {
	if hasProfile(profiles, state.ProfileID) {
		return state.ProfileID
	}
	if hasProfile(profiles, currentID) {
		return currentID
	}
	if len(profiles) > 0 {
		return profiles[0].ID
	}
	return ""
}

func hasProfile(profiles []profile.Profile, id string) bool {
	if id == "" {
		return false
	}
	for _, p := range profiles {
		if p.ID == id {
			return true
		}
	}
	return false
}

func trayConnectState(state vpn.State, selectedProfileID string) (checked bool, enabled bool) {
	checked = state.Status == vpn.StatusConnected || state.Status == vpn.StatusConnecting
	enabled = state.Status != vpn.StatusDisconnecting && (checked || selectedProfileID != "")
	return checked, enabled
}
