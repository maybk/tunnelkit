//go:build !windows

package storage

import (
	"errors"
	"os"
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

// MarkDataDirNoIndex 在类 Unix 平台为空操作：数据目录为隐藏路径（~/.tunnelkit），
// 主流桌面索引器均默认跳过隐藏目录，无需写入占位标记文件。
func MarkDataDirNoIndex(string) error {
	return nil
}

func isIgnorableDirSyncError(err error) bool {
	return errors.Is(err, syscall.EINVAL) ||
		errors.Is(err, syscall.EBADF) ||
		errors.Is(err, syscall.EROFS) ||
		errors.Is(err, syscall.ENOTSUP) ||
		errors.Is(err, syscall.EOPNOTSUPP)
}
