// Package app 负责将 Wails 运行时、桌面窗口、菜单栏与领域服务装配起来。
package app

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"tunnelkit/internal/api"
	"tunnelkit/internal/migration"
	"tunnelkit/internal/profile"
	"tunnelkit/internal/storage"
	"tunnelkit/internal/update"
	"tunnelkit/internal/vpn"
)

const (
	ApplicationName      = "TunnelKit"
	ApplicationID        = "com.tunnelkit.app"
	EventVPNState        = "vpn:state"
	EventUpdateState     = "update:state"
	EventSettingsChanged = "settings:changed"
)

func init() {
	application.RegisterEvent[vpn.State](EventVPNState)
	application.RegisterEvent[update.State](EventUpdateState)
	application.RegisterEvent[profile.AppSettings](EventSettingsChanged)
}

func loadVersion(assets fs.FS) (string, error) {
	raw, err := fs.ReadFile(assets, "build/config.yml")
	if err != nil {
		return "", fmt.Errorf("读取应用版本配置失败: %w", err)
	}
	inInfo := false
	for line := range strings.SplitSeq(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			inInfo = strings.HasPrefix(trimmed, "info:")
			continue
		}
		if inInfo && strings.HasPrefix(trimmed, "version:") {
			rest, _, _ := strings.Cut(strings.TrimPrefix(trimmed, "version:"), "#")
			version := strings.Trim(strings.TrimSpace(rest), `"'`)
			if version != "" {
				return version, nil
			}
		}
	}
	return "", errors.New("build/config.yml 缺少 info.version")
}

// Run 装配领域服务、Wails 应用、主窗口与菜单栏，并阻塞运行直到应用退出。
func Run(assets embed.FS) error {
	version, err := loadVersion(assets)
	if err != nil {
		return err
	}
	icons, err := loadIcons(assets)
	if err != nil {
		return err
	}
	frontendFS, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		frontendFS = assets
	}

	rootDir, err := storage.DefaultRoot()
	if err != nil {
		return fmt.Errorf("初始化数据目录失败: %w", err)
	}
	if err := storage.PrepareRoot(rootDir); err != nil {
		slog.Warn("收紧数据根目录权限失败", "error", err)
	}
	if report, migErr := migration.Run(rootDir); migErr != nil {
		slog.Warn(
			"本地数据无感迁移存在告警",
			"moved", report.Moved,
			"conflicts", report.Conflicts,
			"key_migrated", report.KeyMigrated,
			"upgraded_envelopes", report.UpgradedEnvelopes,
			"error", migErr,
		)
	} else if len(report.Conflicts) > 0 {
		slog.Warn(
			"检测到旧版与新版数据文件并存，已保留新版文件并跳过冲突项",
			"moved", report.Moved,
			"conflicts", report.Conflicts,
			"key_migrated", report.KeyMigrated,
			"upgraded_envelopes", report.UpgradedEnvelopes,
		)
	} else if report.HasActivity() {
		slog.Info(
			"已完成本地数据无感迁移",
			"moved", report.Moved,
			"key_migrated", report.KeyMigrated,
			"upgraded_envelopes", report.UpgradedEnvelopes,
		)
	}

	if err := storage.HardenExistingLayout(rootDir); err != nil {
		slog.Warn("收紧本地存储目录与文件权限失败", "error", err)
	}

	profileStore := profile.NewStore(rootDir)
	if err := profileStore.RecoverPendingBackup(); err != nil {
		slog.Warn("恢复未完成的备份导入事务失败", "error", err)
	}
	vpnService := vpn.NewService(rootDir, profileStore, vpn.NewDefaultLauncher())

	var (
		mainWindow application.Window
		wailsApp   *application.App
		updaterWin *updaterWindow
	)
	appCtx, cancelApp := context.WithCancel(context.Background())
	tray := &trayController{}
	getApp := func() *application.App { return wailsApp }
	initialSettings := profile.DefaultSettings()
	if settings, settingsErr := profileStore.GetSettings(); settingsErr == nil {
		initialSettings = settings
	} else {
		slog.Warn("读取应用设置失败，已使用默认设置启动应用", "error", settingsErr)
	}

	updater := newUpdater(version, vpnService, getApp, func() {
		updaterWin.AllowClose()
	})
	updaterWin = newUpdaterWindow(getApp, profileStore, updater)
	updateBridge := newUpdateStateBridge(
		updater.State(),
		initialSettings.SkippedUpdateVersion,
		initialSettings.Revision,
		func(state update.State) {
			if app := getApp(); app != nil {
				app.Event.Emit(EventUpdateState, state)
			}
		},
		tray.refresh,
	)
	updater.SetStateListener(updateBridge.HandleState)
	checkUpdateFromTray := func() {
		go runTrayUpdateCheck(appCtx, updater.Check, updaterWin.Open, func(notice trayCheckNotice) {
			updateBridge.ShowTrayNotice(notice, trayCheckNoticeDuration)
		})
	}
	systemAPI := api.NewSystemAPI(version, rootDir)
	updateAPI := api.NewUpdateAPI(updater, updaterWin.Open)
	profileAPI := api.NewProfileAPI(profileStore, vpnService, tray.refresh, func(settings profile.AppSettings) {
		updateBridge.SyncSkipped(settings.SkippedUpdateVersion, settings.Revision)
		if app := getApp(); app != nil {
			app.Event.Emit(EventSettingsChanged, settings)
		}
	})

	quitter := &quitGuard{
		stop: func(ctx context.Context) error {
			resume, err := updater.PrepareQuit(ctx)
			if err != nil {
				return fmt.Errorf("等待更新结束: %w", err)
			}
			if err := vpnService.Shutdown(ctx); err != nil {
				resume()
				return fmt.Errorf("清理 VPN: %w", err)
			}
			return nil
		},
		quit: func() {
			updaterWin.AllowClose()
			wailsApp.Quit()
		},
		onError: func(err error) {
			slog.Error("退出前清理失败", "error", err)
			showMainWindow(mainWindow, icons.appIcon)
			wailsApp.Dialog.Error().SetTitle("无法退出 TunnelKit").SetMessage("应用尚未完成更新或 VPN 清理，请稍后重试退出。").AttachToWindow(mainWindow).Show()
		},
	}

	wailsApp = application.New(application.Options{
		Name:        ApplicationName,
		Description: "Fortinet SSL-VPN 桌面客户端",
		Icon:        icons.appIcon,
		LogLevel:    slog.LevelWarn,
		Services: []application.Service{
			application.NewService(profileAPI),
			application.NewService(api.NewVPNAPI(vpnService)),
			application.NewService(systemAPI),
			application.NewService(updateAPI),
		},
		Assets: application.AssetOptions{
			Handler:    application.AssetFileServerFS(frontendFS),
			Middleware: WithSecurityHeaders(nil),
		},
		KeyBindings: map[string]func(application.Window){
			"CmdOrCtrl+q": func(application.Window) { wailsApp.Quit() },
		},
		ShouldQuit: quitter.shouldQuit,
		OnShutdown: func() {
			cancelApp()
			updateBridge.Stop()
			updaterWin.AllowClose()
			updater.CleanupStaged()
			if err := shutdownVPN(vpnService); err != nil {
				slog.Error("关闭时保留未清理 VPN 会话", "error", err)
			}
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: ApplicationID,
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				showMainWindow(mainWindow, icons.appIcon)
			},
		},
		Mac:     macAppOptions(),
		Windows: windowsAppOptions(),
		Linux:   linuxAppOptions(),
	})

	mainWindow = createMainWindow(wailsApp, initialSettings.Theme)
	tray.init(trayDeps{
		app:             wailsApp,
		mainWindow:      mainWindow,
		vpnService:      vpnService,
		profileStore:    profileStore,
		icons:           icons,
		getUpdateState:  updater.State,
		getUpdateNotice: updateBridge.Notice,
		checkUpdate:     checkUpdateFromTray,
		openUpdater:     updaterWin.Open,
	})
	bindVPNListener(vpnService, tray.refresh, func(state vpn.State) {
		wailsApp.Event.Emit(EventVPNState, state)
	})

	wailsApp.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		go update.CleanupOldArtifacts()
		go vpnService.Recover(context.Background())
		startAutoUpdateCheck(appCtx, profileStore, updater)
	})
	wailsApp.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) {
		showMainWindow(mainWindow, icons.appIcon)
	})

	return wailsApp.Run()
}

func bindVPNListener(vpnService *vpn.Service, refreshTray func(), emit func(vpn.State)) {
	initialState := vpnService.State()
	var (
		mu            sync.Mutex
		lastStatus    = initialState.Status
		lastProfileID = initialState.ProfileID
	)
	vpnService.SetListener(func(state vpn.State) {
		mu.Lock()
		changed := state.Status != lastStatus || state.ProfileID != lastProfileID
		if changed {
			lastStatus = state.Status
			lastProfileID = state.ProfileID
		}
		mu.Unlock()
		if changed && refreshTray != nil {
			refreshTray()
		}
		if emit != nil {
			emit(state)
		}
	})
}

func macAppOptions() application.MacOptions {
	return application.MacOptions{
		ApplicationShouldTerminateAfterLastWindowClosed: false,
	}
}

func windowsAppOptions() application.WindowsOptions {
	return application.WindowsOptions{
		DisableQuitOnLastWindowClosed: true,
	}
}

func linuxAppOptions() application.LinuxOptions {
	return application.LinuxOptions{
		ApplicationID:                 ApplicationID,
		DisableQuitOnLastWindowClosed: true,
	}
}

func shutdownVPN(vpnService *vpn.Service) error {
	if vpnService == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return vpnService.Shutdown(ctx)
}
