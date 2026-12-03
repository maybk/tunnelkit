//go:build windows

package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"tunnelkit/internal/privilege"
)

func TestIsWindowsTransientReplaceErr(t *testing.T) {
	transientCases := []error{
		os.ErrPermission,
		fmt.Errorf("rename failed: %w", syscall.Errno(5)),
		fmt.Errorf("sharing violation: %w", syscall.Errno(32)),
		fmt.Errorf("lock violation: %w", syscall.Errno(33)),
		fmt.Errorf("user mapped file: %w", syscall.Errno(1224)),
	}
	for _, err := range transientCases {
		if !isWindowsTransientReplaceErr(err) {
			t.Fatalf("expected transient error to return true: %v", err)
		}
	}

	nonTransientCases := []error{
		nil,
		os.ErrNotExist,
		errors.New("unrelated disk failure"),
		syscall.Errno(2), // ERROR_FILE_NOT_FOUND
	}
	for _, err := range nonTransientCases {
		if isWindowsTransientReplaceErr(err) {
			t.Fatalf("expected non-transient error to return false: %v", err)
		}
	}
}

func TestIsWindowsDirWritable(t *testing.T) {
	writableDir := t.TempDir()
	if !isWindowsDirWritable(writableDir) {
		t.Fatal("writable directory should report writable=true")
	}
	entries, err := os.ReadDir(writableDir)
	if err != nil {
		t.Fatalf("ReadDir writableDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("DELETE_ON_CLOSE write probe leaked temporary files: %v", entries)
	}

	if isWindowsDirWritable(filepath.Join(writableDir, "missing-dir")) {
		t.Fatal("non-existent directory must report writable=false")
	}

	if isWindowsDirWritableWithOp(writableDir, func(string) error {
		return os.ErrPermission
	}) {
		t.Fatal("permission denied probe must report writable=false")
	}
}

func TestApplyWindowsInstallerUpdateSuccessAndCancelRollback(t *testing.T) {
	tmpRoot := t.TempDir()
	stageDir := filepath.Join(tmpRoot, "tunnelkit-update-stage")
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(stageDir, "tunnelkit-1.1.7-windows-amd64-setup.exe")
	if err := os.WriteFile(archivePath, []byte("fake-nsis-installer"), 0o600); err != nil {
		t.Fatal(err)
	}
	targetDir := `C:\Program Files\maybk\TunnelKit`

	// 1. 用户取消 UAC：暂存安装包必须恢复原位且不残留临时安装目录，返回 ErrElevationCancelled。
	_, err := applyWindowsInstallerUpdate(
		context.Background(),
		archivePath,
		targetDir,
		tmpRoot,
		4242,
		func(_ context.Context, file, parameters, directory string) error {
			if directory != targetDir {
				t.Errorf("launch workDir = %q, want %q", directory, targetDir)
			}
			wantArgs := `/UPDATE /P /WAITPID=4242 /D=C:\Program Files\maybk\TunnelKit`
			if parameters != wantArgs {
				t.Errorf("launch args = %q, want %q", parameters, wantArgs)
			}
			if !strings.HasPrefix(filepath.Base(filepath.Dir(file)), installerTempDirPrefix) {
				t.Errorf("staged setup dir must use %q prefix, got %q", installerTempDirPrefix, file)
			}
			return privilege.ErrCancelled
		},
	)
	if !errors.Is(err, ErrElevationCancelled) {
		t.Fatalf("expected ErrElevationCancelled, got %v", err)
	}
	restored, err := os.ReadFile(archivePath)
	if err != nil || string(restored) != "fake-nsis-installer" {
		t.Fatalf("expected archivePath to be restored after UAC cancel: content=%q err=%v", restored, err)
	}
	entries, err := os.ReadDir(tmpRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), installerTempDirPrefix) {
			t.Fatalf("expected temporary installer dir to be cleaned on UAC cancel, found %q", e.Name())
		}
	}

	// 2. UAC 授权并成功拉起：安装包移入独立临时目录，返回无副作用 restart 回调。
	var launchedFile string
	restartFn, err := applyWindowsInstallerUpdate(
		context.Background(),
		archivePath,
		targetDir,
		tmpRoot,
		4242,
		func(_ context.Context, file, _ string, _ string) error {
			launchedFile = file
			return nil
		},
	)
	if err != nil {
		t.Fatalf("expected installer launch success, got %v", err)
	}
	if restartFn == nil || restartFn() != nil {
		t.Fatal("expected non-nil no-op restart callback")
	}
	if _, err := os.Stat(archivePath); !os.IsNotExist(err) {
		t.Fatalf("expected archivePath to be moved out of stageDir, err=%v", err)
	}
	if got, err := os.ReadFile(launchedFile); err != nil || string(got) != "fake-nsis-installer" {
		t.Fatalf("expected staged setup.exe at %q, err=%v", launchedFile, err)
	}

	// 3. 模拟重启后普通权限回收残留安装目录。
	cleanStaleInstallerDirs(tmpRoot)
	if _, err := os.Stat(filepath.Dir(launchedFile)); !os.IsNotExist(err) {
		t.Fatalf("expected cleanStaleInstallerDirs to remove %q, err=%v", filepath.Dir(launchedFile), err)
	}
}

func TestRemoveUnlockedWindowsBackups(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"tunnelkit.exe",
		"tunnelkit.exe.old",
		"tunnelkit-helper.exe",
		"tunnelkit-helper.exe.old",
		"wintun.dll.old", // 孤儿备份（主文件缺失），必须保留。
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	removeUnlockedWindowsBackups(dir, []string{"tunnelkit-helper.exe", "wintun.dll"})

	if _, err := os.Stat(filepath.Join(dir, "tunnelkit-helper.exe.old")); !os.IsNotExist(err) {
		t.Fatalf("expected tunnelkit-helper.exe.old to be removed immediately, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "wintun.dll.old")); err != nil {
		t.Fatalf("expected orphan wintun.dll.old without primary file to be preserved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "tunnelkit.exe.old")); err != nil {
		t.Fatalf("expected running tunnelkit.exe.old to remain untouched until restart: %v", err)
	}
}
