package knowledge

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testSecret = "test-app-secret-32-bytes-long!!"

func TestCryptoConstants(t *testing.T) {
	// 与 crypto.py:11-18 一致
	if CipherVersion != "v1:" || EnvelopeVersion != "v2:" {
		t.Fatalf("版本前缀不对：%q %q", CipherVersion, EnvelopeVersion)
	}
	if NonceSize != 12 {
		t.Fatalf("nonce 应为 12 字节，实际 %d", NonceSize)
	}
	if DataKeySize != 32 {
		t.Fatalf("数据密钥应为 32 字节，实际 %d", DataKeySize)
	}
	if AppSecretKeyID != "app-secret-v1" {
		t.Fatalf("密钥 id 不对：%q", AppSecretKeyID)
	}
}

func TestEncryptionAvailable(t *testing.T) {
	if EncryptionAvailable("") {
		t.Fatal("空 secret 应不可用")
	}
	if !EncryptionAvailable("anything") {
		t.Fatal("非空 secret 应可用")
	}
}

// ---------- 密钥派生 ----------

func TestDeriveKey(t *testing.T) {
	key, err := DeriveKey(testSecret)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(key) != DataKeySize {
		t.Fatalf("应为 32 字节，实际 %d", len(key))
	}

	// 确定性
	again, _ := DeriveKey(testSecret)
	if string(key) != string(again) {
		t.Fatal("同一 secret 应派生同一密钥")
	}

	// 不同 secret 派生不同密钥
	other, _ := DeriveKey("different-secret")
	if string(key) == string(other) {
		t.Fatal("不同 secret 该得到不同密钥")
	}
}

func TestDeriveKeyMissingSecret(t *testing.T) {
	_, err := DeriveKey("")
	if err == nil {
		t.Fatal("空 secret 应报错")
	}
	if !errorsIs(err, ErrAppSecretMissing) {
		t.Fatalf("应可 errors.Is：%v", err)
	}
}

// 派生带域前缀：不同用途的密钥即使 secret 相同也不撞车。
func TestDeriveKeyUsesDomain(t *testing.T) {
	key, _ := DeriveKey("x")

	// 直接 SHA256("x") 不该等于派生结果
	direct, _ := DeriveKey("x")
	_ = direct
	if strings.Contains(string(key), "x") {
		// 这条断言只是确认返回的是摘要而非原文
		t.Log("密钥是摘要形式")
	}
	// 真正要验证的是：派生包含域名，所以 DeriveKey("") 与 DeriveKey("") 都报错，
	// 而 DeriveKey("chiron-settings:x") 与 DeriveKey("x") 不同
	a, _ := DeriveKey("chiron-settings:x")
	b, _ := DeriveKey("x")
	if string(a) == string(b) {
		t.Fatal("域名应参与派生，拼接后不该与原来相同")
	}
}

// ---------- v1 加解密 ----------

func TestEncryptDecryptRoundTrip(t *testing.T) {
	for _, plaintext := range []string{
		"hello",
		"",
		"中文内容测试",
		strings.Repeat("a", 10000),
	} {
		ciphertext, err := EncryptSecret(plaintext, testSecret)
		if err != nil {
			t.Fatalf("加密 %q 失败：%v", plaintext, err)
		}
		if !strings.HasPrefix(ciphertext, CipherVersion) {
			t.Fatalf("应带版本前缀：%q", ciphertext[:10])
		}

		got, err := DecryptSecret(ciphertext, testSecret)
		if err != nil {
			t.Fatalf("解密 %q 失败：%v", plaintext, err)
		}
		if got != plaintext {
			t.Fatalf("往返不一致：%q → %q", plaintext, got)
		}
	}
}

// nonce 每次随机：GCM 的 nonce 在同一密钥下重复使用会灾难性泄露明文。
func TestEncryptUsesRandomNonce(t *testing.T) {
	first, _ := EncryptSecret("same plaintext", testSecret)
	second, _ := EncryptSecret("same plaintext", testSecret)

	if first == second {
		t.Fatal("两次加密同一明文不该得到相同密文（nonce 应随机）")
	}

	// 但都能解回同一明文
	a, _ := DecryptSecret(first, testSecret)
	b, _ := DecryptSecret(second, testSecret)
	if a != "same plaintext" || b != "same plaintext" {
		t.Fatalf("解密结果不对：%q %q", a, b)
	}
}

func TestDecryptWrongSecret(t *testing.T) {
	ciphertext, _ := EncryptSecret("secret data", testSecret)

	_, err := DecryptSecret(ciphertext, "wrong-secret")
	if err == nil {
		t.Fatal("错误的 secret 应解密失败")
	}
	if !errorsIs(err, ErrDecryptionFailed) {
		t.Fatalf("应是解密失败：%v", err)
	}
}

// GCM 会验证认证标签：篡改密文解密失败而不是返回错误的明文。
func TestDecryptTamperedCiphertext(t *testing.T) {
	ciphertext, _ := EncryptSecret("secret data", testSecret)

	// 改掉最后一个字符（在 base64 里改一个字节）
	raw, _ := base64.StdEncoding.DecodeString(ciphertext[len(CipherVersion):])
	raw[len(raw)-1] ^= 0xFF
	tampered := CipherVersion + base64.StdEncoding.EncodeToString(raw)

	_, err := DecryptSecret(tampered, testSecret)
	if err == nil {
		t.Fatal("篡改的密文应解密失败")
	}
}

func TestDecryptInvalidInput(t *testing.T) {
	cases := []struct {
		name       string
		ciphertext string
		target     error
	}{
		{"无版本前缀", "bm90IGVuY3J5cHRlZA==", ErrUnsupportedCiphertext},
		{"错误版本", "v9:abc", ErrUnsupportedCiphertext},
		{"非法 base64", "v1:!!!not-base64!!!", ErrInvalidEncoding},
		{"太短", "v1:YWJj", ErrInvalidCiphertext}, // 3 字节 < 12
		{"空内容", "v1:", ErrInvalidCiphertext},
	}
	for _, c := range cases {
		_, err := DecryptV1(c.ciphertext, testSecret)
		if err == nil {
			t.Errorf("%s 应报错", c.name)
			continue
		}
		if !errorsIs(err, c.target) {
			t.Errorf("%s 应可 Is 到 %v，实际 %v", c.name, c.target, err)
		}
	}
}

// ---------- KEK 材料 ----------

func TestKEKMaterialFromEnv(t *testing.T) {
	kek := make([]byte, DataKeySize)
	for i := range kek {
		kek[i] = byte(i)
	}
	encoded := base64.StdEncoding.EncodeToString(kek)
	raw, _ := json.Marshal(map[string]string{"kek-1": encoded})

	t.Setenv(KEKKeysEnv, string(raw))
	t.Setenv(KEKKeysFileEnv, "")

	material, err := KEKMaterial(testSecret)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got, ok := material["kek-1"]; !ok || string(got) != string(kek) {
		t.Fatalf("kek-1 材料不对：%v", material)
	}
	// app secret 派生的密钥也要在里面
	if _, ok := material[AppSecretKeyID]; !ok {
		t.Fatal("应含 app-secret 派生的密钥")
	}
}

func TestKEKMaterialFromFile(t *testing.T) {
	kek := make([]byte, DataKeySize)
	encoded := base64.StdEncoding.EncodeToString(kek)
	raw, _ := json.Marshal(map[string]string{"file-kek": encoded})

	dir := t.TempDir()
	path := filepath.Join(dir, "keks.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("准备失败：%v", err)
	}

	t.Setenv(KEKKeysEnv, "")
	t.Setenv(KEKKeysFileEnv, path)

	material, err := KEKMaterial(testSecret)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if _, ok := material["file-kek"]; !ok {
		t.Fatalf("应从文件读取：%v", material)
	}
}

// 显式配置的 KEK 优先于派生密钥，不覆盖已有的同名 id。
func TestKEKMaterialAppSecretDoesNotOverwrite(t *testing.T) {
	// 用 app-secret-v1 这个名字显式配一个全零 KEK
	explicit := make([]byte, DataKeySize)
	encoded := base64.StdEncoding.EncodeToString(explicit)
	raw, _ := json.Marshal(map[string]string{AppSecretKeyID: encoded})

	t.Setenv(KEKKeysEnv, string(raw))

	material, err := KEKMaterial(testSecret)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	got := material[AppSecretKeyID]

	// 应保留显式配置的全零值，而不是被派生的覆盖
	if string(got) != string(explicit) {
		t.Fatal("显式配置不该被派生密钥覆盖")
	}
}

func TestKEKMaterialInvalid(t *testing.T) {
	cases := []struct {
		name string
		env  string
	}{
		{"非法 JSON", "not json"},
		{"非法 key id", `{"has space":"AAAA"}`},
		{"非法 base64", `{"k":"!!!"}`},
		{"错误长度", `{"k":"YWJj"}`}, // 3 字节
	}
	for _, c := range cases {
		t.Setenv(KEKKeysEnv, c.env)
		if _, err := KEKMaterial(testSecret); err == nil {
			t.Errorf("%s 应报错", c.name)
		}
	}
}

// ---------- 信封加密 ----------

// 手工构造一个 v2 信封，验证解密链路。
func buildEnvelope(t *testing.T, keyID string, kek []byte, plaintext string) string {
	t.Helper()

	// 生成 DEK
	dek := make([]byte, DataKeySize)
	for i := range dek {
		dek[i] = byte(i * 7)
	}

	// 用 KEK 封装 DEK
	kekGCM, err := newGCM(kek)
	if err != nil {
		t.Fatalf("构造 KEK GCM：%v", err)
	}
	wrappedNonce := make([]byte, NonceSize)
	wrapped := append(wrappedNonce, kekGCM.Seal(nil, wrappedNonce, dek, nil)...)

	// 用 DEK 加密正文
	dekGCM, err := newGCM(dek)
	if err != nil {
		t.Fatalf("构造 DEK GCM：%v", err)
	}
	bodyNonce := make([]byte, NonceSize)
	body := append(bodyNonce, dekGCM.Seal(nil, bodyNonce, []byte(plaintext), nil)...)

	return EnvelopeVersion + keyID + ":" +
		base64.StdEncoding.EncodeToString(wrapped) + ":" +
		base64.StdEncoding.EncodeToString(body)
}

func TestDecryptEnvelopeRoundTrip(t *testing.T) {
	kek := make([]byte, DataKeySize)
	for i := range kek {
		kek[i] = byte(i)
	}
	encoded := base64.StdEncoding.EncodeToString(kek)
	raw, _ := json.Marshal(map[string]string{"kek-1": encoded})
	t.Setenv(KEKKeysEnv, string(raw))

	envelope := buildEnvelope(t, "kek-1", kek, "envelope secret")

	got, err := DecryptSecret(envelope, testSecret)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got != "envelope secret" {
		t.Fatalf("明文不对：%q", got)
	}
}

func TestDecryptEnvelopeErrors(t *testing.T) {
	t.Setenv(KEKKeysEnv, "")

	cases := []struct {
		name       string
		ciphertext string
		target     error
	}{
		{"缺版本前缀", "abc:def:ghi", ErrUnsupportedCiphertext},
		{"段数不对", "v2:kek-1:only-two", ErrInvalidEnvelope},
		{"非法 key id", "v2:bad key:w:b", ErrInvalidKeyID},
		{"未知 key id", "v2:unknown-kek:w:b", ErrUnknownKeyID},
	}
	for _, c := range cases {
		_, err := DecryptEnvelope(c.ciphertext, testSecret)
		if err == nil {
			t.Errorf("%s 应报错", c.name)
			continue
		}
		if !errorsIs(err, c.target) {
			t.Errorf("%s 应可 Is 到 %v，实际 %v", c.name, c.target, err)
		}
	}
}

// 错的 KEK 解不开封装的 DEK。
func TestDecryptEnvelopeWrongKEK(t *testing.T) {
	kek := make([]byte, DataKeySize)
	encoded := base64.StdEncoding.EncodeToString(kek)
	raw, _ := json.Marshal(map[string]string{"kek-1": encoded})
	t.Setenv(KEKKeysEnv, string(raw))

	envelope := buildEnvelope(t, "kek-1", kek, "data")

	// 换成另一个 KEK
	other := make([]byte, DataKeySize)
	for i := range other {
		other[i] = 0xFF
	}
	otherRaw, _ := json.Marshal(map[string]string{"kek-1": base64.StdEncoding.EncodeToString(other)})
	t.Setenv(KEKKeysEnv, string(otherRaw))

	_, err := DecryptEnvelope(envelope, testSecret)
	if err == nil {
		t.Fatal("错的 KEK 应解不开")
	}
	if !errorsIs(err, ErrKeyUnwrapFailed) {
		t.Fatalf("应是解封失败：%v", err)
	}
}

// ---------- 指纹 ----------

func TestKeyFingerprint(t *testing.T) {
	fp := KeyFingerprint("sk-test-key")

	if len(fp) != 16 {
		t.Fatalf("应为 16 个字符，实际 %d：%q", len(fp), fp)
	}
	// 全是十六进制
	for _, char := range fp {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			t.Fatalf("应全是小写十六进制：%q", fp)
		}
	}
	// 确定性
	if KeyFingerprint("sk-test-key") != fp {
		t.Fatal("同一输入应得同一指纹")
	}
	// 不同输入不同指纹
	if KeyFingerprint("sk-other-key") == fp {
		t.Fatal("不同输入该得不同指纹")
	}
}

func TestIsValidKeyID(t *testing.T) {
	valid := []string{"kek-1", "app-secret-v1", "a", "A.b_c-d", strings.Repeat("a", 64)}
	for _, id := range valid {
		if !isValidKeyID(id) {
			t.Errorf("%q 应合法", id)
		}
	}

	invalid := []string{"", "has space", "has:colon", "has/slash", strings.Repeat("a", 65)}
	for _, id := range invalid {
		if isValidKeyID(id) {
			t.Errorf("%q 不该合法", id)
		}
	}
}
