package storage

import (
	"os"
	"path/filepath"
)

// EnsurePrivateDir 确保私有目录存在，并将其收紧为仅当前用户可访问（Unix 0700，Windows 可继承 Protected DACL）。
func EnsurePrivateDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return RestrictPrivateDir(path)
}

// WriteFile 在目标目录内通过临时文件 + Rename 原子写入文件，并强制应用指定权限。
func WriteFile(path string, data []byte, perm os.FileMode) error {
	return WriteFileWithHook(path, data, perm, nil)
}

// WritePrivateFile 以仅当前用户可读写权限原子写入敏感或私有文件：
// 先收紧父目录私有权限（使 Windows 临时文件创建瞬间即继承 Protected DACL），
// 在临时文件落盘后、原子替换目标前再次收紧文件权限（Unix 0600，Windows NTFS 受保护 DACL）。
func WritePrivateFile(path string, data []byte) error {
	if err := EnsurePrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	return WriteFileWithHook(path, data, 0o600, RestrictPrivateFile)
}

// WriteFileWithHook 在目标目录内通过临时文件 + Rename 原子写入文件；
// 若提供 beforeRename，则在临时文件关闭落盘后、原子重命名之前执行，失败时清理临时文件且不覆盖原目标。
func WriteFileWithHook(path string, data []byte, perm os.FileMode, beforeRename func(tmpPath string) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}

	if err := tmp.Chmod(perm); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if beforeRename != nil {
		if err := beforeRename(tmpPath); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
	}
	if err := RenameWithRetry(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = SyncDir(dir)
	return nil
}
