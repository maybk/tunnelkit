//go:build windows

package storage

import (
	"errors"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// windowsTransientBackoff 对齐 Go 工具链 robustio 策略：仅针对 Windows 杀软扫描、索引器或 NTFS delete-pending
// 引发的瞬时共享锁做有限指数退避（总计约 1.035s），非瞬时错误立即返回。
var windowsTransientBackoff = [...]time.Duration{
	5 * time.Millisecond,
	10 * time.Millisecond,
	20 * time.Millisecond,
	40 * time.Millisecond,
	80 * time.Millisecond,
	160 * time.Millisecond,
	320 * time.Millisecond,
	400 * time.Millisecond,
}

// RenameWithRetry 在 Windows 上使用带 WRITE_THROUGH 的 MoveFileExW 执行同卷原子替换，
// 并仅对瞬时锁错误（ERROR_ACCESS_DENIED / ERROR_SHARING_VIOLATION / ERROR_LOCK_VIOLATION）做指数退避重试。
func RenameWithRetry(src, dst string) error {
	err := moveFileDurable(src, dst)
	if err == nil {
		return nil
	}
	clearReadOnlyIfRegular(dst)
	if !isTransientWindowsFSError(err) {
		return err
	}
	for _, delay := range windowsTransientBackoff {
		time.Sleep(delay)
		if err = moveFileDurable(src, dst); err == nil {
			return nil
		}
		if !isTransientWindowsFSError(err) {
			return err
		}
	}
	return err
}

// SyncDir 在 Windows 上为空操作：NTFS 目录项持久性已由 MoveFileExW(MOVEFILE_WRITE_THROUGH) 保障，
// 且只读目录句柄调用 FlushFileBuffers 会固定返回 ERROR_ACCESS_DENIED。
func SyncDir(string) error {
	return nil
}

// MarkDataDirNoIndex 在 Windows 上为常规数据目录设置 FILE_ATTRIBUTE_NOT_CONTENT_INDEXED，
// 阻止 SearchIndexer 全文索引本地配置、凭据与日志文件，拒绝非目录与重解析点。
func MarkDataDirNoIndex(dir string) error {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return mapWindowsPathError("open", dir, err)
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return mapWindowsPathError("stat", dir, err)
	}
	if attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return &os.PathError{Op: "open", Path: dir, Err: os.ErrInvalid}
	}
	if attrs&windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED != 0 {
		return nil
	}
	if err := windows.SetFileAttributes(p, attrs|windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED); err != nil {
		return mapWindowsPathError("chmod", dir, err)
	}
	return nil
}

func moveFileDurable(src, dst string) error {
	from, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	to, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	const durableFlags = windows.MOVEFILE_REPLACE_EXISTING | windows.MOVEFILE_WRITE_THROUGH
	err = windows.MoveFileEx(from, to, durableFlags)
	if err != nil && (errors.Is(err, windows.ERROR_INVALID_PARAMETER) || errors.Is(err, windows.ERROR_NOT_SUPPORTED)) {
		err = windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING)
	}
	if err != nil {
		if errno, ok := errors.AsType[windows.Errno](err); ok {
			err = syscall.Errno(errno)
		}
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	return nil
}

func isTransientWindowsFSError(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, syscall.Errno(windows.ERROR_ACCESS_DENIED)) ||
		errors.Is(err, syscall.Errno(windows.ERROR_SHARING_VIOLATION)) ||
		errors.Is(err, syscall.Errno(windows.ERROR_LOCK_VIOLATION))
}
