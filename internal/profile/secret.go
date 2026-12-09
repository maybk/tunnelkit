package profile

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"sync"

	"tunnelkit/internal/credentials"
	"tunnelkit/internal/storage"
)

var errSecretNotFound = errors.New("未找到已保存的密码")

type secretAccessError struct {
	msg string
	err error
}

func (e *secretAccessError) Error() string { return e.msg }
func (e *secretAccessError) Unwrap() error { return e.err }

// secretVault 使用 credentials.Sealer 将密码加密保存在 secrets.json。
type secretVault struct {
	rootDir     string
	secretsPath string
	sealer      *credentials.Sealer
	mu          sync.Mutex
}

func newSecretVault(rootDir string) *secretVault {
	return &secretVault{
		rootDir:     rootDir,
		secretsPath: storage.SecretsPath(rootDir),
		sealer:      credentials.New(rootDir),
	}
}

func (v *secretVault) saveWithRollback(profileID, password string) (func() error, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	secrets, err := v.readMap()
	if err != nil {
		return nil, wrapSecretError("保存密码失败", err, false)
	}
	prevSealed, hadPrev := secrets[profileID]
	// 库中若已存在除当前配置外的其他密码条目，必须复用已有主密钥，
	// 严禁在缺少旧 secret.key 时自动新建主密钥造成双密钥混写损坏。
	hasOther := hasOtherSecretKey(secrets, profileID)
	var sealed credentials.Sealed
	if hasOther {
		sealed, err = v.sealer.EncryptWithExistingKey(password)
	} else {
		sealed, err = v.sealer.Encrypt(password)
	}
	if err != nil {
		return nil, wrapSecretError("保存密码失败", err, hasOther)
	}
	secrets[profileID] = sealed
	if err := v.writeMap(secrets); err != nil {
		return nil, wrapSecretError("保存密码失败", err, false)
	}
	rollback := func() error {
		v.mu.Lock()
		defer v.mu.Unlock()

		cur, readErr := v.readMap()
		if readErr != nil {
			return readErr
		}
		if hadPrev {
			cur[profileID] = prevSealed
		} else {
			delete(cur, profileID)
		}
		return v.writeMap(cur)
	}
	return rollback, nil
}

func (v *secretVault) load(profileID string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	secrets, err := v.readMap()
	if err != nil {
		return "", err
	}
	sealed, ok := secrets[profileID]
	if !ok {
		return "", errSecretNotFound
	}
	return v.sealer.Decrypt(sealed)
}

func (v *secretVault) has(profileID string) (bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	secrets, err := v.readMap()
	if err != nil {
		return false, err
	}
	_, ok := secrets[profileID]
	return ok, nil
}

func (v *secretVault) idSet() (map[string]struct{}, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	secrets, err := v.readMap()
	if err != nil {
		return nil, err
	}
	set := make(map[string]struct{}, len(secrets))
	for id := range secrets {
		set[id] = struct{}{}
	}
	return set, nil
}

func (v *secretVault) remove(profileID string) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	secrets, err := v.readMap()
	if err != nil {
		return err
	}
	if _, ok := secrets[profileID]; !ok {
		return nil
	}
	delete(secrets, profileID)
	return v.writeMap(secrets)
}

func (v *secretVault) readMap() (map[string]credentials.Sealed, error) {
	data, _, err := storage.ReadRegularFileBounded(v.secretsPath, maxProfileDocumentSize)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]credentials.Sealed{}, nil
	}
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(storage.StripUTF8BOM(data))
	if len(trimmed) == 0 {
		return map[string]credentials.Sealed{}, nil
	}
	payload, err := storage.DecodeDocument(trimmed, secretSchemaVersion)
	if err != nil {
		return nil, fmt.Errorf("解析密码文件失败: %w", err)
	}
	var m map[string]credentials.Sealed
	if err := json.Unmarshal(payload, &m); err != nil {
		return nil, fmt.Errorf("解析密码文件失败: %w", err)
	}
	if m == nil {
		m = map[string]credentials.Sealed{}
	}
	return m, nil
}

func (v *secretVault) writeMap(m map[string]credentials.Sealed) error {
	data, err := storage.MarshalDocument(secretSchemaVersion, m)
	if err != nil {
		return err
	}
	return storage.WriteManagedFile(v.rootDir, v.secretsPath, append(data, '\n'))
}

func hasOtherSecretKey(existing map[string]credentials.Sealed, target string) bool {
	if len(existing) == 0 {
		return false
	}
	if len(existing) > 1 {
		return true
	}
	_, exists := existing[target]
	return !exists
}

func wrapSecretError(prefix string, err error, guardMixedKey bool) error {
	switch {
	case errors.Is(err, credentials.ErrMasterKeyMissing):
		if guardMixedKey {
			return &secretAccessError{
				msg: prefix + "：检测到已有加密密码但缺少主密钥 secrets/secret.key，已阻止写入以防损坏原有密码；请恢复原 secrets/secret.key，或删除 secrets/secrets.json 后重新保存",
				err: err,
			}
		}
		return &secretAccessError{
			msg: prefix + "：缺少主密钥 secrets/secret.key；跨设备复制时请将 config/profiles.json 与整个 secrets/ 目录一并复制",
			err: err,
		}
	case errors.Is(err, credentials.ErrMasterKeyInvalid):
		return &secretAccessError{
			msg: prefix + "：主密钥 secrets/secret.key 无效或已损坏；请从原设备重新复制整个 secrets/ 目录，或删除损坏的 secrets/secret.key 与 secrets/secrets.json 后重新保存密码",
			err: err,
		}
	case errors.Is(err, credentials.ErrDecryptFailed):
		return &secretAccessError{
			msg: prefix + "：密码解密失败；请确认 secrets/secrets.json 与 secrets/secret.key 来自同一设备且未被修改，或在编辑连接时重新输入密码",
			err: err,
		}
	case errors.Is(err, fs.ErrPermission):
		return &secretAccessError{
			msg: prefix + "：无权访问本地凭据文件；请检查 ~/.tunnelkit/secrets 目录及 secret.key 与 secrets.json 的读写权限",
			err: err,
		}
	default:
		return fmt.Errorf("%s: %w", prefix, err)
	}
}
