package profile

import (
	"archive/zip"
	"bytes"
	"fmt"
	"path/filepath"
	"time"

	"tunnelkit/internal/credentials"
	"tunnelkit/internal/storage"
)

// ExportBackupArchive 将当前连接配置、应用设置（以及可选的独立口令加密密码）导出为跨平台 .zip 归档。
func (s *Store) ExportBackupArchive(destPath string, opts BackupExportOptions) (string, error) {
	normalizedPath, err := normalizeBackupZipPath(destPath)
	if err != nil {
		return "", err
	}
	targetPath, err := s.rejectManagedPath(normalizedPath)
	if err != nil {
		return "", err
	}
	if opts.IncludeSecrets {
		if err := credentials.ValidatePassphrase(opts.Passphrase); err != nil {
			return "", err
		}
	}

	profiles, settings, passwords, err := s.snapshotForBackupExport(opts.IncludeSecrets)
	if err != nil {
		return "", err
	}
	defer clear(passwords)

	var secretsData []byte
	if opts.IncludeSecrets {
		secretsData, err = sealBackupSecrets(passwords, opts.Passphrase)
		if err != nil {
			return "", err
		}
	}

	now := time.Now().UTC()
	profilesData, err := marshalProfilesDocument(profiles)
	if err != nil {
		return "", fmt.Errorf("编码连接配置失败: %w", err)
	}
	// 跨机备份不携带单机跳过更新版本，保证导入到新设备后可正常收到更新提醒。
	settings.Revision = 0
	settings.SkippedUpdateVersion = ""
	settingsData, err := marshalSettingsDocument(settings)
	if err != nil {
		return "", fmt.Errorf("编码应用设置失败: %w", err)
	}

	manifest := BackupManifest{
		SchemaVersion:        backupFormatVersion,
		App:                  backupAppName,
		ExportedAt:           now.Format(time.RFC3339),
		IncludesSecrets:      opts.IncludeSecrets,
		HasSettings:          true,
		ProfileCount:         len(profiles),
		EncryptedSecretCount: len(passwords),
	}
	manifestData, err := marshalIndentedJSON(manifest)
	if err != nil {
		return "", fmt.Errorf("编码备份清单失败: %w", err)
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if err := writeZipEntry(zw, backupManifestFileName, manifestData, now); err != nil {
		return "", fmt.Errorf("写入备份清单失败: %w", err)
	}
	if err := writeZipEntry(zw, backupProfilesFileName, profilesData, now); err != nil {
		return "", fmt.Errorf("写入连接配置失败: %w", err)
	}
	if err := writeZipEntry(zw, backupSettingsFileName, settingsData, now); err != nil {
		return "", fmt.Errorf("写入应用设置失败: %w", err)
	}
	if opts.IncludeSecrets {
		if err := writeZipEntry(zw, backupSecretsFileName, secretsData, now); err != nil {
			return "", fmt.Errorf("写入加密凭据失败: %w", err)
		}
	}
	if err := zw.Close(); err != nil {
		return "", fmt.Errorf("封装备份归档失败: %w", err)
	}

	if err := storage.WritePrivateFile(targetPath, buf.Bytes()); err != nil {
		return "", fmt.Errorf("保存备份文件失败: %w", err)
	}
	return targetPath, nil
}

func (s *Store) snapshotForBackupExport(includeSecrets bool) ([]Profile, AppSettings, map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.ensureBackupCommitRecoveredLocked(); err != nil {
		return nil, AppSettings{}, nil, err
	}
	profiles, err := s.readAll()
	if err != nil {
		return nil, AppSettings{}, nil, err
	}
	settings, err := s.readSettingsLocked()
	if err != nil {
		return nil, AppSettings{}, nil, err
	}
	if !includeSecrets {
		return profiles, settings, nil, nil
	}

	allPasswords, err := s.secrets.loadAll()
	if err != nil {
		return nil, AppSettings{}, nil, err
	}
	defer clear(allPasswords)

	filtered := make(map[string]string, len(allPasswords))
	for _, p := range profiles {
		if pwd, ok := allPasswords[p.ID]; ok && pwd != "" {
			filtered[p.ID] = pwd
		}
	}
	if len(filtered) == 0 {
		return nil, AppSettings{}, nil, ErrBackupNoSavedSecrets
	}
	return profiles, settings, filtered, nil
}

// InspectBackupArchive 预检外部备份归档格式、内容摘要及与本地配置的差异计数，不修改任何本地文件。
func (s *Store) InspectBackupArchive(srcPath string) (BackupInspectResult, error) {
	cleanPath, err := s.rejectManagedPath(srcPath)
	if err != nil {
		return BackupInspectResult{}, err
	}
	parsed, err := parseBackupArchive(cleanPath)
	if err != nil {
		return BackupInspectResult{}, err
	}

	s.mu.Lock()
	if err := s.ensureBackupCommitRecoveredLocked(); err != nil {
		s.mu.Unlock()
		return BackupInspectResult{}, err
	}
	existing, err := s.readAll()
	s.mu.Unlock()
	if err != nil {
		return BackupInspectResult{}, err
	}

	existingIDs := profileIDSet(existing)
	var newCount, skippedCount int
	for _, p := range parsed.profiles {
		if _, exists := existingIDs[p.ID]; exists {
			skippedCount++
		} else {
			newCount++
		}
	}

	return BackupInspectResult{
		FilePath:             cleanPath,
		FileName:             filepath.Base(cleanPath),
		ExportedAt:           parsed.manifest.ExportedAt,
		ProfileCount:         len(parsed.profiles),
		LocalProfileCount:    len(existing),
		NewProfileCount:      newCount,
		SkippedProfileCount:  skippedCount,
		HasSettings:          parsed.hasSettings,
		HasEncryptedSecrets:  parsed.hasEncryptedSecrets,
		EncryptedSecretCount: parsed.manifest.EncryptedSecretCount,
	}, nil
}

// PreparedBackupImport 持有已完成归档解析、字段校验与可选口令解密的待提交备份上下文；
// 使用结束后须调用 Close 归零内存中的明文密码。
type PreparedBackupImport struct {
	mode               BackupImportMode
	parsed             *parsedBackupArchive
	restoreSecrets     bool
	decryptedPasswords map[string]string
}

// Mode 返回经归一化后的导入模式（merge 或 replace）。
func (p *PreparedBackupImport) Mode() BackupImportMode {
	if p == nil {
		return BackupImportModeMerge
	}
	return p.mode
}

// Close 归零并释放待提交上下文中的明文密码映射。
func (p *PreparedBackupImport) Close() {
	if p == nil {
		return
	}
	clear(p.decryptedPasswords)
	p.decryptedPasswords = nil
}

// PrepareBackupImport 在不修改本地文件也不持有仓库锁的前提下，完成路径边界校验、
// 归档结构解析与可选口令解密；便于调用方在触发高风险断开连接前先行校验归档与口令。
func (s *Store) PrepareBackupImport(srcPath string, opts BackupImportOptions) (*PreparedBackupImport, error) {
	cleanPath, err := s.rejectManagedPath(srcPath)
	if err != nil {
		return nil, err
	}
	mode, err := normalizeBackupImportMode(opts.Mode)
	if err != nil {
		return nil, err
	}
	parsed, err := parseBackupArchive(cleanPath)
	if err != nil {
		return nil, err
	}

	restoreSecrets := opts.RestoreSecrets && parsed.hasEncryptedSecrets
	var decryptedPasswords map[string]string
	if restoreSecrets {
		allowedIDs := profileIDSet(parsed.profiles)
		// Argon2id 解密耗时且纯计算，在锁外执行；口令错误在此处提前失败，绝不修改本地文件或中断连接。
		decryptedPasswords, err = openBackupSecrets(parsed.secretsDoc, opts.Passphrase, allowedIDs)
		if err != nil {
			return nil, err
		}
	}

	return &PreparedBackupImport{
		mode:               mode,
		parsed:             parsed,
		restoreSecrets:     restoreSecrets,
		decryptedPasswords: decryptedPasswords,
	}, nil
}

// ImportBackupArchive 从外部 .zip 备份归档导入连接配置、可选应用设置与可选加密密码，
// 并经由前滚 WAL 保证 config/ 与 secrets/ 跨目录提交的崩溃一致性。
func (s *Store) ImportBackupArchive(srcPath string, opts BackupImportOptions) (BackupImportResult, error) {
	prepared, err := s.PrepareBackupImport(srcPath, opts)
	if err != nil {
		return BackupImportResult{}, err
	}
	defer prepared.Close()
	return s.ApplyBackupImport(prepared)
}

// ApplyBackupImport 将已预检解密的 PreparedBackupImport 经前滚 WAL 事务原子提交到本地存储。
func (s *Store) ApplyBackupImport(prepared *PreparedBackupImport) (BackupImportResult, error) {
	if prepared == nil || prepared.parsed == nil {
		return BackupImportResult{}, fmt.Errorf("待提交的备份导入上下文无效")
	}
	mode := prepared.mode
	parsed := prepared.parsed
	restoreSecrets := prepared.restoreSecrets
	decryptedPasswords := prepared.decryptedPasswords

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.ensureBackupCommitRecoveredLocked(); err != nil {
		return BackupImportResult{}, err
	}
	existing, err := s.readAll()
	if err != nil {
		return BackupImportResult{}, err
	}
	currentSettings, err := s.readSettingsLocked()
	if err != nil {
		return BackupImportResult{}, err
	}

	// 本地尚无任何连接时，两种模式均等价于首次整库恢复，自动一并恢复应用设置（如存在）。
	effectiveMode := mode
	if len(existing) == 0 {
		effectiveMode = BackupImportModeReplace
	}

	var (
		finalProfiles     []Profile
		importedCount     int
		skippedCount      int
		passwordsToApply  map[string]string
		retainedSecretIDs map[string]struct{}
		settingsRestored  bool
		secretsRestored   bool
	)

	switch effectiveMode {
	case BackupImportModeMerge:
		existingIDs := profileIDSet(existing)
		finalProfiles = make([]Profile, 0, len(existing)+len(parsed.profiles))
		finalProfiles = append(finalProfiles, existing...)
		addedIDs := make(map[string]struct{}, len(parsed.profiles))
		for _, p := range parsed.profiles {
			if _, exists := existingIDs[p.ID]; exists {
				skippedCount++
				continue
			}
			finalProfiles = append(finalProfiles, p)
			addedIDs[p.ID] = struct{}{}
			importedCount++
		}
		if importedCount == 0 {
			return BackupImportResult{}, ErrBackupNothingToMerge
		}
		if restoreSecrets {
			passwordsToApply = make(map[string]string, len(addedIDs))
			for id := range addedIDs {
				if pwd, ok := decryptedPasswords[id]; ok && pwd != "" {
					passwordsToApply[id] = pwd
				}
			}
			defer clear(passwordsToApply)
			secretsRestored = len(passwordsToApply) > 0
		}

	case BackupImportModeReplace:
		finalProfiles = make([]Profile, len(parsed.profiles))
		copy(finalProfiles, parsed.profiles)
		importedCount = len(finalProfiles)
		if restoreSecrets {
			passwordsToApply = decryptedPasswords
			secretsRestored = len(passwordsToApply) > 0
		} else {
			retainedSecretIDs = retainedSecretProfileIDs(existing, finalProfiles)
		}
		settingsRestored = parsed.hasSettings
	}

	secretsBytes, secretsChanged, err := s.secrets.prepareBackupPayload(
		effectiveMode,
		restoreSecrets,
		passwordsToApply,
		retainedSecretIDs,
	)
	if err != nil {
		return BackupImportResult{}, err
	}

	profilesBytes, err := marshalProfilesDocument(finalProfiles)
	if err != nil {
		return BackupImportResult{}, fmt.Errorf("编码导入配置列表失败: %w", err)
	}

	writes := make([]backupStagedWrite, 0, 3)
	if secretsChanged {
		writes = append(writes, backupStagedWrite{target: backupTargetSecrets, data: secretsBytes})
	}
	if settingsRestored {
		settingsBytes, err := marshalSettingsDocument(parsed.settings)
		if err != nil {
			return BackupImportResult{}, fmt.Errorf("编码导入应用设置失败: %w", err)
		}
		writes = append(writes, backupStagedWrite{target: backupTargetSettings, data: settingsBytes})
	}
	writes = append(writes, backupStagedWrite{target: backupTargetProfiles, data: profilesBytes})

	if err := s.commitBackupWritesLocked(writes); err != nil {
		return BackupImportResult{}, err
	}

	resultSettings := currentSettings
	if settingsRestored {
		s.settingsRevision++
		resultSettings = parsed.settings
	}
	resultSettings.Revision = s.settingsRevision

	hasPwd, err := s.secrets.idSet()
	if err != nil {
		return BackupImportResult{}, err
	}
	for i := range finalProfiles {
		_, finalProfiles[i].HasPassword = hasPwd[finalProfiles[i].ID]
	}

	return BackupImportResult{
		Profiles:         finalProfiles,
		Settings:         resultSettings,
		Mode:             effectiveMode,
		ImportedCount:    importedCount,
		SkippedCount:     skippedCount,
		SecretsRestored:  secretsRestored,
		SettingsRestored: settingsRestored,
	}, nil
}

func normalizeBackupImportMode(raw BackupImportMode) (BackupImportMode, error) {
	switch raw {
	case "", BackupImportModeMerge:
		return BackupImportModeMerge, nil
	case BackupImportModeReplace:
		return BackupImportModeReplace, nil
	default:
		return "", fmt.Errorf("不支持的备份导入模式 %q", raw)
	}
}

func profileIDSet(profiles []Profile) map[string]struct{} {
	set := make(map[string]struct{}, len(profiles))
	for _, p := range profiles {
		set[p.ID] = struct{}{}
	}
	return set
}
