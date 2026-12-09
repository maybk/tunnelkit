package credentials

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tunnelkit/internal/storage"
)

const (
	masterKeySize         = 32
	maxMasterKeyFileBytes = 4 << 10 // 4 KiB
	staleEmptyKeyAge      = 5 * time.Second
)

var (
	// ErrMasterKeyMissing 表示凭据目录中缺少主密钥 secret.key。
	ErrMasterKeyMissing = errors.New("缺少主密钥 secret.key")
	// ErrMasterKeyInvalid 表示主密钥 secret.key 格式无效、为空、非常规文件或已损坏。
	ErrMasterKeyInvalid = errors.New("主密钥 secret.key 无效或已损坏")
	// ErrDecryptFailed 表示主密钥与密文不匹配、密文格式无效或认证失败。
	ErrDecryptFailed = errors.New("解密凭据失败")
)

var errKeyFileIncomplete = errors.New("密钥文件正在写入中")

// Sealed 表示 AES-256-GCM 密封后的凭据密文结构。
type Sealed struct {
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

// Sealer 使用保存在 secrets/secret.key 的跨平台 256 位随机主密钥提供并发安全的 AES-256-GCM 加解密。
type Sealer struct {
	mu        sync.Mutex
	rootDir   string
	keyPath   string
	cachedGCM cipher.AEAD
	keyInfo   os.FileInfo
}

// New 创建指向指定数据根目录的 Sealer。
func New(root string) *Sealer {
	return &Sealer{
		rootDir: root,
		keyPath: storage.SecretKeyPath(root),
	}
}

// KeyPath 返回主密钥文件路径。
func (v *Sealer) KeyPath() string {
	return v.keyPath
}

func (v *Sealer) cipher(createIfMissing bool) (cipher.AEAD, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.cachedGCM != nil && v.keyInfo != nil {
		if info, err := os.Lstat(v.keyPath); err == nil &&
			info.Mode().IsRegular() &&
			os.SameFile(info, v.keyInfo) &&
			info.ModTime().Equal(v.keyInfo.ModTime()) &&
			info.Size() == v.keyInfo.Size() {
			return v.cachedGCM, nil
		}
		v.cachedGCM = nil
		v.keyInfo = nil
	}

	key, info, err := v.loadKeyLocked(createIfMissing)
	if err != nil {
		return nil, err
	}
	// 使用完毕后立即归零原始主密钥切片，避免明文主密钥长期驻留内存。
	defer clear(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	v.cachedGCM = gcm
	v.keyInfo = info
	return gcm, nil
}

// Encrypt 使用主密钥将明文密封为 AES-256-GCM 密文；若主密钥文件尚不存在则原子生成新的跨平台主密钥。
func (v *Sealer) Encrypt(plaintext string) (Sealed, error) {
	return v.encrypt(plaintext, true)
}

// EncryptWithExistingKey 仅使用已有主密钥密封明文；若主密钥文件缺失则返回 ErrMasterKeyMissing，
// 用于阻止凭据库在丢失旧密钥时静默生成新密钥导致双密钥混写。
func (v *Sealer) EncryptWithExistingKey(plaintext string) (Sealed, error) {
	return v.encrypt(plaintext, false)
}

func (v *Sealer) encrypt(plaintext string, createIfMissing bool) (Sealed, error) {
	gcm, err := v.cipher(createIfMissing)
	if err != nil {
		return Sealed{}, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return Sealed{}, err
	}
	plain := []byte(plaintext)
	defer clear(plain)
	return Sealed{
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(gcm.Seal(nil, nonce, plain, nil)),
	}, nil
}

// Decrypt 使用已有主密钥解封由 Encrypt 生成的密文；只读路径绝不新建或删除主密钥文件。
func (v *Sealer) Decrypt(sealed Sealed) (string, error) {
	gcm, err := v.cipher(false)
	if err != nil {
		return "", err
	}
	nonce, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sealed.Nonce))
	if err != nil {
		return "", fmt.Errorf("%w: 解析凭据 nonce 失败: %w", ErrDecryptFailed, err)
	}
	if len(nonce) != gcm.NonceSize() {
		return "", fmt.Errorf("%w: 凭据 nonce 长度无效", ErrDecryptFailed)
	}

	ciphertext, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sealed.Ciphertext))
	if err != nil {
		return "", fmt.Errorf("%w: 解析凭据密文失败: %w", ErrDecryptFailed, err)
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrDecryptFailed, err)
	}
	defer clear(plain)
	return string(plain), nil
}

func (v *Sealer) loadKeyLocked(createIfMissing bool) ([]byte, os.FileInfo, error) {
	key, info, err := v.readKey(createIfMissing)
	if err == nil {
		return key, info, nil
	}
	if errors.Is(err, errKeyFileIncomplete) {
		key, info, err = v.waitForConcurrentKeyWriteLocked(createIfMissing)
		if err == nil {
			return key, info, nil
		}
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	if !createIfMissing {
		return nil, nil, fmt.Errorf("%w: %w", ErrMasterKeyMissing, err)
	}
	return v.createKeyLocked()
}

func (v *Sealer) createKeyLocked() ([]byte, os.FileInfo, error) {
	newKey := make([]byte, masterKeySize)
	if _, err := rand.Read(newKey); err != nil {
		return nil, nil, fmt.Errorf("生成主密钥失败: %w", err)
	}
	payload := encodeKeyPayload(newKey)
	defer clear(payload)

	dir := filepath.Dir(v.keyPath)
	if err := storage.EnsureManagedDir(v.rootDir, dir); err != nil {
		clear(newKey)
		return nil, nil, err
	}

	// 先完整落盘并收紧临时文件权限（且父目录已具备受保护私有 ACL），再通过 os.Link 原子排他绑定到 secret.key。
	tmp, err := os.CreateTemp(dir, ".secret.key.tmp-*")
	if err != nil {
		clear(newKey)
		return nil, nil, err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		clear(newKey)
		return nil, nil, err
	}
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		clear(newKey)
		return nil, nil, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		clear(newKey)
		return nil, nil, err
	}
	if err := tmp.Close(); err != nil {
		clear(newKey)
		return nil, nil, err
	}
	if err := storage.RestrictPrivateFile(tmpPath); err != nil {
		clear(newKey)
		return nil, nil, err
	}

	if err := os.Link(tmpPath, v.keyPath); err != nil {
		if errors.Is(err, fs.ErrExist) {
			clear(newKey)
			return v.waitForConcurrentKeyWriteLocked(true)
		}
		// 兼容不支持硬链接的文件系统，回退至排他创建。
		return v.createExclFallbackLocked(newKey, payload)
	}
	_ = storage.SyncDir(dir)

	info, _ := os.Lstat(v.keyPath)
	return newKey, info, nil
}

func (v *Sealer) createExclFallbackLocked(newKey, payload []byte) ([]byte, os.FileInfo, error) {
	f, err := os.OpenFile(v.keyPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		clear(newKey)
		return v.waitForConcurrentKeyWriteLocked(true)
	}
	if err != nil {
		clear(newKey)
		return nil, nil, err
	}
	if _, err := f.Write(payload); err != nil {
		_ = f.Close()
		_ = os.Remove(v.keyPath)
		clear(newKey)
		return nil, nil, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(v.keyPath)
		clear(newKey)
		return nil, nil, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(v.keyPath)
		clear(newKey)
		return nil, nil, err
	}
	if err := storage.RestrictPrivateFile(v.keyPath); err != nil {
		_ = os.Remove(v.keyPath)
		clear(newKey)
		return nil, nil, err
	}
	_ = storage.SyncDir(filepath.Dir(v.keyPath))
	info, _ := os.Lstat(v.keyPath)
	return newKey, info, nil
}

func (v *Sealer) waitForConcurrentKeyWriteLocked(allowStaleCleanup bool) ([]byte, os.FileInfo, error) {
	for range 20 {
		key, info, readErr := v.readKey(allowStaleCleanup)
		if readErr == nil {
			return key, info, nil
		}
		// 仅在检测到并发写入中的未完成空文件时等待重试，确定性错误立即返回。
		if !errors.Is(readErr, errKeyFileIncomplete) {
			return nil, nil, readErr
		}
		time.Sleep(10 * time.Millisecond)
	}
	key, info, readErr := v.readKey(allowStaleCleanup)
	if readErr == nil {
		return key, info, nil
	}
	if errors.Is(readErr, errKeyFileIncomplete) {
		return nil, nil, fmt.Errorf("%w: 主密钥文件为空", ErrMasterKeyInvalid)
	}
	return nil, nil, readErr
}

func (v *Sealer) readKey(allowStaleCleanup bool) ([]byte, os.FileInfo, error) {
	data, info, err := storage.ReadRegularFileBounded(v.keyPath, maxMasterKeyFileBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
			return nil, nil, err
		}
		if errors.Is(err, os.ErrInvalid) || errors.Is(err, storage.ErrFileTooLarge) {
			return nil, nil, fmt.Errorf("%w: %w", ErrMasterKeyInvalid, err)
		}
		return nil, nil, err
	}
	defer clear(data)

	trimmed := bytes.TrimSpace(storage.StripUTF8BOM(data))
	if len(trimmed) == 0 {
		if time.Since(info.ModTime()) > staleEmptyKeyAge {
			if allowStaleCleanup {
				if cur, statErr := os.Lstat(v.keyPath); statErr == nil &&
					cur.Mode().IsRegular() &&
					os.SameFile(cur, info) &&
					cur.ModTime().Equal(info.ModTime()) &&
					cur.Size() == info.Size() {
					_ = os.Remove(v.keyPath)
					return nil, nil, fs.ErrNotExist
				}
				return nil, nil, errKeyFileIncomplete
			}
			return nil, nil, fmt.Errorf("%w: 主密钥文件为空", ErrMasterKeyInvalid)
		}
		return nil, nil, errKeyFileIncomplete
	}

	raw := make([]byte, base64.StdEncoding.DecodedLen(len(trimmed)))
	n, err := base64.StdEncoding.Decode(raw, trimmed)
	if err != nil {
		clear(raw)
		return nil, nil, fmt.Errorf("%w: Base64 解码失败: %w", ErrMasterKeyInvalid, err)
	}
	raw = raw[:n]
	if len(raw) != masterKeySize {
		clear(raw)
		return nil, nil, fmt.Errorf("%w: 期望 %d 字节主密钥，实际 %d 字节", ErrMasterKeyInvalid, masterKeySize, len(raw))
	}
	return raw, info, nil
}

func encodeKeyPayload(key []byte) []byte {
	payload := make([]byte, base64.StdEncoding.EncodedLen(len(key))+1)
	base64.StdEncoding.Encode(payload, key)
	payload[len(payload)-1] = '\n'
	return payload
}
