package kms

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

const (
	VersionV2      = "v2:"
	DataKeySize    = 32
	nonceSize      = 12
	AppSecretKeyID = "app-secret-v1"
)

var (
	ErrKeyUnavailable = errors.New("kms: key material unavailable")
	ErrUnknownKeyID   = errors.New("kms: unknown key id")
	ErrInvalidCipher  = errors.New("kms: invalid ciphertext")
)

var keyIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

type Provider interface {
	Name() string
	ActiveKeyID() string
	WrapKey(dek []byte) (keyID string, wrapped []byte, err error)
	UnwrapKey(keyID string, wrapped []byte) ([]byte, error)
}

type Options struct {
	AppSecret string
}

type Factory func(Options) (Provider, error)

var registry = map[string]Factory{}

func Register(name string, factory Factory) {
	registry[strings.ToLower(strings.TrimSpace(name))] = factory
}

func Open(name string, opts Options) (Provider, error) {
	f, ok := registry[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return nil, fmt.Errorf("kms: unknown provider %q", name)
	}
	return f(opts)
}

func FromEnv(appSecret string) (Provider, error) {
	name := strings.TrimSpace(os.Getenv("KMS_PROVIDER"))
	if name == "" {
		name = "local"
	}
	return Open(name, Options{AppSecret: appSecret})
}

func init() {
	Register("local", func(opts Options) (Provider, error) { return NewLocal(opts.AppSecret) })
}

type localProvider struct {
	active string
	keks   map[string][]byte
}

func NewLocal(appSecret string) (*localProvider, error) {
	keks, err := loadKEKs()
	if err != nil {
		return nil, err
	}
	active := strings.TrimSpace(os.Getenv("KMS_ACTIVE_KEY_ID"))
	if len(keks) == 0 {
		if appSecret == "" {
			return nil, ErrKeyUnavailable
		}
		sum := sha256.Sum256([]byte("chiron-settings:" + appSecret))
		keks = map[string][]byte{AppSecretKeyID: sum[:]}
		if active == "" {
			active = AppSecretKeyID
		}
	}
	if active == "" {
		if len(keks) == 1 {
			for id := range keks {
				active = id
			}
		} else {
			return nil, errors.New("kms: KMS_ACTIVE_KEY_ID is required when multiple KEKs are configured")
		}
	}
	if _, ok := keks[active]; !ok {
		return nil, fmt.Errorf("kms: active key id %q not found in KMS_KEK_KEYS", active)
	}
	return &localProvider{active: active, keks: keks}, nil
}

func NewLocalWithKEKs(active string, keks map[string][]byte) (Provider, error) {
	if len(keks) == 0 {
		return nil, ErrKeyUnavailable
	}
	if _, ok := keks[active]; !ok {
		return nil, fmt.Errorf("kms: active key id %q not found", active)
	}
	for id, k := range keks {
		if !keyIDPattern.MatchString(id) {
			return nil, fmt.Errorf("kms: invalid key id %q", id)
		}
		if len(k) != DataKeySize {
			return nil, fmt.Errorf("kms: key %q must be %d bytes", id, DataKeySize)
		}
	}
	return &localProvider{active: active, keks: keks}, nil
}

func loadKEKs() (map[string][]byte, error) {
	raw := os.Getenv("KMS_KEK_KEYS")
	if raw == "" {
		if path := os.Getenv("KMS_KEK_KEYS_FILE"); path != "" {
			if b, err := os.ReadFile(path); err == nil {
				raw = string(b)
			}
		}
	}
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	return ParseKEKs(raw)
}

func ParseKEKs(raw string) (map[string][]byte, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var decoded map[string]string
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return nil, fmt.Errorf("kms: parse KMS_KEK_KEYS: %w", err)
	}
	out := make(map[string][]byte, len(decoded))
	for id, b64 := range decoded {
		if !keyIDPattern.MatchString(id) {
			return nil, fmt.Errorf("kms: invalid key id %q", id)
		}
		key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
		if err != nil {
			return nil, fmt.Errorf("kms: key %q is not valid base64: %w", id, err)
		}
		if len(key) != DataKeySize {
			return nil, fmt.Errorf("kms: key %q must decode to %d bytes, got %d", id, DataKeySize, len(key))
		}
		out[id] = key
	}
	return out, nil
}

func (p *localProvider) Name() string        { return "local" }
func (p *localProvider) ActiveKeyID() string { return p.active }

func (p *localProvider) WrapKey(dek []byte) (string, []byte, error) {
	kek := p.keks[p.active]
	aead, err := aeadFor(kek)
	if err != nil {
		return "", nil, err
	}
	nonce := make([]byte, nonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", nil, err
	}
	wrapped := aead.Seal(nil, nonce, dek, nil)
	return p.active, append(nonce, wrapped...), nil
}

func (p *localProvider) UnwrapKey(keyID string, wrapped []byte) ([]byte, error) {
	kek, ok := p.keks[keyID]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownKeyID, keyID)
	}
	aead, err := aeadFor(kek)
	if err != nil {
		return nil, err
	}
	if len(wrapped) <= nonceSize {
		return nil, ErrInvalidCipher
	}
	nonce, sealed := wrapped[:nonceSize], wrapped[nonceSize:]
	dek, err := aead.Open(nil, nonce, sealed, nil)
	if err != nil {
		return nil, ErrInvalidCipher
	}
	if len(dek) != DataKeySize {
		return nil, ErrInvalidCipher
	}
	return dek, nil
}

type Envelope struct {
	provider Provider
}

func NewEnvelope(p Provider) *Envelope { return &Envelope{provider: p} }

func (e *Envelope) ActiveKeyID() string {
	if e == nil || e.provider == nil {
		return ""
	}
	return e.provider.ActiveKeyID()
}

func (e *Envelope) ProviderName() string {
	if e == nil || e.provider == nil {
		return ""
	}
	return e.provider.Name()
}

func (e *Envelope) Seal(plain []byte) (string, error) {
	if e == nil || e.provider == nil {
		return "", ErrKeyUnavailable
	}
	dek := make([]byte, DataKeySize)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return "", err
	}
	defer wipe(dek)

	keyID, wrappedDEK, err := e.provider.WrapKey(dek)
	if err != nil {
		return "", err
	}
	if !keyIDPattern.MatchString(keyID) {
		return "", fmt.Errorf("kms: invalid key id %q", keyID)
	}
	aead, err := aeadFor(dek)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, nonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nil, nonce, plain, nil)

	return VersionV2 + keyID + ":" +
		base64.StdEncoding.EncodeToString(wrappedDEK) + ":" +
		base64.StdEncoding.EncodeToString(append(nonce, sealed...)), nil
}

func (e *Envelope) Open(cipher string) ([]byte, error) {
	if e == nil || e.provider == nil {
		return nil, ErrKeyUnavailable
	}
	if !strings.HasPrefix(cipher, VersionV2) {
		return nil, ErrInvalidCipher
	}
	parts := strings.Split(strings.TrimPrefix(cipher, VersionV2), ":")
	if len(parts) != 3 {
		return nil, ErrInvalidCipher
	}
	keyID := parts[0]
	if !keyIDPattern.MatchString(keyID) {
		return nil, ErrInvalidCipher
	}
	wrappedDEK, err := base64.StdEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrInvalidCipher
	}
	body, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil || len(body) <= nonceSize {
		return nil, ErrInvalidCipher
	}
	dek, err := e.provider.UnwrapKey(keyID, wrappedDEK)
	if err != nil {
		return nil, err
	}
	defer wipe(dek)

	aead, err := aeadFor(dek)
	if err != nil {
		return nil, err
	}
	nonce, sealed := body[:nonceSize], body[nonceSize:]
	plain, err := aead.Open(nil, nonce, sealed, nil)
	if err != nil {
		return nil, ErrInvalidCipher
	}
	return plain, nil
}

func IsSealed(s string) bool { return strings.HasPrefix(s, VersionV2) }

func KeyID(cipher string) string {
	if !strings.HasPrefix(cipher, VersionV2) {
		return ""
	}
	rest := strings.TrimPrefix(cipher, VersionV2)
	i := strings.IndexByte(rest, ':')
	if i <= 0 {
		return ""
	}
	id := rest[:i]
	if !keyIDPattern.MatchString(id) {
		return ""
	}
	return id
}

func (e *Envelope) Rewrap(cipher string) (out string, changed bool, err error) {
	current := KeyID(cipher)
	if current == "" {
		return "", false, ErrInvalidCipher
	}
	if current == e.provider.ActiveKeyID() {
		return cipher, false, nil
	}
	plain, err := e.Open(cipher)
	if err != nil {
		return "", false, err
	}
	out, err = e.Seal(plain)
	if err != nil {
		return "", false, err
	}
	return out, true, nil
}

func aeadFor(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
