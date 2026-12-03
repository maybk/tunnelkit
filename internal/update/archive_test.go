package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExtractArchiveAndAtomicReplaceHelpers(t *testing.T) {
	tmpDir := t.TempDir()

	// 1. 测试 ZIP 解压与缺失目标文件报错
	zipPath := filepath.Join(tmpDir, "pkg.zip")
	zipBuf := new(bytes.Buffer)
	zw := zip.NewWriter(zipBuf)
	for name, body := range map[string]string{
		"nested/tunnelkit.exe":        "new-gui-binary",
		"nested/tunnelkit-helper.exe": "new-helper-binary",
	} {
		fw, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zw.Create: %v", err)
		}
		_, _ = fw.Write([]byte(body))
	}
	_ = zw.Close()
	if err := os.WriteFile(zipPath, zipBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("write zip: %v", err)
	}

	zipOutDir := filepath.Join(tmpDir, "zip-out")
	if err := os.MkdirAll(zipOutDir, 0o700); err != nil {
		t.Fatalf("mkdir zip-out: %v", err)
	}
	if err := ExtractZipTargets(zipPath, zipOutDir, map[string]os.FileMode{
		"tunnelkit.exe":        0o755,
		"tunnelkit-helper.exe": 0o755,
	}); err != nil {
		t.Fatalf("ExtractZipTargets failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(zipOutDir, "tunnelkit.exe")); err != nil {
		t.Fatalf("expected extracted tunnelkit.exe: %v", err)
	}
	if err := ExtractZipTargets(zipPath, zipOutDir, map[string]os.FileMode{
		"missing.exe": 0o755,
	}); err == nil {
		t.Fatal("expected error when required target is missing in zip")
	}

	// 2. 测试 TAR.GZ 解压与缺失目标文件报错
	tarGzPath := filepath.Join(tmpDir, "pkg.tar.gz")
	tarBuf := new(bytes.Buffer)
	gw := gzip.NewWriter(tarBuf)
	tw := tar.NewWriter(gw)
	for name, body := range map[string]string{
		"tunnelkit":        "linux-gui-binary",
		"tunnelkit-helper": "linux-helper-binary",
	} {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o755,
			Size: int64(len(body)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tw.WriteHeader: %v", err)
		}
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	_ = gw.Close()
	if err := os.WriteFile(tarGzPath, tarBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("write tar.gz: %v", err)
	}

	tarOutDir := filepath.Join(tmpDir, "tar-out")
	if err := os.MkdirAll(tarOutDir, 0o700); err != nil {
		t.Fatalf("mkdir tar-out: %v", err)
	}
	if err := ExtractTarGzTargets(tarGzPath, tarOutDir, map[string]os.FileMode{
		"tunnelkit":        0o755,
		"tunnelkit-helper": 0o755,
	}); err != nil {
		t.Fatalf("ExtractTarGzTargets failed: %v", err)
	}
	if err := ExtractTarGzTargets(tarGzPath, tarOutDir, map[string]os.FileMode{
		"missing-bin": 0o755,
	}); err == nil {
		t.Fatal("expected error when required target is missing in tar.gz")
	}

	// 3. 测试备份替换（Windows 模式 useAtomicRename=false 与 Linux 模式 useAtomicRename=true）及回滚
	installDir := filepath.Join(tmpDir, "install")
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		t.Fatalf("mkdir installDir: %v", err)
	}
	dstGUI := filepath.Join(installDir, "tunnelkit")
	dstHelper := filepath.Join(installDir, "tunnelkit-helper")
	if err := os.WriteFile(dstGUI, []byte("old-gui"), 0o755); err != nil {
		t.Fatalf("write old gui: %v", err)
	}
	if err := os.WriteFile(dstHelper, []byte("old-helper"), 0o755); err != nil {
		t.Fatalf("write old helper: %v", err)
	}

	if err := ReplaceFilesWithBackup(tarOutDir, installDir, []string{"tunnelkit", "tunnelkit-helper"}, 0o755, false); err != nil {
		t.Fatalf("ReplaceFilesWithBackup (copy mode) failed: %v", err)
	}
	gotGUI, err := os.ReadFile(dstGUI)
	if err != nil || string(gotGUI) != "linux-gui-binary" {
		t.Fatalf("unexpected dstGUI content: %q (err=%v)", gotGUI, err)
	}
	if _, err := os.Stat(dstGUI + ".old"); err != nil {
		t.Fatalf("expected backup file %s.old to exist: %v", dstGUI, err)
	}

	CleanDirectoryBackups(installDir)
	if _, err := os.Stat(dstGUI + ".old"); !os.IsNotExist(err) {
		t.Fatalf("expected CleanDirectoryBackups to remove .old file, err=%v", err)
	}

	if err := ReplaceFilesWithBackup(tarOutDir, installDir, []string{"tunnelkit", "tunnelkit-helper"}, 0o755, true); err != nil {
		t.Fatalf("ReplaceFilesWithBackup (atomic rename mode) failed: %v", err)
	}

	// 测试当第二个源文件不存在时自动回滚第一个文件
	if err := os.WriteFile(dstGUI, []byte("rollback-baseline"), 0o755); err != nil {
		t.Fatalf("write baseline gui: %v", err)
	}
	if err := ReplaceFilesWithBackup(tarOutDir, installDir, []string{"tunnelkit", "non-existent-file"}, 0o755, false); err == nil {
		t.Fatal("expected error when replacing non-existent file")
	}
	rolledBack, err := os.ReadFile(dstGUI)
	if err != nil || string(rolledBack) != "rollback-baseline" {
		t.Fatalf("expected dstGUI to rollback to 'rollback-baseline', got %q (err=%v)", rolledBack, err)
	}

	// 4. 测试路径解析与清理辅助函数
	CleanupOldArtifacts()
	if exe, err := ResolveExecutablePath(); err != nil || exe == "" {
		t.Fatalf("ResolveExecutablePath failed: exe=%q err=%v", exe, err)
	}
	bundle, ok := ResolveMacAppBundlePath("/Applications/tunnelkit.app/Contents/MacOS/tunnelkit")
	if !ok || bundle != "/Applications/tunnelkit.app" {
		t.Fatalf("unexpected bundle path: %q (ok=%v)", bundle, ok)
	}
	if backslashDir, ok := ResolveMacAppBundlePath(`/Users/alice/a\b/TunnelKit.App/Contents/MacOS/tunnelkit`); !ok || backslashDir != `/Users/alice/a\b/TunnelKit.App` {
		t.Fatalf("expected literal backslash in POSIX directory to be preserved: %q (ok=%v)", backslashDir, ok)
	}
	for _, invalid := range []string{
		"/usr/local/bin/tunnelkit",
		"/.app/Contents/MacOS/tunnelkit",
		"TunnelKit.app/Contents/MacOS/tunnelkit",
		`\Applications\TunnelKit.App\Contents\MacOS\tunnelkit`,
	} {
		if _, ok := ResolveMacAppBundlePath(invalid); ok {
			t.Fatalf("expected ok=false for non-app-bundle path %q", invalid)
		}
	}

	if !CanInstallInPlace("darwin", "/Applications/TunnelKit.app/Contents/MacOS/tunnelkit", "", "") {
		t.Fatal("expected darwin .app bundle to support in-place self-update")
	}
	if !CanInstallInPlace("darwin", "/Users/alice/Applications/TunnelKit.app/Contents/MacOS/tunnelkit", "", "") {
		t.Fatal("expected user Applications darwin .app bundle to support in-place self-update")
	}
	for _, blockedMac := range []string{
		"/usr/local/bin/tunnelkit",
		"/Volumes/TunnelKit/TunnelKit.app/Contents/MacOS/tunnelkit",
		"/private/var/folders/xx/yy/T/AppTranslocation/1234/d/TunnelKit.app/Contents/MacOS/tunnelkit",
	} {
		if CanInstallInPlace("darwin", blockedMac, "", "") {
			t.Fatalf("expected darwin path %q to be blocked from in-place self-update", blockedMac)
		}
	}
	if !CanInstallInPlace("windows", `C:\Program Files\TunnelKit\tunnelkit.exe`, "", "") {
		t.Fatal("expected windows exe to support in-place self-update")
	}
	if CanInstallInPlace("windows", `C:\Users\alice\scoop\apps\tunnelkit\1.1.6\tunnelkit.exe`, "", "") {
		t.Fatal("expected windows Scoop-managed path to be blocked from in-place self-update")
	}
	for _, allowedLinux := range []string{
		"/usr/local/bin/tunnelkit",
		"/opt/tunnelkit/tunnelkit",
		"/home/alice/.local/bin/tunnelkit",
	} {
		if !CanInstallInPlace("linux", allowedLinux, "", "") {
			t.Fatalf("expected linux manual install path %q to support in-place self-update", allowedLinux)
		}
	}
	for _, blockedLinux := range []string{
		"/usr/bin/tunnelkit",
		"/bin/tunnelkit",
		"/sbin/tunnelkit",
		"/usr/sbin/tunnelkit",
		"/snap/tunnelkit/current/tunnelkit",
		"/nix/store/abc-tunnelkit/bin/tunnelkit",
		"/app/bin/tunnelkit",
		"/home/linuxbrew/.linuxbrew/bin/tunnelkit",
	} {
		if CanInstallInPlace("linux", blockedLinux, "", "") {
			t.Fatalf("expected linux package-managed path %q to be blocked from in-place self-update", blockedLinux)
		}
	}
	if CanInstallInPlace("linux", "/tmp/.mount_tunnelkit/usr/local/bin/tunnelkit", "/home/user/TunnelKit.AppImage", "") {
		t.Fatal("expected linux AppImage mount not to support tar.gz in-place self-update")
	}
	if CanInstallInPlace("linux", "/usr/local/bin/tunnelkit", "", "dev.tunnelkit.TunnelKit") {
		t.Fatal("expected linux Flatpak sandbox not to support in-place self-update")
	}
	if CanInstallInPlace("freebsd", "/usr/local/bin/tunnelkit", "", "") {
		t.Fatal("expected unsupported OS to return false")
	}
}

func TestExtractZipTargetsSkipsSymlinks(t *testing.T) {
	tmpDir := t.TempDir()
	zipPath := filepath.Join(tmpDir, "symlink.zip")
	buf := new(bytes.Buffer)
	zw := zip.NewWriter(buf)

	hdr := &zip.FileHeader{Name: "tunnelkit.exe"}
	hdr.SetMode(os.ModeSymlink | 0o777)
	fw, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("/etc/passwd"))
	_ = zw.Close()

	if err := os.WriteFile(zipPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ExtractZipTargets(zipPath, t.TempDir(), map[string]os.FileMode{"tunnelkit.exe": 0o755}); err == nil {
		t.Fatal("expected symlink entry to be ignored and trigger missing target error")
	}
}

func TestOrphanOldBackupPreservedAcrossCleanupAndFailedRetry(t *testing.T) {
	tmpDir := t.TempDir()
	installDir := filepath.Join(tmpDir, "install")
	stageDir := filepath.Join(tmpDir, "stage")
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 模拟上次更新在重命名 .old 后异常中断：主文件缺失，仅存 .old 唯一备份。
	orphanOld := filepath.Join(installDir, "tunnelkit.old")
	if err := os.WriteFile(orphanOld, []byte("only-backup"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 启动清理必须保留孤儿 .old，防止丢失唯一备份。
	CleanDirectoryBackups(installDir)
	if _, err := os.Stat(orphanOld); err != nil {
		t.Fatalf("CleanDirectoryBackups must preserve orphan .old when main binary is missing: %v", err)
	}

	// 重试替换在写入阶段失败（stage 中缺少源文件）时，应自动将孤儿 .old 恢复为主文件。
	if err := ReplaceFilesWithBackup(stageDir, installDir, []string{"tunnelkit"}, 0o755, false); err == nil {
		t.Fatal("expected ReplaceFilesWithBackup to fail when staged source is missing")
	}
	restored, err := os.ReadFile(filepath.Join(installDir, "tunnelkit"))
	if err != nil || string(restored) != "only-backup" {
		t.Fatalf("expected orphan .old to be restored to tunnelkit, got %q (err=%v)", restored, err)
	}
}

func TestRetryOnTransientBackoffAndShortCircuit(t *testing.T) {
	transientErr := errors.New("transient lock")
	fatalErr := errors.New("fatal error")
	isTransient := func(err error) bool { return errors.Is(err, transientErr) }

	// 1. 瞬时错误按指数退避并封顶后恢复成功。
	var sleeps []time.Duration
	attempts := 0
	err := retryOnTransient(func() error {
		attempts++
		if attempts < 5 {
			return transientErr
		}
		return nil
	}, isTransient, 10, 20*time.Millisecond, 50*time.Millisecond, func(d time.Duration) {
		sleeps = append(sleeps, d)
	})
	if err != nil {
		t.Fatalf("expected eventual success, got %v", err)
	}
	wantSleeps := []time.Duration{20 * time.Millisecond, 40 * time.Millisecond, 50 * time.Millisecond, 50 * time.Millisecond}
	if len(sleeps) != len(wantSleeps) {
		t.Fatalf("sleep count = %d (%v), want %v", len(sleeps), sleeps, wantSleeps)
	}
	for i := range wantSleeps {
		if sleeps[i] != wantSleeps[i] {
			t.Fatalf("sleep[%d] = %v, want %v", i, sleeps[i], wantSleeps[i])
		}
	}

	// 2. 非瞬时错误立即短路，不休眠不重试。
	shortCircuitCalls := 0
	shortCircuitSleeps := 0
	err = retryOnTransient(func() error {
		shortCircuitCalls++
		return fatalErr
	}, isTransient, 10, 20*time.Millisecond, 50*time.Millisecond, func(time.Duration) {
		shortCircuitSleeps++
	})
	if !errors.Is(err, fatalErr) || shortCircuitCalls != 1 || shortCircuitSleeps != 0 {
		t.Fatalf("expected immediate short-circuit: err=%v calls=%d sleeps=%d", err, shortCircuitCalls, shortCircuitSleeps)
	}

	// 3. 持续瞬时错误在上限次后退出。
	exhaustedCalls := 0
	err = retryOnTransient(func() error {
		exhaustedCalls++
		return transientErr
	}, isTransient, 3, time.Millisecond, 2*time.Millisecond, func(time.Duration) {})
	if !errors.Is(err, transientErr) || exhaustedCalls != 3 {
		t.Fatalf("expected exhaustion after 3 attempts: err=%v calls=%d", err, exhaustedCalls)
	}
}
