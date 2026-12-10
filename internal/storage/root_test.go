package storage

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPrepareRootAndHardenExistingLayoutLazyAndSafe(t *testing.T) {
	missingRoot := filepath.Join(t.TempDir(), "not-created-yet")
	if err := PrepareRoot(missingRoot); err != nil {
		t.Fatalf("PrepareRoot(missing) = %v, want nil", err)
	}
	if _, err := os.Lstat(missingRoot); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("PrepareRoot must not pre-create missing root, stat err = %v", err)
	}
	if err := HardenExistingLayout(missingRoot); err != nil {
		t.Fatalf("HardenExistingLayout(missing) = %v, want nil", err)
	}
	if _, err := os.Lstat(missingRoot); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("HardenExistingLayout must not create missing root, stat err = %v", err)
	}
	if err := PrepareRoot("   "); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("PrepareRoot(blank) = %v, want os.ErrInvalid", err)
	}
	if err := HardenExistingLayout("   "); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("HardenExistingLayout(blank) = %v, want os.ErrInvalid", err)
	}

	root := filepath.Join(t.TempDir(), "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(root, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := PrepareRoot(root); err != nil {
		t.Fatalf("PrepareRoot(existing) = %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(root)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("root perm = %04o, want 0700", info.Mode().Perm())
		}
	}

	// 常规文件不是合法根目录。
	regularFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(regularFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := PrepareRoot(regularFile); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("PrepareRoot(file) = %v, want os.ErrInvalid", err)
	}

	if runtime.GOOS != "windows" {
		linkRoot := filepath.Join(t.TempDir(), "symlink-root")
		if err := os.Symlink(root, linkRoot); err != nil {
			t.Fatal(err)
		}
		if err := PrepareRoot(linkRoot); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("PrepareRoot(symlink) = %v, want os.ErrInvalid", err)
		}
		if err := HardenExistingLayout(linkRoot); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("HardenExistingLayout(symlink) = %v, want os.ErrInvalid", err)
		}
	}
}

func TestHardenExistingLayoutTightensExistingDomainsFilesAndLogsWithoutCreatingEmptyDirs(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".tunnelkit")
	configDir := ConfigDir(root)
	secretsDir := SecretsDir(root)
	logsDir := LogsDir(root)
	for _, dir := range []string{configDir, secretsDir, logsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := []string{
		ProfilesPath(root),
		SettingsPath(root),
		SecretKeyPath(root),
		SecretsPath(root),
		LogPath(root, "0123456789abcdef0123456789abcdef"),
	}
	for _, f := range files {
		if err := os.WriteFile(f, []byte("payload\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" {
			if err := os.Chmod(f, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if runtime.GOOS != "windows" {
		for _, dir := range []string{root, configDir, secretsDir, logsDir} {
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}

	if err := HardenExistingLayout(root); err != nil {
		t.Fatalf("HardenExistingLayout: %v", err)
	}
	// 未初始化的 state/ 目录绝不能被预建。
	if _, err := os.Lstat(StateDir(root)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("HardenExistingLayout must not create missing state/, err = %v", err)
	}
	if runtime.GOOS != "windows" {
		for _, dir := range []string{root, configDir, secretsDir, logsDir} {
			info, err := os.Stat(dir)
			if err != nil {
				t.Fatalf("Stat(%s): %v", dir, err)
			}
			if info.Mode().Perm() != 0o700 {
				t.Fatalf("dir %s perm = %04o, want 0700", dir, info.Mode().Perm())
			}
		}
		for _, f := range files {
			if HasBroadPermissions(f) {
				t.Fatalf("expected HardenExistingLayout to tighten %s", f)
			}
		}

		// 若某个子域目录被替换为符号链接，必须报错且不修改外部目标。
		outsideDir := t.TempDir()
		outsideFile := filepath.Join(outsideDir, "session.json")
		if err := os.WriteFile(outsideFile, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(outsideFile, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideDir, StateDir(root)); err != nil {
			t.Fatal(err)
		}
		if err := HardenExistingLayout(root); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("HardenExistingLayout(symlink domain) = %v, want os.ErrInvalid", err)
		}
		if !HasBroadPermissions(outsideFile) {
			t.Fatal("HardenExistingLayout must not traverse symlinked domain dir")
		}
	}
}

func TestWriteManagedFileHardensRootAndSubdirAndRejectsEscape(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, ".tunnelkit")
	target := ProfilesPath(root)
	if err := WriteManagedFile(root, target, []byte(`{"schemaVersion":1,"data":[]}`+"\n")); err != nil {
		t.Fatalf("WriteManagedFile: %v", err)
	}
	if HasBroadPermissions(target) {
		t.Fatal("expected WriteManagedFile target to have private permissions")
	}
	if runtime.GOOS != "windows" {
		for _, dir := range []string{root, ConfigDir(root)} {
			info, err := os.Stat(dir)
			if err != nil {
				t.Fatalf("Stat(%s): %v", dir, err)
			}
			if info.Mode().Perm() != 0o700 {
				t.Fatalf("dir %s perm = %04o, want 0700", dir, info.Mode().Perm())
			}
		}
	}
	if err := WriteManagedFile(root, filepath.Join(base, "outside.json"), []byte("x")); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("WriteManagedFile(escape) = %v, want os.ErrInvalid", err)
	}
}

func TestEnsureManagedDirStepByStepHardeningSelfHealAndBoundaries(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, ".tunnelkit")
	nested := filepath.Join(root, "config", "sub")

	if err := EnsureManagedDir(root, nested); err != nil {
		t.Fatalf("EnsureManagedDir failed: %v", err)
	}
	if runtime.GOOS != "windows" {
		for _, dir := range []string{root, filepath.Join(root, "config"), nested} {
			info, err := os.Stat(dir)
			if err != nil {
				t.Fatalf("Stat(%s): %v", dir, err)
			}
			if info.Mode().Perm() != 0o700 {
				t.Fatalf("dir %s perm = %04o, want 0700", dir, info.Mode().Perm())
			}
		}
	}

	// 运行期外部删除根目录后，再次调用必须自动重建并加固（无 sync.Once 缓存失效）。
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if err := EnsureManagedDir(root, nested); err != nil {
		t.Fatalf("EnsureManagedDir runtime self-heal failed: %v", err)
	}
	if _, err := StatDirNoFollow(nested); err != nil {
		t.Fatalf("expected recreated nested dir, got %v", err)
	}

	// 拒绝越界路径与相似前缀路径。
	for _, outside := range []string{
		filepath.Join(base, "outside"),
		filepath.Join(base, ".tunnelkit-other"),
		filepath.Join(root, "..", "escape"),
	} {
		if err := EnsureManagedDir(root, outside); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("EnsureManagedDir(%q) = %v, want os.ErrInvalid", outside, err)
		}
	}

	// 拒绝中间目录或叶目录符号链接。
	if runtime.GOOS != "windows" {
		outside := filepath.Join(base, "real-outside")
		if err := os.Mkdir(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		linkMid := filepath.Join(root, "linked")
		if err := os.Symlink(outside, linkMid); err != nil {
			t.Fatal(err)
		}
		if err := EnsureManagedDir(root, filepath.Join(linkMid, "leaf")); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("EnsureManagedDir through symlink mid = %v, want os.ErrInvalid", err)
		}
		if err := EnsureManagedDir(root, linkMid); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("EnsureManagedDir on symlink leaf = %v, want os.ErrInvalid", err)
		}
	}
}

func TestWritePrivateFileDoesNotMutateExistingParentDirAndRejectsSymlinkTarget(t *testing.T) {
	sharedDir := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(sharedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(sharedDir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	target := filepath.Join(sharedDir, "export.json")
	if err := WritePrivateFile(target, []byte("ok\n")); err != nil {
		t.Fatalf("WritePrivateFile failed: %v", err)
	}
	if HasBroadPermissions(target) {
		t.Fatal("expected target file itself to be private")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(sharedDir)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Fatalf("WritePrivateFile mutated existing parent dir perm to %04o, want 0755", info.Mode().Perm())
		}
	}

	// 拒绝写入目录目标。
	dirTarget := filepath.Join(sharedDir, "sub")
	if err := os.Mkdir(dirTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WritePrivateFile(dirTarget, []byte("x")); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("WritePrivateFile(dir) = %v, want os.ErrInvalid", err)
	}

	// 拒绝替换符号链接目标且不篡改指向文件。
	if runtime.GOOS != "windows" {
		realOutside := filepath.Join(sharedDir, "outside.txt")
		if err := os.WriteFile(realOutside, []byte("original\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		linkTarget := filepath.Join(sharedDir, "link.json")
		if err := os.Symlink(realOutside, linkTarget); err != nil {
			t.Fatal(err)
		}
		if err := WritePrivateFile(linkTarget, []byte("overwrite\n")); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("WritePrivateFile(symlink) = %v, want os.ErrInvalid", err)
		}
		got, err := os.ReadFile(realOutside)
		if err != nil || string(got) != "original\n" {
			t.Fatalf("symlink target mutated: (%q, %v)", string(got), err)
		}

		// 允许外部父目录为符号链接（如 macOS /tmp 或同步目录），写入成功且不修改父目录权限。
		linkParent := filepath.Join(sharedDir, "parent-link")
		if err := os.Symlink(sharedDir, linkParent); err != nil {
			t.Fatal(err)
		}
		viaLink := filepath.Join(linkParent, "via-link.json")
		if err := WritePrivateFile(viaLink, []byte("via-link\n")); err != nil {
			t.Fatalf("WritePrivateFile(symlink parent) = %v, want nil", err)
		}
		if HasBroadPermissions(viaLink) {
			t.Fatal("expected file written via symlink parent to be private")
		}
		if info, err := os.Stat(sharedDir); err != nil || info.Mode().Perm() != 0o755 {
			t.Fatalf("WritePrivateFile via symlink parent mutated dir perm: info=%v err=%v", info, err)
		}
	}
}

func TestQuarantineCorruptFileCollisionAndSymlinkRejection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	fixed := time.Date(2026, 12, 9, 10, 20, 30, 0, time.UTC)

	if err := os.WriteFile(path, []byte("{corrupt-1"), 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := QuarantineCorruptFile(path, fixed)
	if err != nil {
		t.Fatalf("first QuarantineCorruptFile: %v", err)
	}
	wantFirst := path + ".corrupt-20261209T102030Z"
	if first != wantFirst {
		t.Fatalf("first quarantine path = %q, want %q", first, wantFirst)
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected original path removed after quarantine, err = %v", err)
	}

	// 同秒碰撞应追加递增序号。
	if err := os.WriteFile(path, []byte("{corrupt-2"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := QuarantineCorruptFile(path, fixed)
	if err != nil {
		t.Fatalf("second QuarantineCorruptFile: %v", err)
	}
	if !strings.HasSuffix(second, ".corrupt-20261209T102030Z-1") {
		t.Fatalf("second quarantine path = %q, want -1 suffix", second)
	}

	// 拒绝隔离目录与符号链接。
	if _, err := QuarantineCorruptFile(dir, fixed); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("QuarantineCorruptFile(dir) = %v, want os.ErrInvalid", err)
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(dir, "link.json")
		if err := os.Symlink(first, link); err != nil {
			t.Fatal(err)
		}
		if _, err := QuarantineCorruptFile(link, fixed); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("QuarantineCorruptFile(symlink) = %v, want os.ErrInvalid", err)
		}

		// 拒绝在符号链接父目录内执行损坏文件隔离。
		outsideDir := t.TempDir()
		outsideFile := filepath.Join(outsideDir, "settings.json")
		if err := os.WriteFile(outsideFile, []byte("{bad"), 0o600); err != nil {
			t.Fatal(err)
		}
		linkDir := filepath.Join(dir, "linked-dir")
		if err := os.Symlink(outsideDir, linkDir); err != nil {
			t.Fatal(err)
		}
		if _, err := QuarantineCorruptFile(filepath.Join(linkDir, "settings.json"), fixed); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("QuarantineCorruptFile(symlink parent) = %v, want os.ErrInvalid", err)
		}
		if _, err := os.Lstat(outsideFile); err != nil {
			t.Fatalf("outside file behind symlink parent must remain untouched: %v", err)
		}
	}
}
