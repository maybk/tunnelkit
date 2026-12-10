package profile

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"time"

	"tunnelkit/internal/storage"
)

const (
	settingsSchemaVersion   = 1
	maxSettingsDocumentSize = 256 << 10 // 256 KiB
	maxSkippedVersionLen    = 32
)

// AppSettings 表示桌面客户端应用级偏好设置。
type AppSettings struct {
	Revision             uint64 `json:"revision,omitempty,omitzero"`
	Theme                string `json:"theme"`
	AutoCheckUpdate      bool   `json:"autoCheckUpdate"`
	SkippedUpdateVersion string `json:"skippedUpdateVersion,omitempty"`
}

// SettingsPatch 只包含调用方明确修改的应用设置字段。
type SettingsPatch struct {
	Theme                *string `json:"theme,omitempty"`
	AutoCheckUpdate      *bool   `json:"autoCheckUpdate,omitempty"`
	SkippedUpdateVersion *string `json:"skippedUpdateVersion,omitempty"`
}

// DefaultSettings 返回默认应用设置。
func DefaultSettings() AppSettings {
	return AppSettings{
		Theme:           "system",
		AutoCheckUpdate: true,
	}
}

// Apply 将显式提供的字段合并到当前设置快照，未提供字段保持不变。
func (p SettingsPatch) Apply(current AppSettings) AppSettings {
	if p.Theme != nil {
		current.Theme = *p.Theme
	}
	if p.AutoCheckUpdate != nil {
		current.AutoCheckUpdate = *p.AutoCheckUpdate
	}
	if p.SkippedUpdateVersion != nil {
		current.SkippedUpdateVersion = *p.SkippedUpdateVersion
	}
	return current
}

// GetSettings 读取应用通用设置；文件不存在或为空时返回默认值。
func (s *Store) GetSettings() (AppSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureBackupCommitRecoveredLocked(); err != nil {
		return DefaultSettings(), err
	}
	settings, err := s.readSettingsLocked()
	settings.Revision = s.settingsRevision
	return settings, err
}

// PatchSettings 在同一把锁内读取、合并、归一化并原子落盘应用设置。
func (s *Store) PatchSettings(patch SettingsPatch) (AppSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.ensureBackupCommitRecoveredLocked(); err != nil {
		return AppSettings{}, err
	}
	current, err := s.readSettingsLocked()
	if err != nil {
		return AppSettings{}, err
	}
	saved := normalizeAppSettings(patch.Apply(current))
	if err := s.writeSettingsLocked(saved); err != nil {
		return AppSettings{}, err
	}
	s.settingsRevision++
	saved.Revision = s.settingsRevision
	return saved, nil
}

func (s *Store) readSettingsLocked() (AppSettings, error) {
	def := DefaultSettings()
	data, _, err := storage.ReadRegularFileBounded(s.settingsPath, maxSettingsDocumentSize)
	if errors.Is(err, fs.ErrNotExist) {
		return def, nil
	}
	if errors.Is(err, storage.ErrFileTooLarge) {
		return s.quarantineCorruptSettingsLocked(err)
	}
	if err != nil {
		return def, fmt.Errorf("读取应用设置文件失败: %w", err)
	}
	trimmed := bytes.TrimSpace(storage.StripUTF8BOM(data))
	if len(trimmed) == 0 {
		return def, nil
	}
	payload, err := storage.DecodeDocument(trimmed, settingsSchemaVersion)
	if err != nil {
		if errors.Is(err, storage.ErrUnsupportedVersion) {
			return def, fmt.Errorf("解析应用设置文件失败: %w", err)
		}
		return s.quarantineCorruptSettingsLocked(err)
	}
	out := def
	if err := json.Unmarshal(payload, &out); err != nil {
		return s.quarantineCorruptSettingsLocked(err)
	}
	return normalizeAppSettings(out), nil
}

func (s *Store) quarantineCorruptSettingsLocked(cause error) (AppSettings, error) {
	def := DefaultSettings()
	backupPath, err := storage.QuarantineCorruptFile(s.settingsPath, time.Now())
	if err != nil {
		return def, fmt.Errorf("隔离损坏的应用设置文件失败: %w", errors.Join(cause, err))
	}
	slog.Warn("应用设置文件已损坏，已隔离并恢复默认设置", "backup", backupPath, "error", cause)
	return def, nil
}

func marshalSettingsDocument(settings AppSettings) ([]byte, error) {
	// 修订号仅用于同一应用进程内的窗口同步。
	settings.Revision = 0
	data, err := storage.MarshalDocument(settingsSchemaVersion, settings)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func (s *Store) writeSettingsLocked(settings AppSettings) error {
	data, err := marshalSettingsDocument(settings)
	if err != nil {
		return err
	}
	return storage.WriteManagedFile(s.rootDir, s.settingsPath, data)
}

func normalizeAppSettings(settings AppSettings) AppSettings {
	settings.Theme = normalizeThemeMode(settings.Theme)
	settings.SkippedUpdateVersion = normalizeSkippedUpdateVersion(settings.SkippedUpdateVersion)
	return settings
}

func normalizeThemeMode(raw string) string {
	trimmed := strings.TrimSpace(raw)
	switch trimmed {
	case "light", "dark", "system":
		return trimmed
	default:
		return "system"
	}
}

func normalizeSkippedUpdateVersion(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > 1 && (trimmed[0] == 'v' || trimmed[0] == 'V') {
		trimmed = trimmed[1:]
	}
	if trimmed == "" || len(trimmed) > maxSkippedVersionLen {
		return ""
	}
	if trimmed[0] < '0' || trimmed[0] > '9' {
		return ""
	}
	for i := range len(trimmed) {
		ch := trimmed[i]
		isDigit := ch >= '0' && ch <= '9'
		isLetter := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
		isAllowedPunct := ch == '.' || ch == '-' || ch == '+'
		if !isDigit && !isLetter && !isAllowedPunct {
			return ""
		}
	}
	return trimmed
}
