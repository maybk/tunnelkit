package profile

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"tunnelkit/internal/storage"
)

func TestStoreSettingsDefaultsAndPatchPersistence(t *testing.T) {
	rootDir := t.TempDir()
	store := NewStore(rootDir)

	got, err := store.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings on missing file failed: %v", err)
	}
	if got != DefaultSettings() {
		t.Fatalf("GetSettings() = %+v, want %+v", got, DefaultSettings())
	}

	saved, err := store.PatchSettings(SettingsPatch{Theme: new("dark")})
	if err != nil {
		t.Fatalf("PatchSettings(theme) failed: %v", err)
	}
	if saved.Revision != 1 || saved.Theme != "dark" || !saved.AutoCheckUpdate {
		t.Fatalf("unexpected saved settings after theme patch: %+v", saved)
	}

	saved, err = store.PatchSettings(SettingsPatch{AutoCheckUpdate: new(false)})
	if err != nil {
		t.Fatalf("PatchSettings(autoCheckUpdate) failed: %v", err)
	}
	if saved.Revision != 2 || saved.Theme != "dark" || saved.AutoCheckUpdate {
		t.Fatalf("unexpected saved settings after autoCheckUpdate patch: %+v", saved)
	}

	if current, err := store.GetSettings(); err != nil || current != saved {
		t.Fatalf("current settings = %+v, err = %v", current, err)
	}
	raw, err := os.ReadFile(storage.SettingsPath(rootDir))
	if err != nil {
		t.Fatalf("read persisted settings.json: %v", err)
	}
	if strings.Contains(string(raw), `"revision"`) {
		t.Fatalf("settings.json must omit process-local revision, got:\n%s", raw)
	}
	saved.Revision = 0
	reloaded, err := NewStore(rootDir).GetSettings()
	if err != nil {
		t.Fatalf("reloaded GetSettings failed: %v", err)
	}
	if reloaded != saved {
		t.Fatalf("reloaded settings = %+v, want %+v", reloaded, saved)
	}
}

func TestStoreSettingsNormalizesInvalidThemeAndPreservesMissingFields(t *testing.T) {
	rootDir := t.TempDir()
	store := NewStore(rootDir)

	saved, err := store.PatchSettings(SettingsPatch{Theme: new("neon-pink")})
	if err != nil {
		t.Fatalf("PatchSettings(invalid theme) failed: %v", err)
	}
	if saved.Theme != "system" {
		t.Fatalf("Theme = %q, want system", saved.Theme)
	}

	// 缺少 autoCheckUpdate 字段的旧/手写 JSON 应保留默认 true，而非被零值覆盖为 false。
	rawPath := storage.SettingsPath(rootDir)
	if err := os.WriteFile(rawPath, []byte(`{"theme":"light"}`+"\n"), 0o600); err != nil {
		t.Fatalf("write raw settings: %v", err)
	}
	got, err := store.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings on legacy partial JSON failed: %v", err)
	}
	if got.Theme != "light" || !got.AutoCheckUpdate || got.SkippedUpdateVersion != "" {
		t.Fatalf("GetSettings() = %+v, want Theme=light AutoCheckUpdate=true SkippedUpdateVersion=''", got)
	}

	// skippedUpdateVersion 应持久化并归一化；非法或超长值会被置空。
	saved, err = store.PatchSettings(SettingsPatch{SkippedUpdateVersion: new("  v1.2.3-rc.1  ")})
	if err != nil {
		t.Fatalf("PatchSettings(skippedUpdateVersion) failed: %v", err)
	}
	if saved.SkippedUpdateVersion != "1.2.3-rc.1" {
		t.Fatalf("SkippedUpdateVersion = %q, want 1.2.3-rc.1", saved.SkippedUpdateVersion)
	}
	if reloaded, err := NewStore(rootDir).GetSettings(); err != nil || reloaded.SkippedUpdateVersion != "1.2.3-rc.1" {
		t.Fatalf("reloaded SkippedUpdateVersion = %+v, err=%v", reloaded, err)
	}

	for _, invalid := range []string{"../evil", "1.2.3 bad", "abc", strings.Repeat("1", 33), ""} {
		gotInvalid, patchErr := store.PatchSettings(SettingsPatch{SkippedUpdateVersion: new(invalid)})
		if patchErr != nil {
			t.Fatalf("PatchSettings(invalid %q) failed: %v", invalid, patchErr)
		}
		if gotInvalid.SkippedUpdateVersion != "" {
			t.Fatalf("invalid skippedUpdateVersion %q normalized to %q, want empty", invalid, gotInvalid.SkippedUpdateVersion)
		}
	}

	// 损坏 JSON 应返回明确错误。
	if err := os.WriteFile(rawPath, []byte("{bad json"), 0o600); err != nil {
		t.Fatalf("write corrupted settings: %v", err)
	}
	if _, err := store.GetSettings(); err == nil {
		t.Fatal("expected error for corrupted settings JSON")
	}
}

func TestStoreSettingsConcurrentPatchAndPrepareStorage(t *testing.T) {
	rootDir := t.TempDir()
	store := NewStore(rootDir)

	modes := []string{"system", "light", "dark"}
	var wg sync.WaitGroup
	for idx := range 12 {
		wg.Go(func() {
			if _, err := store.PatchSettings(SettingsPatch{
				Theme:           new(modes[idx%len(modes)]),
				AutoCheckUpdate: new(idx%2 == 0),
			}); err != nil {
				t.Errorf("concurrent PatchSettings(%d) failed: %v", idx, err)
			}
		})
	}
	wg.Wait()

	if _, err := os.Stat(filepath.Join(rootDir, "settings.json")); err != nil {
		t.Fatalf("expected settings.json to exist: %v", err)
	}
	store.PrepareStorage()
	if _, err := store.GetSettings(); err != nil {
		t.Fatalf("GetSettings after concurrent updates failed: %v", err)
	}
}
