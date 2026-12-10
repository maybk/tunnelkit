package credentials

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func withFastArgon2Params(t *testing.T) {
	t.Helper()
	prev := defaultArgon2idParams
	defaultArgon2idParams = Argon2idParams{
		Time:      1,
		MemoryKiB: argon2MinMemoryKiB,
		Threads:   1,
	}
	t.Cleanup(func() {
		defaultArgon2idParams = prev
	})
}

func TestPassphraseSealOpenAndValidation(t *testing.T) {
	// 验证默认参数符合桌面强保护边界。
	if defaultArgon2idParams.Time < 3 || defaultArgon2idParams.MemoryKiB < 64*1024 || defaultArgon2idParams.Threads < 1 {
		t.Fatalf("unexpected default Argon2id params: %+v", defaultArgon2idParams)
	}

	withFastArgon2Params(t)

	for _, tc := range []struct {
		name string
		pass string
		want error
	}{
		{name: "empty", pass: "", want: ErrPassphraseRequired},
		{name: "too_short_ascii", pass: "1234567", want: ErrPassphraseTooShort},
		{name: "too_short_unicode", pass: "密码一二三四五", want: ErrPassphraseTooShort},
		{name: "valid_unicode_min", pass: "密码一二三四五六", want: nil},
		{name: "valid_with_spaces", pass: "  pass phrase  ", want: nil},
		{name: "too_long", pass: strings.Repeat("a", PassphraseMaxLength+1), want: ErrPassphraseTooLong},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidatePassphrase(tc.pass)
			if !errors.Is(err, tc.want) {
				t.Fatalf("ValidatePassphrase(%q) = %v, want %v", tc.pass, err, tc.want)
			}
		})
	}

	const aad = "tunnelkit-backup-secrets:v1"
	const passphrase = " correct horse battery "
	plaintext := []byte(`{"schemaVersion":1,"passwords":{"p1":"s3cr3t!"}}`)

	env, err := SealWithPassphrase(plaintext, passphrase, aad)
	if err != nil {
		t.Fatalf("SealWithPassphrase failed: %v", err)
	}
	if err := ValidatePassphraseEnvelope(env); err != nil {
		t.Fatalf("ValidatePassphraseEnvelope failed: %v", err)
	}

	// 相同明文与口令每次加密须产生独立盐值与随机 nonce。
	env2, err := SealWithPassphrase(plaintext, passphrase, aad)
	if err != nil {
		t.Fatalf("second SealWithPassphrase failed: %v", err)
	}
	if env.Salt == env2.Salt || env.Nonce == env2.Nonce || env.Ciphertext == env2.Ciphertext {
		t.Fatal("expected distinct salt, nonce, and ciphertext across repeated seals")
	}

	got, err := OpenWithPassphrase(env, passphrase, aad)
	if err != nil {
		t.Fatalf("OpenWithPassphrase failed: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("decrypted plaintext = %q, want %q", string(got), string(plaintext))
	}

	// 口令空白不裁剪：去掉空格后必须解密失败。
	if _, err := OpenWithPassphrase(env, strings.TrimSpace(passphrase), aad); !errors.Is(err, ErrPassphraseInvalid) {
		t.Fatalf("trimmed passphrase err = %v, want ErrPassphraseInvalid", err)
	}
	// 错误 AAD 必须拒绝。
	if _, err := OpenWithPassphrase(env, passphrase, "other-aad"); !errors.Is(err, ErrPassphraseInvalid) {
		t.Fatalf("wrong AAD err = %v, want ErrPassphraseInvalid", err)
	}
	// 空口令与超长口令不触发 KDF 直接报错。
	if _, err := OpenWithPassphrase(env, "", aad); !errors.Is(err, ErrPassphraseRequired) {
		t.Fatalf("empty passphrase err = %v, want ErrPassphraseRequired", err)
	}
	if _, err := OpenWithPassphrase(env, strings.Repeat("x", PassphraseMaxLength+1), aad); !errors.Is(err, ErrPassphraseTooLong) {
		t.Fatalf("oversized passphrase err = %v, want ErrPassphraseTooLong", err)
	}
}

func TestValidatePassphraseEnvelopeRejectsDoSAndTamperedHeaders(t *testing.T) {
	withFastArgon2Params(t)
	validEnv, err := SealWithPassphrase([]byte("payload"), "strong-passphrase", "aad")
	if err != nil {
		t.Fatal(err)
	}

	mutate := func(fn func(*PassphraseEnvelope)) PassphraseEnvelope {
		copyEnv := validEnv
		fn(&copyEnv)
		return copyEnv
	}

	badCases := []struct {
		name string
		env  PassphraseEnvelope
	}{
		{name: "bad_version", env: mutate(func(e *PassphraseEnvelope) { e.SchemaVersion = 2 })},
		{name: "bad_kdf", env: mutate(func(e *PassphraseEnvelope) { e.KDF = "scrypt" })},
		{name: "bad_cipher", env: mutate(func(e *PassphraseEnvelope) { e.Cipher = "chacha20" })},
		{name: "time_zero", env: mutate(func(e *PassphraseEnvelope) { e.KDFParams.Time = 0 })},
		{name: "time_dos", env: mutate(func(e *PassphraseEnvelope) { e.KDFParams.Time = argon2MaxTime + 1 })},
		{name: "memory_low", env: mutate(func(e *PassphraseEnvelope) { e.KDFParams.MemoryKiB = argon2MinMemoryKiB - 1 })},
		{name: "memory_oom_dos", env: mutate(func(e *PassphraseEnvelope) { e.KDFParams.MemoryKiB = argon2MaxMemoryKiB + 1 })},
		{name: "threads_dos", env: mutate(func(e *PassphraseEnvelope) { e.KDFParams.Threads = argon2MaxThreads + 1 })},
		{name: "short_salt", env: mutate(func(e *PassphraseEnvelope) { e.Salt = "AAAA" })},
		{name: "bad_nonce", env: mutate(func(e *PassphraseEnvelope) { e.Nonce = "AAAA" })},
		{name: "short_ciphertext", env: mutate(func(e *PassphraseEnvelope) { e.Ciphertext = "AAAA" })},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidatePassphraseEnvelope(tc.env); !errors.Is(err, ErrEnvelopeInvalid) {
				t.Fatalf("ValidatePassphraseEnvelope(%s) = %v, want ErrEnvelopeInvalid", tc.name, err)
			}
			if _, err := OpenWithPassphrase(tc.env, "strong-passphrase", "aad"); !errors.Is(err, ErrEnvelopeInvalid) {
				t.Fatalf("OpenWithPassphrase(%s) = %v, want ErrEnvelopeInvalid", tc.name, err)
			}
		})
	}
}
