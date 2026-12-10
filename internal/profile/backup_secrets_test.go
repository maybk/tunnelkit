package profile

import (
	"errors"
	"testing"

	"tunnelkit/fortivpn"
	"tunnelkit/internal/credentials"
)

func TestSealAndOpenBackupSecretsFiltersUnknownIDs(t *testing.T) {
	passwords := map[string]string{
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": "pwd-a",
		"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb": "pwd-b",
		"cccccccccccccccccccccccccccccccc": "",
	}
	passphrase := "BackupSecretsTest#2026"

	raw, err := sealBackupSecrets(passwords, passphrase)
	if err != nil {
		t.Fatalf("sealBackupSecrets 失败: %v", err)
	}
	doc, err := parseBackupSecretsDocument(raw)
	if err != nil {
		t.Fatalf("parseBackupSecretsDocument 失败: %v", err)
	}
	if doc.Count != len(passwords) {
		t.Fatalf("密文记录计数错误: got %d, want %d", doc.Count, len(passwords))
	}

	allowed := map[string]struct{}{
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": {},
		"cccccccccccccccccccccccccccccccc": {},
	}
	opened, err := openBackupSecrets(doc, passphrase, allowed)
	if err != nil {
		t.Fatalf("openBackupSecrets 失败: %v", err)
	}
	if len(opened) != 1 || opened["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"] != "pwd-a" {
		t.Fatalf("应仅保留 allowed 且非空密码条目，实际: %+v", opened)
	}

	// 错误口令返回 ErrPassphraseInvalid。
	if _, err := openBackupSecrets(doc, "wrong-passphrase", allowed); !errors.Is(err, credentials.ErrPassphraseInvalid) {
		t.Fatalf("错误口令应返回 ErrPassphraseInvalid，实际: %v", err)
	}
	// 空口令返回 ErrPassphraseRequired。
	if _, err := openBackupSecrets(doc, "", allowed); !errors.Is(err, credentials.ErrPassphraseRequired) {
		t.Fatalf("空口令应返回 ErrPassphraseRequired，实际: %v", err)
	}
}

func TestRetainedSecretProfileIDsFiveFieldFingerprint(t *testing.T) {
	base := Profile{
		ID:       "0123456789abcdef0123456789abcdef",
		Name:     "总部",
		Host:     "vpn.corp.example",
		Port:     443,
		Username: "alice",
		Realm:    "corp",
		Auth:     string(fortivpn.AuthPassword),
	}

	t.Run("case-folded host and changed display name still retained", func(t *testing.T) {
		incoming := base
		incoming.Name = "总部（重命名）"
		incoming.Host = "VPN.CORP.EXAMPLE"
		incoming.Routes = string(fortivpn.RouteFull)
		got := retainedSecretProfileIDs([]Profile{base}, []Profile{incoming})
		if _, ok := got[base.ID]; !ok {
			t.Fatal("仅显示名/路由或主机大小写变化应保留本地密码")
		}
	})

	mutations := []struct {
		name   string
		mutate func(*Profile)
	}{
		{"host changed", func(p *Profile) { p.Host = "evil.example.com" }},
		{"port changed", func(p *Profile) { p.Port = 8443 }},
		{"username changed", func(p *Profile) { p.Username = "bob" }},
		{"realm changed", func(p *Profile) { p.Realm = "other" }},
		{"auth changed", func(p *Profile) { p.Auth = string(fortivpn.AuthSAML) }},
	}

	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			incoming := base
			tc.mutate(&incoming)
			got := retainedSecretProfileIDs([]Profile{base}, []Profile{incoming})
			if len(got) != 0 {
				t.Fatalf("变更 %s 后绝不能保留旧密码，实际: %+v", tc.name, got)
			}
		})
	}
}
