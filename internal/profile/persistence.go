package profile

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"

	"tunnelkit/fortivpn"
	"tunnelkit/internal/storage"
)

const (
	profileSchemaVersion   = 1
	secretSchemaVersion    = 1
	maxProfileDocumentSize = 4 << 20 // 4 MiB
)

// decodeProfiles 解码当前版本化配置列表文档。
func decodeProfiles(data []byte, out *[]Profile) error {
	payload, err := storage.DecodeDocument(data, profileSchemaVersion)
	if err != nil {
		return err
	}
	return json.Unmarshal(payload, out)
}

func (s *Store) readAll() ([]Profile, error) {
	data, _, err := storage.ReadRegularFileBounded(s.path, maxProfileDocumentSize)
	if errors.Is(err, fs.ErrNotExist) {
		return []Profile{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %w", err)
	}
	trimmed := bytes.TrimSpace(storage.StripUTF8BOM(data))
	if len(trimmed) == 0 {
		return []Profile{}, nil
	}

	var list []Profile
	if err := decodeProfiles(trimmed, &list); err != nil {
		return nil, fmt.Errorf("解析配置文件失败: %w", err)
	}

	valid := list[:0]
	for _, p := range list {
		if !IsValidID(p.ID) {
			slog.Warn("忽略 ID 非法的配置条目", "id", p.ID)
			continue
		}
		if p.Port == 0 {
			p.Port = DefaultPort
		}
		if p.Auth == "" {
			p.Auth = string(fortivpn.AuthPassword)
		}
		if p.Routes == "" {
			p.Routes = string(fortivpn.RouteGateway)
		}
		if p.DNS == "" {
			p.DNS = string(fortivpn.DNSSplit)
		}
		valid = append(valid, p)
	}
	return valid, nil
}

func marshalProfilesDocument(profiles []Profile) ([]byte, error) {
	// HasPassword 由 secretVault 实时计算，不落盘。
	persisted := make([]Profile, len(profiles))
	for i, p := range profiles {
		p.HasPassword = false
		persisted[i] = p
	}
	data, err := storage.MarshalDocument(profileSchemaVersion, persisted)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func (s *Store) writeAll(profiles []Profile) error {
	data, err := marshalProfilesDocument(profiles)
	if err != nil {
		return err
	}
	return storage.WriteManagedFile(s.rootDir, s.path, data)
}
