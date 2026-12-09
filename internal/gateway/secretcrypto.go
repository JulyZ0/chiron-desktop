package gateway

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
	"regexp"
	"strings"
)

// 密文格式常量。对应 knowledge/crypto.py:11-16。
const (
	// CipherVersionV1 是 v1 前缀：nonce 与密文直接拼在 base64 里。
	CipherVersionV1 = "v1:"
	// CipherVersionV2 是 v2 前缀：信封格式，KEK 包 DEK，DEK 包数据。
	CipherVersionV2 = "v2:"

	// NonceSize 是 AES-GCM 的标准 nonce 长度。
	NonceSize = 12
	// DataKeySize 是数据密钥长度（AES-256）。
	DataKeySize = 32

	// AppSecretKeyID 是「用 APP_SECRET 派生」这把 KEK 的逻辑名。
	AppSecretKeyID = "app-secret-v1"
)

// keyDomain 是派生密钥时混入的域分隔串。
//
// 对应 crypto.py:18 的 _KEY_DOMAIN。它的作用是防止同一个 APP_SECRET 在别的
// 用途里派生出相同的密钥——没有域分隔，一个密钥泄漏会波及所有用它派生密钥的地方。
const keyDomain = "chiron-settings:"

// keyIDPattern 限定 KEK 的逻辑名。对应 crypto.py:19。
//
// 限制字符集是为了防止名字里混进控制字符或分隔符——v2 信封用 ":" 分段，
// keyID 里出现 ":" 会让解析歧义。
var keyIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// SecretCryptoError 是加解密失败的统一错误。
//
// 对应 crypto.py:21。所有底层失败（base64、GCM 校验、密钥未知）都收敛成这一种，
// 且信息刻意模糊：告诉调用方「解不开」就够了，说清是哪一步失败反而给攻击者线索。
type SecretCryptoError struct {
	Reason string
	Cause  error
}

func (e *SecretCryptoError) Error() string {
	if e.Cause != nil {
		return "secret crypto: " + e.Reason + ": " + e.Cause.Error()
	}
	return "secret crypto: " + e.Reason
}

func (e *SecretCryptoError) Unwrap() error { return e.Cause }

func newSecretErr(reason string) *SecretCryptoError {
	return &SecretCryptoError{Reason: reason}
}

func wrapSecretErr(reason string, cause error) *SecretCryptoError {
	return &SecretCryptoError{Reason: reason, Cause: cause}
}

// EncryptionAvailable 表示是否配置了 APP_SECRET。
func EncryptionAvailable(appSecret string) bool { return appSecret != "" }

// DeriveKey 从 APP_SECRET 派生出 AES-256 密钥。
//
// 对应 derive_key。用 SHA256(域分隔 + secret) 而不是直接截断：
// secret 可能是任意长度的口令，SHA256 把它均匀铺成 32 字节。
func DeriveKey(appSecret string) ([]byte, error) {
	if appSecret == "" {
		return nil, newSecretErr("APP_SECRET is not configured")
	}
	sum := sha256.Sum256(append([]byte(keyDomain), []byte(appSecret)...))
	return sum[:], nil
}

// EncryptSecret 用 APP_SECRET 派生的密钥加密明文，输出 v1 格式。
//
// 对应 encrypt_secret。nonce 每次随机——GCM 下 nonce 重用会直接泄漏明文异或值。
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
		return "", wrapSecretErr("nonce generation failed", err)
	}

	sealed := gcm.Seal(nil, nonce, []byte(plaintext), nil)
	payload := append(nonce, sealed...)
	return CipherVersionV1 + base64.StdEncoding.EncodeToString(payload), nil
}

// DecryptSecret 解密 v1 或 v2 格式的密文。
//
// 对应 decrypt_secret。按前缀分派：v2 走信封（KEK 解 DEK、DEK 解数据），
// 其余按 v1 处理。这个分派是向后兼容的关键——存量数据都是 v1。
func DecryptSecret(ciphertext, appSecret string) (string, error) {
	if strings.HasPrefix(ciphertext, CipherVersionV2) {
		return DecryptEnvelope(ciphertext, appSecret)
	}
	return DecryptV1(ciphertext, appSecret)
}

// DecryptV1 解密 v1 格式。
func DecryptV1(ciphertext, appSecret string) (string, error) {
	key, err := DeriveKey(appSecret)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(ciphertext, CipherVersionV1) {
		return "", newSecretErr("unsupported ciphertext version")
	}

	raw, decodeErr := base64.StdEncoding.Strict().DecodeString(ciphertext[len(CipherVersionV1):])
	if decodeErr != nil {
		return "", wrapSecretErr("invalid ciphertext encoding", decodeErr)
	}
	if len(raw) <= NonceSize {
		return "", newSecretErr("invalid ciphertext")
	}

	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	plain, openErr := gcm.Open(nil, raw[:NonceSize], raw[NonceSize:], nil)
	if openErr != nil {
		return "", wrapSecretErr("decryption failed", openErr)
	}
	return string(plain), nil
}

// kekMaterial 收集可用的 KEK 列表。
//
// 对应 _kek_material。两个来源：
//  1. 环境变量 KMS_KEK_KEYS（JSON 对象）或 KMS_KEK_KEYS_FILE 指向的文件
//  2. APP_SECRET 派生的密钥（逻辑名 app-secret-v1）
//
// 两者合并而不是二选一：轮换期间旧数据用旧 KEK、新数据用新 KEK，都要能解。
func kekMaterial(appSecret string) (map[string][]byte, error) {
	out := map[string][]byte{}

	raw := os.Getenv("KMS_KEK_KEYS")
	if strings.TrimSpace(raw) == "" {
		if path := os.Getenv("KMS_KEK_KEYS_FILE"); path != "" {
			if content, err := os.ReadFile(path); err == nil {
				raw = string(content)
			}
		}
	}

	if strings.TrimSpace(raw) != "" {
		var decoded map[string]string
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
			return nil, wrapSecretErr("invalid KMS_KEK_KEYS json", err)
		}
		for keyID, encoded := range decoded {
			if !keyIDPattern.MatchString(keyID) {
				return nil, newSecretErr("invalid KMS key id")
			}
			material, decodeErr := base64.StdEncoding.Strict().DecodeString(encoded)
			if decodeErr != nil {
				return nil, wrapSecretErr("invalid KMS key material", decodeErr)
			}
			if len(material) != DataKeySize {
				return nil, newSecretErr("invalid KMS key size")
			}
			out[keyID] = material
		}
	}

	if appSecret != "" {
		derived, err := DeriveKey(appSecret)
		if err != nil {
			return nil, err
		}
		// 不覆盖：环境变量里显式配置的同名 KEK 优先。
		if _, exists := out[AppSecretKeyID]; !exists {
			out[AppSecretKeyID] = derived
		}
	}
	return out, nil
}

// DecryptEnvelope 解密 v2 信封格式。
//
// 对应 decrypt_envelope。格式是 `v2:<keyID>:<base64(wrapped DEK)>:<base64(body)>`：
//  1. 用 keyID 找到对应 KEK
//  2. KEK 解开 wrapped，得到 32 字节 DEK
//  3. DEK 解开 body，得到明文
//
// 两层的意义：换 KEK 时只需重包 DEK，不用重新加密全部数据。
func DecryptEnvelope(ciphertext, appSecret string) (string, error) {
	if !strings.HasPrefix(ciphertext, CipherVersionV2) {
		return "", newSecretErr("unsupported ciphertext version")
	}

	parts := strings.Split(ciphertext[len(CipherVersionV2):], ":")
	if len(parts) != 3 {
		return "", newSecretErr("invalid envelope format")
	}
	keyID, wrappedB64, bodyB64 := parts[0], parts[1], parts[2]

	if !keyIDPattern.MatchString(keyID) {
		return "", newSecretErr("invalid key id")
	}

	keks, err := kekMaterial(appSecret)
	if err != nil {
		return "", err
	}
	kek, ok := keks[keyID]
	if !ok {
		return "", newSecretErr("unknown key id")
	}

	wrapped, decodeErr := base64.StdEncoding.Strict().DecodeString(wrappedB64)
	if decodeErr != nil {
		return "", wrapSecretErr("invalid ciphertext encoding", decodeErr)
	}
	body, decodeErr := base64.StdEncoding.Strict().DecodeString(bodyB64)
	if decodeErr != nil {
		return "", wrapSecretErr("invalid ciphertext encoding", decodeErr)
	}
	if len(wrapped) <= NonceSize || len(body) <= NonceSize {
		return "", newSecretErr("invalid ciphertext")
	}

	kekGCM, err := newGCM(kek)
	if err != nil {
		return "", err
	}
	dek, openErr := kekGCM.Open(nil, wrapped[:NonceSize], wrapped[NonceSize:], nil)
	if openErr != nil {
		return "", wrapSecretErr("key unwrap failed", openErr)
	}
	if len(dek) != DataKeySize {
		return "", newSecretErr("invalid data key")
	}

	dataGCM, err := newGCM(dek)
	if err != nil {
		return "", err
	}
	plain, openErr := dataGCM.Open(nil, body[:NonceSize], body[NonceSize:], nil)
	if openErr != nil {
		return "", wrapSecretErr("decryption failed", openErr)
	}
	return string(plain), nil
}

// KeyFingerprint 返回明文的短指纹，用于日志里标识密钥而不泄漏它。
//
// 对应 key_fingerprint。16 个 hex 字符 = 64 位，碰撞概率足够低，也不可逆。
func KeyFingerprint(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])[:16]
}

// newGCM 按密钥长度构造 AES-GCM。
func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, wrapSecretErr("invalid key", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, wrapSecretErr("invalid key", err)
	}
	if gcm.NonceSize() != NonceSize {
		// 标准库保证是 12，这里显式确认：若哪天变了，格式就不兼容了。
		return nil, fmt.Errorf("secret crypto: unexpected nonce size %d", gcm.NonceSize())
	}
	return gcm, nil
}

// ErrSecretCrypto 供调用方用 errors.Is 判断类别。
var ErrSecretCrypto = errors.New("secret crypto error")

// IsSecretCryptoError 判断错误是否属于加解密失败。
func IsSecretCryptoError(err error) bool {
	var target *SecretCryptoError
	return errors.As(err, &target)
}
