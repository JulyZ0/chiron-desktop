package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"unicode"
)

var BcryptCost = func() int {
	const defaultCost = 12
	return defaultCost
}()

func ValidatePasswordComplexity(password string) (bool, string) {
	if len(password) < 8 {
		return false, "密码长度不能少于 8 个字符"
	}
	if len(password) > 128 {
		return false, "密码长度不能超过 128 个字符"
	}

	var (
		hasUpper   bool
		hasLower   bool
		hasDigit   bool
		hasSpecial bool
	)
	for _, ch := range password {
		switch {
		case unicode.IsUpper(ch):
			hasUpper = true
		case unicode.IsLower(ch):
			hasLower = true
		case unicode.IsDigit(ch):
			hasDigit = true
		case unicode.IsPunct(ch) || unicode.IsSymbol(ch) || ch == ' ':
			hasSpecial = true
		}
	}
	if !hasUpper {
		return false, "密码必须包含大写字母"
	}
	if !hasLower {
		return false, "密码必须包含小写字母"
	}
	if !hasDigit {
		return false, "密码必须包含数字"
	}
	if !hasSpecial {
		return false, "密码必须包含特殊字符（如 !@#$%^&*）"
	}
	return true, ""
}

const EnvOIDCSecretKey = "ENT_OIDC_SECRET_KEY"

const appSecretEncryptionDomain = "chiron-encrypt:"

var keySourceOnce sync.Once

func LoadOIDCEncryptionKey() []byte {
	raw := os.Getenv(EnvOIDCSecretKey)
	if len(raw) >= 8 {
		keySourceOnce.Do(func() { slog.Info("credential encryption key source", "source", EnvOIDCSecretKey) })
		sum := sha256.Sum256([]byte(raw))
		return sum[:]
	}
	if raw != "" {
		slog.Warn("ENT_OIDC_SECRET_KEY too short (< 8 chars), falling back to APP_SECRET",
			"length", len(raw))
	}
	appSecret := os.Getenv("APP_SECRET")
	if len(appSecret) >= 8 {
		keySourceOnce.Do(func() {
			slog.Info("credential encryption key source",
				"source", "APP_SECRET(derived)",
				"hint", "set "+EnvOIDCSecretKey+" to use a dedicated key")
		})
		sum := sha256.Sum256([]byte(appSecretEncryptionDomain + appSecret))
		return sum[:]
	}
	keySourceOnce.Do(func() {
		slog.Warn("credential encryption unavailable: set " + EnvOIDCSecretKey + " or APP_SECRET")
	})
	return nil
}

func EncryptAESGCM(key []byte, plaintext string) (string, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("aes-gcm nonce: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func DecryptAESGCM(key []byte, encoded string) (string, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("aes-gcm decode: %w", err)
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("aes-gcm: ciphertext too short")
	}
	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("aes-gcm open: %w", err)
	}
	return string(plaintext), nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("aes-gcm: key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
