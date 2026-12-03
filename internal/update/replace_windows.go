//go:build windows

package update

import (
	"errors"
	"os"
	"syscall"
)

func isWindowsTransientReplaceErr(err error) bool {
	// Win32 权限拒绝（含 NTFS DELETE_PENDING）、共享冲突、锁冲突或内存映射占用，
	// 均可能表示可执行映像或 DLL 正被运行进程或杀毒扫描器短暂占用。
	const (
		errorSharingViolation syscall.Errno = 32
		errorLockViolation    syscall.Errno = 33
		errorUserMappedFile   syscall.Errno = 1224
	)
	return errors.Is(err, os.ErrPermission) ||
		errors.Is(err, errorSharingViolation) ||
		errors.Is(err, errorLockViolation) ||
		errors.Is(err, errorUserMappedFile)
}

func canCleanDirectoryBackups(dir string) bool {
	return isWindowsDirWritable(dir)
}

func cleanupPlatformTempArtifacts() {
	cleanStaleInstallerDirs(os.TempDir())
}
