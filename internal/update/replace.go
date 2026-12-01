package update

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	windowsReplaceMaxAttempts = 14
	windowsReplaceBaseDelay   = 20 * time.Millisecond
	windowsReplaceMaxDelay    = 250 * time.Millisecond
)

// ErrRollbackFailed 表示组件恢复未完成，禁止直接降级重试覆盖剩余备份。
var ErrRollbackFailed = errors.New("恢复原应用失败，已中止更新并保留原文件备份")

// ResolveExecutablePath 获取当前进程可执行文件的真实绝对路径（自动解析符号链接）。
func ResolveExecutablePath() (string, error) {
	selfExe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("定位当前可执行文件失败: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(selfExe); err == nil {
		selfExe = resolved
	}
	return selfExe, nil
}

// CleanupOldArtifacts 清理上次自更新在当前可执行文件同目录下遗留的备份文件。
func CleanupOldArtifacts() {
	selfExe, err := ResolveExecutablePath()
	if err != nil {
		return
	}
	CleanDirectoryBackups(filepath.Dir(selfExe))
	if bundlePath, ok := ResolveMacAppBundlePath(selfExe); ok {
		CleanMacBundleArtifacts(bundlePath)
	}
}

// CanInstallCurrentProcess 判断当前正在运行的进程安装形态是否支持原地自更新。
func CanInstallCurrentProcess() bool {
	selfExe, err := ResolveExecutablePath()
	if err != nil {
		return false
	}
	return CanInstallInPlace(runtime.GOOS, selfExe, os.Getenv("APPIMAGE"), os.Getenv("FLATPAK_ID"))
}

// CanInstallInPlace 判断给定的平台、可执行文件路径与环境变量是否支持原地自更新替换。
func CanInstallInPlace(goos, exePath, appImageEnv, flatpakEnv string) bool {
	cleaned := strings.TrimSpace(exePath)
	if cleaned == "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "darwin":
		bundlePath, ok := ResolveMacAppBundlePath(cleaned)
		if !ok {
			return false
		}
		norm := path.Clean(bundlePath)
		// 只读 DMG 挂载卷与 Gatekeeper App Translocation 路径不可原地覆盖。
		if strings.HasPrefix(norm, "/Volumes/") || strings.Contains(norm, "/AppTranslocation/") {
			return false
		}
		return true
	case "windows":
		return true
	case "linux":
		// AppImage 与 Flatpak 运行在只读容器/FUSE 挂载中，不支持按 tar.gz 原地替换。
		if strings.TrimSpace(appImageEnv) != "" || strings.TrimSpace(flatpakEnv) != "" {
			return false
		}
		norm := path.Clean(strings.ReplaceAll(cleaned, "\\", "/"))
		for _, prefix := range []string{
			"/usr/bin/",
			"/bin/",
			"/sbin/",
			"/usr/sbin/",
			"/snap/",
			"/nix/store/",
			"/app/",
			"/home/linuxbrew/",
		} {
			if strings.HasPrefix(norm, prefix) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// CleanDirectoryBackups 清理指定目录中的自更新备份文件（仅当主目标存在时删除对应 .old）。
func CleanDirectoryBackups(dir string) {
	for _, name := range []string{
		"tunnelkit.exe",
		"tunnelkit-helper.exe",
		"wintun.dll",
		"tunnelkit",
		"tunnelkit-helper",
	} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			_ = os.Remove(filepath.Join(dir, name+".old"))
		}
	}
}

// CleanMacBundleArtifacts 清理指定 macOS .app 同目录下遗留的自更新备份与暂存目录。
func CleanMacBundleArtifacts(bundlePath string) {
	if _, err := os.Lstat(bundlePath); err != nil {
		return
	}
	_ = os.RemoveAll(bundlePath + ".bak")
	_ = os.RemoveAll(bundlePath + ".new")
	_ = os.RemoveAll(bundlePath + ".stage")
	parentDir := filepath.Dir(bundlePath)
	stagePrefix := "." + filepath.Base(bundlePath) + ".stage-"
	entries, err := os.ReadDir(parentDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), stagePrefix) {
			_ = os.RemoveAll(filepath.Join(parentDir, entry.Name()))
		}
	}
}

// ReplaceFilesWithBackup 将 stageDir 中的文件原子替换到 targetDir（原文件先重命名为 .old，若中途失败自动逆序回滚）。
func ReplaceFilesWithBackup(stageDir, targetDir string, names []string, mode os.FileMode, removeBackup bool) error {
	var backedUp []string
	var replaced []string

	rollback := func() error {
		var rollbackErr error
		for _, name := range slices.Backward(replaced) {
			targetPath := filepath.Join(targetDir, name)
			if err := retryReplaceOnTransient(func() error {
				return removeIfExists(targetPath)
			}); err != nil {
				rollbackErr = errors.Join(rollbackErr, err)
			}
		}
		for _, name := range slices.Backward(backedUp) {
			oldPath := filepath.Join(targetDir, name+".old")
			dstPath := filepath.Join(targetDir, name)
			rollbackErr = errors.Join(rollbackErr, retryReplaceOnTransient(func() error {
				return os.Rename(oldPath, dstPath)
			}))
		}
		return rollbackErr
	}

	fail := func(cause error) error {
		if restoreErr := rollback(); restoreErr != nil {
			return errors.Join(ErrRollbackFailed, cause, restoreErr)
		}
		return cause
	}

	for _, name := range names {
		srcPath := filepath.Join(stageDir, name)
		dstPath := filepath.Join(targetDir, name)
		oldPath := dstPath + ".old"

		_, statErr := os.Lstat(dstPath)
		switch {
		case statErr == nil:
			// 仅当目标主文件存在时清理旧 .old，防止上次中断遗留的唯一备份被误删。
			if err := retryReplaceOnTransient(func() error {
				return removeIfExists(oldPath)
			}); err != nil {
				return fail(err)
			}
			if err := retryReplaceOnTransient(func() error {
				return os.Rename(dstPath, oldPath)
			}); err != nil {
				return fail(err)
			}
			backedUp = append(backedUp, name)
		case errors.Is(statErr, os.ErrNotExist):
			if _, bakErr := os.Lstat(oldPath); bakErr == nil {
				backedUp = append(backedUp, name)
			}
		default:
			return fail(statErr)
		}

		if err := copyAndRenameFile(srcPath, dstPath, mode); err != nil {
			return fail(err)
		}
		replaced = append(replaced, name)
	}

	if removeBackup {
		for _, name := range backedUp {
			oldPath := filepath.Join(targetDir, name+".old")
			_ = retryReplaceOnTransient(func() error {
				return removeIfExists(oldPath)
			})
		}
	}
	return nil
}

func copyAndRenameFile(srcPath, dstPath string, mode os.FileMode) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	tmpPath := dstPath + ".new"
	if err := retryReplaceOnTransient(func() error {
		return removeIfExists(tmpPath)
	}); err != nil {
		return err
	}
	if err := writeLimitedFile(tmpPath, in, mode); err != nil {
		return err
	}
	if err := retryReplaceOnTransient(func() error {
		return os.Rename(tmpPath, dstPath)
	}); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func removeIfExists(targetPath string) error {
	if err := os.Remove(targetPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func retryReplaceOnTransient(op func() error) error {
	return retryOnTransient(
		op,
		isWindowsTransientReplaceErr,
		windowsReplaceMaxAttempts,
		windowsReplaceBaseDelay,
		windowsReplaceMaxDelay,
		time.Sleep,
	)
}

func retryOnTransient(
	op func() error,
	isTransient func(error) bool,
	maxAttempts int,
	baseDelay, maxDelay time.Duration,
	sleep func(time.Duration),
) error {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	delay := baseDelay
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		lastErr = op()
		if lastErr == nil || !isTransient(lastErr) || attempt == maxAttempts-1 {
			return lastErr
		}
		if sleep != nil && delay > 0 {
			sleep(delay)
		}
		if delay > 0 {
			delay *= 2
			if maxDelay > 0 && delay > maxDelay {
				delay = maxDelay
			}
		}
	}
	return lastErr
}

// ResolveMacAppBundlePath 从可执行文件路径向上查找所属的 .app 包根目录。
func ResolveMacAppBundlePath(exePath string) (string, bool) {
	if !path.IsAbs(exePath) || strings.HasSuffix(exePath, "/") {
		return "", false
	}
	cleaned := path.Clean(exePath)
	dir := path.Dir(cleaned)
	if path.Base(dir) != "MacOS" {
		return "", false
	}
	contentsDir := path.Dir(dir)
	if path.Base(contentsDir) != "Contents" {
		return "", false
	}
	bundleDir := path.Dir(contentsDir)
	base := path.Base(bundleDir)
	if len(base) <= len(".app") || !strings.EqualFold(path.Ext(base), ".app") {
		return "", false
	}
	return bundleDir, true
}
