//go:build !windows

package netcfg

import (
	"errors"
	"os"
	"syscall"
)

func renameJournalFile(src, dst string) error {
	return os.Rename(src, dst)
}

func syncJournalDir(dir string) error {
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := parent.Sync()
	closeErr := parent.Close()
	if syncErr != nil && !isIgnorableJournalDirSyncErr(syncErr) {
		return syncErr
	}
	return closeErr
}

func isIgnorableJournalDirSyncErr(err error) bool {
	return errors.Is(err, syscall.EINVAL) ||
		errors.Is(err, syscall.EBADF) ||
		errors.Is(err, syscall.EROFS) ||
		errors.Is(err, syscall.ENOTSUP) ||
		errors.Is(err, syscall.EOPNOTSUPP)
}
