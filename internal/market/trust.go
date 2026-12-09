package market

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrExternalSourceDisabled = errors.New(
		"external market sources are disabled: set MARKET_REMOTE_ENABLED=true to allow them")
	ErrManifestUnavailable      = errors.New("market item has no manifest_url")
	ErrManifestDigestMissing    = errors.New("manifest sha256 is required")
	ErrManifestDigestMismatch   = errors.New("manifest sha256 mismatch")
	ErrManifestUnsigned         = errors.New("manifest signature is required")
	ErrTrustRootMissing         = errors.New("no trusted signing keys configured (MARKET_TRUSTED_KEYS)")
	ErrManifestSignatureInvalid = errors.New("manifest signature is invalid")
	ErrManifestFetchFailed      = errors.New("manifest fetch failed")
)

type Verification struct {
	Verified       bool   `json:"verified"`
	ManifestSHA256 string `json:"manifest_sha256,omitempty"`
	KeyID          string `json:"signature_key_id,omitempty"`
	Signed         bool   `json:"signed,omitempty"`
}

type TrustPolicy struct {
	ExternalEnabled  bool
	RequireSignature bool
	TrustedKeys      map[string]ed25519.PublicKey
}

type Verifier interface {
	Verify(ctx context.Context, item Item) (Item, Verification, error)
}

type ManifestVerifier struct {
	docs   DocumentFetcher
	policy TrustPolicy
}

func NewTrustVerifier(docs DocumentFetcher, policy TrustPolicy) *ManifestVerifier {
	return &ManifestVerifier{docs: docs, policy: policy}
}

func (v *ManifestVerifier) Verify(ctx context.Context, item Item) (Item, Verification, error) {
	if item.Source == SourceBuiltin {
		return item, Verification{}, nil
	}
	if !v.policy.ExternalEnabled {
		return item, Verification{}, ErrExternalSourceDisabled
	}
	if strings.TrimSpace(item.ManifestURL) == "" {
		return item, Verification{}, ErrManifestUnavailable
	}
	if strings.TrimSpace(item.SHA256) == "" {
		return item, Verification{}, ErrManifestDigestMissing
	}
	if item.Signature == nil && v.policy.RequireSignature {
		return item, Verification{}, ErrManifestUnsigned
	}
	if v.docs == nil {
		return item, Verification{}, fmt.Errorf("%w: document fetcher unavailable", ErrManifestFetchFailed)
	}

	raw, err := v.docs.FetchDocument(ctx, item.ManifestURL, MaxDocumentBytes)
	if err != nil {
		return item, Verification{}, fmt.Errorf("%w: %v", ErrManifestFetchFailed, err)
	}

	ver, err := VerifyManifestBytes(raw, item, v.policy)
	if err != nil {
		return item, Verification{}, err
	}

	out := item
	out.Payload = raw
	return out, ver, nil
}

func VerifyManifestBytes(raw []byte, item Item, policy TrustPolicy) (Verification, error) {
	want := strings.ToLower(strings.TrimSpace(item.SHA256))
	if want == "" {
		return Verification{}, ErrManifestDigestMissing
	}
	wantRaw, err := hex.DecodeString(want)
	if err != nil || len(wantRaw) != sha256.Size {
		return Verification{}, fmt.Errorf("%w: sha256 must be 64 hex characters", ErrManifestDigestMissing)
	}

	digest := sha256.Sum256(raw)
	if subtle.ConstantTimeCompare(digest[:], wantRaw) != 1 {
		return Verification{}, fmt.Errorf("%w: got %s", ErrManifestDigestMismatch, hex.EncodeToString(digest[:]))
	}

	ver := Verification{Verified: true, ManifestSHA256: hex.EncodeToString(digest[:])}
	sig := item.Signature
	if sig == nil {
		if policy.RequireSignature {
			return Verification{}, ErrManifestUnsigned
		}
		return ver, nil
	}
	if len(policy.TrustedKeys) == 0 {
		return Verification{}, ErrTrustRootMissing
	}
	pub, ok := policy.TrustedKeys[strings.TrimSpace(sig.KeyID)]
	if !ok {
		return Verification{}, fmt.Errorf("%w: unknown key_id %q", ErrManifestSignatureInvalid, sig.KeyID)
	}
	sigRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sig.Value))
	if err != nil {
		return Verification{}, fmt.Errorf("%w: signature is not valid base64", ErrManifestSignatureInvalid)
	}
	if len(sigRaw) != ed25519.SignatureSize || !ed25519.Verify(pub, digest[:], sigRaw) {
		return Verification{}, ErrManifestSignatureInvalid
	}
	ver.Signed, ver.KeyID = true, strings.TrimSpace(sig.KeyID)
	return ver, nil
}

func ParseTrustedKeys(in map[string]string) map[string]ed25519.PublicKey {
	return parseTrustedKeys(in)
}
