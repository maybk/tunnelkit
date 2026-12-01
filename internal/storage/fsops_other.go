//go:build !windows

package storage

import (
	"errors"
	"os"
	"runtime"
	"syscall"
)

// RenameWithRetry 在类 Unix 系统上执行 POSIX 原子重命名。
func RenameWithRetry(src, dst string) error {
	return os.Rename(src, dst)
}

// SyncDir 刷新类 Unix 父目录元数据至持久化存储，
// 自动忽略特殊文件系统（tmpfs/FAT/FUSE 等）不支持目录 fsync 时的良性错误。
func SyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := d.Sync()
	closeErr := d.Close()
	if syncErr != nil && !isIgnorableDirSyncError(syncErr) {
		return syncErr
	}
	return closeErr
}

// MarkDataDirNoIndex 在 macOS/Linux 数据目录放置对应索引器排除标记，阻止桌面索引器扫描本地配置、凭据与日志。
func MarkDataDirNoIndex(dir string) error {
	var markerName string
	switch runtime.GOOS {
	case "darwin":
		markerName = ".metadata_never_index"
	case "linux":
		markerName = ".trackerignore"
	default:
		return nil
	}
	linfo, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.IsDir() {
		return &os.PathError{Op: "open", Path: dir, Err: os.ErrInvalid}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	rinfo, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(linfo, rinfo) || !rinfo.IsDir() {
		return &os.PathError{Op: "open", Path: dir, Err: os.ErrInvalid}
	}
	f, err := root.OpenFile(markerName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.Close()
}

func isIgnorableDirSyncError(err error) bool {
	return errors.Is(err, syscall.EINVAL) ||
		errors.Is(err, syscall.EBADF) ||
		errors.Is(err, syscall.EROFS) ||
		errors.Is(err, syscall.ENOTSUP) ||
		errors.Is(err, syscall.EOPNOTSUPP)
}
