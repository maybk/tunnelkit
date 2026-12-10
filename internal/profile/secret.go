package profile

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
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

// loadAll 读取并解密当前密码库中所有条目，供含密备份导出使用；调用方使用后须及时 clear 归零。
func (v *secretVault) loadAll() (map[string]string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	secrets, err := v.readMap()
	if err != nil {
		return nil, err
	}
	if len(secrets) == 0 {
		return map[string]string{}, nil
	}
	plaintexts := make(map[string]string, len(secrets))
	for _, id := range slices.Sorted(maps.Keys(secrets)) {
		plain, decErr := v.sealer.Decrypt(secrets[id])
		if decErr != nil {
			clear(plaintexts)
			return nil, wrapSecretError("读取已保存密码失败", decErr, false)
		}
		plaintexts[id] = plain
	}
	return plaintexts, nil
}

// prepareBackupPayload 在内存中计算备份导入后的加密密码库文档字节（不修改现存 secrets.json）。
// 合并模式仅加密追加新增配置的密码并保留全部旧密文；替换模式在恢复密码时重建密文库，不恢复密码时仅保留 retainedIDs 对应旧密文。
func (v *secretVault) prepareBackupPayload(
	mode BackupImportMode,
	restoreSecrets bool,
	incomingPasswords map[string]string,
	retainedIDs map[string]struct{},
) (data []byte, changed bool, err error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	secrets, err := v.readMap()
	if err != nil {
		return nil, false, wrapSecretError("读取密码文件失败", err, false)
	}

	switch mode {
	case BackupImportModeMerge:
		if !restoreSecrets || len(incomingPasswords) == 0 {
			return nil, false, nil
		}
		hasExisting := len(secrets) > 0
		next := make(map[string]credentials.Sealed, len(secrets)+len(incomingPasswords))
		maps.Copy(next, secrets)
		for _, id := range slices.Sorted(maps.Keys(incomingPasswords)) {
			var sealed credentials.Sealed
			if hasExisting {
				sealed, err = v.sealer.EncryptWithExistingKey(incomingPasswords[id])
			} else {
				sealed, err = v.sealer.Encrypt(incomingPasswords[id])
			}
			if err != nil {
				return nil, false, wrapSecretError("写入导入密码失败", err, hasExisting)
			}
			next[id] = sealed
		}
		encoded, marshalErr := marshalSecretsDocument(next)
		if marshalErr != nil {
			return nil, false, marshalErr
		}
		return encoded, true, nil

	case BackupImportModeReplace:
		if !restoreSecrets {
			if len(secrets) == 0 {
				return nil, false, nil
			}
			pruned := make(map[string]credentials.Sealed, len(secrets))
			for id, sealed := range secrets {
				if _, keep := retainedIDs[id]; keep {
					pruned[id] = sealed
				}
			}
			if len(pruned) == len(secrets) {
				return nil, false, nil
			}
			encoded, marshalErr := marshalSecretsDocument(pruned)
			if marshalErr != nil {
				return nil, false, marshalErr
			}
			return encoded, true, nil
		}

		if len(incomingPasswords) == 0 && len(secrets) == 0 {
			return nil, false, nil
		}
		next := make(map[string]credentials.Sealed, len(incomingPasswords))
		for _, id := range slices.Sorted(maps.Keys(incomingPasswords)) {
			sealed, encErr := v.sealer.Encrypt(incomingPasswords[id])
			if encErr != nil {
				return nil, false, wrapSecretError("写入导入密码失败", encErr, false)
			}
			next[id] = sealed
		}
		encoded, marshalErr := marshalSecretsDocument(next)
		if marshalErr != nil {
			return nil, false, marshalErr
		}
		return encoded, true, nil

	default:
		return nil, false, fmt.Errorf("不支持的导入模式: %q", mode)
	}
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

func marshalSecretsDocument(m map[string]credentials.Sealed) ([]byte, error) {
	data, err := storage.MarshalDocument(secretSchemaVersion, m)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func (v *secretVault) writeMap(m map[string]credentials.Sealed) error {
	data, err := marshalSecretsDocument(m)
	if err != nil {
		return err
	}
	return storage.WriteManagedFile(v.rootDir, v.secretsPath, data)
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
