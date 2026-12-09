package credentials

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"tunnelkit/internal/storage"
)

func TestSealerRoundTripAndPortableKeyPersistence(t *testing.T) {
	root := t.TempDir()
	s1 := New(root)
	sealed, err := s1.Encrypt("top-secret-value")
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	if sealed.Nonce == "" || sealed.Ciphertext == "" {
		t.Fatalf("expected non-empty sealed payload: %+v", sealed)
	}

	// 验证落盘主密钥为三端通用的标准 Base64 32 字节原始密钥。
	rawKeyFile, err := os.ReadFile(storage.SecretKeyPath(root))
	if err != nil {
		t.Fatalf("ReadFile secret.key: %v", err)
	}
	decodedKey, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(rawKeyFile)))
	if err != nil {
		t.Fatalf("DecodeString secret.key: %v", err)
	}
	if len(decodedKey) != masterKeySize {
		t.Fatalf("decoded secret.key len = %d, want %d", len(decodedKey), masterKeySize)
	}
	if storage.HasBroadPermissions(storage.SecretKeyPath(root)) {
		t.Fatal("expected newly created secret.key not to have broad permissions")
	}

	// 新建实例从磁盘加载同一密钥解封。
	s2 := New(root)
	plain, err := s2.Decrypt(sealed)
	if err != nil {
		t.Fatalf("Decrypt failed: %v", err)
	}
	if plain != "top-secret-value" {
		t.Fatalf("Decrypt = %q, want %q", plain, "top-secret-value")
	}

	// 模拟跨端编辑带入 UTF-8 BOM 与 CRLF，验证依然正常解密。
	bomCRLF := append([]byte{0xEF, 0xBB, 0xBF}, []byte(strings.TrimSpace(string(rawKeyFile))+"\r\n")...)
	if err := storage.WritePrivateFile(storage.SecretKeyPath(root), bomCRLF); err != nil {
		t.Fatalf("WritePrivateFile BOM/CRLF: %v", err)
	}
	plainBOM, err := New(root).Decrypt(sealed)
	if err != nil || plainBOM != "top-secret-value" {
		t.Fatalf("Decrypt with BOM/CRLF = (%q, %v)", plainBOM, err)
	}
}

func TestSealerRejectsInvalidNonceAndCiphertext(t *testing.T) {
	s := New(t.TempDir())
	sealed, err := s.Encrypt("hello")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Decrypt(Sealed{Nonce: "bad-base64!", Ciphertext: "AA=="}); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed for invalid base64 nonce, got %v", err)
	}
	if _, err := s.Decrypt(Sealed{Nonce: "AA==", Ciphertext: "AA=="}); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed for invalid nonce length, got %v", err)
	}
	sealed.Ciphertext = "AAAA"
	if _, err := s.Decrypt(sealed); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed for tampered ciphertext, got %v", err)
	}
}

func TestSealerDecryptAndExistingKeyNeverCreateOrDeleteKey(t *testing.T) {
	t.Run("missing key", func(t *testing.T) {
		root := t.TempDir()
		s := New(root)

		if _, err := s.Decrypt(Sealed{Nonce: "AAAAAAAAAAAAAAAA", Ciphertext: "AAAA"}); !errors.Is(err, ErrMasterKeyMissing) {
			t.Fatalf("Decrypt missing key err = %v, want ErrMasterKeyMissing", err)
		}
		if _, err := s.EncryptWithExistingKey("secret"); !errors.Is(err, ErrMasterKeyMissing) {
			t.Fatalf("EncryptWithExistingKey missing key err = %v, want ErrMasterKeyMissing", err)
		}
		if _, err := os.Stat(storage.SecretKeyPath(root)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("expected secret.key not to be created, stat err=%v", err)
		}
	})

	t.Run("stale empty key untouched on read and cleaned on write", func(t *testing.T) {
		root := t.TempDir()
		keyPath := storage.SecretKeyPath(root)
		if err := storage.WritePrivateFile(keyPath, nil); err != nil {
			t.Fatalf("WritePrivateFile empty: %v", err)
		}
		oldTime := time.Now().Add(-10 * time.Second)
		if err := os.Chtimes(keyPath, oldTime, oldTime); err != nil {
			t.Fatalf("Chtimes: %v", err)
		}

		s := New(root)
		if _, err := s.Decrypt(Sealed{Nonce: "AAAAAAAAAAAAAAAA", Ciphertext: "AAAA"}); !errors.Is(err, ErrMasterKeyInvalid) {
			t.Fatalf("Decrypt stale empty key err = %v, want ErrMasterKeyInvalid", err)
		}
		if _, err := os.Stat(keyPath); err != nil {
			t.Fatalf("Decrypt must not delete stale empty key file: %v", err)
		}

		sealed, err := s.Encrypt("recovered-after-stale-empty")
		if err != nil {
			t.Fatalf("Encrypt after stale empty key failed: %v", err)
		}
		got, err := New(root).Decrypt(sealed)
		if err != nil || got != "recovered-after-stale-empty" {
			t.Fatalf("Decrypt after recovery = (%q, %v)", got, err)
		}
	})
}

func TestSealerRejectsNon32ByteMasterKey(t *testing.T) {
	for _, rawLen := range []int{16, 48, 96} {
		root := t.TempDir()
		badKey := bytes.Repeat([]byte{0xAB}, rawLen)
		if err := storage.WritePrivateFile(storage.SecretKeyPath(root), []byte(base64.StdEncoding.EncodeToString(badKey)+"\n")); err != nil {
			t.Fatalf("write invalid length key (%d): %v", rawLen, err)
		}
		if _, err := New(root).Decrypt(Sealed{Nonce: "AAAAAAAAAAAAAAAA", Ciphertext: "AAAA"}); !errors.Is(err, ErrMasterKeyInvalid) {
			t.Fatalf("Decrypt(%d-byte key) err = %v, want ErrMasterKeyInvalid", rawLen, err)
		}
	}
}

func TestSealerConcurrentFirstKeyCreation(t *testing.T) {
	root := t.TempDir()
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	sealedList := make([]Sealed, workers)

	for i := range workers {
		wg.Go(func() {
			s := New(root)
			out, err := s.Encrypt("concurrent-secret")
			if err != nil {
				errs <- err
				return
			}
			sealedList[i] = out
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Encrypt failed: %v", err)
	}

	verifier := New(root)
	for i, item := range sealedList {
		got, err := verifier.Decrypt(item)
		if err != nil || got != "concurrent-secret" {
			t.Fatalf("worker %d Decrypt = %q, err = %v", i, got, err)
		}
	}
}

func TestSealerInvalidatesCacheOnKeyRotation(t *testing.T) {
	root := t.TempDir()
	s := New(root)
	first, err := s.Encrypt("before-rotation")
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	if err := os.Remove(storage.SecretKeyPath(root)); err != nil {
		t.Fatalf("Remove secret.key: %v", err)
	}
	second, err := s.Encrypt("after-rotation")
	if err != nil {
		t.Fatalf("Encrypt after key removal failed: %v", err)
	}
	if _, err := s.Decrypt(first); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed from old rotated key, got %v", err)
	}
	got, err := s.Decrypt(second)
	if err != nil || got != "after-rotation" {
		t.Fatalf("Decrypt after rotation = %q, err = %v", got, err)
	}
}

func TestSealerRejectsSymlinkAndOversizedKeyFile(t *testing.T) {
	t.Run("oversized key file", func(t *testing.T) {
		root := t.TempDir()
		if err := storage.WriteFile(storage.SecretKeyPath(root), []byte(strings.Repeat("A", maxMasterKeyFileBytes+64)), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if _, err := New(root).Encrypt("hello"); !errors.Is(err, ErrMasterKeyInvalid) {
			t.Fatalf("expected ErrMasterKeyInvalid for oversized secret.key, got %v", err)
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("symlink key file", func(t *testing.T) {
			root := t.TempDir()
			s := New(root)
			if _, err := s.Encrypt("seed"); err != nil {
				t.Fatalf("seed Encrypt: %v", err)
			}
			moved := filepath.Join(root, "real-secret.key")
			if err := os.Rename(storage.SecretKeyPath(root), moved); err != nil {
				t.Fatalf("Rename: %v", err)
			}
			if err := os.Symlink(moved, storage.SecretKeyPath(root)); err != nil {
				t.Fatalf("Symlink: %v", err)
			}
			if _, err := s.Encrypt("after-symlink"); !errors.Is(err, ErrMasterKeyInvalid) {
				t.Fatalf("expected ErrMasterKeyInvalid for symlink secret.key, got %v", err)
			}
		})
	}
}
