package profile

import (
	"encoding/json/v2"
	"fmt"
	"strings"

	"tunnelkit/internal/credentials"
)

const (
	backupSecretsFileName      = "secrets.enc.json" // #nosec G101 -- backup archive filename, not a credential.
	backupSecretsSchemaVersion = 1
	backupSecretsAAD           = "tunnelkit-backup-secrets:v1"
)

type backupSecretsDocument struct {
	SchemaVersion int                            `json:"schemaVersion"`
	Count         int                            `json:"count"`
	Envelope      credentials.PassphraseEnvelope `json:"envelope"`
}

type backupSecretsPayload struct {
	Passwords map[string]string `json:"passwords"`
}

// sealBackupSecrets 使用用户提供的独立口令将密码映射加密封装为 secrets.enc.json 内容。
func sealBackupSecrets(passwords map[string]string, passphrase string) ([]byte, error) {
	payloadBytes, err := json.Marshal(backupSecretsPayload{Passwords: passwords})
	if err != nil {
		return nil, fmt.Errorf("序列化加密凭据载荷失败: %w", err)
	}
	defer clear(payloadBytes)

	env, err := credentials.SealWithPassphrase(payloadBytes, passphrase, backupSecretsAAD)
	if err != nil {
		return nil, err
	}
	doc := backupSecretsDocument{
		SchemaVersion: backupSecretsSchemaVersion,
		Count:         len(passwords),
		Envelope:      env,
	}
	return marshalIndentedJSON(doc)
}

// openBackupSecrets 使用用户口令解密 secrets.enc.json，仅保留属于 allowedProfileIDs 且非空的密码条目。
func openBackupSecrets(
	doc backupSecretsDocument,
	passphrase string,
	allowedProfileIDs map[string]struct{},
) (map[string]string, error) {
	plain, err := credentials.OpenWithPassphrase(doc.Envelope, passphrase, backupSecretsAAD)
	if err != nil {
		return nil, err
	}
	defer clear(plain)

	var payload backupSecretsPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return nil, fmt.Errorf("解析解密后的凭据内容失败: %w", err)
	}
	filtered := make(map[string]string, len(payload.Passwords))
	for id, pwd := range payload.Passwords {
		if pwd == "" {
			continue
		}
		if _, ok := allowedProfileIDs[id]; !ok {
			continue
		}
		filtered[id] = pwd
	}
	return filtered, nil
}

// retainedSecretProfileIDs 在「替换且不恢复密码」模式下筛选允许继续沿用本地旧密文的配置 ID。
// 仅当 ID 相同且 5 个身份与目标字段（Host 忽略大小写、Port、Username、Realm、Auth）完全一致时才保留，
// 防止外部归档通过复用旧配置 ID 篡改网关或账户信息从而窃取既有密码。
func retainedSecretProfileIDs(existing, incoming []Profile) map[string]struct{} {
	if len(existing) == 0 || len(incoming) == 0 {
		return nil
	}
	existingByID := make(map[string]Profile, len(existing))
	for _, p := range existing {
		existingByID[p.ID] = p
	}
	retained := make(map[string]struct{})
	for _, p := range incoming {
		prev, ok := existingByID[p.ID]
		if !ok {
			continue
		}
		if sameCredentialTarget(prev, p) {
			retained[p.ID] = struct{}{}
		}
	}
	return retained
}

func sameCredentialTarget(a, b Profile) bool {
	return strings.EqualFold(strings.TrimSpace(a.Host), strings.TrimSpace(b.Host)) &&
		a.Port == b.Port &&
		a.Username == b.Username &&
		a.Realm == b.Realm &&
		a.Auth == b.Auth
}
