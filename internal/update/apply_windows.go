//go:build windows

package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"tunnelkit/internal/privilege"
)

func applyPlatformUpdate(ctx context.Context, archivePath string, _ ProgressFunc) (func() error, error) {
	selfExe, err := ResolveExecutablePath()
	if err != nil {
		return nil, fmt.Errorf("定位当前可执行文件失败: %w", err)
	}
	targetDir := filepath.Dir(selfExe)

	mode := CurrentInstallMode()
	switch strings.ToLower(filepath.Ext(archivePath)) {
	case ".exe":
		if mode != InstallModeWindowsInstaller {
			return nil, ErrSelfUpdateNotReady
		}
		return applyWindowsInstallerUpdate(ctx, archivePath, targetDir, os.TempDir(), os.Getpid(), privilege.StartElevatedWindows)
	case ".zip":
		if mode != InstallModeInPlace {
			return nil, ErrSelfUpdateNotReady
		}
		return applyWindowsPortableZipUpdate(archivePath, targetDir)
	default:
		return nil, fmt.Errorf("不支持的 Windows 更新包格式: %s", filepath.Base(archivePath))
	}
}

func applyWindowsInstallerUpdate(
	ctx context.Context,
	archivePath, targetDir, tempDir string,
	parentPID int,
	launchElevated func(ctx context.Context, file, parameters, directory string) error,
) (func() error, error) {
	args, err := buildWindowsInstallerArgs(parentPID, targetDir)
	if err != nil {
		return nil, fmt.Errorf("准备安装程序参数失败: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	installerDir, err := os.MkdirTemp(tempDir, installerTempDirPrefix)
	if err != nil {
		return nil, fmt.Errorf("准备安装程序目录失败: %w", err)
	}
	stagedSetup := filepath.Join(installerDir, filepath.Base(archivePath))
	if err := retryReplaceOnTransient(func() error {
		return os.Rename(archivePath, stagedSetup)
	}); err != nil {
		_ = os.RemoveAll(installerDir)
		return nil, fmt.Errorf("准备安装程序失败: %w", err)
	}

	restore := func() {
		_ = retryReplaceOnTransient(func() error {
			return os.Rename(stagedSetup, archivePath)
		})
		_ = os.RemoveAll(installerDir)
	}

	// 使用受保护的 targetDir 作为提权安装程序工作目录，避免从普通用户可写的临时目录解析相对路径或 DLL。
	if err := launchElevated(ctx, stagedSetup, args, targetDir); err != nil {
		restore()
		if errors.Is(err, privilege.ErrCancelled) {
			return nil, ErrElevationCancelled
		}
		return nil, fmt.Errorf("启动安装程序失败: %w", err)
	}

	// 安装程序已提权接管升级并在完成后通过 LaunchAsDesktopUser 降权拉起新版，
	// 主进程只需正常进入 StageRestarting 并优雅退出，由 NSIS 等待 PID 释放后覆盖文件。
	return func() error { return nil }, nil
}

func applyWindowsPortableZipUpdate(archivePath, targetDir string) (func() error, error) {
	stageDir, err := os.MkdirTemp("", "tunnelkit-win-stage-*")
	if err != nil {
		return nil, fmt.Errorf("创建解压临时目录失败: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(stageDir)
	}()

	required := map[string]os.FileMode{
		"tunnelkit.exe":        0o755,
		"tunnelkit-helper.exe": 0o755,
		"wintun.dll":           0o644,
	}
	if err := ExtractZipTargets(archivePath, stageDir, required); err != nil {
		return nil, err
	}

	files := []string{"tunnelkit.exe", "tunnelkit-helper.exe", "wintun.dll"}
	if err := ReplaceFilesWithBackup(stageDir, targetDir, files, 0o755, false); err != nil {
		return nil, fmt.Errorf("替换应用文件失败: %w", err)
	}
	// tunnelkit.exe.old 仍被当前运行进程映像占用，留待重启后由 CleanDirectoryBackups 清理；
	// 其余未锁定的辅助组件备份立即删除，避免便携版目录残留多余 .old 文件。
	removeUnlockedWindowsBackups(targetDir, []string{"tunnelkit-helper.exe", "wintun.dll"})

	targetExe := filepath.Join(targetDir, "tunnelkit.exe")
	restart := func() error {
		return startDetachedProcess(targetExe, targetDir, restartArguments())
	}
	return restart, nil
}

func removeUnlockedWindowsBackups(targetDir string, names []string) {
	for _, name := range names {
		if _, err := os.Lstat(filepath.Join(targetDir, name)); err == nil {
			oldPath := filepath.Join(targetDir, name+".old")
			_ = retryReplaceOnTransient(func() error {
				return removeIfExists(oldPath)
			})
		}
	}
}

func startDetachedProcess(exePath, workDir string, args []string) error {
	cmd := exec.Command(exePath, args...)
	cmd.Dir = workDir
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags:    syscall.CREATE_NEW_PROCESS_GROUP,
		NoInheritHandles: true,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动新版本应用失败: %w", err)
	}
	_ = cmd.Process.Release()
	return nil
}
