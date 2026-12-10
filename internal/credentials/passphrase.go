package credentials

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	// PassphraseEnvelopeSchemaVersion 是口令加密封包的当前格式版本。
	PassphraseEnvelopeSchemaVersion = 1
	// PassphraseMinLength 是导出加密凭据时要求的最小口令字符数。
	PassphraseMinLength = 8
	// PassphraseMaxLength 是口令允许的最大字符数上限。
	PassphraseMaxLength = 256
	// PassphraseKDFArgon2id 标识 OWASP / RFC 9106 推荐的 Argon2id 密钥派生算法。
	PassphraseKDFArgon2id = "argon2id"
	// PassphraseCipherAES256GCM 标识 AES-256-GCM 认证加密算法。
	PassphraseCipherAES256GCM = "aes-256-gcm" // #nosec G101 -- cipher algorithm identifier, not a credential.

	passphraseSaltBytes   = 16
	passphraseMinSaltLen  = 16
	passphraseMaxSaltLen  = 64
	passphraseNonceBytes  = 12
	passphraseMinGCMTag   = 16
	argon2MinTime         = 1
	argon2MaxTime         = 16
	argon2MinMemoryKiB    = 8 * 1024   // 8 MiB
	argon2MaxMemoryKiB    = 256 * 1024 // 256 MiB，防止恶意归档构造超大内存参数引发 OOM
	argon2MinThreads      = 1
	argon2MaxThreads      = 16
	argon2DerivedKeyBytes = 32
)

var (
	// ErrPassphraseRequired 表示调用方未提供口令。
	ErrPassphraseRequired = errors.New("请输入备份口令")
	// ErrPassphraseTooShort 表示设置的口令长度不足 PassphraseMinLength 个字符。
	ErrPassphraseTooShort = errors.New("备份口令至少需要 8 个字符")
	// ErrPassphraseTooLong 表示口令长度超出 PassphraseMaxLength 个字符。
	ErrPassphraseTooLong = errors.New("备份口令不能超过 256 个字符")
	// ErrPassphraseInvalid 表示提供的口令无法通过 AEAD 认证解密。
	ErrPassphraseInvalid = errors.New("备份口令不正确，请重新输入")
	// ErrEnvelopeInvalid 表示口令加密封包格式、算法或 KDF 参数不合法。
	ErrEnvelopeInvalid = errors.New("加密凭据格式无效或已损坏")
)

// Argon2idParams 描述 Argon2id 密钥派生的迭代次数、内存与并发度参数。
type Argon2idParams struct {
	Time      uint32 `json:"time"`
	MemoryKiB uint32 `json:"memoryKiB"`
	Threads   uint8  `json:"threads"`
}

// PassphraseEnvelope 是自描述的跨平台口令加密封包（Argon2id + AES-256-GCM）。
type PassphraseEnvelope struct {
	SchemaVersion int            `json:"schemaVersion"`
	KDF           string         `json:"kdf"`
	KDFParams     Argon2idParams `json:"kdfParams"`
	Salt          string         `json:"salt"`
	Cipher        string         `json:"cipher"`
	Nonce         string         `json:"nonce"`
	Ciphertext    string         `json:"ciphertext"`
}

// defaultArgon2idParams 采用 RFC 9106 / OWASP 推荐的桌面离线强保护参数（64 MiB, 3 passes, 4 lanes），
// 仅限本包单元测试在局部覆盖以加快执行。
var defaultArgon2idParams = Argon2idParams{
	Time:      3,
	MemoryKiB: 64 * 1024,
	Threads:   4,
}

// ValidatePassphrase 校验新建口令的长度边界（保留原始空白字符，不做静默裁剪）。
func ValidatePassphrase(passphrase string) error {
	if passphrase == "" {
		return ErrPassphraseRequired
	}
	n := utf8.RuneCountInString(passphrase)
	if n < PassphraseMinLength {
		return ErrPassphraseTooShort
	}
	if n > PassphraseMaxLength {
		return ErrPassphraseTooLong
	}
	return nil
}

// ValidatePassphraseEnvelope 在不执行 KDF 运算的前提下校验加密封包的结构、算法白名单与防 DoS 参数边界。
func ValidatePassphraseEnvelope(env PassphraseEnvelope) error {
	_, _, _, err := parsePassphraseEnvelope(env)
	return err
}

func parsePassphraseEnvelope(env PassphraseEnvelope) (salt, nonce, ciphertext []byte, err error) {
	if env.SchemaVersion != PassphraseEnvelopeSchemaVersion {
		return nil, nil, nil, fmt.Errorf("%w: 不支持的加密封包版本 %d", ErrEnvelopeInvalid, env.SchemaVersion)
	}
	if env.KDF != PassphraseKDFArgon2id {
		return nil, nil, nil, fmt.Errorf("%w: 不支持的密钥派生算法 %q", ErrEnvelopeInvalid, env.KDF)
	}
	if env.Cipher != PassphraseCipherAES256GCM {
		return nil, nil, nil, fmt.Errorf("%w: 不支持的加密算法 %q", ErrEnvelopeInvalid, env.Cipher)
	}
	p := env.KDFParams
	if p.Time < argon2MinTime || p.Time > argon2MaxTime {
		return nil, nil, nil, fmt.Errorf("%w: Argon2id time 超出安全范围 (%d)", ErrEnvelopeInvalid, p.Time)
	}
	if p.MemoryKiB < argon2MinMemoryKiB || p.MemoryKiB > argon2MaxMemoryKiB {
		return nil, nil, nil, fmt.Errorf("%w: Argon2id memoryKiB 超出安全范围 (%d)", ErrEnvelopeInvalid, p.MemoryKiB)
	}
	if p.Threads < argon2MinThreads || p.Threads > argon2MaxThreads {
		return nil, nil, nil, fmt.Errorf("%w: Argon2id threads 超出安全范围 (%d)", ErrEnvelopeInvalid, p.Threads)
	}

	salt, err = base64.StdEncoding.DecodeString(strings.TrimSpace(env.Salt))
	if err != nil || len(salt) < passphraseMinSaltLen || len(salt) > passphraseMaxSaltLen {
		return nil, nil, nil, fmt.Errorf("%w: 无效的盐值", ErrEnvelopeInvalid)
	}
	nonce, err = base64.StdEncoding.DecodeString(strings.TrimSpace(env.Nonce))
	if err != nil || len(nonce) != passphraseNonceBytes {
		return nil, nil, nil, fmt.Errorf("%w: 无效的 nonce", ErrEnvelopeInvalid)
	}
	ciphertext, err = base64.StdEncoding.DecodeString(strings.TrimSpace(env.Ciphertext))
	if err != nil || len(ciphertext) < passphraseMinGCMTag {
		return nil, nil, nil, fmt.Errorf("%w: 无效的密文载荷", ErrEnvelopeInvalid)
	}
	return salt, nonce, ciphertext, nil
}

// SealWithPassphrase 使用用户口令经 Argon2id 派生 256 位密钥并以 AES-256-GCM（绑定可选 AAD）加密明文字节。
func SealWithPassphrase(plaintext []byte, passphrase, aad string) (PassphraseEnvelope, error) {
	if err := ValidatePassphrase(passphrase); err != nil {
		return PassphraseEnvelope{}, err
	}

	salt := make([]byte, passphraseSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return PassphraseEnvelope{}, fmt.Errorf("生成加密盐值失败: %w", err)
	}
	nonce := make([]byte, passphraseNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return PassphraseEnvelope{}, fmt.Errorf("生成加密随机数失败: %w", err)
	}

	params := defaultArgon2idParams
	passBytes := []byte(passphrase)
	defer clear(passBytes)

	key := argon2.IDKey(passBytes, salt, params.Time, params.MemoryKiB, params.Threads, argon2DerivedKeyBytes)
	defer clear(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return PassphraseEnvelope{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return PassphraseEnvelope{}, err
	}

	var additional []byte
	if aad != "" {
		additional = []byte(aad)
	}
	sealed := gcm.Seal(nil, nonce, plaintext, additional)
	return PassphraseEnvelope{
		SchemaVersion: PassphraseEnvelopeSchemaVersion,
		KDF:           PassphraseKDFArgon2id,
		KDFParams:     params,
		Salt:          base64.StdEncoding.EncodeToString(salt),
		Cipher:        PassphraseCipherAES256GCM,
		Nonce:         base64.StdEncoding.EncodeToString(nonce),
		Ciphertext:    base64.StdEncoding.EncodeToString(sealed),
	}, nil
}

// OpenWithPassphrase 校验封包边界并用给定口令与 AAD 认证解密载荷；口令错误或密文被篡改时返回 ErrPassphraseInvalid。
func OpenWithPassphrase(env PassphraseEnvelope, passphrase, aad string) ([]byte, error) {
	salt, nonce, ciphertext, err := parsePassphraseEnvelope(env)
	if err != nil {
		return nil, err
	}
	if passphrase == "" {
		return nil, ErrPassphraseRequired
	}
	if utf8.RuneCountInString(passphrase) > PassphraseMaxLength {
		return nil, ErrPassphraseTooLong
	}

	passBytes := []byte(passphrase)
	defer clear(passBytes)

	p := env.KDFParams
	key := argon2.IDKey(passBytes, salt, p.Time, p.MemoryKiB, p.Threads, argon2DerivedKeyBytes)
	defer clear(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	var additional []byte
	if aad != "" {
		additional = []byte(aad)
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, additional)
	if err != nil {
		return nil, ErrPassphraseInvalid
	}
	return plain, nil
}
