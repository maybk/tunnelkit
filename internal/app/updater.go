package app

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"tunnelkit/internal/profile"
	"tunnelkit/internal/update"
	"tunnelkit/internal/vpn"
)

const (
	autoUpdateCheckDelay    = 3 * time.Second
	trayCheckNoticeDuration = 5 * time.Second
)

func newUpdater(
	version string,
	vpnService *vpn.Service,
	getApp func() *application.App,
	onRestarting func(),
) *update.Checker {
	return update.NewChecker(
		version,
		update.WithSelfUpdateCapable(update.CanInstallCurrentProcess()),
		update.WithPreUpdateHook(func(ctx context.Context) error {
			// 异常态也可能保留辅助会话，安装前必须确认停止与网络恢复完成，并进入维护门禁。
			return vpnService.BeginUpdate(ctx)
		}),
		update.WithUpdateFinishedHook(func(restarting bool) {
			vpnService.EndUpdate(restarting)
			if restarting {
				if onRestarting != nil {
					onRestarting()
				}
				if wailsApp := getApp(); wailsApp != nil {
					go wailsApp.Quit()
				}
			}
		}),
	)
}

// updateStateBridge 将更新状态广播至前端，维护已忽略版本与托盘检查瞬态回执，
// 并仅在托盘展示文案、可用态或动作实际变化时触发菜单重建。
type updateStateBridge struct {
	mu             sync.Mutex
	lastRev        uint64
	lastState      update.State
	skippedVersion string
	settingsRev    uint64
	notice         trayCheckNotice
	noticeGen      uint64
	noticeTimer    *time.Timer
	lastItem       trayUpdateMenuItem
	emit           func(update.State)
	refreshTray    func()
}

func newUpdateStateBridge(
	initial update.State,
	initialSkipped string,
	initialSettingsRev uint64,
	emit func(update.State),
	refreshTray func(),
) *updateStateBridge {
	return &updateStateBridge{
		lastRev:        initial.Revision,
		lastState:      initial,
		skippedVersion: initialSkipped,
		settingsRev:    initialSettingsRev,
		lastItem:       buildTrayUpdateMenuItem(initial, initialSkipped, trayNoticeNone),
		emit:           emit,
		refreshTray:    refreshTray,
	}
}

func (b *updateStateBridge) Notice() trayCheckNotice {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.notice
}

func (b *updateStateBridge) clearNoticeLocked() {
	b.noticeGen++
	b.notice = trayNoticeNone
	if b.noticeTimer != nil {
		b.noticeTimer.Stop()
		b.noticeTimer = nil
	}
}

func (b *updateStateBridge) HandleState(state update.State) {
	b.mu.Lock()
	if state.Revision < b.lastRev {
		b.mu.Unlock()
		return
	}
	b.lastRev = state.Revision
	b.lastState = state
	// 新一轮检查或进入更新流程后立即清理旧的托盘瞬态回执。
	switch state.Phase {
	case update.PhaseChecking,
		update.PhaseAvailable,
		update.PhaseDownloading,
		update.PhaseVerifying,
		update.PhaseReady,
		update.PhaseInstalling:
		b.clearNoticeLocked()
	}
	nextItem := buildTrayUpdateMenuItem(state, b.skippedVersion, b.notice)
	trayChanged := nextItem != b.lastItem
	if trayChanged {
		b.lastItem = nextItem
	}
	b.mu.Unlock()

	if b.emit != nil {
		b.emit(state)
	}
	if trayChanged && b.refreshTray != nil {
		b.refreshTray()
	}
}

func (b *updateStateBridge) SyncSkipped(skippedVersion string, revision uint64) {
	b.mu.Lock()
	if revision <= b.settingsRev {
		b.mu.Unlock()
		return
	}
	b.settingsRev = revision
	b.skippedVersion = skippedVersion
	nextItem := buildTrayUpdateMenuItem(b.lastState, b.skippedVersion, b.notice)
	trayChanged := nextItem != b.lastItem
	if trayChanged {
		b.lastItem = nextItem
	}
	b.mu.Unlock()

	if trayChanged && b.refreshTray != nil {
		b.refreshTray()
	}
}

func (b *updateStateBridge) canShowNoticeLocked() bool {
	switch b.lastState.Phase {
	case update.PhaseIdle, update.PhaseUpToDate, update.PhaseFailed:
		return true
	case update.PhaseAvailable:
		version := ""
		if b.lastState.Info != nil {
			version = b.lastState.Info.LatestVersion
		}
		return isVersionSkipped(version, b.skippedVersion)
	default:
		return false
	}
}

// ShowTrayNotice 在托盘菜单短暂展示主动检查结果回执，到期后自动恢复为「检查更新…」。
func (b *updateStateBridge) ShowTrayNotice(notice trayCheckNotice, duration time.Duration) {
	b.mu.Lock()
	if notice != trayNoticeNone && !b.canShowNoticeLocked() {
		b.mu.Unlock()
		return
	}
	b.clearNoticeLocked()
	b.notice = notice
	gen := b.noticeGen
	if notice != trayNoticeNone && duration > 0 {
		b.noticeTimer = time.AfterFunc(duration, func() {
			b.expireNotice(gen)
		})
	}
	nextItem := buildTrayUpdateMenuItem(b.lastState, b.skippedVersion, b.notice)
	trayChanged := nextItem != b.lastItem
	if trayChanged {
		b.lastItem = nextItem
	}
	b.mu.Unlock()

	if trayChanged && b.refreshTray != nil {
		b.refreshTray()
	}
}

func (b *updateStateBridge) expireNotice(gen uint64) {
	b.mu.Lock()
	if b.noticeGen != gen {
		b.mu.Unlock()
		return
	}
	b.notice = trayNoticeNone
	b.noticeTimer = nil
	nextItem := buildTrayUpdateMenuItem(b.lastState, b.skippedVersion, b.notice)
	trayChanged := nextItem != b.lastItem
	if trayChanged {
		b.lastItem = nextItem
	}
	b.mu.Unlock()

	if trayChanged && b.refreshTray != nil {
		b.refreshTray()
	}
}

// Stop 清理未到期的托盘回执计时器，避免应用退出阶段残留定时回调。
func (b *updateStateBridge) Stop() {
	b.mu.Lock()
	b.clearNoticeLocked()
	b.mu.Unlock()
}

// runTrayUpdateCheck 执行托盘主动检查：发现新版本时直接打开独立更新窗口，
// 无更新或失败时保持静默不弹窗，仅通过托盘菜单短暂回执结果。
func runTrayUpdateCheck(
	ctx context.Context,
	check func(context.Context) (update.Info, error),
	openWindow func(),
	showNotice func(trayCheckNotice),
) {
	info, err := check(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		slog.Debug("菜单栏检查更新未成功", "error", err)
		if showNotice != nil {
			showNotice(trayNoticeFailed)
		}
		return
	}
	if info.HasUpdate {
		if openWindow != nil {
			openWindow()
		}
		return
	}
	if showNotice != nil {
		showNotice(trayNoticeUpToDate)
	}
}

// startAutoUpdateCheck 启动后在后台静默检查新版本，仅更新托盘与界面提示状态，绝不主动弹窗打扰。
func startAutoUpdateCheck(
	ctx context.Context,
	profileStore *profile.Store,
	checker *update.Checker,
) {
	go runAutoUpdateCheck(
		ctx,
		autoUpdateCheckDelay,
		profileStore.GetSettings,
		func() bool { return checker.State().Phase != update.PhaseIdle },
		checker.Check,
	)
}

func runAutoUpdateCheck(
	ctx context.Context,
	delay time.Duration,
	getSettings func() (profile.AppSettings, error),
	alreadyHandled func() bool,
	check func(context.Context) (update.Info, error),
) {
	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	} else if ctx.Err() != nil {
		return
	}

	if alreadyHandled != nil && alreadyHandled() {
		return
	}

	settings, err := getSettings()
	if err != nil {
		slog.Warn("读取自动更新设置失败，已跳过本次启动检查", "error", err)
		return
	}
	if !settings.AutoCheckUpdate {
		return
	}

	if _, err := check(ctx); err != nil {
		slog.Debug("启动静默检查更新未成功", "error", err)
	}
}
