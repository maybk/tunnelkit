package vpn

import (
	"errors"
	"io/fs"
	"os"
	"runtime"
	"testing"

	"tunnelkit/internal/profile"
	"tunnelkit/internal/storage"
)

func TestClearLogFastPathAndManagedLogPermissions(t *testing.T) {
	root := t.TempDir()
	store := profile.NewStore(root)
	svc := NewService(root, store, &fakeLauncher{})

	const profileID = "0123456789abcdef0123456789abcdef"
	if err := svc.ClearLog(profileID); err != nil {
		t.Fatalf("ClearLog(missing) err = %v, want nil", err)
	}
	if _, err := os.Lstat(storage.LogsDir(root)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ClearLog on missing log must not create logs dir, stat err = %v", err)
	}

	// 写入日志时懒创建并收紧 logs/ 与日志文件权限；ClearLog 清空内容但保留常规文件。
	svc.appendLogf(profileID, "INFO", "hello")
	logPath := storage.LogPath(root, profileID)
	if storage.HasBroadPermissions(logPath) {
		t.Fatal("expected created log file to have private permissions")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(storage.LogsDir(root))
		if err != nil {
			t.Fatalf("Stat logs dir: %v", err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("logs dir perm = %04o, want 0700", info.Mode().Perm())
		}
	}
	if err := svc.ClearLog(profileID); err != nil {
		t.Fatalf("ClearLog(existing) err = %v", err)
	}
	got, err := os.ReadFile(logPath)
	if err != nil || len(got) != 0 {
		t.Fatalf("log content after ClearLog = (%q, %v), want empty", string(got), err)
	}
}
