package migration

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io/fs"

	"tunnelkit/internal/storage"
)

const (
	currentEnvelopeVersion = 1
	maxLegacyDocumentBytes = 4 << 20 // 4 MiB
)

type envelopeUpgradeTarget struct {
	label       string
	path        string
	expectArray bool
}

// migrateLegacyEnvelopes 主动为历史无 schemaVersion 封套的合法 profiles.json（数组）与
// secrets.json（对象）补齐 schemaVersion: 1 封套；损坏 JSON 与已带版本（含未来版本）文件原样保留。
func migrateLegacyEnvelopes(rootDir string) ([]string, error) {
	targets := []envelopeUpgradeTarget{
		{
			label:       "config/profiles.json",
			path:        storage.ProfilesPath(rootDir),
			expectArray: true,
		},
		{
			label:       "secrets/secrets.json",
			path:        storage.SecretsPath(rootDir),
			expectArray: false,
		},
	}

	var (
		upgraded []string
		errs     []error
	)
	for _, target := range targets {
		didUpgrade, err := upgradeLegacyEnvelopeFile(rootDir, target)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if didUpgrade {
			upgraded = append(upgraded, target.label)
		}
	}
	return upgraded, errors.Join(errs...)
}

func upgradeLegacyEnvelopeFile(rootDir string, target envelopeUpgradeTarget) (bool, error) {
	data, _, err := storage.ReadRegularFileBounded(target.path, maxLegacyDocumentBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	trimmed := bytes.TrimSpace(storage.StripUTF8BOM(data))
	if len(trimmed) == 0 {
		return false, nil
	}
	val := jsontext.Value(trimmed)
	if !val.IsValid() {
		// 损坏 JSON 绝不盲目套壳，原样交给常态层 Fail-Closed 报错。
		return false, nil
	}

	switch trimmed[0] {
	case '{':
		if target.expectArray {
			return false, nil
		}
		var fields map[string]jsontext.Value
		if err := json.Unmarshal(trimmed, &fields); err != nil {
			return false, nil
		}
		if _, hasVersion := fields["schemaVersion"]; hasVersion {
			// 已带 schemaVersion（当前或未来版本）严格原样保留。
			return false, nil
		}
	case '[':
		if !target.expectArray {
			return false, nil
		}
	default:
		return false, nil
	}

	encoded, err := storage.MarshalDocument(currentEnvelopeVersion, val)
	if err != nil {
		return false, err
	}
	if err := storage.WriteManagedFile(rootDir, target.path, append(encoded, '\n')); err != nil {
		return false, err
	}
	return true, nil
}
