package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	StageDownloading = "downloading"
	StageVerifying   = "verifying"
	StageReady       = "ready"
	StageInstalling  = "installing"
	StageRestarting  = "restarting"
)

// Progress 表示应用内自更新的实时阶段与进度。
type Progress struct {
	Stage           string `json:"stage"`
	DownloadedBytes int64  `json:"downloadedBytes"`
	TotalBytes      int64  `json:"totalBytes"`
	Percent         int    `json:"percent"`
	Message         string `json:"message"`
}

// ProgressFunc 用于接收自更新过程中的状态与进度通知。
type ProgressFunc func(Progress)

// ApplierFunc 将已通过 SHA-256 校验的安装包应用到当前系统，并返回重启新进程的函数。
type ApplierFunc func(ctx context.Context, archivePath string, report ProgressFunc) (restart func() error, err error)

type stagedUpdate struct {
	info        Info
	tmpDir      string
	archivePath string
	expectedSHA string
	size        int64
}

// Download 执行阶段一：下载更新包并校验 SHA-256，完成后保留在私有临时目录等待安装。
// 下载阶段不中断活跃 VPN 连接，且进入校验前可通过 CancelDownload 取消。
func (c *Checker) Download(ctx context.Context, onProgress ProgressFunc) (Info, error) {
	dlCtx, err := c.beginUpdateWithDownloadCancel(ctx)
	if err != nil {
		return Info{}, err
	}
	staged, err := c.ensureStaged(dlCtx, c.makeReporter(onProgress))
	finished := c.finishUpdate(false, false)
	if err != nil {
		return Info{}, err
	}
	if finished.Phase != PhaseReady {
		return Info{}, ErrUpdateNotReady
	}
	ready := readyProgress(staged.size)
	if c.progressListener != nil {
		c.progressListener(ready)
	}
	if onProgress != nil {
		onProgress(ready)
	}
	return staged.info, nil
}

// CancelDownload 取消正在进行的更新包下载；未处于下载阶段或已进入校验/安装临界区时返回 false。
func (c *Checker) CancelDownload() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cancelDownloadLocked()
}

func (c *Checker) cancelDownloadLocked() bool {
	if c.downloadCancel == nil || c.installing || (c.lastProgress != nil && c.lastProgress.Stage == StageVerifying) {
		return false
	}
	c.downloadCancel()
	c.downloadCancel = nil
	return true
}

// HasStagedUpdate 返回当前是否已有已下载校验的待安装更新包。
func (c *Checker) HasStagedUpdate() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.staged != nil
}

// CleanupStaged 清理尚未安装的暂存更新目录，通常在应用退出前调用。
func (c *Checker) CleanupStaged() {
	c.CancelDownload()
	c.mu.Lock()
	if c.updateDone != nil || c.staged == nil {
		c.mu.Unlock()
		return
	}
	tmpDir := c.staged.tmpDir
	c.staged = nil
	snap, listener := c.commitStateLocked()
	c.mu.Unlock()
	if tmpDir != "" {
		_ = os.RemoveAll(tmpDir)
	}
	dispatchState(snap, listener)
}

// InstallAndRestart 执行阶段二：对已暂存更新包做二次 SHA-256 校验、断开 VPN、原地替换并重启。
// 若管理员授权被取消或替换前失败，将保留已校验的暂存包以便用户直接重试而无需重新下载。
func (c *Checker) InstallAndRestart(ctx context.Context) error {
	staged, err := c.beginInstall()
	if err != nil {
		return err
	}
	prepared, restarting := false, false
	defer func() { c.finishUpdate(prepared, restarting) }()

	report := c.makeReporter(nil)
	restartFn, err := c.runStagedInstall(ctx, staged, report, &prepared)
	if err != nil {
		return err
	}
	err = c.invokeRestart(restartFn)
	restarting = err == nil
	return err
}

// Apply 兼容单步入口：下载、校验 SHA-256 并执行平台原地更新，返回重启新进程的函数。
func (c *Checker) Apply(ctx context.Context, onProgress ProgressFunc) (func() error, error) {
	dlCtx, err := c.beginUpdateWithDownloadCancel(ctx)
	if err != nil {
		return nil, err
	}
	prepared := false
	defer func() { c.finishUpdate(prepared, false) }()

	report := c.makeReporter(onProgress)
	staged, err := c.ensureStaged(dlCtx, report)
	if err != nil {
		return nil, err
	}
	if err := c.enterInstall(dlCtx); err != nil {
		return nil, err
	}
	return c.runStagedInstall(ctx, staged, report, &prepared)
}

// ApplyAndRestart 兼容单步入口：若尚未下载则先下载校验，随后执行安装并重启。
func (c *Checker) ApplyAndRestart(ctx context.Context) error {
	dlCtx, err := c.beginUpdateWithDownloadCancel(ctx)
	if err != nil {
		return err
	}
	prepared, restarting := false, false
	defer func() { c.finishUpdate(prepared, restarting) }()

	report := c.makeReporter(nil)
	staged, err := c.ensureStaged(dlCtx, report)
	if err != nil {
		return err
	}
	if err := c.enterInstall(dlCtx); err != nil {
		return err
	}
	restartFn, err := c.runStagedInstall(ctx, staged, report, &prepared)
	if err != nil {
		return err
	}
	err = c.invokeRestart(restartFn)
	restarting = err == nil
	return err
}

func (c *Checker) invokeRestart(restartFn func() error) error {
	if c.restartHandler != nil {
		return c.restartHandler(restartFn)
	}
	if restartFn != nil {
		return restartFn()
	}
	return nil
}

func (c *Checker) beginUpdateWithDownloadCancel(ctx context.Context) (context.Context, error) {
	c.mu.Lock()
	if c.updateDone != nil || c.closing || c.restarting {
		c.mu.Unlock()
		return nil, ErrUpdateInProgress
	}
	dlCtx, cancel := context.WithCancel(ctx)
	if c.cachedInfo != nil {
		c.activeInfo = new(*c.cachedInfo)
	}
	c.updateDone = make(chan struct{})
	c.downloadCancel = cancel
	snap, listener := c.commitStateLocked()
	c.mu.Unlock()
	dispatchState(snap, listener)
	return dlCtx, nil
}

func (c *Checker) beginInstall() (stagedUpdate, error) {
	c.mu.Lock()
	if c.updateDone != nil || c.closing || c.restarting {
		c.mu.Unlock()
		return stagedUpdate{}, ErrUpdateInProgress
	}
	if c.staged == nil || (c.cachedInfo != nil && !c.stagedMatchesLocked(*c.cachedInfo)) {
		c.mu.Unlock()
		return stagedUpdate{}, ErrUpdateNotReady
	}
	staged := *c.staged
	c.activeInfo = new(staged.info)
	c.updateDone = make(chan struct{})
	c.installing = true
	snap, listener := c.commitStateLocked()
	c.mu.Unlock()
	dispatchState(snap, listener)
	return staged, nil
}

// enterInstall 将单步更新从可取消下载切换到安装临界区。
func (c *Checker) enterInstall(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing || ctx.Err() != nil {
		return ErrUpdateCancelled
	}
	if c.cachedInfo != nil && !c.stagedMatchesLocked(*c.cachedInfo) {
		return ErrUpdateNotReady
	}
	c.installing = true
	return nil
}

func (c *Checker) finishUpdate(prepared, restarting bool) State {
	if prepared && c.updateFinishedHook != nil {
		c.updateFinishedHook(restarting)
	}
	var obsoleteTmpDir string
	c.mu.Lock()
	if c.downloadCancel != nil {
		c.downloadCancel()
		c.downloadCancel = nil
	}
	c.installing = false
	c.restarting = restarting
	if !restarting {
		c.activeInfo = nil
		c.lastProgress = nil
	}
	if c.staged != nil && c.cachedInfo != nil && !c.stagedMatchesLocked(*c.cachedInfo) {
		obsoleteTmpDir = c.staged.tmpDir
		c.staged = nil
	}
	close(c.updateDone)
	c.updateDone = nil
	snap, listener := c.commitStateLocked()
	c.mu.Unlock()
	if obsoleteTmpDir != "" {
		_ = os.RemoveAll(obsoleteTmpDir)
	}
	dispatchState(snap, listener)
	return snap
}

func (c *Checker) snapshotStaged() (stagedUpdate, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.staged == nil {
		return stagedUpdate{}, false
	}
	return *c.staged, true
}

func (c *Checker) discardStaged(tmpDir string) {
	c.mu.Lock()
	if c.staged != nil && (tmpDir == "" || c.staged.tmpDir == tmpDir) {
		tmpDir = c.staged.tmpDir
		c.staged = nil
	}
	c.mu.Unlock()
	if tmpDir != "" {
		_ = os.RemoveAll(tmpDir)
	}
}

func (c *Checker) resolveInstallableInfo(ctx context.Context) (Info, string, error) {
	c.mu.Lock()
	var info Info
	var hasCached bool
	if c.cachedInfo != nil && c.cachedInfo.CanSelfUpdate {
		info = *c.cachedInfo
		hasCached = true
	}
	c.mu.Unlock()

	if !hasCached {
		checked, err := c.Check(ctx)
		if err != nil {
			return Info{}, "", err
		}
		info = checked
	}

	if !info.HasUpdate || !info.CanSelfUpdate || info.AssetURL == "" || info.AssetName == "" {
		return Info{}, "", ErrSelfUpdateNotReady
	}
	expectedSum, ok := ParseSHA256Digest(info.AssetSHA256)
	if !ok {
		return Info{}, "", ErrSelfUpdateNotReady
	}
	validateURL := c.assetURLValidator
	if validateURL == nil {
		validateURL = IsValidAssetDownloadURL
	}
	if !validateURL(info.AssetURL, "v"+info.LatestVersion, info.AssetName) {
		return Info{}, "", ErrSelfUpdateNotReady
	}
	return info, expectedSum, nil
}

func (c *Checker) ensureStaged(ctx context.Context, report ProgressFunc) (stagedUpdate, error) {
	info, expectedSum, err := c.resolveInstallableInfo(ctx)
	if err != nil {
		return stagedUpdate{}, updateDownloadError(err)
	}

	c.setActiveRelease(info)
	if err := ctx.Err(); err != nil {
		return stagedUpdate{}, updateDownloadError(err)
	}

	// 若磁盘已有同版本暂存包，重新核验 SHA-256 通过后直接复用，避免重复下载。
	if existing, ok := c.snapshotStaged(); ok {
		if existing.info.LatestVersion == info.LatestVersion &&
			existing.info.AssetName == info.AssetName &&
			strings.EqualFold(existing.expectedSHA, expectedSum) {
			if err := verifyFileSHA256(existing.archivePath, expectedSum); err == nil {
				return existing, nil
			}
		}
		c.discardStaged(existing.tmpDir)
	}

	tmpDir, err := os.MkdirTemp("", "tunnelkit-update-*")
	if err != nil {
		return stagedUpdate{}, fmt.Errorf("创建更新临时目录失败: %w", err)
	}

	archivePath := filepath.Join(tmpDir, filepath.Base(info.AssetName))
	retain := false
	defer func() {
		if !retain {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	downloaded, err := c.downloadAndVerify(ctx, info, expectedSum, archivePath, report)
	if err != nil {
		return stagedUpdate{}, updateDownloadError(err)
	}

	size := max(downloaded, info.AssetSize)
	staged := stagedUpdate{
		info:        info,
		tmpDir:      tmpDir,
		archivePath: archivePath,
		expectedSHA: expectedSum,
		size:        size,
	}

	var prevTmpDir string
	c.mu.Lock()
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return stagedUpdate{}, updateDownloadError(err)
	}
	if c.staged != nil && c.staged.tmpDir != tmpDir {
		prevTmpDir = c.staged.tmpDir
	}
	c.staged = &staged
	retain = true
	c.mu.Unlock()
	if prevTmpDir != "" {
		_ = os.RemoveAll(prevTmpDir)
	}
	return staged, nil
}

func updateDownloadError(err error) error {
	if errors.Is(err, context.Canceled) {
		return ErrUpdateCancelled
	}
	return err
}

func (c *Checker) runStagedInstall(
	ctx context.Context,
	staged stagedUpdate,
	report ProgressFunc,
	prepared *bool,
) (func() error, error) {
	report(Progress{
		Stage:           StageInstalling,
		DownloadedBytes: staged.size,
		TotalBytes:      staged.size,
		Percent:         100,
		Message:         "正在安装更新…",
	})

	// 防 TOCTOU：真正执行停机与替换前静默复验暂存归档 SHA-256，不倒退进度文案。
	if err := verifyFileSHA256(staged.archivePath, staged.expectedSHA); err != nil {
		c.discardStaged(staged.tmpDir)
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrUpdateNotReady
		}
		return nil, err
	}

	if c.preUpdateHook != nil {
		if err := c.preUpdateHook(ctx); err != nil {
			return nil, err
		}
		*prepared = true
	}

	installReport := func(p Progress) {
		if p.Stage == "" {
			p.Stage = StageInstalling
		}
		if p.TotalBytes <= 0 {
			p.DownloadedBytes = staged.size
			p.TotalBytes = staged.size
		}
		if p.Percent <= 0 {
			p.Percent = 100
		}
		report(p)
	}

	applier := c.applier
	if applier == nil {
		applier = applyPlatformUpdate
	}
	restartFn, err := applier(ctx, staged.archivePath, installReport)
	if err != nil {
		return nil, err
	}

	c.discardStaged(staged.tmpDir)
	report(Progress{
		Stage:           StageRestarting,
		DownloadedBytes: staged.size,
		TotalBytes:      staged.size,
		Percent:         100,
		Message:         "正在重启应用…",
	})
	return restartFn, nil
}
