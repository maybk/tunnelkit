//go:build unix

package storage

import (
	"errors"
	"os"
	"syscall"
)

func openNoFollow(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK) {
			return nil, &os.PathError{Op: "open", Path: path, Err: os.ErrInvalid}
		}
		return nil, err
	}
	if _, err := statRegularFile(f, path); err != nil {
		return nil, err
	}
	return f, nil
}

func openPrivateWriteNoFollow(path string, appendMode bool) (*os.File, error) {
	flags := os.O_CREATE | os.O_WRONLY | syscall.O_NONBLOCK | syscall.O_NOFOLLOW
	if appendMode {
		flags |= os.O_APPEND
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK) ||
			errors.Is(err, syscall.ENXIO) || errors.Is(err, syscall.EISDIR) ||
			errors.Is(err, syscall.EOPNOTSUPP) {
			return nil, &os.PathError{Op: "open", Path: path, Err: os.ErrInvalid}
		}
		return nil, err
	}
	info, err := statRegularFile(f, path)
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := f.Chmod(0o600); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	return f, nil
}
