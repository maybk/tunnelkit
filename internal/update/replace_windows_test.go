//go:build windows

package update

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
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

func TestNeedsWindowsElevation(t *testing.T) {
	writableDir := t.TempDir()
	if needsWindowsElevation(writableDir) {
		t.Fatal("writable directory should not require elevation")
	}
	entries, err := os.ReadDir(writableDir)
	if err != nil {
		t.Fatalf("ReadDir writableDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("write probe leaked temporary files: %v", entries)
	}

	if needsWindowsElevation(filepath.Join(writableDir, "missing-dir")) {
		t.Fatal("non-existent directory should not trigger elevation")
	}

	if !needsWindowsElevationWithProbe(writableDir, func(string, string) (*os.File, error) {
		return nil, &os.PathError{Op: "open", Path: writableDir, Err: os.ErrPermission}
	}) {
		t.Fatal("permission denied probe must require elevation")
	}
}
