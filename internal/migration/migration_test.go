package migration

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"tunnelkit/internal/storage"
)

func TestRunNoOpOnMissingAndEmptyRoot(t *testing.T) {
	missingRoot := filepath.Join(t.TempDir(), "fresh")
	report, err := Run(missingRoot)
	if err != nil {
		t.Fatalf("Run(missingRoot) err = %v, want nil", err)
	}
	if report.HasActivity() {
		t.Fatalf("expected no activity on missing root, got %+v", report)
	}
	if _, err := os.Lstat(missingRoot); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Run(missingRoot) must not create root dir, stat err = %v", err)
	}

	emptyRoot := t.TempDir()
	report, err = Run(emptyRoot)
	if err != nil {
		t.Fatalf("Run(emptyRoot) err = %v, want nil", err)
	}
	if report.HasActivity() {
		t.Fatalf("expected no activity on empty root, got %+v", report)
	}
	entries, err := os.ReadDir(emptyRoot)
	if err != nil {
		t.Fatalf("ReadDir(emptyRoot): %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("Run(emptyRoot) must not create empty subdirs, got %v", entries)
	}
}

func TestRunMigratesFullLegacyV11LayoutAndIsIdempotent(t *testing.T) {
	root := t.TempDir()

	// 构造完整的 v1.1.x 旧布局（5 个待迁移文件 + logs/<id>.log 原地不动）。
	rawKey := make([]byte, portableMasterKeySize)
	if _, err := rand.Read(rawKey); err != nil {
		t.Fatal(err)
	}
	keyContent := base64.StdEncoding.EncodeToString(rawKey) + "\n"
	profilesContent := `{"schemaVersion":1,"data":[]}` + "\n"
	settingsContent := `{"schemaVersion":1,"data":{"theme":"dark","autoCheckUpdate":true}}` + "\n"
	secretsContent := `{"schemaVersion":1,"data":{}}` + "\n"
	sessionContent := `{"schemaVersion":1,"data":{"protocol":3,"endpoint":"/tmp/h.sock","sealedToken":{"nonce":"aa","ciphertext":"bb"}}}` + "\n"
	logContent := "2026-12-09 10:00:00 INFO  connected\n"

	writeTestFile(t, filepath.Join(root, "secret.key"), keyContent)
	writeTestFile(t, filepath.Join(root, "secrets.json"), secretsContent)
	writeTestFile(t, filepath.Join(root, "profiles.json"), profilesContent)
	writeTestFile(t, filepath.Join(root, "settings.json"), settingsContent)
	writeTestFile(t, filepath.Join(root, "run", "session.json"), sessionContent)
	writeTestFile(t, storage.LogPath(root, "0123456789abcdef0123456789abcdef"), logContent)

	report, err := Run(root)
	if err != nil {
		t.Fatalf("Run(full legacy) err = %v", err)
	}
	wantMoved := []string{"secret.key", "secrets.json", "profiles.json", "settings.json", "run/session.json"}
	if !slices.Equal(report.Moved, wantMoved) {
		t.Fatalf("Moved = %v, want %v", report.Moved, wantMoved)
	}
	if len(report.Conflicts) != 0 || report.KeyMigrated || len(report.UpgradedEnvelopes) != 0 {
		t.Fatalf("unexpected extra report activity: %+v", report)
	}

	assertFileContent(t, storage.SecretKeyPath(root), keyContent)
	assertFileContent(t, storage.SecretsPath(root), secretsContent)
	assertFileContent(t, storage.ProfilesPath(root), profilesContent)
	assertFileContent(t, storage.SettingsPath(root), settingsContent)
	assertFileContent(t, storage.SessionPath(root), sessionContent)
	assertFileContent(t, storage.LogPath(root, "0123456789abcdef0123456789abcdef"), logContent)

	// 旧路径和已空的 run/ 目录均已清理。
	for _, old := range []string{
		filepath.Join(root, "secret.key"),
		filepath.Join(root, "secrets.json"),
		filepath.Join(root, "profiles.json"),
		filepath.Join(root, "settings.json"),
		filepath.Join(root, "run"),
	} {
		if _, err := os.Lstat(old); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("expected legacy path %s to be removed, err = %v", old, err)
		}
	}

	// 二次运行必须完全幂等。
	second, err := Run(root)
	if err != nil {
		t.Fatalf("second Run err = %v", err)
	}
	if second.HasActivity() {
		t.Fatalf("expected idempotent second Run to have no activity, got %+v", second)
	}
}

func TestRunPartialLayoutLazySubdirsAndNonEmptyRunPreserved(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "profiles.json"), `{"schemaVersion":1,"data":[]}`+"\n")
	writeTestFile(t, filepath.Join(root, "run", "session.json"), `{"schemaVersion":1,"data":{"protocol":3,"endpoint":"/tmp/a","sealedToken":{"nonce":"a","ciphertext":"b"}}}`+"\n")
	writeTestFile(t, filepath.Join(root, "run", "keep.txt"), "external-note\n")

	report, err := Run(root)
	if err != nil {
		t.Fatalf("Run err = %v", err)
	}
	if !slices.Equal(report.Moved, []string{"profiles.json", "run/session.json"}) {
		t.Fatalf("Moved = %v", report.Moved)
	}
	// 无凭据旧文件时不预建 secrets/，无日志时不预建 logs/。
	for _, absent := range []string{storage.SecretsDir(root), storage.LogsDir(root)} {
		if _, err := os.Lstat(absent); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("expected %s not to be created lazily, err = %v", absent, err)
		}
	}
	// 非空 run/ 目录及其未知文件安全保留。
	assertFileContent(t, filepath.Join(root, "run", "keep.txt"), "external-note\n")
}

func TestRunResumesInterruptedCredentialMigration(t *testing.T) {
	root := t.TempDir()
	// 模拟上次迁移搬完 secret.key 后断电：新路径已有 secret.key，旧根无 secret.key，但旧根仍有 secrets.json。
	rawKey := make([]byte, portableMasterKeySize)
	if _, err := rand.Read(rawKey); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, storage.SecretKeyPath(root), base64.StdEncoding.EncodeToString(rawKey)+"\n")
	writeTestFile(t, filepath.Join(root, "secrets.json"), `{"schemaVersion":1,"data":{"p1":{"nonce":"n","ciphertext":"c"}}}`+"\n")
	writeTestFile(t, filepath.Join(root, "profiles.json"), `{"schemaVersion":1,"data":[]}`+"\n")

	report, err := Run(root)
	if err != nil {
		t.Fatalf("Run(resume) err = %v", err)
	}
	if !slices.Equal(report.Moved, []string{"secrets.json", "profiles.json"}) {
		t.Fatalf("Moved = %v, want [secrets.json profiles.json]", report.Moved)
	}
	if len(report.Conflicts) != 0 {
		t.Fatalf("expected no conflicts on valid resume, got %v", report.Conflicts)
	}
	assertFileContent(t, storage.SecretsPath(root), `{"schemaVersion":1,"data":{"p1":{"nonce":"n","ciphertext":"c"}}}`+"\n")
}

func TestRunGuardsCredentialPairAndFileConflicts(t *testing.T) {
	root := t.TempDir()
	// 场景：新机已有 secrets/secret.key（例如先用 SAML 建立过会话，尚无 secrets/secrets.json），
	// 用户又按旧习惯把另一台旧机器的 secret.key + secrets.json + profiles.json 拷进根目录。
	// 凭据对冲突保护必须整体跳过 secret.key 与 secrets.json，绝不把旧 secrets.json 搬去配新 secret.key！
	newKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x11}, portableMasterKeySize)) + "\n"
	oldKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x22}, portableMasterKeySize)) + "\n"
	oldSecrets := `{"schemaVersion":1,"data":{"old":{"nonce":"n","ciphertext":"c"}}}` + "\n"
	newProfiles := `{"schemaVersion":1,"data":[{"id":"new"}]}` + "\n"
	oldProfiles := `{"schemaVersion":1,"data":[{"id":"old"}]}` + "\n"

	writeTestFile(t, storage.SecretKeyPath(root), newKey)
	writeTestFile(t, storage.ProfilesPath(root), newProfiles)
	writeTestFile(t, filepath.Join(root, "secret.key"), oldKey)
	writeTestFile(t, filepath.Join(root, "secrets.json"), oldSecrets)
	writeTestFile(t, filepath.Join(root, "profiles.json"), oldProfiles)

	report, err := Run(root)
	if err != nil {
		t.Fatalf("Run(conflict) err = %v, want nil (conflicts reported non-fatally)", err)
	}
	if len(report.Moved) != 0 {
		t.Fatalf("expected zero moves under conflicts, got %v", report.Moved)
	}
	wantConflicts := []string{"secret.key", "secrets.json", "profiles.json"}
	if !slices.Equal(report.Conflicts, wantConflicts) {
		t.Fatalf("Conflicts = %v, want %v", report.Conflicts, wantConflicts)
	}

	// 验证新域完全未受污染，旧文件均留在根目录原封不动。
	assertFileContent(t, storage.SecretKeyPath(root), newKey)
	assertFileContent(t, storage.ProfilesPath(root), newProfiles)
	if _, err := os.Lstat(storage.SecretsPath(root)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("secrets/secrets.json must not be created from mismatched legacy secrets, err = %v", err)
	}
	assertFileContent(t, filepath.Join(root, "secret.key"), oldKey)
	assertFileContent(t, filepath.Join(root, "secrets.json"), oldSecrets)
	assertFileContent(t, filepath.Join(root, "profiles.json"), oldProfiles)
}

func TestRunRejectsSymlinkLegacyFilesWithoutMutatingTargets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.json")
	writeTestFile(t, outside, `{"schemaVersion":1,"data":[]}`+"\n")
	if err := os.Symlink(outside, filepath.Join(root, "profiles.json")); err != nil {
		t.Fatal(err)
	}

	report, err := Run(root)
	if err == nil {
		t.Fatal("expected error when legacy file is a symlink")
	}
	if len(report.Moved) != 0 {
		t.Fatalf("symlink must not be moved, got %v", report.Moved)
	}
	if _, statErr := os.Lstat(storage.ProfilesPath(root)); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("target profiles.json must not be created from symlink, err = %v", statErr)
	}
	assertFileContent(t, outside, `{"schemaVersion":1,"data":[]}`+"\n")

	t.Run("rejects symlinked legacy run dir and symlinked target config dir", func(t *testing.T) {
		root2 := t.TempDir()
		outsideRun := t.TempDir()
		outsideSession := filepath.Join(outsideRun, "session.json")
		writeTestFile(t, outsideSession, `{"schemaVersion":1,"data":{"protocol":3}}`+"\n")
		if err := os.Symlink(outsideRun, filepath.Join(root2, "run")); err != nil {
			t.Fatal(err)
		}

		outsideCfg := t.TempDir()
		writeTestFile(t, filepath.Join(outsideCfg, "profiles.json"), `{"schemaVersion":1,"data":[]}`+"\n")
		if err := os.Symlink(outsideCfg, filepath.Join(root2, "config")); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(root2, "profiles.json"), `{"schemaVersion":1,"data":[]}`+"\n")

		rep, runErr := Run(root2)
		if runErr == nil {
			t.Fatal("expected errors for symlinked run dir and symlinked target config dir")
		}
		if len(rep.Moved) != 0 || len(rep.Conflicts) != 0 {
			t.Fatalf("symlinked dirs must fail as errors rather than moves/conflicts, got %+v", rep)
		}
		assertFileContent(t, outsideSession, `{"schemaVersion":1,"data":{"protocol":3}}`+"\n")
	})
}

func TestMigrateLegacyDPAPIKeyLogic(t *testing.T) {
	realKey := make([]byte, portableMasterKeySize)
	if _, err := rand.Read(realKey); err != nil {
		t.Fatal(err)
	}
	syntheticDPAPI := append([]byte("synthetic-dpapi-blob-header-20b"), realKey...)
	encodedDPAPI := base64.StdEncoding.EncodeToString(syntheticDPAPI) + "\n"

	t.Run("rewrites unsealed key atomically to portable 32-byte base64", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, storage.SecretKeyPath(root), encodedDPAPI)

		migrated, err := migrateLegacyDPAPIKeyWith(root, func(in []byte) ([]byte, error) {
			if !bytes.Equal(in, syntheticDPAPI) {
				return nil, errors.New("unexpected input")
			}
			out := make([]byte, len(realKey))
			copy(out, realKey)
			return out, nil
		})
		if err != nil || !migrated {
			t.Fatalf("migrateLegacyDPAPIKeyWith = (%v, %v), want (true, nil)", migrated, err)
		}

		raw, err := os.ReadFile(storage.SecretKeyPath(root))
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil || !bytes.Equal(decoded, realKey) {
			t.Fatalf("migrated portable key mismatch: len=%d err=%v", len(decoded), err)
		}
		if storage.HasBroadPermissions(storage.SecretKeyPath(root)) {
			t.Fatal("migrated secret.key must have tightened private permissions")
		}

		// 再次执行应为无操作。
		again, err := migrateLegacyDPAPIKeyWith(root, func([]byte) ([]byte, error) {
			t.Fatal("portable key must not invoke unseal")
			return nil, nil
		})
		if err != nil || again {
			t.Fatalf("second migration = (%v, %v), want (false, nil)", again, err)
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("non-Windows skips DPAPI unseal without affecting layout or envelope migration", func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, filepath.Join(root, "secret.key"), encodedDPAPI)
			writeTestFile(t, filepath.Join(root, "profiles.json"), `[{"id":"0123456789abcdef0123456789abcdef"}]`+"\n")

			report, err := Run(root)
			if err != nil {
				t.Fatalf("Run err = %v, want nil", err)
			}
			if report.KeyMigrated {
				t.Fatalf("expected KeyMigrated=false on non-Windows, got %+v", report)
			}
			if !slices.Equal(report.Moved, []string{"secret.key", "profiles.json"}) {
				t.Fatalf("Moved = %v", report.Moved)
			}
			if !slices.Equal(report.UpgradedEnvelopes, []string{"config/profiles.json"}) {
				t.Fatalf("UpgradedEnvelopes = %v", report.UpgradedEnvelopes)
			}
			assertFileContent(t, storage.SecretKeyPath(root), encodedDPAPI)
		})
	}
}

func TestRunUpgradesUnversionedEnvelopesAndPreservesCorruptAndFutureFiles(t *testing.T) {
	t.Run("upgrades legacy unversioned profiles and secrets from root", func(t *testing.T) {
		root := t.TempDir()
		bom := []byte{0xEF, 0xBB, 0xBF}
		legacyProfiles := append(append([]byte(nil), bom...), []byte(`[{"id":"0123456789abcdef0123456789abcdef","name":"Legacy"}]`)...)
		legacySecrets := []byte(`{"0123456789abcdef0123456789abcdef":{"nonce":"n1","ciphertext":"c1"}}`)
		writeTestFile(t, filepath.Join(root, "profiles.json"), string(legacyProfiles))
		writeTestFile(t, filepath.Join(root, "secrets.json"), string(legacySecrets))

		report, err := Run(root)
		if err != nil {
			t.Fatalf("Run err = %v", err)
		}
		if !slices.Equal(report.UpgradedEnvelopes, []string{"config/profiles.json", "secrets/secrets.json"}) {
			t.Fatalf("UpgradedEnvelopes = %v", report.UpgradedEnvelopes)
		}

		for _, path := range []string{storage.ProfilesPath(root), storage.SecretsPath(root)} {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			payload, err := storage.DecodeDocument(raw, 1)
			if err != nil {
				t.Fatalf("DecodeDocument(%s) after upgrade failed: %v", path, err)
			}
			if err := json.Unmarshal(payload, new(any)); err != nil {
				t.Fatalf("invalid decoded payload in %s: %v", path, err)
			}
		}

		// 幂等二次运行不再重复升级。
		again, err := Run(root)
		if err != nil || again.HasActivity() {
			t.Fatalf("second Run = (%+v, %v), want no activity", again, err)
		}
	})

	t.Run("preserves corrupt JSON, mismatched JSON shapes, and future schemaVersion byte-for-byte", func(t *testing.T) {
		root := t.TempDir()
		corrupt := "{not valid json"
		future := `{"schemaVersion":99,"data":{"k":{"nonce":"n","ciphertext":"c"}}}` + "\n"
		writeTestFile(t, storage.ProfilesPath(root), corrupt)
		writeTestFile(t, storage.SecretsPath(root), future)

		report, err := Run(root)
		if err != nil {
			t.Fatalf("Run err = %v", err)
		}
		if len(report.UpgradedEnvelopes) != 0 {
			t.Fatalf("corrupt/future files must not be upgraded, got %v", report.UpgradedEnvelopes)
		}
		assertFileContent(t, storage.ProfilesPath(root), corrupt)
		assertFileContent(t, storage.SecretsPath(root), future)

		// 顶层 JSON 形态不符预期（profiles 非数组、secrets 非对象）也不得被盲目套壳。
		rootMismatch := t.TempDir()
		badProfiles := `{"unexpected":true}` + "\n"
		badSecrets := `["unexpected"]` + "\n"
		writeTestFile(t, storage.ProfilesPath(rootMismatch), badProfiles)
		writeTestFile(t, storage.SecretsPath(rootMismatch), badSecrets)

		repMismatch, err := Run(rootMismatch)
		if err != nil {
			t.Fatalf("Run(mismatch) err = %v", err)
		}
		if len(repMismatch.UpgradedEnvelopes) != 0 {
			t.Fatalf("mismatched JSON shapes must not be wrapped, got %v", repMismatch.UpgradedEnvelopes)
		}
		assertFileContent(t, storage.ProfilesPath(rootMismatch), badProfiles)
		assertFileContent(t, storage.SecretsPath(rootMismatch), badSecrets)
	})
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("MkdirAll(%s): %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

func assertFileContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", path, err)
	}
	if string(got) != want {
		t.Fatalf("file %s = %q, want %q", path, string(got), want)
	}
}
