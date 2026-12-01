package profile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestStoreDeletePreservesSecretWhenProfileWriteFails(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root)

	saved, err := store.Save(Input{
		Name:     "主网关",
		Host:     "vpn.example.com",
		Username: "alice",
		Password: "keep-me-on-failure",
	})
	if err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	writeErr := errors.New("simulated profiles.json write failure")
	store.writeProfilesFn = func([]Profile) error { return writeErr }
	if err := store.Delete(saved.ID); !errors.Is(err, writeErr) {
		t.Fatalf("Delete err = %v, want %v", err, writeErr)
	}
	store.writeProfilesFn = nil

	// 配置和密码均必须完整保留，不出现“删除失败但密码永久丢失”的破坏状态。
	got, pwd, err := store.GetWithPassword(saved.ID)
	if err != nil {
		t.Fatalf("GetWithPassword after failed Delete failed: %v", err)
	}
	if got.ID != saved.ID || pwd != "keep-me-on-failure" {
		t.Fatalf("unexpected profile/password after failed Delete: id=%q pwd=%q", got.ID, pwd)
	}
}

func TestStoreSaveRollsBackSecretWhenProfileWriteFails(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root)

	// 1. 新建配置在写 profiles.json 失败时，必须回滚删除刚写入的孤儿密码条目。
	writeErr := errors.New("simulated write failure on create")
	store.writeProfilesFn = func([]Profile) error { return writeErr }
	if _, err := store.Save(Input{
		Name:     "新网关",
		Host:     "new.example.com",
		Username: "bob",
		Password: "ephemeral-password",
	}); !errors.Is(err, writeErr) {
		t.Fatalf("Save(create) err = %v, want %v", err, writeErr)
	}
	store.writeProfilesFn = nil

	ids, err := store.secrets.idSet()
	if err != nil {
		t.Fatalf("idSet failed: %v", err)
	}
	if len(ids) != 0 {
		t.Fatalf("expected secret rollback to leave 0 secrets, got %v", ids)
	}

	// 2. 更新已有配置密码在写 profiles.json 失败时，必须将密码准确回滚至原值。
	existing, err := store.Save(Input{
		Name:     "生产网关",
		Host:     "prod.example.com",
		Username: "alice",
		Password: "original-password",
	})
	if err != nil {
		t.Fatalf("initial Save failed: %v", err)
	}

	updateErr := errors.New("simulated write failure on update")
	store.writeProfilesFn = func([]Profile) error { return updateErr }
	if _, err := store.Save(Input{
		ID:       existing.ID,
		Name:     "生产网关-新名称",
		Host:     "prod2.example.com",
		Username: "alice",
		Password: "replacement-password",
	}); !errors.Is(err, updateErr) {
		t.Fatalf("Save(update) err = %v, want %v", err, updateErr)
	}
	store.writeProfilesFn = nil

	got, pwd, err := store.GetWithPassword(existing.ID)
	if err != nil {
		t.Fatalf("GetWithPassword after failed update failed: %v", err)
	}
	if got.Name != "生产网关" || pwd != "original-password" {
		t.Fatalf("expected rolled back profile/password, got name=%q pwd=%q", got.Name, pwd)
	}
}

func TestPrepareStorageEmptyDirNoIndexWriteAndInitializedDirTightens(t *testing.T) {
	emptyRoot := t.TempDir()
	NewStore(emptyRoot).PrepareStorage()
	entries, err := os.ReadDir(emptyRoot)
	if err != nil {
		t.Fatalf("ReadDir emptyRoot: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("PrepareStorage must not create any files in empty dir, got %d entries", len(entries))
	}

	root := t.TempDir()
	store := NewStore(root)
	if _, err := store.Save(Input{
		Name:     "dir-tighten",
		Host:     "vpn.example.com",
		Username: "alice",
		Password: "secret",
	}); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(root, 0o755); err != nil {
			t.Fatal(err)
		}
		store.PrepareStorage()
		info, err := os.Stat(root)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("PrepareStorage did not tighten root dir perm: got %04o, want 0700", info.Mode().Perm())
		}
		for _, marker := range []string{".metadata_never_index", ".trackerignore"} {
			if _, err := os.Lstat(filepath.Join(root, marker)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected Unix no-index marker %s: stat err = %v", marker, err)
			}
		}
	}
}

func TestPatchSettingsInitializesFreshDataDir(t *testing.T) {
	root := filepath.Join(t.TempDir(), "fresh")
	store := NewStore(root)
	theme := "dark"
	if _, err := store.PatchSettings(SettingsPatch{Theme: &theme}); err != nil {
		t.Fatalf("PatchSettings failed: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(root)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("PatchSettings data dir perm = %04o, want 0700", info.Mode().Perm())
		}
		for _, marker := range []string{".metadata_never_index", ".trackerignore"} {
			if _, err := os.Lstat(filepath.Join(root, marker)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected Unix no-index marker %s after PatchSettings: stat err = %v", marker, err)
			}
		}
	}
}
