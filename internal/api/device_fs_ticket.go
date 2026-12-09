package api

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
)

const (
	deviceProofVersion = 1
	deviceTicketTTL    = 60 * time.Second
	deviceProofSkew    = 5 * time.Minute
)

func deviceProofMessage(deviceID string, issuedAt int64, nonce string) string {
	return strings.Join([]string{
		fmt.Sprintf("chiron-device-proof/v%d", deviceProofVersion),
		"device_id=" + deviceID,
		fmt.Sprintf("issued_at=%d", issuedAt),
		"nonce=" + nonce,
	}, "\n")
}

type deviceTicketRequest struct {
	DeviceID  string `json:"device_id"`
	Version   int    `json:"version"`
	Nonce     string `json:"nonce"`
	IssuedAt  int64  `json:"issued_at"`
	Signature string `json:"signature"`
	PublicKey string `json:"public_key"`
	KeyID     string `json:"key_id"`
}

type deviceTicket struct {
	tenant    string
	user      string
	device    string
	keyID     string
	expiresAt time.Time
	issuedAt  time.Time
}

type deviceTicketStore struct {
	mu       sync.Mutex
	tickets  map[string]deviceTicket
	bindings map[string]string
	now      func() time.Time
}

var deviceTicketSingleton = newDeviceTicketStore()

func newDeviceTicketStore() *deviceTicketStore {
	return &deviceTicketStore{
		tickets:  make(map[string]deviceTicket),
		bindings: make(map[string]string),
		now:      time.Now,
	}
}

func deviceTicketKey(tenant, user, device string) string {
	return tenant + "\x00" + user + "\x00" + device
}

func (s *deviceTicketStore) issue(t deviceTicket, ttl time.Duration) (string, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	for key, ticket := range s.tickets {
		if !ticket.expiresAt.After(now) {
			delete(s.tickets, key)
		}
	}

	bindingKey := deviceTicketKey(t.tenant, t.user, t.device)
	if bound, ok := s.bindings[bindingKey]; ok && bound != t.keyID {
		return "", time.Time{}
	}
	s.bindings[bindingKey] = t.keyID

	raw := make([]byte, 24)
	if _, err := readRand(raw); err != nil {
		return "", time.Time{}
	}
	value := base64.RawURLEncoding.EncodeToString(raw)
	t.issuedAt = now
	t.expiresAt = now.Add(ttl)
	s.tickets[value] = t
	return value, t.expiresAt
}

func (s *deviceTicketStore) consume(value string) (deviceTicket, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ticket, ok := s.tickets[value]
	if !ok {
		return deviceTicket{}, false
	}
	delete(s.tickets, value)
	if !ticket.expiresAt.After(s.now()) {
		return deviceTicket{}, false
	}
	return ticket, true
}

func (s *deviceTicketStore) boundKeyID(tenant, user, device string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bindings[deviceTicketKey(tenant, user, device)]
}

func verifyDeviceProof(req deviceTicketRequest, now time.Time) (string, error) {
	if req.Version != deviceProofVersion {
		return "", fmt.Errorf("unsupported device proof version %d", req.Version)
	}
	deviceID := strings.TrimSpace(req.DeviceID)
	if deviceID == "" {
		return "", fmt.Errorf("device_id required")
	}
	if strings.TrimSpace(req.Nonce) == "" {
		return "", fmt.Errorf("device proof nonce required")
	}
	if req.IssuedAt <= 0 {
		return "", fmt.Errorf("device proof issued_at required")
	}
	drift := now.Sub(time.UnixMilli(req.IssuedAt))
	if drift > deviceProofSkew || drift < -deviceProofSkew {
		return "", fmt.Errorf("device proof issued_at out of window")
	}
	pub, err := decodeEd25519PublicKey(req.PublicKey)
	if err != nil {
		return "", err
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.Signature))
	if err != nil {
		return "", fmt.Errorf("device proof signature is not base64")
	}
	if len(sig) != ed25519.SignatureSize {
		return "", fmt.Errorf("device proof signature has wrong length")
	}
	msg := deviceProofMessage(deviceID, req.IssuedAt, req.Nonce)
	if !ed25519.Verify(pub, []byte(msg), sig) {
		return "", fmt.Errorf("device proof signature mismatch")
	}

	keyID := strings.TrimSpace(req.KeyID)
	want := keyIDOf(pub)
	if keyID != "" && keyID != want {
		return "", fmt.Errorf("device proof key_id does not match public key")
	}
	return want, nil
}

func decodeEd25519PublicKey(encoded string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return nil, fmt.Errorf("device public_key is not base64")
	}
	const spkiPrefixLen = 12
	if len(raw) != spkiPrefixLen+ed25519.PublicKeySize {
		return nil, fmt.Errorf("device public_key has wrong length")
	}
	if hex.EncodeToString(raw[:spkiPrefixLen]) != "302a300506032b6570032100" {
		return nil, fmt.Errorf("device public_key is not an ed25519 spki key")
	}
	return ed25519.PublicKey(raw[spkiPrefixLen:]), nil
}

func keyIDOf(pub ed25519.PublicKey) string {
	spki := append([]byte{0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00}, pub...)
	sum := sha256.Sum256(spki)
	return hex.EncodeToString(sum[:16])
}

func DeviceFSTicketHandler(store *deviceTicketStore, authenticator *auth.Authenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil || authenticator == nil {
			JSON(w, http.StatusServiceUnavailable, APIResponse{Success: false, Error: "device bridge unavailable"})
			return
		}
		token := bearerToken(r)
		if token == "" {
			Unauthorized(w, "missing token")
			return
		}
		claims, err := authenticator.ValidateToken(token)
		if err != nil {
			Unauthorized(w, err.Error())
			return
		}
		var body deviceTicketRequest
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
		body.DeviceID = strings.TrimSpace(body.DeviceID)
		if body.DeviceID == "" {
			BadRequest(w, "device_id required")
			return
		}

		keyID, err := verifyDeviceProof(body, time.Now())
		if err != nil {
			slog.Warn("device ticket proof rejected", "device", body.DeviceID, "error", err)
			Unauthorized(w, "device proof rejected")
			return
		}

		ticket, expiresAt := store.issue(deviceTicket{
			tenant: smTenant(claims),
			user:   claims.UserID,
			device: body.DeviceID,
			keyID:  keyID,
		}, deviceTicketTTL)
		if ticket == "" {
			JSON(w, http.StatusForbidden, APIResponse{
				Success: false, Code: CodeForbidden,
				Error: "device key does not match the registered device identity",
			})
			return
		}
		OK(w, map[string]interface{}{
			"ticket":     ticket,
			"expires_in": int(deviceTicketTTL.Seconds()),
			"expires_at": expiresAt.Unix(),
			"protocol":   deviceFSProtocolVersion,
		})
	}
}

var readRand = rand.Read

func bearerToken(r *http.Request) string {
	raw := strings.TrimSpace(r.Header.Get("Authorization"))
	if raw == "" {
		return ""
	}
	if idx := strings.IndexByte(raw, ' '); idx > 0 {
		if strings.EqualFold(raw[:idx], "bearer") {
			return strings.TrimSpace(raw[idx+1:])
		}
		return ""
	}
	return ""
}
