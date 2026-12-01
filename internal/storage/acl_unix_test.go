//go:build !windows

package storage

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func TestUnixRestrictPrivateFileAndBroadPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.key")
	if err := os.WriteFile(path, []byte("synthetic\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if !HasBroadPermissions(path) {
		t.Fatal("expected 0644 file to report broad permissions")
	}
	if err := RestrictPrivateFile(path); err != nil {
		t.Fatalf("RestrictPrivateFile: %v", err)
	}
	if HasBroadPermissions(path) {
		t.Fatal("expected tightened 0600 file not to report broad permissions")
	}
	if err := RestrictPrivateFile(dir); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("RestrictPrivateFile(dir) err = %v, want os.ErrInvalid", err)
	}

	// 验证对符号链接拒绝收紧且绝不篡改目标文件权限。
	target := filepath.Join(dir, "outside.txt")
	if err := os.WriteFile(target, []byte("outside\n"), 0o644); err != nil {
		t.Fatalf("WriteFile target: %v", err)
	}
	link := filepath.Join(dir, "link.key")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	if HasBroadPermissions(link) {
		t.Fatal("expected symlink not to report broad permissions")
	}
	if err := RestrictPrivateFile(link); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("RestrictPrivateFile(symlink) err = %v, want os.ErrInvalid", err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("Stat target: %v", err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("symlink target permission mutated to %04o, want 0644", info.Mode().Perm())
	}
}

func TestUnixRestrictPrivateDirSyncAndNoIndex(t *testing.T) {
	base := t.TempDir()
	privateDir := filepath.Join(base, "private")
	if err := os.Mkdir(privateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(privateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := EnsurePrivateDir(privateDir); err != nil {
		t.Fatalf("EnsurePrivateDir failed: %v", err)
	}
	info, err := os.Stat(privateDir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("privateDir perm = %04o, want 0700", info.Mode().Perm())
	}
	// 幂等再次收紧
	if err := RestrictPrivateDir(privateDir); err != nil {
		t.Fatalf("idempotent RestrictPrivateDir failed: %v", err)
	}

	// 拒绝常规文件
	regularFile := filepath.Join(base, "file.txt")
	if err := os.WriteFile(regularFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RestrictPrivateDir(regularFile); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("RestrictPrivateDir(file) = %v, want os.ErrInvalid", err)
	}

	// 拒绝目录符号链接且绝不修改目标目录权限
	outsideDir := filepath.Join(base, "outside")
	if err := os.Mkdir(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(base, "dir-link")
	if err := os.Symlink(outsideDir, linkDir); err != nil {
		t.Fatal(err)
	}
	if err := RestrictPrivateDir(linkDir); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("RestrictPrivateDir(symlink) = %v, want os.ErrInvalid", err)
	}
	outsideInfo, err := os.Stat(outsideDir)
	if err != nil {
		t.Fatal(err)
	}
	if outsideInfo.Mode().Perm() != 0o755 {
		t.Fatalf("symlink target dir perm mutated to %04o, want 0755", outsideInfo.Mode().Perm())
	}

	// SyncDir 与良性错误识别
	if err := SyncDir(privateDir); err != nil {
		t.Fatalf("SyncDir failed: %v", err)
	}
	for _, benign := range []error{syscall.EINVAL, syscall.EBADF, syscall.EROFS, syscall.ENOTSUP, syscall.EOPNOTSUPP} {
		if !isIgnorableDirSyncError(benign) {
			t.Fatalf("expected %v to be ignorable dir sync error", benign)
		}
	}
	if isIgnorableDirSyncError(syscall.EIO) {
		t.Fatal("EIO must not be ignored")
	}

	// MarkDataDirNoIndex 写入与幂等性、符号链接拒绝
	if err := MarkDataDirNoIndex(privateDir); err != nil {
		t.Fatalf("MarkDataDirNoIndex failed: %v", err)
	}
	if err := MarkDataDirNoIndex(privateDir); err != nil {
		t.Fatalf("idempotent MarkDataDirNoIndex failed: %v", err)
	}
	switch runtime.GOOS {
	case "darwin":
		if _, err := os.Stat(filepath.Join(privateDir, ".metadata_never_index")); err != nil {
			t.Fatalf("expected .metadata_never_index on darwin: %v", err)
		}
	case "linux":
		if _, err := os.Stat(filepath.Join(privateDir, ".trackerignore")); err != nil {
			t.Fatalf("expected .trackerignore on linux: %v", err)
		}
	}
	if err := MarkDataDirNoIndex(linkDir); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("MarkDataDirNoIndex(symlink) = %v, want os.ErrInvalid", err)
	}
}
