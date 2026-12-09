package profile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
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

	// 缺少 autoCheckUpdate 字段的精简版本化 JSON 应保留默认 true，而非被零值覆盖为 false。
	rawPath := storage.SettingsPath(rootDir)
	if err := os.WriteFile(rawPath, []byte(`{"schemaVersion":1,"data":{"theme":"light"}}`+"\n"), 0o600); err != nil {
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

	// 损坏 JSON 应自动隔离为 .corrupt-* 并回退默认设置，且后续 PatchSettings 可正常落盘。
	if err := os.WriteFile(rawPath, []byte("{bad json"), 0o600); err != nil {
		t.Fatalf("write corrupted settings: %v", err)
	}
	gotCorrupt, err := store.GetSettings()
	if err != nil {
		t.Fatalf("expected corrupted settings JSON to self-heal, got err: %v", err)
	}
	if gotCorrupt.Theme != "system" || !gotCorrupt.AutoCheckUpdate || gotCorrupt.SkippedUpdateVersion != "" {
		t.Fatalf("GetSettings after corrupt self-heal = %+v, want defaults", gotCorrupt)
	}
	corruptMatches, err := filepath.Glob(rawPath + ".corrupt-*")
	if err != nil || len(corruptMatches) != 1 {
		t.Fatalf("expected 1 quarantined corrupt backup, got %v (err=%v)", corruptMatches, err)
	}
	if savedAfter, err := store.PatchSettings(SettingsPatch{Theme: new("dark")}); err != nil || savedAfter.Theme != "dark" {
		t.Fatalf("PatchSettings after corrupt self-heal = (%+v, %v)", savedAfter, err)
	}

	// 未来 schemaVersion 必须严格 Fail-Closed，绝不自动隔离改名或覆写。
	futureRaw := `{"schemaVersion":99,"data":{"theme":"dark"}}` + "\n"
	if err := os.WriteFile(rawPath, []byte(futureRaw), 0o600); err != nil {
		t.Fatalf("write future settings: %v", err)
	}
	if _, err := store.GetSettings(); !errors.Is(err, storage.ErrUnsupportedVersion) {
		t.Fatalf("GetSettings(future schemaVersion) err = %v, want ErrUnsupportedVersion", err)
	}
	if _, err := store.PatchSettings(SettingsPatch{Theme: new("light")}); !errors.Is(err, storage.ErrUnsupportedVersion) {
		t.Fatalf("PatchSettings(future schemaVersion) err = %v, want ErrUnsupportedVersion", err)
	}
	if afterFuture, err := os.ReadFile(rawPath); err != nil || string(afterFuture) != futureRaw {
		t.Fatalf("future settings file mutated: (%q, %v)", string(afterFuture), err)
	}

	// 超限设置文件应隔离自愈；符号链接目标必须严格 Fail-Closed 且不改名。
	oversized := strings.Repeat("a", maxSettingsDocumentSize+64)
	if err := os.WriteFile(rawPath, []byte(oversized), 0o600); err != nil {
		t.Fatalf("write oversized settings: %v", err)
	}
	if gotOversized, err := store.GetSettings(); err != nil || gotOversized.Theme != "system" {
		t.Fatalf("GetSettings(oversized) = (%+v, %v), want self-heal defaults", gotOversized, err)
	}
	if runtime.GOOS != "windows" {
		outside := filepath.Join(rootDir, "outside-settings.json")
		if err := os.WriteFile(outside, []byte("{bad"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, rawPath); err != nil {
			t.Fatal(err)
		}
		if _, err := store.GetSettings(); err == nil {
			t.Fatal("expected symlinked settings.json to fail closed")
		}
		if info, err := os.Lstat(rawPath); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("symlinked settings.json must not be quarantined or removed: info=%v err=%v", info, err)
		}
	}
}

func TestStoreSettingsConcurrentPatch(t *testing.T) {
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

	if _, err := os.Stat(storage.SettingsPath(rootDir)); err != nil {
		t.Fatalf("expected settings.json to exist: %v", err)
	}
	if _, err := store.GetSettings(); err != nil {
		t.Fatalf("GetSettings after concurrent updates failed: %v", err)
	}
}
