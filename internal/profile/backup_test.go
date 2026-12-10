package profile

import (
	"archive/zip"
	"bytes"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tunnelkit/fortivpn"
	"tunnelkit/internal/credentials"
)

func TestBackupExportAndImportConfigOnlyRoundTrip(t *testing.T) {
	srcRoot := t.TempDir()
	srcStore := NewStore(srcRoot)

	p1, err := srcStore.Save(Input{
		Name:       "办公内网",
		Host:       "vpn.corp.example",
		Port:       10443,
		Username:   "alice",
		Password:   "pwd-alice-secret",
		Realm:      "corp",
		Auth:       string(fortivpn.AuthPassword),
		ClientCert: "/etc/certs/alice.crt",
		ClientKey:  "/etc/certs/alice.key",
	})
	if err != nil {
		t.Fatalf("保存密码配置失败: %v", err)
	}
	p2, err := srcStore.Save(Input{
		Name: "SAML 门户",
		Host: "saml.corp.example",
		Port: 443,
		Auth: string(fortivpn.AuthSAML),
	})
	if err != nil {
		t.Fatalf("保存 SAML 配置失败: %v", err)
	}
	if _, err := srcStore.PatchSettings(SettingsPatch{
		Theme:                new("dark"),
		AutoCheckUpdate:      new(false),
		SkippedUpdateVersion: new("1.9.9"),
	}); err != nil {
		t.Fatalf("更新设置失败: %v", err)
	}

	outDir := t.TempDir()
	exportedPath, err := srcStore.ExportBackupArchive(filepath.Join(outDir, "my-backup"), BackupExportOptions{
		IncludeSecrets: false,
	})
	if err != nil {
		t.Fatalf("导出仅配置备份失败: %v", err)
	}
	if !strings.HasSuffix(exportedPath, ".zip") {
		t.Fatalf("应自动补全 .zip 后缀，实际: %q", exportedPath)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(exportedPath)
		if err != nil {
			t.Fatalf("stat 导出文件失败: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("导出备份文件权限应为 0600，实际 %o", info.Mode().Perm())
		}
	}

	// 新设备（本地 0 连接）预检与导入：即使传入 merge，空库也自动等价完整恢复并恢复设置。
	dstRoot := t.TempDir()
	dstStore := NewStore(dstRoot)

	info, err := dstStore.InspectBackupArchive(exportedPath)
	if err != nil {
		t.Fatalf("预检备份失败: %v", err)
	}
	if info.ProfileCount != 2 || info.LocalProfileCount != 0 || info.NewProfileCount != 2 || info.SkippedProfileCount != 0 {
		t.Fatalf("预检计数不符合预期: %+v", info)
	}
	if !info.HasSettings || info.HasEncryptedSecrets || info.EncryptedSecretCount != 0 {
		t.Fatalf("预检标志不符合预期: %+v", info)
	}

	res, err := dstStore.ImportBackupArchive(exportedPath, BackupImportOptions{
		Mode: BackupImportModeMerge,
	})
	if err != nil {
		t.Fatalf("导入备份失败: %v", err)
	}
	if res.Mode != BackupImportModeReplace || res.ImportedCount != 2 || res.SkippedCount != 0 {
		t.Fatalf("空库导入结果不符合预期: %+v", res)
	}
	if !res.SettingsRestored || res.SecretsRestored {
		t.Fatalf("设置/密码恢复标志错误: %+v", res)
	}
	if res.Settings.Theme != "dark" || res.Settings.AutoCheckUpdate {
		t.Fatalf("未正确恢复应用设置: %+v", res.Settings)
	}
	if res.Settings.SkippedUpdateVersion != "" {
		t.Fatalf("导入不应携带旧机 SkippedUpdateVersion，实际 %q", res.Settings.SkippedUpdateVersion)
	}

	list, err := dstStore.List()
	if err != nil {
		t.Fatalf("读取导入后列表失败: %v", err)
	}
	if len(list) != 2 || list[0].ID != p1.ID || list[1].ID != p2.ID {
		t.Fatalf("导入后配置列表不匹配: %+v", list)
	}
	if list[0].ClientCert != "/etc/certs/alice.crt" || list[0].ClientKey != "/etc/certs/alice.key" {
		t.Fatalf("客户端证书路径字段未保留: %+v", list[0])
	}
	if list[0].HasPassword || list[1].HasPassword {
		t.Fatalf("仅配置导入不应写入任何密码: %+v", list)
	}
}

func TestBackupExportZeroProfilesWithSettings(t *testing.T) {
	srcRoot := t.TempDir()
	srcStore := NewStore(srcRoot)
	if _, err := srcStore.PatchSettings(SettingsPatch{Theme: new("light"), AutoCheckUpdate: new(false)}); err != nil {
		t.Fatalf("更新设置失败: %v", err)
	}

	zipPath := filepath.Join(t.TempDir(), "settings-only.zip")
	if _, err := srcStore.ExportBackupArchive(zipPath, BackupExportOptions{}); err != nil {
		t.Fatalf("0 配置导出应成功: %v", err)
	}
	// 没有已保存密码时要求含密导出必须返回哨兵错误。
	_, err := srcStore.ExportBackupArchive(zipPath, BackupExportOptions{
		IncludeSecrets: true,
		Passphrase:     "valid-passphrase-1234",
	})
	if !errors.Is(err, ErrBackupNoSavedSecrets) {
		t.Fatalf("无已保存密码导出含密备份应返回 ErrBackupNoSavedSecrets，实际: %v", err)
	}

	dstStore := NewStore(t.TempDir())
	res, err := dstStore.ImportBackupArchive(zipPath, BackupImportOptions{Mode: BackupImportModeMerge})
	if err != nil {
		t.Fatalf("空库导入 0 配置+设置备份失败: %v", err)
	}
	if len(res.Profiles) != 0 || !res.SettingsRestored || res.Settings.Theme != "light" || res.Settings.AutoCheckUpdate {
		t.Fatalf("0 配置+设置恢复结果不符合预期: %+v", res)
	}
}

func TestBackupEncryptedSecretsExportAndMergeMode(t *testing.T) {
	srcRoot := t.TempDir()
	srcStore := NewStore(srcRoot)

	shared, err := srcStore.Save(Input{
		Name:     "共享网关-备份版",
		Host:     "shared.example.com",
		Port:     443,
		Username: "bob",
		Password: "backup-shared-password",
	})
	if err != nil {
		t.Fatalf("保存 shared 失败: %v", err)
	}
	extra, err := srcStore.Save(Input{
		Name:     "新增网关",
		Host:     "new.example.com",
		Port:     8443,
		Username: "carol",
		Password: "backup-carol-password",
	})
	if err != nil {
		t.Fatalf("保存 extra 失败: %v", err)
	}
	if _, err := srcStore.PatchSettings(SettingsPatch{Theme: new("dark")}); err != nil {
		t.Fatalf("更新源设置失败: %v", err)
	}

	passphrase := "StrongBackupPass#2026"
	zipPath := filepath.Join(t.TempDir(), "with-secrets.zip")
	if _, err := srcStore.ExportBackupArchive(zipPath, BackupExportOptions{
		IncludeSecrets: true,
		Passphrase:     passphrase,
	}); err != nil {
		t.Fatalf("导出含密备份失败: %v", err)
	}

	// 目标库已有 1 个同 ID 配置（密码与名称不同）和 1 个独立本地配置，且主题为 light。
	dstRoot := t.TempDir()
	dstStore := NewStore(dstRoot)
	localOnly, err := dstStore.Save(Input{
		Name:     "本地专属",
		Host:     "local.example.com",
		Port:     443,
		Username: "localuser",
		Password: "local-only-password",
	})
	if err != nil {
		t.Fatalf("保存本地专属配置失败: %v", err)
	}
	// 注入同 ID 本地配置以验证合并跳过策略。
	localShared := shared
	localShared.Name = "共享网关-本地保留版"
	if err := dstStore.writeAll([]Profile{localOnly, localShared}); err != nil {
		t.Fatalf("写入本地同 ID 配置失败: %v", err)
	}
	if _, err := dstStore.secrets.saveWithRollback(shared.ID, "local-shared-password"); err != nil {
		t.Fatalf("写入本地同 ID 密码失败: %v", err)
	}
	if _, err := dstStore.PatchSettings(SettingsPatch{Theme: new("light")}); err != nil {
		t.Fatalf("设置本地主题失败: %v", err)
	}

	// 1. 预检计数应准确报告 1 新增 + 1 跳过 + 2 加密密码。
	inspect, err := dstStore.InspectBackupArchive(zipPath)
	if err != nil {
		t.Fatalf("预检含密备份失败: %v", err)
	}
	if inspect.LocalProfileCount != 2 || inspect.NewProfileCount != 1 || inspect.SkippedProfileCount != 1 || !inspect.HasEncryptedSecrets || inspect.EncryptedSecretCount != 2 {
		t.Fatalf("合并预检结果不符合预期: %+v", inspect)
	}

	// 2. 错误口令必须提前失败且不修改任何本地文件。
	_, err = dstStore.ImportBackupArchive(zipPath, BackupImportOptions{
		Mode:           BackupImportModeMerge,
		RestoreSecrets: true,
		Passphrase:     "wrong-passphrase-9999",
	})
	if !errors.Is(err, credentials.ErrPassphraseInvalid) {
		t.Fatalf("错误口令应返回 ErrPassphraseInvalid，实际: %v", err)
	}
	afterWrong, _ := dstStore.List()
	if len(afterWrong) != 2 {
		t.Fatalf("错误口令后不应修改本地配置，实际数量 %d", len(afterWrong))
	}

	// 3. 正确口令合并导入：保留本地两条配置、本地密码和本地主题，仅追加 extra 及其密码。
	res, err := dstStore.ImportBackupArchive(zipPath, BackupImportOptions{
		Mode:           BackupImportModeMerge,
		RestoreSecrets: true,
		Passphrase:     passphrase,
	})
	if err != nil {
		t.Fatalf("合并导入含密备份失败: %v", err)
	}
	if res.Mode != BackupImportModeMerge || res.ImportedCount != 1 || res.SkippedCount != 1 || !res.SecretsRestored || res.SettingsRestored {
		t.Fatalf("合并结果不符合预期: %+v", res)
	}
	if res.Settings.Theme != "light" {
		t.Fatalf("合并模式不应覆盖本地主题设置，实际: %+v", res.Settings)
	}
	if len(res.Profiles) != 3 {
		t.Fatalf("合并后应有 3 个配置，实际 %d", len(res.Profiles))
	}

	// 核验三条密码各自完好无损。
	if _, pwd, err := dstStore.GetWithPassword(localOnly.ID); err != nil || pwd != "local-only-password" {
		t.Fatalf("本地专属密码受损: pwd=%q err=%v", pwd, err)
	}
	if got, pwd, err := dstStore.GetWithPassword(shared.ID); err != nil || pwd != "local-shared-password" || got.Name != "共享网关-本地保留版" {
		t.Fatalf("同 ID 本地配置与密码应被完整保留: name=%q pwd=%q err=%v", got.Name, pwd, err)
	}
	if _, pwd, err := dstStore.GetWithPassword(extra.ID); err != nil || pwd != "backup-carol-password" {
		t.Fatalf("新增配置密码未正确恢复: pwd=%q err=%v", pwd, err)
	}

	// 4. 再次合并同一备份：全部 ID 本地已存在，必须返回 ErrBackupNothingToMerge。
	_, err = dstStore.ImportBackupArchive(zipPath, BackupImportOptions{
		Mode:           BackupImportModeMerge,
		RestoreSecrets: true,
		Passphrase:     passphrase,
	})
	if !errors.Is(err, ErrBackupNothingToMerge) {
		t.Fatalf("无新增配置合并应返回 ErrBackupNothingToMerge，实际: %v", err)
	}
}

func TestBackupReplaceModePrunesTamperedTargetSecrets(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root)

	sameTarget, err := store.Save(Input{
		Name:     "正常同目标",
		Host:     "vpn.company.example",
		Port:     443,
		Username: "alice",
		Realm:    "staff",
		Password: "secret-same-target",
	})
	if err != nil {
		t.Fatalf("保存 sameTarget 失败: %v", err)
	}
	hijacked, err := store.Save(Input{
		Name:     "将被篡改主机",
		Host:     "legit.company.example",
		Port:     443,
		Username: "bob",
		Realm:    "staff",
		Password: "secret-must-prune",
	})
	if err != nil {
		t.Fatalf("保存 hijacked 失败: %v", err)
	}
	removed, err := store.Save(Input{
		Name:     "会被移除",
		Host:     "old.company.example",
		Port:     443,
		Username: "charlie",
		Password: "secret-removed",
	})
	if err != nil {
		t.Fatalf("保存 removed 失败: %v", err)
	}

	// 构造不含密码的替换备份：sameTarget 仅 Host 大小写变化（合法同目标），hijacked 篡改了 Host（企图窃密），removed 被移除。
	sameCopy := sameTarget
	sameCopy.Host = "VPN.COMPANY.EXAMPLE"
	sameCopy.Name = "正常同目标-重命名"

	hijackedCopy := hijacked
	hijackedCopy.Host = "evil.attacker.example"

	zipPath := buildSyntheticBackupZip(t, []Profile{sameCopy, hijackedCopy}, AppSettings{Theme: "dark", AutoCheckUpdate: false})

	res, err := store.ImportBackupArchive(zipPath, BackupImportOptions{
		Mode:           BackupImportModeReplace,
		RestoreSecrets: false,
	})
	if err != nil {
		t.Fatalf("替换导入失败: %v", err)
	}
	if res.Mode != BackupImportModeReplace || res.ImportedCount != 2 || !res.SettingsRestored || res.SecretsRestored {
		t.Fatalf("替换导入结果异常: %+v", res)
	}
	if res.Settings.Theme != "dark" || res.Settings.AutoCheckUpdate {
		t.Fatalf("替换模式应恢复设置: %+v", res.Settings)
	}

	// sameTarget 5 字段一致（Host 大小写折叠）-> 保留本地旧密码。
	if _, pwd, err := store.GetWithPassword(sameTarget.ID); err != nil || pwd != "secret-same-target" {
		t.Fatalf("同目标旧密码应保留: pwd=%q err=%v", pwd, err)
	}
	// hijacked 主机被篡改 -> 本地旧密码必须被立即裁剪！
	if has, err := store.secrets.has(hijacked.ID); err != nil || has {
		t.Fatalf("篡改主机后的同 ID 旧密码必须被裁剪: has=%v err=%v", has, err)
	}
	// removed 不在新列表中 -> 本地旧密码必须被裁剪！
	if has, err := store.secrets.has(removed.ID); err != nil || has {
		t.Fatalf("被替换移除配置的旧密码必须被裁剪: has=%v err=%v", has, err)
	}
}

func TestBackupRejectsManagedDataDirAndSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root)

	insidePaths := []string{
		filepath.Join(root, "backup.zip"),
		filepath.Join(root, "config", "backup.zip"),
		filepath.Join(root, "secrets", "nested", "backup.zip"),
	}
	for _, p := range insidePaths {
		if _, err := store.ExportBackupArchive(p, BackupExportOptions{}); !errors.Is(err, ErrBackupPathInDataDir) {
			t.Fatalf("导出到受管目录内 %q 应返回 ErrBackupPathInDataDir，实际: %v", p, err)
		}
		if _, err := store.InspectBackupArchive(p); !errors.Is(err, ErrBackupPathInDataDir) {
			t.Fatalf("预检受管目录内 %q 应返回 ErrBackupPathInDataDir，实际: %v", p, err)
		}
		if _, err := store.ImportBackupArchive(p, BackupImportOptions{}); !errors.Is(err, ErrBackupPathInDataDir) {
			t.Fatalf("导入受管目录内 %q 应返回 ErrBackupPathInDataDir，实际: %v", p, err)
		}
	}

	// 外部符号链接指向受管目录也必须被拒绝。
	extDir := t.TempDir()
	linkDir := filepath.Join(extDir, "escape")
	if err := os.Symlink(root, linkDir); err == nil {
		if _, err := store.ExportBackupArchive(filepath.Join(linkDir, "sneak.zip"), BackupExportOptions{}); !errors.Is(err, ErrBackupPathInDataDir) {
			t.Fatalf("通过符号链接逃逸入受管目录应返回 ErrBackupPathInDataDir，实际: %v", err)
		}
	}

	// 外部符号链接指向受管目录之外的常规目录与文件（例如 macOS /tmp 或同步目录）应可正常导出与预检。
	if runtime.GOOS != "windows" {
		realOut := filepath.Join(extDir, "real-out")
		if err := os.MkdirAll(realOut, 0o755); err != nil {
			t.Fatal(err)
		}
		extLinkDir := filepath.Join(extDir, "ext-link-dir")
		if err := os.Symlink(realOut, extLinkDir); err != nil {
			t.Fatal(err)
		}
		exported, err := store.ExportBackupArchive(filepath.Join(extLinkDir, "ok.zip"), BackupExportOptions{})
		if err != nil {
			t.Fatalf("导出至受管目录外的符号链接目录应成功，实际: %v", err)
		}
		aliasZip := filepath.Join(extDir, "latest.zip")
		if err := os.Symlink(exported, aliasZip); err != nil {
			t.Fatal(err)
		}
		if _, err := store.InspectBackupArchive(aliasZip); err != nil {
			t.Fatalf("预检受管目录外的符号链接备份文件应成功，实际: %v", err)
		}
	}
}

func TestBackupArchiveRejectsMalformedInputs(t *testing.T) {
	store := NewStore(t.TempDir())

	validProfile := Profile{
		ID:       "0123456789abcdef0123456789abcdef",
		Name:     "合法配置",
		Host:     "vpn.example.com",
		Port:     443,
		Username: "alice",
		Auth:     string(fortivpn.AuthPassword),
		Routes:   string(fortivpn.RouteGateway),
		DNS:      string(fortivpn.DNSSplit),
	}
	validProfilesJSON, err := marshalProfilesDocument([]Profile{validProfile})
	if err != nil {
		t.Fatal(err)
	}
	validManifest := BackupManifest{
		SchemaVersion: backupFormatVersion,
		App:           backupAppName,
		ExportedAt:    "2026-12-10T00:00:00Z",
		ProfileCount:  1,
	}
	validManifestJSON, err := marshalIndentedJSON(validManifest)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("not a zip", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "plain.zip")
		if err := os.WriteFile(p, []byte("not a zip"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.InspectBackupArchive(p); err == nil {
			t.Fatal("非 ZIP 文件应报错")
		}
	})

	t.Run("path traversal entry", func(t *testing.T) {
		p := writeRawZip(t, map[string][]byte{
			"../evil.json":         []byte(`{}`),
			backupManifestFileName: validManifestJSON,
			backupProfilesFileName: validProfilesJSON,
		})
		if _, err := store.InspectBackupArchive(p); err == nil {
			t.Fatal("包含路径穿越条目应报错")
		}
	})

	t.Run("duplicate entry", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "dup.zip")
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for range 2 {
			w, _ := zw.Create(backupManifestFileName)
			_, _ = w.Write(validManifestJSON)
		}
		w, _ := zw.Create(backupProfilesFileName)
		_, _ = w.Write(validProfilesJSON)
		_ = zw.Close()
		if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.InspectBackupArchive(p); err == nil {
			t.Fatal("重复条目应报错")
		}
	})

	t.Run("foreign app manifest", func(t *testing.T) {
		badManifest := validManifest
		badManifest.App = "other-app"
		badRaw, _ := marshalIndentedJSON(badManifest)
		p := writeRawZip(t, map[string][]byte{
			backupManifestFileName: badRaw,
			backupProfilesFileName: validProfilesJSON,
		})
		if _, err := store.InspectBackupArchive(p); err == nil {
			t.Fatal("其他应用导出的归档应报错")
		}
	})

	t.Run("manifest claims secrets but missing file", func(t *testing.T) {
		badManifest := validManifest
		badManifest.IncludesSecrets = true
		badManifest.EncryptedSecretCount = 1
		badRaw, _ := marshalIndentedJSON(badManifest)
		p := writeRawZip(t, map[string][]byte{
			backupManifestFileName: badRaw,
			backupProfilesFileName: validProfilesJSON,
		})
		if _, err := store.InspectBackupArchive(p); err == nil {
			t.Fatal("声明含密码但缺 secrets.enc.json 应报错")
		}
	})

	t.Run("duplicate profile id", func(t *testing.T) {
		dupProfilesJSON, _ := marshalProfilesDocument([]Profile{validProfile, validProfile})
		m := validManifest
		m.ProfileCount = 2
		mRaw, _ := marshalIndentedJSON(m)
		p := writeRawZip(t, map[string][]byte{
			backupManifestFileName: mRaw,
			backupProfilesFileName: dupProfilesJSON,
		})
		if _, err := store.InspectBackupArchive(p); err == nil {
			t.Fatal("重复配置 ID 应报错")
		}
	})

	t.Run("invalid profile id", func(t *testing.T) {
		badProfile := validProfile
		badProfile.ID = "not-a-valid-32-hex-id"
		badJSON, _ := marshalProfilesDocument([]Profile{badProfile})
		p := writeRawZip(t, map[string][]byte{
			backupManifestFileName: validManifestJSON,
			backupProfilesFileName: badJSON,
		})
		if _, err := store.InspectBackupArchive(p); err == nil {
			t.Fatal("非法配置 ID 应报错")
		}
	})

	t.Run("oversized uncompressed entry", func(t *testing.T) {
		// 构造高压缩比全零内容超过 8 MiB，验证防 Zip Bomb 解压上限拦截。
		oversized := bytes.Repeat([]byte(" "), maxBackupEntrySize+1024)
		p := writeRawZip(t, map[string][]byte{
			backupManifestFileName: validManifestJSON,
			backupProfilesFileName: oversized,
		})
		if _, err := store.InspectBackupArchive(p); err == nil {
			t.Fatal("超大解压条目（Zip Bomb）应被拦截")
		}
	})

	t.Run("invalid backup secrets envelope kdf params rejected during inspect", func(t *testing.T) {
		m := validManifest
		m.IncludesSecrets = true
		m.EncryptedSecretCount = 1
		mRaw, _ := marshalIndentedJSON(m)
		badDoc := backupSecretsDocument{
			SchemaVersion: backupSecretsSchemaVersion,
			Count:         1,
			Envelope: credentials.PassphraseEnvelope{
				SchemaVersion: credentials.PassphraseEnvelopeSchemaVersion,
				KDF:           credentials.PassphraseKDFArgon2id,
				KDFParams:     credentials.Argon2idParams{Time: 3, MemoryKiB: 9999999, Threads: 4},
				Salt:          "AAAAAAAAAAAAAAAAAAAAAA==",
				Cipher:        credentials.PassphraseCipherAES256GCM,
				Nonce:         "AAAAAAAAAAAAAAAA",
				Ciphertext:    "AAAAAAAAAAAAAAAAAAAAAA==",
			},
		}
		secRaw, _ := json.Marshal(badDoc)
		p := writeRawZip(t, map[string][]byte{
			backupManifestFileName: mRaw,
			backupProfilesFileName: validProfilesJSON,
			backupSecretsFileName:  secRaw,
		})
		if _, err := store.InspectBackupArchive(p); !errors.Is(err, credentials.ErrEnvelopeInvalid) {
			t.Fatalf("恶意超大 Argon2id 内存参数应在 Inspect 阶段即报错，实际: %v", err)
		}
	})
}

func buildSyntheticBackupZip(t *testing.T, profiles []Profile, settings AppSettings) string {
	t.Helper()
	profilesRaw, err := marshalProfilesDocument(profiles)
	if err != nil {
		t.Fatal(err)
	}
	settingsRaw, err := marshalSettingsDocument(settings)
	if err != nil {
		t.Fatal(err)
	}
	manifest := BackupManifest{
		SchemaVersion: backupFormatVersion,
		App:           backupAppName,
		ExportedAt:    "2026-12-10T00:00:00Z",
		HasSettings:   true,
		ProfileCount:  len(profiles),
	}
	manifestRaw, err := marshalIndentedJSON(manifest)
	if err != nil {
		t.Fatal(err)
	}
	return writeRawZip(t, map[string][]byte{
		backupManifestFileName: manifestRaw,
		backupProfilesFileName: profilesRaw,
		backupSettingsFileName: settingsRaw,
	})
}

func writeRawZip(t *testing.T, files map[string][]byte) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "test.zip")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}
