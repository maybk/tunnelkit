//go:build !unix && !windows

package storage

import (
	"errors"
	"os"
)

func openNoFollow(path string) (*os.File, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, &os.PathError{Op: "open", Path: path, Err: os.ErrInvalid}
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := statRegularFile(f, path)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(linfo, info) {
		_ = f.Close()
		return nil, &os.PathError{Op: "open", Path: path, Err: os.ErrInvalid}
	}
	return f, nil
}

func openPrivateWriteNoFollow(path string, appendMode bool) (*os.File, error) {
	linfo, statErr := os.Lstat(path)
	if statErr == nil {
		if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
			return nil, &os.PathError{Op: "open", Path: path, Err: os.ErrInvalid}
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, statErr
	}

	flags := os.O_CREATE | os.O_WRONLY
	if appendMode {
		flags |= os.O_APPEND
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return nil, err
	}
	info, err := statRegularFile(f, path)
	if err != nil {
		return nil, err
	}
	if statErr == nil && !os.SameFile(linfo, info) {
		_ = f.Close()
		return nil, &os.PathError{Op: "open", Path: path, Err: os.ErrInvalid}
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := f.Chmod(0o600); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	return f, nil
}
