package storage

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const maxQuarantineCollisions = 100

// WriteFile 在目标目录内通过临时文件 + Rename 原子写入文件，并强制应用指定权限。
func WriteFile(path string, data []byte, perm os.FileMode) error {
	return WriteFileWithHook(path, data, perm, nil)
}

// WriteManagedFile 在受管目录 rootDir 内逐级防链接并加固目录权限后，以私有权限原子写入目标文件；
// 拒绝越界路径、符号链接、重解析点与目录目标。
func WriteManagedFile(rootDir, path string, data []byte) error {
	if err := EnsureManagedDir(rootDir, filepath.Dir(path)); err != nil {
		return err
	}
	if err := rejectNonRegularTarget(path); err != nil {
		return err
	}
	return writeAtomicInDir(path, data, 0o600, RestrictPrivateFile)
}

// WritePrivateFile 向外部用户路径以私有权限原子写入文件，且不修改已存在父目录的权限：
// 允许父目录为符号链接、Windows 联接点或云同步目录（如 macOS /tmp、Windows OneDrive 桌面），
// 仍拒绝覆写符号链接目标与目录/非常规文件；受管目录 ~/.tunnelkit 内写入请使用 WriteManagedFile。
func WritePrivateFile(path string, data []byte) error {
	if err := ensureExternalParentDir(path); err != nil {
		return err
	}
	if err := rejectExternalNonRegularTarget(path); err != nil {
		return err
	}
	return writeAtomicInDir(path, data, 0o600, RestrictPrivateFile)
}

// WriteFileWithHook 在目标目录内通过临时文件 + Rename 原子写入文件；
// 若提供 beforeRename，则在临时文件关闭落盘后、原子重命名之前执行，失败时清理临时文件且不覆盖原目标。
func WriteFileWithHook(path string, data []byte, perm os.FileMode, beforeRename func(tmpPath string) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeAtomicInDir(path, data, perm, beforeRename)
}

// WritePrivateStagedFile 在已存在的常规非链接目录内以私有权限（Unix 0600 / Windows 受保护 DACL）
// 创建并刷盘暂存文件，返回暂存文件路径供多文件提交事务后续原子重命名落位；失败时自动清理。
func WritePrivateStagedFile(dir, pattern string, data []byte) (string, error) {
	if _, err := StatDirNoFollow(dir); err != nil {
		return "", err
	}
	return writeTempSyncedFile(dir, pattern, data, 0o600, RestrictPrivateFile)
}

// QuarantineCorruptFile 校验父目录与 path 均为常规非链接节点后，将其原子重命名为 <path>.corrupt-<UTC-timestamp>
// 保留损坏现场（同秒碰撞时自动追加递增序号），并刷盘父目录。拒绝符号链接、重解析点与非文件目标。
func QuarantineCorruptFile(path string, now time.Time) (string, error) {
	if _, err := StatDirNoFollow(filepath.Dir(path)); err != nil {
		return "", err
	}
	if _, err := StatRegularNoFollow(path); err != nil {
		return "", err
	}
	if now.IsZero() {
		now = time.Now()
	}
	stamp := now.UTC().Format("20060102T150405Z")
	base := path + ".corrupt-" + stamp
	for i := range maxQuarantineCollisions {
		candidate := base
		if i > 0 {
			candidate = fmt.Sprintf("%s-%d", base, i)
		}
		if _, err := os.Lstat(candidate); errors.Is(err, fs.ErrNotExist) {
			if err := RenameWithRetry(path, candidate); err != nil {
				return "", err
			}
			_ = SyncDir(filepath.Dir(path))
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", &os.PathError{Op: "rename", Path: path, Err: fs.ErrExist}
}

func rejectNonRegularTarget(path string) error {
	_, err := StatRegularNoFollow(path)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func ensureExternalParentDir(path string) error {
	parent := filepath.Dir(path)
	info, err := os.Stat(parent)
	if err == nil {
		if !info.IsDir() {
			return &os.PathError{Op: "stat", Path: parent, Err: os.ErrInvalid}
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.MkdirAll(parent, 0o700)
}

func rejectExternalNonRegularTarget(path string) error {
	linfo, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return &os.PathError{Op: "stat", Path: path, Err: os.ErrInvalid}
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return &os.PathError{Op: "stat", Path: path, Err: os.ErrInvalid}
	}
	return nil
}

func writeAtomicInDir(path string, data []byte, perm os.FileMode, beforeRename func(tmpPath string) error) error {
	dir := filepath.Dir(path)
	tmpPath, err := writeTempSyncedFile(dir, "."+filepath.Base(path)+".tmp-*", data, perm, beforeRename)
	if err != nil {
		return err
	}
	if err := RenameWithRetry(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = SyncDir(dir)
	return nil
}

func writeTempSyncedFile(dir, pattern string, data []byte, perm os.FileMode, afterClose func(tmpPath string) error) (string, error) {
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}

	if err := tmp.Chmod(perm); err != nil {
		cleanup()
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if afterClose != nil {
		if err := afterClose(tmpPath); err != nil {
			_ = os.Remove(tmpPath)
			return "", err
		}
	}
	return tmpPath, nil
}
