package migration

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"tunnelkit/internal/storage"
)

const (
	portableMasterKeySize = 32
	maxMasterKeyFileBytes = 4 << 10 // 4 KiB
)

var errNotLegacyDPAPI = errors.New("not a legacy DPAPI master key")

func migrateLegacyDPAPIKey(rootDir string) (bool, error) {
	return migrateLegacyDPAPIKeyWith(rootDir, unsealDPAPIKey)
}

func migrateLegacyDPAPIKeyWith(rootDir string, unseal func([]byte) ([]byte, error)) (bool, error) {
	keyPath := storage.SecretKeyPath(rootDir)
	data, origInfo, err := storage.ReadRegularFileBounded(keyPath, maxMasterKeyFileBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer clear(data)

	trimmed := bytes.TrimSpace(storage.StripUTF8BOM(data))
	if len(trimmed) == 0 {
		return false, nil
	}

	raw := make([]byte, base64.StdEncoding.DecodedLen(len(trimmed)))
	n, err := base64.StdEncoding.Decode(raw, trimmed)
	if err != nil {
		clear(raw)
		return false, nil
	}
	raw = raw[:n]
	defer clear(raw)

	if len(raw) <= portableMasterKeySize {
		return false, nil
	}

	key, err := unseal(raw)
	if errors.Is(err, errNotLegacyDPAPI) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer clear(key)
	if len(key) != portableMasterKeySize {
		return false, fmt.Errorf("解封旧版主密钥长度异常: 期望 %d 字节，实际 %d 字节", portableMasterKeySize, len(key))
	}

	// 原子写回前复核文件未被外部并发替换，避免覆盖新写入的主密钥。
	if origInfo != nil {
		cur, statErr := storage.StatRegularNoFollow(keyPath)
		if statErr != nil {
			return false, statErr
		}
		if !os.SameFile(cur, origInfo) ||
			!cur.ModTime().Equal(origInfo.ModTime()) ||
			cur.Size() != origInfo.Size() {
			return false, nil
		}
	}

	payload := make([]byte, base64.StdEncoding.EncodedLen(len(key))+1)
	base64.StdEncoding.Encode(payload, key)
	payload[len(payload)-1] = '\n'
	defer clear(payload)

	if err := storage.WriteManagedFile(rootDir, keyPath, payload); err != nil {
		return false, err
	}
	return true, nil
}
