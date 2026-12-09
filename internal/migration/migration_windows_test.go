//go:build windows

package migration

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"tunnelkit/internal/storage"
)

func protectWithWindowsDPAPIForTest(t *testing.T, raw []byte) []byte {
	t.Helper()
	inBlob := windows.DataBlob{
		Size: uint32(len(raw)),
		Data: &raw[0],
	}
	var outBlob windows.DataBlob
	if err := windows.CryptProtectData(&inBlob, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &outBlob); err != nil {
		t.Fatalf("CryptProtectData: %v", err)
	}
	defer func() {
		_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))
	}()
	out := make([]byte, outBlob.Size)
	copy(out, unsafe.Slice(outBlob.Data, outBlob.Size))
	return out
}

func TestWindowsLegacyDPAPIAndLayoutCombinedMigration(t *testing.T) {
	rawKey := make([]byte, portableMasterKeySize)
	if _, err := rand.Read(rawKey); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}

	root := t.TempDir()
	dpapiBlob := protectWithWindowsDPAPIForTest(t, rawKey)
	if !hasDPAPIMagic(dpapiBlob) {
		t.Fatal("expected Win32 CryptProtectData output to start with standard DPAPI header")
	}

	// 模拟 Windows v1.1.3 跨代直跳升级：根目录存在 DPAPI secret.key 与无封套 profiles.json。
	legacyKeyPath := filepath.Join(root, "secret.key")
	if err := storage.WriteFile(legacyKeyPath, []byte(base64.StdEncoding.EncodeToString(dpapiBlob)+"\n"), 0o600); err != nil {
		t.Fatalf("write legacy DPAPI key: %v", err)
	}
	if err := storage.WriteFile(filepath.Join(root, "profiles.json"), []byte(`[]`), 0o600); err != nil {
		t.Fatalf("write legacy profiles.json: %v", err)
	}

	report, err := Run(root)
	if err != nil {
		t.Fatalf("Run failed on Windows DPAPI + layout migration: %v", err)
	}
	if !report.KeyMigrated {
		t.Fatalf("expected KeyMigrated=true, got report=%+v", report)
	}

	keyPath := storage.SecretKeyPath(root)
	migratedRaw, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("ReadFile migrated key: %v", err)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(migratedRaw)))
	if err != nil || !bytes.Equal(decoded, rawKey) {
		t.Fatalf("migrated key mismatch: len=%d err=%v", len(decoded), err)
	}
	if storage.HasBroadPermissions(keyPath) {
		t.Fatal("expected migrated secret.key to have tightened Windows Protected DACL")
	}
}
