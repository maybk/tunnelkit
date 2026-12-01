//go:build windows

package netcfg

import (
	"errors"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

var windowsJournalBackoff = [...]time.Duration{
	5 * time.Millisecond,
	10 * time.Millisecond,
	20 * time.Millisecond,
	40 * time.Millisecond,
	80 * time.Millisecond,
	160 * time.Millisecond,
	320 * time.Millisecond,
	400 * time.Millisecond,
}

func renameJournalFile(src, dst string) error {
	err := moveJournalFileDurable(src, dst)
	if err == nil || !isTransientWindowsJournalErr(err) {
		return err
	}
	for _, delay := range windowsJournalBackoff {
		time.Sleep(delay)
		if err = moveJournalFileDurable(src, dst); err == nil {
			return nil
		}
		if !isTransientWindowsJournalErr(err) {
			return err
		}
	}
	return err
}

func moveJournalFileDurable(src, dst string) error {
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

func isTransientWindowsJournalErr(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, syscall.Errno(windows.ERROR_ACCESS_DENIED)) ||
		errors.Is(err, syscall.Errno(windows.ERROR_SHARING_VIOLATION)) ||
		errors.Is(err, syscall.Errno(windows.ERROR_LOCK_VIOLATION))
}

func syncJournalDir(string) error {
	return nil
}
