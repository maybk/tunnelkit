//go:build windows

package storage

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

func openNoFollow(path string) (*os.File, error) {
	h, err := openRegularHandleNoFollow(path, windows.GENERIC_READ)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	if _, err := statRegularFile(f, path); err != nil {
		return nil, err
	}
	return f, nil
}

func openPrivateWriteNoFollow(path string, appendMode bool) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	// 追加模式不授予 FILE_WRITE_DATA，确保 Win32 内核原子追加到当前文件末尾（即便文件刚被清空）。
	access := uint32(windows.GENERIC_WRITE | windows.FILE_READ_ATTRIBUTES | windows.READ_CONTROL)
	if appendMode {
		access = windows.FILE_APPEND_DATA |
			windows.FILE_READ_ATTRIBUTES |
			windows.FILE_WRITE_ATTRIBUTES |
			windows.FILE_WRITE_EA |
			windows.STANDARD_RIGHTS_WRITE |
			windows.SYNCHRONIZE
	}
	h, err := windows.CreateFile(
		p,
		access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			if attrs, attrErr := windows.GetFileAttributes(p); attrErr == nil &&
				attrs&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
				return nil, &os.PathError{Op: "open", Path: path, Err: os.ErrInvalid}
			}
		}
		return nil, mapWindowsPathError("open", path, err)
	}
	if err := validateRegularDiskHandle(h, path); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	broad := hasBroadPermissionsHandle(h)
	f := os.NewFile(uintptr(h), path)
	if _, err := statRegularFile(f, path); err != nil {
		return nil, err
	}
	if broad {
		if err := RestrictPrivateFile(path); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	return f, nil
}
