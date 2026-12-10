package profile

import (
	"archive/zip"
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"strings"
	"time"

	"tunnelkit/internal/credentials"
	"tunnelkit/internal/storage"
)

const (
	backupFormatVersion    = 1
	backupAppName          = "tunnelkit"
	backupManifestFileName = "manifest.json"
	backupProfilesFileName = "profiles.json"
	backupSettingsFileName = "settings.json"
	maxBackupArchiveSize   = 16 << 20 // 16 MiB
	maxBackupEntrySize     = 8 << 20  // 8 MiB
	maxBackupZipEntries    = 32
)

// BackupImportMode 定义备份导入时与本地既有数据的合并策略。
type BackupImportMode string

const (
	// BackupImportModeMerge 保留全部本地配置与应用设置，仅追加本地不存在的配置 ID。
	BackupImportModeMerge BackupImportMode = "merge"
	// BackupImportModeReplace 以备份快照整体替换本地连接配置、应用设置与对应密文。
	BackupImportModeReplace BackupImportMode = "replace"
)

var (
	// ErrBackupPathInDataDir 表示用户选择的备份路径落在了应用受管数据目录内。
	ErrBackupPathInDataDir = errors.New("备份文件不能位于应用数据目录内，请选择其他目录")
	// ErrBackupNoSavedSecrets 表示当前没有可导出的已保存密码。
	ErrBackupNoSavedSecrets = errors.New("暂无已保存的连接密码，无法导出含密备份")
	// ErrBackupNothingToMerge 表示合并模式下备份内所有配置本地均已存在。
	ErrBackupNothingToMerge = errors.New("备份中的连接均已存在，无需合并")
)

// BackupManifest 描述备份归档顶层元信息与版本契约。
type BackupManifest struct {
	SchemaVersion        int    `json:"schemaVersion"`
	App                  string `json:"app"`
	ExportedAt           string `json:"exportedAt"`
	IncludesSecrets      bool   `json:"includesSecrets"`
	HasSettings          bool   `json:"hasSettings"`
	ProfileCount         int    `json:"profileCount"`
	EncryptedSecretCount int    `json:"encryptedSecretCount"`
}

// BackupExportOptions 控制配置备份导出的可选参数。
type BackupExportOptions struct {
	IncludeSecrets bool   `json:"includeSecrets"`
	Passphrase     string `json:"passphrase"`
}

// BackupImportOptions 控制配置备份导入的合并策略与加密密码恢复选项。
type BackupImportOptions struct {
	Mode           BackupImportMode `json:"mode"`
	RestoreSecrets bool             `json:"restoreSecrets"`
	Passphrase     string           `json:"passphrase"`
}

// BackupInspectResult 返回备份归档预检摘要及与本地配置的差异计数，不修改任何本地文件。
type BackupInspectResult struct {
	FilePath             string `json:"filePath"`
	FileName             string `json:"fileName"`
	ExportedAt           string `json:"exportedAt"`
	ProfileCount         int    `json:"profileCount"`
	LocalProfileCount    int    `json:"localProfileCount"`
	NewProfileCount      int    `json:"newProfileCount"`
	SkippedProfileCount  int    `json:"skippedProfileCount"`
	HasSettings          bool   `json:"hasSettings"`
	HasEncryptedSecrets  bool   `json:"hasEncryptedSecrets"`
	EncryptedSecretCount int    `json:"encryptedSecretCount"`
}

// BackupImportResult 描述备份导入完成后的最新配置列表、应用设置与变更统计。
type BackupImportResult struct {
	Profiles              []Profile        `json:"profiles"`
	Settings              AppSettings      `json:"settings"`
	Mode                  BackupImportMode `json:"mode"`
	ImportedCount         int              `json:"importedCount"`
	SkippedCount          int              `json:"skippedCount"`
	SecretsRestored       bool             `json:"secretsRestored"`
	SettingsRestored      bool             `json:"settingsRestored"`
	DisconnectedActiveVPN bool             `json:"disconnectedActiveVpn"`
}

type parsedBackupArchive struct {
	manifest            BackupManifest
	profiles            []Profile
	hasSettings         bool
	settings            AppSettings
	hasEncryptedSecrets bool
	secretsDoc          backupSecretsDocument
}

// normalizeBackupZipPath 清理导出目标路径并在缺少 .zip 后缀时自动补全。
func normalizeBackupZipPath(rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", errors.New("请选择有效的备份文件路径")
	}
	if !strings.EqualFold(filepath.Ext(trimmed), ".zip") {
		trimmed += ".zip"
	}
	return filepath.Clean(trimmed), nil
}

func (s *Store) rejectManagedPath(rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", errors.New("请选择有效的备份文件路径")
	}
	within, err := storage.IsWithinDir(s.rootDir, trimmed)
	if err != nil {
		return "", fmt.Errorf("校验备份路径失败: %w", err)
	}
	if within {
		return "", ErrBackupPathInDataDir
	}
	return filepath.Clean(trimmed), nil
}

func parseBackupArchive(srcPath string) (*parsedBackupArchive, error) {
	raw, _, err := storage.ReadExternalFileBounded(srcPath, maxBackupArchiveSize)
	if err != nil {
		if errors.Is(err, storage.ErrFileTooLarge) {
			return nil, errors.New("备份文件体积超过 16 MiB 上限")
		}
		return nil, fmt.Errorf("读取备份文件失败: %w", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("备份文件不是有效的 ZIP 归档: %w", err)
	}
	if len(zr.File) == 0 {
		return nil, errors.New("备份归档为空")
	}
	if len(zr.File) > maxBackupZipEntries {
		return nil, fmt.Errorf("备份归档条目过多（最多支持 %d 个文件）", maxBackupZipEntries)
	}

	entries, err := extractKnownZipEntries(zr.File)
	if err != nil {
		return nil, err
	}

	manifestRaw, ok := entries[backupManifestFileName]
	if !ok {
		return nil, errors.New("备份归档缺少 manifest.json")
	}
	var manifest BackupManifest
	if err := json.Unmarshal(storage.StripUTF8BOM(manifestRaw), &manifest); err != nil {
		return nil, fmt.Errorf("解析备份清单失败: %w", err)
	}
	if manifest.SchemaVersion != backupFormatVersion {
		return nil, fmt.Errorf("不支持的备份格式版本 %d（当前支持 %d）", manifest.SchemaVersion, backupFormatVersion)
	}
	if manifest.App != backupAppName {
		return nil, fmt.Errorf("该备份文件不属于 TunnelKit（来源标识: %q）", manifest.App)
	}
	if manifest.ProfileCount < 0 || manifest.EncryptedSecretCount < 0 {
		return nil, errors.New("备份清单计数无效")
	}

	profilesRaw, ok := entries[backupProfilesFileName]
	if !ok {
		return nil, errors.New("备份归档缺少 profiles.json")
	}
	var rawProfiles []Profile
	if err := decodeProfiles(profilesRaw, &rawProfiles); err != nil {
		return nil, fmt.Errorf("解析备份连接配置失败: %w", err)
	}
	profiles, err := normalizeImportedProfiles(rawProfiles)
	if err != nil {
		return nil, err
	}
	if manifest.ProfileCount != len(profiles) {
		return nil, fmt.Errorf("备份清单声明连接数（%d）与配置列表实际数量（%d）不一致", manifest.ProfileCount, len(profiles))
	}

	out := &parsedBackupArchive{
		manifest: manifest,
		profiles: profiles,
	}

	settingsRaw, hasSettingsEntry := entries[backupSettingsFileName]
	if manifest.HasSettings && !hasSettingsEntry {
		return nil, errors.New("备份清单声明包含应用设置，但归档缺少 settings.json")
	}
	if !manifest.HasSettings && hasSettingsEntry {
		return nil, errors.New("备份清单未声明包含应用设置，但归档存在异常的 settings.json")
	}
	if hasSettingsEntry {
		settings, err := decodeBackupSettings(settingsRaw)
		if err != nil {
			return nil, err
		}
		out.hasSettings = true
		out.settings = settings
	}

	secretsRaw, hasSecretsEntry := entries[backupSecretsFileName]
	if manifest.IncludesSecrets && !hasSecretsEntry {
		return nil, errors.New("备份清单声明包含加密密码，但归档缺少 secrets.enc.json")
	}
	if !manifest.IncludesSecrets && hasSecretsEntry {
		return nil, errors.New("备份清单未声明包含密码，但归档存在异常的 secrets.enc.json")
	}
	if hasSecretsEntry {
		doc, err := parseBackupSecretsDocument(secretsRaw)
		if err != nil {
			return nil, err
		}
		if manifest.EncryptedSecretCount != doc.Count {
			return nil, fmt.Errorf("备份清单声明加密密码数（%d）与密文文件记录（%d）不一致", manifest.EncryptedSecretCount, doc.Count)
		}
		out.hasEncryptedSecrets = true
		out.secretsDoc = doc
	} else if manifest.EncryptedSecretCount != 0 {
		return nil, errors.New("备份清单中的加密密码计数与归档内容不一致")
	}
	return out, nil
}

func extractKnownZipEntries(files []*zip.File) (map[string][]byte, error) {
	seen := make(map[string]struct{}, len(files))
	known := make(map[string][]byte, 4)

	for _, f := range files {
		name := f.Name
		if err := validateFlatZipEntryName(name, f.FileInfo().IsDir()); err != nil {
			return nil, err
		}
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("备份归档包含重复文件 %q", name)
		}
		seen[name] = struct{}{}

		switch name {
		case backupManifestFileName, backupProfilesFileName, backupSettingsFileName, backupSecretsFileName:
			data, err := readZipEntryBounded(f)
			if err != nil {
				return nil, fmt.Errorf("读取归档文件 %q 失败: %w", name, err)
			}
			known[name] = data
		}
	}
	return known, nil
}

func validateFlatZipEntryName(name string, isDir bool) error {
	if isDir {
		return fmt.Errorf("备份归档包含非法目录条目 %q", name)
	}
	if name == "" || strings.ContainsRune(name, 0) || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("备份归档包含非法路径条目 %q", name)
	}
	if name == "." || name == ".." || path.Clean(name) != name {
		return fmt.Errorf("备份归档包含非法路径条目 %q", name)
	}
	return nil
}

func readZipEntryBounded(f *zip.File) ([]byte, error) {
	if f.UncompressedSize64 > maxBackupEntrySize {
		return nil, errors.New("单文件解压体积超过 8 MiB 上限")
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()

	data, err := io.ReadAll(io.LimitReader(rc, maxBackupEntrySize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBackupEntrySize {
		return nil, errors.New("单文件解压体积超过 8 MiB 上限")
	}
	return data, nil
}

func decodeBackupSettings(raw []byte) (AppSettings, error) {
	trimmed := bytes.TrimSpace(storage.StripUTF8BOM(raw))
	if len(trimmed) == 0 {
		return DefaultSettings(), nil
	}
	payload, err := storage.DecodeDocument(trimmed, settingsSchemaVersion)
	if err != nil {
		return AppSettings{}, fmt.Errorf("解析备份应用设置失败: %w", err)
	}
	out := DefaultSettings()
	if err := json.Unmarshal(payload, &out); err != nil {
		return AppSettings{}, fmt.Errorf("解析备份应用设置失败: %w", err)
	}
	out = normalizeAppSettings(out)
	// 修订号与跨机跳过版本属于单机临时偏好，导入时统一归零。
	out.Revision = 0
	out.SkippedUpdateVersion = ""
	return out, nil
}

func parseBackupSecretsDocument(raw []byte) (backupSecretsDocument, error) {
	var doc backupSecretsDocument
	if err := json.Unmarshal(bytes.TrimSpace(storage.StripUTF8BOM(raw)), &doc); err != nil {
		return backupSecretsDocument{}, fmt.Errorf("解析加密凭据文件失败: %w", err)
	}
	if doc.SchemaVersion != backupSecretsSchemaVersion {
		return backupSecretsDocument{}, fmt.Errorf("不支持的加密凭据版本 %d（当前支持 %d）", doc.SchemaVersion, backupSecretsSchemaVersion)
	}
	if doc.Count < 0 {
		return backupSecretsDocument{}, errors.New("加密凭据计数无效")
	}
	if err := credentials.ValidatePassphraseEnvelope(doc.Envelope); err != nil {
		return backupSecretsDocument{}, err
	}
	return doc, nil
}

func normalizeImportedProfiles(raw []Profile) ([]Profile, error) {
	out := make([]Profile, 0, len(raw))
	seenIDs := make(map[string]struct{}, len(raw))
	now := time.Now().Format(time.RFC3339)

	for i, p := range raw {
		in := Input{
			ID:          p.ID,
			Name:        p.Name,
			Host:        p.Host,
			Port:        p.Port,
			Username:    p.Username,
			Realm:       p.Realm,
			TrustedCert: p.TrustedCert,
			Auth:        p.Auth,
			Routes:      p.Routes,
			ExtraRoutes: p.ExtraRoutes,
			DNS:         p.DNS,
			DNSDomains:  p.DNSDomains,
			Reconnect:   p.Reconnect,
			UserAgent:   p.UserAgent,
			LegacyTLS:   p.LegacyTLS,
			ClientCert:  p.ClientCert,
			ClientKey:   p.ClientKey,
		}
		normalized, err := NormalizeAndValidate(in, true)
		if err != nil {
			label := strings.TrimSpace(p.Name)
			if label == "" {
				label = fmt.Sprintf("第 %d 项", i+1)
			}
			return nil, fmt.Errorf("备份中的连接配置“%s”无效: %w", label, err)
		}
		if normalized.ID == "" {
			label := strings.TrimSpace(p.Name)
			if label == "" {
				label = fmt.Sprintf("第 %d 项", i+1)
			}
			return nil, fmt.Errorf("备份中的连接配置“%s”缺少有效的配置 ID", label)
		}
		if _, dup := seenIDs[normalized.ID]; dup {
			return nil, fmt.Errorf("备份归档包含重复的配置 ID %q", normalized.ID)
		}
		seenIDs[normalized.ID] = struct{}{}

		item := normalized.ToProfile()
		item.HasPassword = false
		item.UpdatedAt = strings.TrimSpace(p.UpdatedAt)
		if item.UpdatedAt == "" {
			item.UpdatedAt = now
		}
		out = append(out, item)
	}
	return out, nil
}

func writeZipEntry(zw *zip.Writer, name string, data []byte, modTime time.Time) error {
	header := &zip.FileHeader{
		Name:     name,
		Method:   zip.Deflate,
		Modified: modTime,
	}
	header.SetMode(0o600)
	w, err := zw.CreateHeader(header)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

func marshalIndentedJSON(v any) ([]byte, error) {
	data, err := json.Marshal(v, jsontext.WithIndent("  "))
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
