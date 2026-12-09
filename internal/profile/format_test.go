package profile

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tunnelkit/internal/credentials"
	"tunnelkit/internal/storage"
)

func TestStoreFailsClosedOnCorruptOrUnversionedProfileAndSecretFiles(t *testing.T) {
	for _, tc := range []struct {
		name string
		path func(string) string
		raw  []byte
	}{
		{name: "profiles_corrupt", path: storage.ProfilesPath, raw: []byte("{corrupt")},
		{name: "profiles_unversioned", path: storage.ProfilesPath, raw: []byte(`[{"id":"0123456789abcdef0123456789abcdef","name":"old","host":"vpn.example.com","port":443,"username":"u"}]`)},
		{name: "secrets_corrupt", path: storage.SecretsPath, raw: []byte("{corrupt")},
		{name: "secrets_unversioned", path: storage.SecretsPath, raw: []byte(`{"id":{"nonce":"aa","ciphertext":"bb"}}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			target := tc.path(root)
			if err := storage.WriteFile(target, tc.raw, 0o600); err != nil {
				t.Fatal(err)
			}
			store := NewStore(root)
			if _, err := store.List(); err == nil {
				t.Fatalf("expected List() to fail closed for %s", tc.name)
			}
			// 绝不自动隔离改名或覆写核心配置与凭据文件。
			after, err := os.ReadFile(target)
			if err != nil || !bytes.Equal(after, tc.raw) {
				t.Fatalf("core file mutated on fail-closed path: err=%v got=%q", err, string(after))
			}
			if matches, _ := filepath.Glob(target + ".corrupt-*"); len(matches) != 0 {
				t.Fatalf("core file must never be quarantined, found %v", matches)
			}
		})
	}
}

func TestFutureProfileAndCredentialFormatsArePreserved(t *testing.T) {
	for _, file := range []string{"profiles", "secrets"} {
		t.Run(file, func(t *testing.T) {
			root := t.TempDir()
			store := NewStore(root)
			p, err := store.Save(Input{Name: "migration", Host: "vpn.example.com", Username: "u", Password: "synthetic-password"})
			if err != nil {
				t.Fatal(err)
			}
			path := storage.ProfilesPath(root)
			if file == "secrets" {
				path = storage.SecretsPath(root)
			}
			raw := []byte(`{"schemaVersion":99,"data":{}}`)
			if err := storage.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Save(Input{ID: p.ID, Name: p.Name, Host: p.Host, Username: p.Username, Password: "synthetic-replacement"}); err == nil {
				t.Fatal("future format accepted")
			}
			if _, err := store.List(); err == nil {
				t.Fatal("future format was hidden from the caller")
			}
			after, _ := os.ReadFile(path)
			if !bytes.Equal(raw, after) {
				t.Fatal("future document overwritten")
			}
		})
	}
}

func TestEmptyProfileAndSecretFilesDefaultToEmptyCollections(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{storage.ProfilesPath(root), storage.SecretsPath(root)} {
		if err := storage.WriteFile(path, []byte(" \n\t "), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	store := NewStore(root)
	list, err := store.List()
	if err != nil || len(list) != 0 {
		t.Fatalf("List() on whitespace files = (%v, %v), want empty slice", list, err)
	}
	saved, err := store.Save(Input{Name: "empty-init", Host: "vpn.example.com", Username: "u", Password: "p"})
	if err != nil || !saved.HasPassword {
		t.Fatalf("Save() after whitespace files = (%+v, %v)", saved, err)
	}
}

func TestStoreRejectsSymlinkProfileAndSecretFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	for _, tc := range []struct {
		name string
		path func(string) string
	}{
		{name: "profiles", path: storage.ProfilesPath},
		{name: "secrets", path: storage.SecretsPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			store := NewStore(root)
			if _, err := store.Save(Input{Name: "symlink-check", Host: "vpn.example.com", Username: "u", Password: "p"}); err != nil {
				t.Fatalf("Save: %v", err)
			}
			target := tc.path(root)
			moved := filepath.Join(root, tc.name+".real.json")
			if err := os.Rename(target, moved); err != nil {
				t.Fatalf("Rename: %v", err)
			}
			if err := os.Symlink(moved, target); err != nil {
				t.Fatalf("Symlink: %v", err)
			}
			if _, err := store.List(); err == nil {
				t.Fatalf("expected List to reject symlinked %s file", tc.name)
			}
		})
	}
}

func TestStoreSupportsUTF8BOMFiles(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root)
	saved, err := store.Save(Input{Name: "bom-vpn", Host: "vpn.example.com", Username: "u", Password: "bom-password"})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	bom := []byte{0xEF, 0xBB, 0xBF}
	for _, path := range []string{storage.ProfilesPath(root), storage.SecretsPath(root), storage.SecretKeyPath(root)} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile %s: %v", path, err)
		}
		if err := storage.WritePrivateFile(path, append(append([]byte(nil), bom...), raw...)); err != nil {
			t.Fatalf("WritePrivateFile BOM %s: %v", path, err)
		}
	}

	reloaded := NewStore(root)
	list, err := reloaded.List()
	if err != nil || len(list) != 1 || !list[0].HasPassword {
		t.Fatalf("List with BOM = (%+v, %v)", list, err)
	}
	_, pwd, err := reloaded.GetWithPassword(saved.ID)
	if err != nil || pwd != "bom-password" {
		t.Fatalf("GetWithPassword with BOM = (%q, %v)", pwd, err)
	}
}

func TestStoreGuardsAgainstMixedMasterKeysAndFormatsErrors(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root)
	first, err := store.Save(Input{Name: "Office A", Host: "a.example.com", Username: "u1", Password: "pwd-a"})
	if err != nil {
		t.Fatalf("Save first: %v", err)
	}
	second, err := store.Save(Input{Name: "Office B", Host: "b.example.com", Username: "u2", Password: "pwd-b"})
	if err != nil {
		t.Fatalf("Save second: %v", err)
	}

	secretsBefore, err := os.ReadFile(storage.SecretsPath(root))
	if err != nil {
		t.Fatalf("ReadFile secrets.json: %v", err)
	}
	if err := os.Remove(storage.SecretKeyPath(root)); err != nil {
		t.Fatalf("Remove secret.key: %v", err)
	}

	// 读取已有配置密码时应明确指出缺少 secret.key，且绝不自动新建密钥。
	if _, _, err := store.GetWithPassword(first.ID); !errors.Is(err, credentials.ErrMasterKeyMissing) {
		t.Fatalf("GetWithPassword missing key err = %v, want ErrMasterKeyMissing", err)
	} else if !strings.Contains(err.Error(), "secret.key") {
		t.Fatalf("expected actionable error message mentioning secret.key, got %q", err.Error())
	}
	if _, err := os.Stat(storage.SecretKeyPath(root)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("GetWithPassword must not recreate secret.key, stat err=%v", err)
	}

	// 存在其他已保存密码时，新增或修改密码必须被阻止以防双密钥混写。
	if _, err := store.Save(Input{Name: "Office C", Host: "c.example.com", Username: "u3", Password: "pwd-c"}); !errors.Is(err, credentials.ErrMasterKeyMissing) {
		t.Fatalf("Save new profile with missing key err = %v, want ErrMasterKeyMissing", err)
	}
	if _, err := store.Save(Input{ID: second.ID, Name: second.Name, Host: second.Host, Username: second.Username, Password: "pwd-b2"}); !errors.Is(err, credentials.ErrMasterKeyMissing) {
		t.Fatalf("Update one of multiple secrets with missing key err = %v, want ErrMasterKeyMissing", err)
	}
	if _, err := os.Stat(storage.SecretKeyPath(root)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("guarded Save must not recreate secret.key, stat err=%v", err)
	}
	secretsAfter, err := os.ReadFile(storage.SecretsPath(root))
	if err != nil || !bytes.Equal(secretsBefore, secretsAfter) {
		t.Fatalf("guarded Save mutated secrets.json")
	}

	// 写入长度非法的主密钥，验证严格返回 ErrMasterKeyInvalid 且提示检查 secrets/ 目录。
	invalidKey := bytes.Repeat([]byte{0x42}, 64)
	if err := storage.WritePrivateFile(storage.SecretKeyPath(root), []byte(base64.StdEncoding.EncodeToString(invalidKey)+"\n")); err != nil {
		t.Fatalf("write invalid length key: %v", err)
	}
	if _, _, err := store.GetWithPassword(first.ID); !errors.Is(err, credentials.ErrMasterKeyInvalid) {
		t.Fatalf("GetWithPassword invalid key err = %v, want ErrMasterKeyInvalid", err)
	} else if !strings.Contains(err.Error(), "secrets/") {
		t.Fatalf("expected actionable error message mentioning secrets/, got %q", err.Error())
	}

	// 删除其余配置仅保留唯一条目且删除密钥后，允许重置唯一条目并重建密钥。
	if err := os.Remove(storage.SecretKeyPath(root)); err != nil {
		t.Fatalf("Remove synthetic secret.key: %v", err)
	}
	if err := store.Delete(second.ID); err != nil {
		t.Fatalf("Delete second: %v", err)
	}
	if _, err := store.Save(Input{ID: first.ID, Name: first.Name, Host: first.Host, Username: first.Username, Password: "pwd-a-reset"}); err != nil {
		t.Fatalf("expected overwriting sole remaining secret without key to succeed: %v", err)
	}
	if _, pwd, err := store.GetWithPassword(first.ID); err != nil || pwd != "pwd-a-reset" {
		t.Fatalf("GetWithPassword after sole secret reset = (%q, %v)", pwd, err)
	}
}
