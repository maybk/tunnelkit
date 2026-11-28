package api

import (
	"context"

	"tunnelkit/internal/update"
)

// UpdateInfo 表示版本更新检查结果。
type UpdateInfo = update.Info

// UpdateState 表示版本更新检查与自更新状态机快照。
type UpdateState = update.State

// UpdateAPI 暴露版本更新状态、独立更新窗口触发与两段式自更新接口。
type UpdateAPI struct {
	checker    *update.Checker
	openWindow func()
}

func NewUpdateAPI(checker *update.Checker, openWindow func()) *UpdateAPI {
	if checker == nil {
		checker = update.NewChecker("")
	}
	return &UpdateAPI{
		checker:    checker,
		openWindow: openWindow,
	}
}

// State 返回当前版本检查与自更新状态快照。
func (a *UpdateAPI) State() UpdateState {
	return a.checker.State()
}

// OpenWindow 按需创建或前置聚焦独立更新窗口。
func (a *UpdateAPI) OpenWindow() {
	if a.openWindow != nil {
		a.openWindow()
	}
}

// Check 检查 GitHub Releases 最新正式版本（优先使用加速源，失败时自动回退官方直连源）。
func (a *UpdateAPI) Check(ctx context.Context) (UpdateInfo, error) {
	return a.checker.Check(ctx)
}

// Download 下载并校验最新正式版更新安装包；使用 WithoutCancel，中止请显式调用 Cancel。
func (a *UpdateAPI) Download(ctx context.Context) error {
	_, err := a.checker.Download(context.WithoutCancel(ctx), nil)
	return err
}

// Cancel 取消进行中的更新安装包下载并清理临时文件；未处于下载阶段时返回 false。
func (a *UpdateAPI) Cancel() bool {
	return a.checker.CancelDownload()
}

// Install 对已下载的更新包二次校验 SHA-256、断开活动 VPN、原地替换组件并自动重启应用。
// 使用 WithoutCancel，避免窗口关闭或调用上下文结束中断安装与回滚临界区。
func (a *UpdateAPI) Install(ctx context.Context) error {
	return a.checker.InstallAndRestart(context.WithoutCancel(ctx))
}
