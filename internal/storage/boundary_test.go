package storage

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestIsWithinDirBoundariesSymlinksAndCaseSensitivity(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, ".tunnelkit")
	if err := os.MkdirAll(ConfigDir(root), 0o700); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		target string
		want   bool
	}{
		{name: "exact_root", target: root, want: true},
		{name: "nested_existing", target: ConfigDir(root), want: true},
		{name: "nested_missing_leaf", target: filepath.Join(root, "config", "export.zip"), want: true},
		{name: "nested_missing_subdir", target: filepath.Join(root, "newdir", "deep", "backup.zip"), want: true},
		{name: "sibling_prefix_collision", target: filepath.Join(base, ".tunnelkit-backup", "a.zip"), want: false},
		{name: "sibling_file", target: filepath.Join(base, "backup.zip"), want: false},
		{name: "dotdot_escape", target: filepath.Join(root, "..", "backup.zip"), want: false},
		{name: "dotdot_reenter", target: filepath.Join(base, "other", "..", ".tunnelkit", "out.zip"), want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := IsWithinDir(root, tc.target)
			if err != nil {
				t.Fatalf("IsWithinDir(%q, %q) err = %v", root, tc.target, err)
			}
			if got != tc.want {
				t.Fatalf("IsWithinDir(%q, %q) = %v, want %v", root, tc.target, got, tc.want)
			}
		})
	}

	if _, err := IsWithinDir(root, "   "); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("IsWithinDir(blank) err = %v, want os.ErrInvalid", err)
	}
	if _, err := IsWithinDir(root, filepath.Join(base, "bad\x00.zip")); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("IsWithinDir(nul) err = %v, want os.ErrInvalid", err)
	}

	// 验证大小写折叠策略单元测试（跨平台逻辑）。
	if !isWithinNormalizedDir("/Users/Alice/.tunnelkit", "/users/alice/.tunnelkit/backup.zip", true) {
		t.Fatal("expected case-insensitive match to detect managed subdir")
	}
	if isWithinNormalizedDir("/home/alice/.tunnelkit", "/home/Alice/.tunnelkit/backup.zip", false) {
		t.Fatal("expected case-sensitive match not to conflate distinct Unix dirs")
	}

	// 验证通过符号链接或悬空符号链接绕过目录边界会被精确拦截。
	if runtime.GOOS != "windows" {
		linkDir := filepath.Join(base, "link-to-root")
		if err := os.Symlink(root, linkDir); err != nil {
			t.Fatal(err)
		}
		within, err := IsWithinDir(root, filepath.Join(linkDir, "backup.zip"))
		if err != nil || !within {
			t.Fatalf("IsWithinDir through symlink dir = (%v, %v), want (true, nil)", within, err)
		}

		danglingLink := filepath.Join(base, "dangling-into-root")
		if err := os.Symlink(filepath.Join(root, "future-dir"), danglingLink); err != nil {
			t.Fatal(err)
		}
		within, err = IsWithinDir(root, filepath.Join(danglingLink, "backup.zip"))
		if err != nil || !within {
			t.Fatalf("IsWithinDir through dangling symlink = (%v, %v), want (true, nil)", within, err)
		}

		// 符号链接循环必须拒绝而不是死循环。
		loopA := filepath.Join(base, "loop-a")
		loopB := filepath.Join(base, "loop-b")
		if err := os.Symlink(loopB, loopA); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(loopA, loopB); err != nil {
			t.Fatal(err)
		}
		if _, err := IsWithinDir(root, filepath.Join(loopA, "backup.zip")); err == nil {
			t.Fatal("expected symlink loop to return error")
		}
	}
}

func TestWritePrivateStagedFileAndBackupRestoreDir(t *testing.T) {
	root := t.TempDir()
	stageDir := BackupRestoreDir(root)
	if err := EnsureManagedDir(root, stageDir); err != nil {
		t.Fatalf("EnsureManagedDir: %v", err)
	}

	staged, err := WritePrivateStagedFile(stageDir, "stage-profiles-*.tmp", []byte("staged\n"))
	if err != nil {
		t.Fatalf("WritePrivateStagedFile: %v", err)
	}
	if HasBroadPermissions(staged) {
		t.Fatal("expected staged file to have private permissions")
	}
	raw, err := os.ReadFile(staged)
	if err != nil || string(raw) != "staged\n" {
		t.Fatalf("staged content = (%q, %v)", string(raw), err)
	}

	// 不存在的目录或符号链接目录必须拒绝。
	if _, err := WritePrivateStagedFile(filepath.Join(root, "missing-dir"), "stage-*.tmp", []byte("x")); err == nil {
		t.Fatal("expected WritePrivateStagedFile on missing dir to fail")
	}
	if runtime.GOOS != "windows" {
		linkDir := filepath.Join(root, "link-stage")
		if err := os.Symlink(stageDir, linkDir); err != nil {
			t.Fatal(err)
		}
		if _, err := WritePrivateStagedFile(linkDir, "stage-*.tmp", []byte("x")); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("WritePrivateStagedFile(symlink dir) err = %v, want os.ErrInvalid", err)
		}
	}
}

func TestReadExternalFileBoundedAllowsSymlinksAndEnforcesBounds(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real-export")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}

	directFile := filepath.Join(realDir, "backup.zip")
	if err := WritePrivateFile(directFile, []byte("zip-bytes")); err != nil {
		t.Fatalf("WritePrivateFile direct: %v", err)
	}
	got, _, err := ReadExternalFileBounded(directFile, 64)
	if err != nil || string(got) != "zip-bytes" {
		t.Fatalf("ReadExternalFileBounded direct = (%q, %v)", string(got), err)
	}
	if _, _, err := ReadExternalFileBounded(directFile, 4); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("ReadExternalFileBounded oversized err = %v, want ErrFileTooLarge", err)
	}
	if _, _, err := ReadExternalFileBounded(realDir, 64); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("ReadExternalFileBounded(dir) err = %v, want os.ErrInvalid", err)
	}

	if runtime.GOOS != "windows" {
		fileLink := filepath.Join(base, "latest-backup.zip")
		if err := os.Symlink(directFile, fileLink); err != nil {
			t.Fatal(err)
		}
		gotLink, _, err := ReadExternalFileBounded(fileLink, 64)
		if err != nil || string(gotLink) != "zip-bytes" {
			t.Fatalf("ReadExternalFileBounded(symlink file) = (%q, %v)", string(gotLink), err)
		}
	}
}
