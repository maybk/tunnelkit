//go:build !windows

package storage

import "os"

// RestrictPrivateFile 以不跟随符号链接的句柄将类 Unix 常规文件权限收紧至 0600。
func RestrictPrivateFile(path string) error {
	f, err := OpenRegularNoFollow(path)
	if err != nil {
		return err
	}
	chmodErr := f.Chmod(0o600)
	closeErr := f.Close()
	if chmodErr != nil {
		return chmodErr
	}
	return closeErr
}

// RestrictPrivateDir 将类 Unix 常规目录权限收紧至 0700，拒绝符号链接与非目录。
func RestrictPrivateDir(path string) error {
	linfo, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.IsDir() {
		return &os.PathError{Op: "chmod", Path: path, Err: os.ErrInvalid}
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(linfo, info) || !info.IsDir() {
		return &os.PathError{Op: "chmod", Path: path, Err: os.ErrInvalid}
	}
	if info.Mode().Perm() == 0o700 {
		return nil
	}
	return f.Chmod(0o700)
}

// HasBroadPermissions 检查类 Unix 常规私有文件是否向当前用户以外的主体暴露了读写执行权限。
func HasBroadPermissions(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false
	}
	return (info.Mode().Perm() & 0o077) != 0
}

// StatRegularNoFollow 以不跟随符号链接的方式检查常规文件，拒绝符号链接、目录与非常规文件（如 FIFO）。
func StatRegularNoFollow(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, &os.PathError{Op: "stat", Path: path, Err: os.ErrInvalid}
	}
	return info, nil
}

// StatDirNoFollow 以不跟随符号链接的方式检查常规目录，拒绝符号链接与非目录。
func StatDirNoFollow(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, &os.PathError{Op: "stat", Path: path, Err: os.ErrInvalid}
	}
	return info, nil
}
