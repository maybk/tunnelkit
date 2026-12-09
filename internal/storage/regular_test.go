package storage

import (
	"bytes"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestReadRegularFileBounded(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.txt")
	want := []byte("hello-regular-file")
	if err := WriteFile(path, want, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	t.Run("regular and empty files", func(t *testing.T) {
		got, info, err := ReadRegularFileBounded(path, int64(len(want)))
		if err != nil {
			t.Fatalf("ReadRegularFileBounded: %v", err)
		}
		if !bytes.Equal(got, want) || info == nil || !info.Mode().IsRegular() {
			t.Fatalf("ReadRegularFileBounded = (%q, %v), want %q", got, info, want)
		}

		emptyPath := filepath.Join(dir, "empty.txt")
		if err := WriteFile(emptyPath, nil, 0o600); err != nil {
			t.Fatalf("WriteFile empty: %v", err)
		}
		gotEmpty, emptyInfo, err := ReadRegularFileBounded(emptyPath, 0)
		if err != nil || len(gotEmpty) != 0 || emptyInfo == nil || !emptyInfo.Mode().IsRegular() {
			t.Fatalf("ReadRegularFileBounded(empty, 0) = (%q, %v, %v)", gotEmpty, emptyInfo, err)
		}

		// 验证 maxBytes == math.MaxInt64 不会发生 +1 整数溢出导致读空。
		gotMax, _, err := ReadRegularFileBounded(path, math.MaxInt64)
		if err != nil || !bytes.Equal(gotMax, want) {
			t.Fatalf("ReadRegularFileBounded(MaxInt64) = (%q, %v), want %q", gotMax, err, want)
		}
	})

	t.Run("missing file", func(t *testing.T) {
		missing := filepath.Join(dir, "missing.txt")
		if _, _, err := ReadRegularFileBounded(missing, 64); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("missing file err = %v, want fs.ErrNotExist", err)
		}
		assertOpenRegularErr(t, missing, fs.ErrNotExist)
	})

	t.Run("negative and oversized bounds", func(t *testing.T) {
		if _, _, err := ReadRegularFileBounded(path, -1); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("negative bound err = %v, want os.ErrInvalid", err)
		}
		if _, _, err := ReadRegularFileBounded(path, 0); !errors.Is(err, ErrFileTooLarge) || !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("zero bound on non-empty file err = %v, want ErrFileTooLarge + os.ErrInvalid", err)
		}
		if _, _, err := ReadRegularFileBounded(path, int64(len(want)-1)); !errors.Is(err, ErrFileTooLarge) || !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("oversized file err = %v, want ErrFileTooLarge + os.ErrInvalid", err)
		}
	})

	t.Run("directory", func(t *testing.T) {
		if _, _, err := ReadRegularFileBounded(dir, 64); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("directory err = %v, want os.ErrInvalid", err)
		}
		assertOpenRegularErr(t, dir, os.ErrInvalid)
	})

	t.Run("symlink and dangling symlink", func(t *testing.T) {
		linkPath := filepath.Join(dir, "link.txt")
		if err := os.Symlink(path, linkPath); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlink creation unavailable on Windows: %v", err)
			}
			t.Fatalf("Symlink: %v", err)
		}
		if _, _, err := ReadRegularFileBounded(linkPath, 64); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("symlink err = %v, want os.ErrInvalid", err)
		}
		assertOpenRegularErr(t, linkPath, os.ErrInvalid)
		if _, err := TailFile(linkPath, 64); err == nil {
			t.Fatal("TailFile must reject symlink")
		}

		danglingLink := filepath.Join(dir, "dangling.txt")
		if err := os.Symlink(filepath.Join(dir, "absent.txt"), danglingLink); err != nil {
			t.Fatalf("dangling Symlink: %v", err)
		}
		if _, _, err := ReadRegularFileBounded(danglingLink, 64); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("dangling symlink err = %v, want os.ErrInvalid", err)
		}
		assertOpenRegularErr(t, danglingLink, os.ErrInvalid)
	})
}

func TestOpenManagedAppendAndResetFile(t *testing.T) {
	t.Run("creates private dir, appends, and keeps writing at offset zero after ResetManagedFile", func(t *testing.T) {
		root := t.TempDir()
		logPath := LogPath(root, "prof-1")

		f, err := OpenManagedAppendFile(root, logPath)
		if err != nil {
			t.Fatalf("OpenManagedAppendFile: %v", err)
		}
		defer f.Close()

		if _, err := f.WriteString("line-1\n"); err != nil {
			t.Fatalf("WriteString line-1: %v", err)
		}
		if HasBroadPermissions(logPath) {
			t.Fatal("expected created log file not to have broad permissions")
		}
		if runtime.GOOS != "windows" {
			dirInfo, err := os.Stat(filepath.Dir(logPath))
			if err != nil {
				t.Fatalf("Stat logs dir: %v", err)
			}
			if dirInfo.Mode().Perm() != 0o700 {
				t.Fatalf("logs dir perm = %04o, want 0700", dirInfo.Mode().Perm())
			}
		}

		if err := ResetManagedFile(root, logPath); err != nil {
			t.Fatalf("ResetManagedFile while append handle open: %v", err)
		}
		if _, err := f.WriteString("line-2\n"); err != nil {
			t.Fatalf("WriteString line-2 after reset: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		got, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		if string(got) != "line-2\n" {
			t.Fatalf("log content after reset+append = %q, want %q", string(got), "line-2\n")
		}
	})

	t.Run("tightens pre-existing broad permissions on Unix", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix permission bit check")
		}
		dir := t.TempDir()
		logPath := filepath.Join(dir, "broad.log")
		if err := os.WriteFile(logPath, []byte("old\n"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if err := os.Chmod(logPath, 0o644); err != nil {
			t.Fatalf("Chmod: %v", err)
		}
		f, err := OpenManagedAppendFile(dir, logPath)
		if err != nil {
			t.Fatalf("OpenManagedAppendFile: %v", err)
		}
		_ = f.Close()
		if HasBroadPermissions(logPath) {
			t.Fatal("expected OpenManagedAppendFile to tighten broad permissions")
		}
	})

	t.Run("rejects directory, symlink, dangling symlink, and symlinked parent without mutating target", func(t *testing.T) {
		dir := t.TempDir()
		subDir := filepath.Join(dir, "sub")
		if err := os.Mkdir(subDir, 0o700); err != nil {
			t.Fatalf("Mkdir subDir: %v", err)
		}
		if f, err := OpenManagedAppendFile(dir, subDir); !errors.Is(err, os.ErrInvalid) {
			if f != nil {
				_ = f.Close()
			}
			t.Fatalf("OpenManagedAppendFile(dir) err = %v, want os.ErrInvalid", err)
		}
		if err := ResetManagedFile(dir, subDir); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("ResetManagedFile(dir) err = %v, want os.ErrInvalid", err)
		}

		target := filepath.Join(dir, "target.txt")
		const intact = "must-stay-intact\n"
		if err := os.WriteFile(target, []byte(intact), 0o600); err != nil {
			t.Fatalf("WriteFile target: %v", err)
		}
		linkPath := filepath.Join(dir, "link.log")
		if err := os.Symlink(target, linkPath); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlink creation unavailable on Windows: %v", err)
			}
			t.Fatalf("Symlink: %v", err)
		}
		if f, err := OpenManagedAppendFile(dir, linkPath); !errors.Is(err, os.ErrInvalid) {
			if f != nil {
				_ = f.Close()
			}
			t.Fatalf("OpenManagedAppendFile(symlink) err = %v, want os.ErrInvalid", err)
		}
		if err := ResetManagedFile(dir, linkPath); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("ResetManagedFile(symlink) err = %v, want os.ErrInvalid", err)
		}
		if got, err := os.ReadFile(target); err != nil || string(got) != intact {
			t.Fatalf("symlink target mutated: (%q, %v), want %q", string(got), err, intact)
		}

		absentTarget := filepath.Join(dir, "absent.txt")
		danglingLink := filepath.Join(dir, "dangling.log")
		if err := os.Symlink(absentTarget, danglingLink); err != nil {
			t.Fatalf("dangling Symlink: %v", err)
		}
		if f, err := OpenManagedAppendFile(dir, danglingLink); !errors.Is(err, os.ErrInvalid) {
			if f != nil {
				_ = f.Close()
			}
			t.Fatalf("OpenManagedAppendFile(dangling) err = %v, want os.ErrInvalid", err)
		}
		if err := ResetManagedFile(dir, danglingLink); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("ResetManagedFile(dangling) err = %v, want os.ErrInvalid", err)
		}
		if _, err := os.Lstat(absentTarget); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("dangling symlink target must not be created, stat err = %v", err)
		}

		realParent := filepath.Join(dir, "real-logs")
		if err := os.Mkdir(realParent, 0o700); err != nil {
			t.Fatalf("Mkdir realParent: %v", err)
		}
		linkParent := filepath.Join(dir, "link-logs")
		if err := os.Symlink(realParent, linkParent); err != nil {
			t.Fatalf("Symlink parent: %v", err)
		}
		if f, err := OpenManagedAppendFile(dir, filepath.Join(linkParent, "a.log")); !errors.Is(err, os.ErrInvalid) {
			if f != nil {
				_ = f.Close()
			}
			t.Fatalf("OpenManagedAppendFile(symlink parent) err = %v, want os.ErrInvalid", err)
		}
		if f, err := OpenManagedAppendFile(dir, filepath.Join(t.TempDir(), "escape.log")); !errors.Is(err, os.ErrInvalid) {
			if f != nil {
				_ = f.Close()
			}
			t.Fatalf("OpenManagedAppendFile(escape) err = %v, want os.ErrInvalid", err)
		}
	})
}

func TestReadRegularFileBoundedConcurrentAtomicReplace(t *testing.T) {
	const (
		readerWorkers = 4
		iterations    = 60
		maxReadBytes  = 4096
		payloadA      = "{\"schemaVersion\":1,\"data\":{\"state\":\"alpha\"}}\n"
		payloadB      = "{\"schemaVersion\":1,\"data\":{\"state\":\"bravo-longer\"}}\n"
	)

	dir := t.TempDir()
	target := filepath.Join(dir, "profiles.json")
	if err := WritePrivateFile(target, []byte(payloadA)); err != nil {
		t.Fatalf("initial WritePrivateFile: %v", err)
	}

	// 验证高频原子替换与并发读取之间不存在 Lstat/open TOCTOU 导致的 os.ErrInvalid 误报。
	var (
		done   atomic.Bool
		reads  atomic.Int64
		writes atomic.Int64
		wg     sync.WaitGroup
	)
	errCh := make(chan error, readerWorkers)
	reportErr := func(err error) {
		select {
		case errCh <- err:
		default:
		}
	}
	stopReaders := sync.OnceFunc(func() {
		done.Store(true)
		wg.Wait()
	})
	defer stopReaders()

	for range readerWorkers {
		wg.Go(func() {
			for !done.Load() {
				raw, info, err := ReadRegularFileBounded(target, maxReadBytes)
				if err != nil {
					if !isTransientWindowsContention(err) {
						reportErr(err)
						return
					}
					yieldWindowsContention()
					continue
				}
				if info == nil || (string(raw) != payloadA && string(raw) != payloadB) {
					reportErr(errors.New("unexpected partial or mismatched payload during concurrent replace"))
					return
				}
				reads.Add(1)
				yieldWindowsContention()
			}
		})
	}

	lastWritten := payloadA
	for i := range iterations {
		body := payloadA
		if i%2 == 1 {
			body = payloadB
		}
		if err := WritePrivateFile(target, []byte(body)); err != nil {
			if isTransientWindowsRenameContention(err) {
				continue
			}
			t.Fatalf("WritePrivateFile iteration %d: %v", i, err)
		}
		lastWritten = body
		writes.Add(1)
	}
	stopReaders()

	select {
	case err := <-errCh:
		t.Fatalf("concurrent ReadRegularFileBounded failed: %v", err)
	default:
	}
	if reads.Load() == 0 || writes.Load() == 0 {
		t.Fatalf("expected concurrent reads and writes to execute, got reads=%d writes=%d", reads.Load(), writes.Load())
	}

	finalRaw, _, err := ReadRegularFileBounded(target, maxReadBytes)
	if err != nil || string(finalRaw) != lastWritten {
		t.Fatalf("final ReadRegularFileBounded = (%q, %v), want %q", string(finalRaw), err, lastWritten)
	}
}

func assertOpenRegularErr(t *testing.T, path string, want error) {
	t.Helper()
	f, err := OpenRegularNoFollow(path)
	if f != nil {
		_ = f.Close()
	}
	if !errors.Is(err, want) {
		t.Fatalf("OpenRegularNoFollow(%q) err = %v, want %v", path, err, want)
	}
}

// isTransientWindowsContention 仅识别 Windows 并发句柄竞争导致的瞬态共享/拒绝访问错误，
// 避免掩盖 os.ErrInvalid、fs.ErrNotExist 或其他真实回归。
func isTransientWindowsContention(err error) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	if errors.Is(err, fs.ErrPermission) {
		return true
	}
	const (
		winErrSharingViolation syscall.Errno = 32 // ERROR_SHARING_VIOLATION
		winErrLockViolation    syscall.Errno = 33 // ERROR_LOCK_VIOLATION
	)
	return errors.Is(err, winErrSharingViolation) || errors.Is(err, winErrLockViolation)
}

// isTransientWindowsRenameContention 仅放行 Windows 上由 os.Rename（MoveFileExW）触发的句柄占用错误，
// 绝不掩盖临时文件创建或 ACL 收紧（chmod）等真实失败。
func isTransientWindowsRenameContention(err error) bool {
	if !isTransientWindowsContention(err) {
		return false
	}
	linkErr, ok := errors.AsType[*os.LinkError](err)
	return ok && linkErr.Op == "rename"
}

// yieldWindowsContention 在 Windows 上短暂让步，避免高频读循环持续占用目标句柄导致 MoveFileExW 饥饿。
func yieldWindowsContention() {
	if runtime.GOOS == "windows" {
		time.Sleep(2 * time.Millisecond)
	}
}
