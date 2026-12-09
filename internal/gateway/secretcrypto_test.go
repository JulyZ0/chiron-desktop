package gateway

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testAppSecret = "test-app-secret-at-least-32-chars-long"

func TestDeriveKeyDeterministic(t *testing.T) {
	first, err := DeriveKey(testAppSecret)
	if err != nil {
		t.Fatalf("派生失败：%v", err)
	}
	if len(first) != 32 {
		t.Fatalf("密钥应为 32 字节，实际 %d", len(first))
	}
	second, _ := DeriveKey(testAppSecret)
	if string(first) != string(second) {
		t.Fatal("同输入应得到同密钥")
	}
	// 不同 secret 必须不同
	other, _ := DeriveKey(testAppSecret + "x")
	if string(first) == string(other) {
		t.Fatal("不同 secret 应得到不同密钥")
	}
}

func TestDeriveKeyRejectsEmpty(t *testing.T) {
	if _, err := DeriveKey(""); err == nil {
		t.Fatal("空 secret 必须报错")
	}
}

func TestEncryptionAvailable(t *testing.T) {
	if EncryptionAvailable("") {
		t.Fatal("空 secret 应返回 false")
	}
	if !EncryptionAvailable("x") {
		t.Fatal("非空 secret 应返回 true")
	}
}

func TestV1RoundTrip(t *testing.T) {
	plaintext := "sk-proj-abcdef1234567890"
	ciphertext, err := EncryptSecret(plaintext, testAppSecret)
	if err != nil {
		t.Fatalf("加密失败：%v", err)
	}
	if !strings.HasPrefix(ciphertext, CipherVersionV1) {
		t.Fatalf("应以 v1: 开头，实际 %q", ciphertext)
	}

	decrypted, err := DecryptSecret(ciphertext, testAppSecret)
	if err != nil {
		t.Fatalf("解密失败：%v", err)
	}
	if decrypted != plaintext {
		t.Fatalf("往返不一致：%q", decrypted)
	}
}

// 每次加密的 nonce 必须不同：GCM 下 nonce 重用会直接泄漏明文异或值。
func TestV1NonceIsRandom(t *testing.T) {
	first, _ := EncryptSecret("same plaintext", testAppSecret)
	second, _ := EncryptSecret("same plaintext", testAppSecret)
	if first == second {
		t.Fatal("同一明文两次加密应产生不同密文（nonce 必须随机）")
	}
}

func TestV1RejectsWrongSecret(t *testing.T) {
	ciphertext, _ := EncryptSecret("secret", testAppSecret)
	if _, err := DecryptSecret(ciphertext, "wrong-secret"); err == nil {
		t.Fatal("错误 secret 必须解密失败")
	}
}

func TestV1RejectsTampered(t *testing.T) {
	ciphertext, _ := EncryptSecret("secret", testAppSecret)
	// 改掉 base64 里的一个字符
	body := ciphertext[len(CipherVersionV1):]
	if len(body) < 4 {
		t.Fatal("密文太短")
	}
	tampered := CipherVersionV1 + flipChar(body, 0)
	if _, err := DecryptSecret(tampered, testAppSecret); err == nil {
		t.Fatal("篡改后必须失败")
	}
}

func flipChar(s string, index int) string {
	b := []byte(s)
	if b[index] == 'A' {
		b[index] = 'B'
	} else {
		b[index] = 'A'
	}
	return string(b)
}

func TestV1RejectsBadEncoding(t *testing.T) {
	cases := []string{
		"v1:not-valid-base64!!!",
		"v1:",
		"v2:looks-like-v2",
		"plaintext-no-prefix",
	}
	for _, ciphertext := range cases {
		if _, err := DecryptSecret(ciphertext, testAppSecret); err == nil {
			t.Errorf("%q 应该解密失败", ciphertext)
		}
	}
}

func TestV1RejectsTooShort(t *testing.T) {
	// nonce 12 字节，data 至少 16 字节（GCM tag）。只放 12 字节应失败。
	short := CipherVersionV1 + base64.StdEncoding.EncodeToString(make([]byte, NonceSize))
	if _, err := DecryptSecret(short, testAppSecret); err == nil {
		t.Fatal("长度不足必须失败")
	}
}

// ---------- v2 信封 ----------

// buildEnvelope 造一个 v2 信密封文。
func buildEnvelope(t *testing.T, keyID string, kek []byte, plaintext string) string {
	t.Helper()

	// DEK
	dek := make([]byte, DataKeySize)
	for i := range dek {
		dek[i] = byte(i + 1)
	}

	kekGCM, err := newGCM(kek)
	if err != nil {
		t.Fatalf("构造 KEK GCM 失败：%v", err)
	}
	wrappedNonce := make([]byte, NonceSize)
	for i := range wrappedNonce {
		wrappedNonce[i] = byte(0xA0 + i)
	}
	wrapped := append(wrappedNonce, kekGCM.Seal(nil, wrappedNonce, dek, nil)...)

	dataGCM, err := newGCM(dek)
	if err != nil {
		t.Fatalf("构造 DEK GCM 失败：%v", err)
	}
	bodyNonce := make([]byte, NonceSize)
	for i := range bodyNonce {
		bodyNonce[i] = byte(0xB0 + i)
	}
	body := append(bodyNonce, dataGCM.Seal(nil, bodyNonce, []byte(plaintext), nil)...)

	return CipherVersionV2 + keyID + ":" +
		base64.StdEncoding.EncodeToString(wrapped) + ":" +
		base64.StdEncoding.EncodeToString(body)
}

func TestEnvelopeRoundTrip(t *testing.T) {
	kek, _ := DeriveKey(testAppSecret)
	envelope := buildEnvelope(t, AppSecretKeyID, kek, "sk-live-secret")

	decrypted, err := DecryptSecret(envelope, testAppSecret)
	if err != nil {
		t.Fatalf("信封解密失败：%v", err)
	}
	if decrypted != "sk-live-secret" {
		t.Fatalf("往返不一致：%q", decrypted)
	}
}

func TestEnvelopeRejectsUnknownKeyID(t *testing.T) {
	kek, _ := DeriveKey(testAppSecret)
	envelope := buildEnvelope(t, "nonexistent-key", kek, "data")
	if _, err := DecryptSecret(envelope, testAppSecret); err == nil {
		t.Fatal("未知 keyID 必须失败")
	}
}

func TestEnvelopeRejectsMalformed(t *testing.T) {
	cases := []string{
		"v2:only-one-part",
		"v2:a:b",
		"v2::dGVzdA==:dGVzdA==",
		"v2:bad id!:dGVzdA==:dGVzdA==",
	}
	for _, envelope := range cases {
		if _, err := DecryptSecret(envelope, testAppSecret); err == nil {
			t.Errorf("%q 应该失败", envelope)
		}
	}
}

// KEK 来自环境变量时要能正常工作。
func TestEnvelopeWithEnvKEK(t *testing.T) {
	kek := make([]byte, DataKeySize)
	for i := range kek {
		kek[i] = byte(0x55)
	}
	encoded := base64.StdEncoding.EncodeToString(kek)
	t.Setenv("KMS_KEK_KEYS", `{"env-key-1":"`+encoded+`"}`)

	envelope := buildEnvelope(t, "env-key-1", kek, "env-secret")
	decrypted, err := DecryptSecret(envelope, "")
	if err != nil {
		t.Fatalf("用环境 KEK 解密失败：%v", err)
	}
	if decrypted != "env-secret" {
		t.Fatalf("解密结果不对：%q", decrypted)
	}
}

func TestEnvelopeWithKEKFile(t *testing.T) {
	kek := make([]byte, DataKeySize)
	for i := range kek {
		kek[i] = byte(0x66)
	}
	encoded := base64.StdEncoding.EncodeToString(kek)

	dir := t.TempDir()
	path := filepath.Join(dir, "kek.json")
	if err := os.WriteFile(path, []byte(`{"file-key":"`+encoded+`"}`), 0o600); err != nil {
		t.Fatalf("写 KEK 文件失败：%v", err)
	}
	t.Setenv("KMS_KEK_KEYS", "")
	t.Setenv("KMS_KEK_KEYS_FILE", path)

	envelope := buildEnvelope(t, "file-key", kek, "file-secret")
	decrypted, err := DecryptSecret(envelope, "")
	if err != nil {
		t.Fatalf("用文件 KEK 解密失败：%v", err)
	}
	if decrypted != "file-secret" {
		t.Fatalf("解密结果不对：%q", decrypted)
	}
}

// 无效的 KEK 配置必须明确报错，而不是静默跳过。
func TestEnvelopeRejectsInvalidKEKConfig(t *testing.T) {
	cases := []string{
		`not-json`,
		`{"key":"not-base64!!!"}`,
		`{"key":"` + base64.StdEncoding.EncodeToString(make([]byte, 16)) + `"}`, // 长度不对
		`{"bad id!":"` + base64.StdEncoding.EncodeToString(make([]byte, 32)) + `"}`,
	}
	for _, config := range cases {
		t.Setenv("KMS_KEK_KEYS", config)
		kek, _ := DeriveKey(testAppSecret)
		envelope := buildEnvelope(t, "env-key-1", kek, "x")
		if _, err := DecryptSecret(envelope, ""); err == nil {
			t.Errorf("配置 %q 应该报错", config)
		}
	}
}

// ---------- 指纹 ----------

func TestKeyFingerprint(t *testing.T) {
	fp := KeyFingerprint("sk-test-key")
	if len(fp) != 16 {
		t.Fatalf("指纹应为 16 字符，实际 %d", len(fp))
	}
	if fp != KeyFingerprint("sk-test-key") {
		t.Fatal("同输入应同指纹")
	}
	if fp == KeyFingerprint("sk-test-key-2") {
		t.Fatal("不同输入应不同指纹")
	}
}

// 错误类型要能用 errors.As 识别。
func TestSecretCryptoErrorType(t *testing.T) {
	_, err := DecryptSecret("v1:bad", testAppSecret)
	if err == nil {
		t.Fatal("应失败")
	}
	if !IsSecretCryptoError(err) {
		t.Fatalf("应为 SecretCryptoError，实际 %T", err)
	}
}

// 错误信息不能泄漏明文或密钥。
func TestErrorMessageDoesNotLeak(t *testing.T) {
	ciphertext, _ := EncryptSecret("sk-very-secret-value", testAppSecret)
	_, err := DecryptSecret(ciphertext, "wrong-secret")
	if err == nil {
		t.Fatal("应失败")
	}
	message := err.Error()
	if strings.Contains(message, "sk-very-secret-value") {
		t.Fatal("错误信息泄漏了明文")
	}
	if strings.Contains(message, testAppSecret) || strings.Contains(message, "wrong-secret") {
		t.Fatal("错误信息泄漏了密钥")
	}
}
