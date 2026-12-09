package knowledge

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// 加密格式常量。对应 crypto.py:11-18。
const (
	// CipherVersion 是 v1（单层 AES-GCM）的版本前缀。
	CipherVersion = "v1:"
	// EnvelopeVersion 是 v2（信封加密）的版本前缀。
	EnvelopeVersion = "v2:"
	// NonceSize 是 GCM 的 nonce 长度。
	NonceSize = 12
	// DataKeySize 是数据密钥的字节数（AES-256）。
	DataKeySize = 32
	// AppSecretKeyID 是 app-secret 派生的密钥在信封里的标识。
	AppSecretKeyID = "app-secret-v1"
)

// keyDomain 是密钥派生的域分隔前缀。
//
// 与直接 SHA256(app_secret) 的区别：不同用途的密钥即使 secret 相同也不撞车。
const keyDomain = "chiron-settings:"

// maxKeyIDLength 是密钥 id 的长度上限。对应 _KEY_ID_RE 的 `{1,64}`。
const maxKeyIDLength = 64

// 信封加密的 KEK 来源环境变量。
const (
	// KEKKeysEnv 直接携带 JSON 形式的 KEK 表。
	KEKKeysEnv = "KMS_KEK_KEYS"
	// KEKKeysFileEnv 指向含 JSON 的文件。
	KEKKeysFileEnv = "KMS_KEK_KEYS_FILE"
)

// ErrSecretCrypto 是加解密错误的基类。对应 SecretCryptoError。
var ErrSecretCrypto = errors.New("knowledge: 密钥加解密失败")

// 具体失败原因。每种都对应源实现里的一个 raise 点——
// 区分它们是为了让排障能定位到环节，而不是只知道「解不开」。
var (
	ErrAppSecretMissing      = fmt.Errorf("%w: APP_SECRET 未配置", ErrSecretCrypto)
	ErrUnsupportedCiphertext = fmt.Errorf("%w: 不支持的密文版本", ErrSecretCrypto)
	ErrInvalidEncoding       = fmt.Errorf("%w: 密文编码非法", ErrSecretCrypto)
	ErrInvalidCiphertext     = fmt.Errorf("%w: 密文长度非法", ErrSecretCrypto)
	ErrDecryptionFailed      = fmt.Errorf("%w: 解密失败", ErrSecretCrypto)
	ErrInvalidEnvelope       = fmt.Errorf("%w: 信封格式非法", ErrSecretCrypto)
	ErrInvalidKeyID          = fmt.Errorf("%w: 密钥 id 非法", ErrSecretCrypto)
	ErrUnknownKeyID          = fmt.Errorf("%w: 未知的密钥 id", ErrSecretCrypto)
	ErrInvalidKeyMaterial    = fmt.Errorf("%w: 密钥材料非法", ErrSecretCrypto)
	ErrKeyUnwrapFailed       = fmt.Errorf("%w: 密钥解封失败", ErrSecretCrypto)
	ErrInvalidDataKey        = fmt.Errorf("%w: 数据密钥长度非法", ErrSecretCrypto)
)

// EncryptionAvailable 判断是否配置了 app secret。
//
// 对应 encryption_available。只检查非空，不检查强度：
// 强度校验属于配置层，加密层只负责「能不能用」。
func EncryptionAvailable(appSecret string) bool {
	return appSecret != ""
}

// DeriveKey 从 app secret 派生 32 字节密钥。
//
// 对应 derive_key：SHA256(域名 + secret)。
//
// 用 SHA256 而不是 KDF（PBKDF2/scrypt）：app secret 是机器生成的
// 高熵随机串，不是用户口令，不需要抗暴力破解的慢哈希。
func DeriveKey(appSecret string) ([]byte, error) {
	if appSecret == "" {
		return nil, ErrAppSecretMissing
	}
	sum := sha256.Sum256(append([]byte(keyDomain), []byte(appSecret)...))
	return sum[:], nil
}

// EncryptSecret 加密一个字符串。
//
// 对应 encrypt_secret。输出格式：`v1:` + base64(nonce || 密文 || 认证标签)。
//
// nonce 每次随机：GCM 的 nonce 在同一密钥下重复使用会**灾难性地**泄露明文。
func EncryptSecret(plaintext, appSecret string) (string, error) {
	key, err := DeriveKey(appSecret)
	if err != nil {
		return "", err
	}

	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}

	nonce := make([]byte, NonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("knowledge: 生成 nonce: %w", err)
	}

	sealed := gcm.Seal(nil, nonce, []byte(plaintext), nil)
	combined := append(nonce, sealed...)
	return CipherVersion + base64.StdEncoding.EncodeToString(combined), nil
}

// DecryptSecret 解密一个字符串，自动识别 v1 与 v2 格式。
//
// 对应 decrypt_secret。
func DecryptSecret(ciphertext, appSecret string) (string, error) {
	if strings.HasPrefix(ciphertext, EnvelopeVersion) {
		return DecryptEnvelope(ciphertext, appSecret)
	}
	return DecryptV1(ciphertext, appSecret)
}

// DecryptV1 解密 v1 格式的密文。
//
// 对应 decrypt_v1。长度检查是必须的：`len(raw) <= nonce` 说明连 nonce
// 都不完整，也没有认证标签。
func DecryptV1(ciphertext, appSecret string) (string, error) {
	key, err := DeriveKey(appSecret)
	if err != nil {
		return "", err
	}

	if !strings.HasPrefix(ciphertext, CipherVersion) {
		return "", ErrUnsupportedCiphertext
	}

	raw, decodeErr := base64.StdEncoding.DecodeString(ciphertext[len(CipherVersion):])
	if decodeErr != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidEncoding, decodeErr)
	}
	if len(raw) <= NonceSize {
		return "", ErrInvalidCiphertext
	}

	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}

	// gcm.Open 会验证认证标签：密文被篡改或密钥不对都会失败，
	// 返回的是错误而不是错误的明文。
	plain, openErr := gcm.Open(nil, raw[:NonceSize], raw[NonceSize:], nil)
	if openErr != nil {
		return "", fmt.Errorf("%w: %v", ErrDecryptionFailed, openErr)
	}
	return string(plain), nil
}

// newGCM 构造 AES-GCM。
func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("knowledge: 构造 AES: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("knowledge: 构造 GCM: %w", err)
	}
	return gcm, nil
}

// ---------- 信封加密 ----------

// KEKMaterial 返回可用的 KEK 表。
//
// 对应 _kek_material。三个来源的优先级：
//  1. KMS_KEK_KEYS 环境变量（JSON）
//  2. KMS_KEK_KEYS_FILE 指向的文件
//  3. app secret 派生的密钥（作为 APP_SECRET_KEY_ID 兜底）
//
// 第三项用 setdefault 语义：已有同名 id 时不覆盖——
// 显式配置的 KEK 优先于派生密钥。
func KEKMaterial(appSecret string) (map[string][]byte, error) {
	material := make(map[string][]byte)

	raw := strings.TrimSpace(os.Getenv(KEKKeysEnv))
	if raw == "" {
		if path := strings.TrimSpace(os.Getenv(KEKKeysFileEnv)); path != "" {
			if data, err := os.ReadFile(path); err == nil {
				raw = strings.TrimSpace(string(data))
			}
		}
	}

	if raw != "" {
		var decoded map[string]string
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
			return nil, fmt.Errorf("%w: KMS_KEK_KEYS 不是合法 JSON", ErrInvalidKeyMaterial)
		}
		for keyID, encoded := range decoded {
			if !isValidKeyID(keyID) {
				return nil, fmt.Errorf("%w: %q", ErrInvalidKeyID, keyID)
			}
			keyBytes, decodeErr := base64.StdEncoding.DecodeString(encoded)
			if decodeErr != nil {
				return nil, fmt.Errorf("%w: %q 的 base64 非法", ErrInvalidKeyMaterial, keyID)
			}
			if len(keyBytes) != DataKeySize {
				return nil, fmt.Errorf("%w: %q 长度为 %d，应为 %d",
					ErrInvalidKeyMaterial, keyID, len(keyBytes), DataKeySize)
			}
			material[keyID] = keyBytes
		}
	}

	if appSecret != "" {
		if _, exists := material[AppSecretKeyID]; !exists {
			derived, err := DeriveKey(appSecret)
			if err != nil {
				return nil, err
			}
			material[AppSecretKeyID] = derived
		}
	}

	return material, nil
}

// DecryptEnvelope 解密 v2 格式的信封密文。
//
// 对应 decrypt_envelope。格式：`v2:<key_id>:<base64(封装的DEK)>:<base64(正文)>`
//
// 两层结构的意义：轮换 KEK 时只需重新封装 DEK，
// 不用重新加密所有正文——正文可能很多，而 DEK 只有 32 字节。
func DecryptEnvelope(ciphertext, appSecret string) (string, error) {
	if !strings.HasPrefix(ciphertext, EnvelopeVersion) {
		return "", ErrUnsupportedCiphertext
	}

	parts := strings.Split(ciphertext[len(EnvelopeVersion):], ":")
	if len(parts) != 3 {
		return "", ErrInvalidEnvelope
	}
	keyID, wrappedB64, bodyB64 := parts[0], parts[1], parts[2]

	if !isValidKeyID(keyID) {
		return "", fmt.Errorf("%w: %q", ErrInvalidKeyID, keyID)
	}

	keks, err := KEKMaterial(appSecret)
	if err != nil {
		return "", err
	}
	kek, ok := keks[keyID]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownKeyID, keyID)
	}

	wrapped, wrapErr := base64.StdEncoding.DecodeString(wrappedB64)
	if wrapErr != nil {
		return "", fmt.Errorf("%w: 封装的 DEK", ErrInvalidEncoding)
	}
	body, bodyErr := base64.StdEncoding.DecodeString(bodyB64)
	if bodyErr != nil {
		return "", fmt.Errorf("%w: 正文", ErrInvalidEncoding)
	}
	if len(wrapped) <= NonceSize || len(body) <= NonceSize {
		return "", ErrInvalidCiphertext
	}

	// 第一层：用 KEK 解开 DEK
	kekGCM, err := newGCM(kek)
	if err != nil {
		return "", err
	}
	dek, unwrapErr := kekGCM.Open(nil, wrapped[:NonceSize], wrapped[NonceSize:], nil)
	if unwrapErr != nil {
		return "", fmt.Errorf("%w: %v", ErrKeyUnwrapFailed, unwrapErr)
	}
	if len(dek) != DataKeySize {
		return "", fmt.Errorf("%w: %d 字节", ErrInvalidDataKey, len(dek))
	}

	// 第二层：用 DEK 解正文
	dekGCM, err := newGCM(dek)
	if err != nil {
		return "", err
	}
	plain, openErr := dekGCM.Open(nil, body[:NonceSize], body[NonceSize:], nil)
	if openErr != nil {
		return "", fmt.Errorf("%w: %v", ErrDecryptionFailed, openErr)
	}
	return string(plain), nil
}

// isValidKeyID 判断密钥 id 是否合法。
//
// 对应 _KEY_ID_RE：字母数字与 `._-`，长度 1-64。
// 校验它是因为 key id 会出现在密文里，非法字符能让信封解析错位。
func isValidKeyID(keyID string) bool {
	if keyID == "" || len(keyID) > maxKeyIDLength {
		return false
	}
	for _, char := range keyID {
		safe := (char >= 'a' && char <= 'z') ||
			(char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') ||
			char == '.' || char == '_' || char == '-'
		if !safe {
			return false
		}
	}
	return true
}

// KeyFingerprint 返回密钥的短指纹。
//
// 对应 key_fingerprint：SHA256 的前 16 个十六进制字符。
//
// 只用于展示与对账（「这个 key 是不是我刚配的那个」），
// 不能用于验证——16 个字符的截断让碰撞变得可行。
func KeyFingerprint(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])[:16]
}
