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

// WritePrivateFile 以仅当前用户可读写权限原子写入独立路径文件，且不隐式修改已存在父目录的权限
// （适用于导出到用户外部目录等非受管路径场景）；受管目录内写入请使用 WriteManagedFile。
func WritePrivateFile(path string, data []byte) error {
	if err := ensureNonSymlinkParentDir(path); err != nil {
		return err
	}
	if err := rejectNonRegularTarget(path); err != nil {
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

// ensureNonSymlinkParentDir 校验父目录非符号链接或重解析点；仅当父目录尚不存在时以 0700 创建，
// 绝不改写已存在父目录的权限或 ACL。
func ensureNonSymlinkParentDir(path string) error {
	parent := filepath.Dir(path)
	if _, err := StatDirNoFollow(parent); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.MkdirAll(parent, 0o700)
}

func rejectNonRegularTarget(path string) error {
	_, err := StatRegularNoFollow(path)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func writeAtomicInDir(path string, data []byte, perm os.FileMode, beforeRename func(tmpPath string) error) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}

	if err := tmp.Chmod(perm); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if beforeRename != nil {
		if err := beforeRename(tmpPath); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
	}
	if err := RenameWithRetry(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = SyncDir(dir)
	return nil
}
