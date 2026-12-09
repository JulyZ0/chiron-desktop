package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

var (
	ErrStateInvalid = errors.New("invalid sso state")
	ErrStateExpired = errors.New("sso state expired")
)

type StatePayload struct {
	ProviderID string `json:"p"`
	Nonce      string `json:"n"`
	ExpiresAt  int64  `json:"e"`
	Mode       string `json:"m,omitempty"`
	UID        string `json:"u,omitempty"`
}

const (
	StateModeLogin = "login"
	StateModeBind  = "bind"
)

type StateCodec struct {
	key []byte
	ttl time.Duration
	now func() time.Time
}

func NewStateCodec(key []byte, ttl time.Duration) *StateCodec {
	return NewStateCodecWithClock(key, ttl, time.Now)
}

func NewStateCodecWithClock(key []byte, ttl time.Duration, now func() time.Time) *StateCodec {
	return &StateCodec{key: key, ttl: ttl, now: now}
}

func (c *StateCodec) Issue(providerID, nonce string) (string, error) {
	return c.IssueMode(providerID, nonce, StateModeLogin, "")
}

func (c *StateCodec) IssueMode(providerID, nonce, mode, uid string) (string, error) {
	if providerID == "" || nonce == "" {
		return "", errors.New("state codec: providerID and nonce are required")
	}
	switch mode {
	case StateModeLogin:
		uid = ""
	case StateModeBind:
		if uid == "" {
			return "", errors.New("state codec: bind mode requires uid")
		}
	default:
		return "", errors.New("state codec: unknown mode " + mode)
	}
	payload := StatePayload{
		ProviderID: providerID,
		Nonce:      nonce,
		ExpiresAt:  c.now().Add(c.ttl).Unix(),
		Mode:       mode,
		UID:        uid,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(raw)
	return body + "." + c.sign(body), nil
}

func (c *StateCodec) Verify(state string) (*StatePayload, error) {
	body, sig, found := cutState(state)
	if !found {
		return nil, ErrStateInvalid
	}
	if !hmac.Equal([]byte(sig), []byte(c.sign(body))) {
		return nil, ErrStateInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return nil, ErrStateInvalid
	}
	var payload StatePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, ErrStateInvalid
	}
	if payload.ProviderID == "" || payload.Nonce == "" {
		return nil, ErrStateInvalid
	}
	if c.now().Unix() > payload.ExpiresAt {
		return nil, ErrStateExpired
	}
	return &payload, nil
}

func cutState(state string) (body, sig string, found bool) {
	for i := len(state) - 1; i >= 0; i-- {
		if state[i] == '.' {
			return state[:i], state[i+1:], true
		}
	}
	return "", "", false
}

func (c *StateCodec) sign(body string) string {
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte(body))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func RandomNonce() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

type OIDCProviderConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	Scopes       []string
	RedirectURL  string

	Protocol     string
	ProviderType string
	AuthURL      string
	TokenURL     string
	UserinfoURL  string
	Extra        map[string]string
}

type IDTokenResult struct {
	Subject   string
	Email     string
	Roles     []string
	Name      string
	AvatarURL string
	Phone     string
}

type OIDCExchanger interface {
	AuthURL(ctx context.Context, p *OIDCProviderConfig, state, nonce string) (string, error)
	ExchangeAndVerify(ctx context.Context, p *OIDCProviderConfig, code, expectedNonce string) (*IDTokenResult, error)
}

type RemoteOIDCExchanger struct {
	mu        sync.Mutex
	providers map[string]*gooidc.Provider
}

func NewRemoteOIDCExchanger() *RemoteOIDCExchanger {
	return &RemoteOIDCExchanger{providers: make(map[string]*gooidc.Provider)}
}

func (e *RemoteOIDCExchanger) discover(ctx context.Context, p *OIDCProviderConfig) (*gooidc.Provider, *oauth2.Config, error) {
	e.mu.Lock()
	provider, ok := e.providers[p.Issuer]
	e.mu.Unlock()
	if !ok {
		var err error
		provider, err = gooidc.NewProvider(ctx, p.Issuer)
		if err != nil {
			return nil, nil, fmt.Errorf("oidc discovery %s: %w", p.Issuer, err)
		}
		e.mu.Lock()
		e.providers[p.Issuer] = provider
		e.mu.Unlock()
	}
	scopes := p.Scopes
	if len(scopes) == 0 {
		scopes = []string{gooidc.ScopeOpenID, "email", "profile"}
	}
	cfg := &oauth2.Config{
		ClientID:     p.ClientID,
		ClientSecret: p.ClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  p.RedirectURL,
		Scopes:       scopes,
	}
	return provider, cfg, nil
}

func (e *RemoteOIDCExchanger) AuthURL(ctx context.Context, p *OIDCProviderConfig, state, nonce string) (string, error) {
	_, cfg, err := e.discover(ctx, p)
	if err != nil {
		return "", err
	}
	return cfg.AuthCodeURL(state, gooidc.Nonce(nonce)), nil
}

func (e *RemoteOIDCExchanger) ExchangeAndVerify(ctx context.Context, p *OIDCProviderConfig, code, expectedNonce string) (*IDTokenResult, error) {
	provider, cfg, err := e.discover(ctx, p)
	if err != nil {
		return nil, err
	}
	token, err := cfg.Exchange(ctx, code)
	if err != nil {
		return nil, fmt.Errorf("oidc exchange: %w", err)
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		return nil, errors.New("oidc: id_token missing in token response")
	}
	idToken, err := provider.Verifier(&gooidc.Config{ClientID: p.ClientID}).Verify(ctx, rawIDToken)
	if err != nil {
		return nil, fmt.Errorf("oidc verify id_token: %w", err)
	}
	if idToken.Nonce != expectedNonce {
		return nil, errors.New("oidc: id_token nonce mismatch")
	}

	result := &IDTokenResult{Subject: idToken.Subject}
	var claims struct {
		Email string `json:"email"`
		Roles any    `json:"roles"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return nil, fmt.Errorf("oidc parse claims: %w", err)
	}
	result.Email = claims.Email
	result.Roles = normalizeRolesClaim(claims.Roles)
	return result, nil
}

func normalizeRolesClaim(v any) []string {
	switch val := v.(type) {
	case string:
		if val == "" {
			return nil
		}
		return []string{val}
	case []any:
		out := make([]string, 0, len(val))
		for _, item := range val {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		sort.Strings(out)
		return out
	default:
		return nil
	}
}
