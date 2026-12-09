package market

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

type InstalledRecord struct {
	Source    string         `json:"source"`
	Kind      Kind           `json:"kind"`
	MarketID  string         `json:"id"`
	Ref       map[string]any `json:"ref"`
	Enabled   bool           `json:"enabled"`
	CreatedAt time.Time      `json:"installed_at"`
}

type InstallStore interface {
	List(ctx context.Context, tenantID, userID string, kind Kind) ([]InstalledRecord, error)
	Get(ctx context.Context, tenantID, userID string, rec InstalledRecord) (InstalledRecord, bool, error)
	Upsert(ctx context.Context, tenantID, userID string, rec InstalledRecord) error
	Delete(ctx context.Context, tenantID, userID string, source string, kind Kind, marketID string) error
}

type Installer interface {
	Install(ctx context.Context, item Item, env map[string]string) (ref map[string]any, err error)
	Uninstall(ctx context.Context, item Item, ref map[string]any) error
}

type Updater interface {
	Update(ctx context.Context, item Item, ref map[string]any) (newRef map[string]any, err error)
}

type Enabler interface {
	SetEnabled(ctx context.Context, item Item, ref map[string]any, enabled bool) error
}

type InstallOptions struct {
	AllowRemoteMCP bool
	Verifier       Verifier
	EnableCheck    EnableCheck
}

type EnableCheck func(ctx context.Context, item Item, ref map[string]any) error

var (
	ErrRemoteMCPForbidden = errors.New(
		"external mcp install is disabled: set MARKET_ALLOW_REMOTE_MCP=true to allow it")
	ErrInstallerUnavailable = errors.New("no installer registered for kind")
	ErrBadRequest           = errors.New("invalid install request")
	ErrUpdateUnavailable    = errors.New("installer does not support in-place update")
	ErrNotInstalled         = errors.New("market item is not installed")
	ErrEnableDenied         = errors.New("market content is not authorized to run yet")
)

type Result struct {
	Source           string         `json:"source"`
	Kind             Kind           `json:"kind"`
	ID               string         `json:"id"`
	Ref              map[string]any `json:"ref"`
	Enabled          bool           `json:"enabled"`
	RequiresApproval bool           `json:"requires_approval"`
	AlreadyInstalled bool           `json:"already_installed,omitempty"`
	Updated          bool           `json:"updated,omitempty"`
}

type InstallService struct {
	store      InstallStore
	installers map[Kind]Installer
	opts       InstallOptions
}

func NewInstallService(store InstallStore, installers map[Kind]Installer, opts InstallOptions) *InstallService {
	m := make(map[Kind]Installer, len(installers))
	for k, v := range installers {
		if v != nil {
			m[k] = v
		}
	}
	return &InstallService{store: store, installers: m, opts: opts}
}

func requiresApproval(item Item, external bool) bool {
	if item.Kind == KindMCP && external {
		return true
	}
	return item.Requires.Approval
}

func installKeyError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadRequest, fmt.Sprintf(format, args...))
}

func (s *InstallService) Install(ctx context.Context, tenantID, userID string, item Item, env map[string]string) (Result, error) {
	kind, err := ParseKind(string(item.Kind))
	if err != nil {
		return Result{}, installKeyError("%v", err)
	}
	if item.Source == "" {
		return Result{}, installKeyError("source is required")
	}
	if item.ID == "" {
		return Result{}, installKeyError("id is required")
	}

	external := item.Source != SourceBuiltin
	if kind == KindMCP && external && !s.opts.AllowRemoteMCP {
		return Result{}, ErrRemoteMCPForbidden
	}
	inst, ok := s.installers[kind]
	if !ok {
		return Result{}, fmt.Errorf("%w: %s", ErrInstallerUnavailable, kind)
	}
	if s.store == nil {
		return Result{}, errors.New("install store unavailable")
	}

	item, verification, verr := s.verify(ctx, item)
	if verr != nil {
		return Result{}, verr
	}

	probe := InstalledRecord{Source: item.Source, Kind: kind, MarketID: item.ID}
	existing, found, err := s.store.Get(ctx, tenantID, userID, probe)
	if err != nil {
		return Result{}, err
	}
	if found {
		if needsUpdate(existing, verification) {
			up, ok := inst.(Updater)
			if !ok {
				return Result{}, fmt.Errorf("%w: %s", ErrUpdateUnavailable, kind)
			}
			newRef, uerr := up.Update(ctx, item, nonNilRef(existing.Ref))
			if uerr != nil {
				return Result{}, uerr
			}
			updated := InstalledRecord{
				Source:    existing.Source,
				Kind:      existing.Kind,
				MarketID:  existing.MarketID,
				Ref:       mergeVerification(newRef, verification),
				Enabled:   false,
				CreatedAt: existing.CreatedAt,
			}
			if err := s.store.Upsert(ctx, tenantID, userID, updated); err != nil {
				return Result{}, err
			}
			return Result{
				Source:           updated.Source,
				Kind:             updated.Kind,
				ID:               updated.MarketID,
				Ref:              updated.Ref,
				Enabled:          false,
				RequiresApproval: requiresApproval(item, external),
				Updated:          true,
			}, nil
		}
		return Result{
			Source:           existing.Source,
			Kind:             existing.Kind,
			ID:               existing.MarketID,
			Ref:              nonNilRef(existing.Ref),
			Enabled:          existing.Enabled,
			RequiresApproval: requiresApproval(item, external),
			AlreadyInstalled: true,
		}, nil
	}

	ref, err := inst.Install(ctx, item, env)
	if err != nil {
		return Result{}, err
	}
	ref = mergeVerification(ref, verification)

	rec := InstalledRecord{
		Source:    item.Source,
		Kind:      kind,
		MarketID:  item.ID,
		Ref:       nonNilRef(ref),
		Enabled:   !external,
		CreatedAt: time.Now().UTC(),
	}
	if err := s.store.Upsert(ctx, tenantID, userID, rec); err != nil {
		return Result{}, err
	}

	return Result{
		Source:           rec.Source,
		Kind:             rec.Kind,
		ID:               rec.MarketID,
		Ref:              rec.Ref,
		Enabled:          rec.Enabled,
		RequiresApproval: requiresApproval(item, external),
	}, nil
}

func (s *InstallService) Uninstall(ctx context.Context, tenantID, userID, source string, kind Kind, id string, item *Item) error {
	k, err := ParseKind(string(kind))
	if err != nil {
		return installKeyError("%v", err)
	}
	if source == "" || id == "" {
		return installKeyError("source and id are required")
	}
	if s.store == nil {
		return errors.New("install store unavailable")
	}

	probe := InstalledRecord{Source: source, Kind: k, MarketID: id}
	existing, found, err := s.store.Get(ctx, tenantID, userID, probe)
	if err != nil {
		return err
	}
	if !found {
		return s.store.Delete(ctx, tenantID, userID, source, k, id)
	}

	upstream := Item{Kind: k, ID: id, Source: source}
	if item != nil {
		upstream = *item
	} else {
		upstream.Name = refString(existing.Ref, "name")
	}
	if inst, ok := s.installers[k]; ok {
		if err := inst.Uninstall(ctx, upstream, nonNilRef(existing.Ref)); err != nil {
			return err
		}
	} else {
		slog.Warn("market uninstall: no installer for kind, dropping record only",
			"kind", string(k), "source", source, "id", id)
	}
	return s.store.Delete(ctx, tenantID, userID, source, k, id)
}

func (s *InstallService) SetEnabled(ctx context.Context, tenantID, userID string, item Item, enabled bool) (Result, error) {
	k, err := ParseKind(string(item.Kind))
	if err != nil {
		return Result{}, installKeyError("%v", err)
	}
	if item.Source == "" || item.ID == "" {
		return Result{}, installKeyError("source and id are required")
	}
	if s.store == nil {
		return Result{}, errors.New("install store unavailable")
	}

	probe := InstalledRecord{Source: item.Source, Kind: k, MarketID: item.ID}
	existing, found, err := s.store.Get(ctx, tenantID, userID, probe)
	if err != nil {
		return Result{}, err
	}
	if !found {
		return Result{}, fmt.Errorf("%w: %s/%s", ErrNotInstalled, item.Source, item.ID)
	}
	if existing.Enabled == enabled {
		return Result{
			Source:           existing.Source,
			Kind:             existing.Kind,
			ID:               existing.MarketID,
			Ref:              nonNilRef(existing.Ref),
			Enabled:          existing.Enabled,
			RequiresApproval: requiresApproval(item, item.Source != SourceBuiltin),
		}, nil
	}

	external := item.Source != SourceBuiltin
	ref := nonNilRef(existing.Ref)
	item.Kind, item.Source, item.ID = k, existing.Source, existing.MarketID

	if enabled {
		item, ref, err = s.prepareEnable(ctx, item, ref, external)
		if err != nil {
			return Result{}, err
		}
	}

	if enabled && k == KindMCP && external && !s.opts.AllowRemoteMCP {
		return Result{}, ErrRemoteMCPForbidden
	}

	if inst, ok := s.installers[k]; ok {
		if en, ok := inst.(Enabler); ok {
			if err := en.SetEnabled(ctx, item, ref, enabled); err != nil {
				return Result{}, err
			}
		}
	}

	existing.Enabled = enabled
	existing.Ref = ref
	if err := s.store.Upsert(ctx, tenantID, userID, existing); err != nil {
		return Result{}, err
	}
	return Result{
		Source:           existing.Source,
		Kind:             existing.Kind,
		ID:               existing.MarketID,
		Ref:              ref,
		Enabled:          enabled,
		RequiresApproval: requiresApproval(item, external),
	}, nil
}

func (s *InstallService) prepareEnable(ctx context.Context, item Item, ref map[string]any, external bool) (Item, map[string]any, error) {
	if external && s.opts.Verifier != nil {
		verified, verification, err := s.opts.Verifier.Verify(ctx, item)
		if err != nil {
			return item, ref, err
		}
		item, ref = verified, mergeVerification(ref, verification)
	}
	if s.opts.EnableCheck != nil {
		if err := s.opts.EnableCheck(ctx, item, ref); err != nil {
			return item, ref, err
		}
	}
	return item, ref, nil
}

func (s *InstallService) List(ctx context.Context, tenantID, userID string, kind Kind) ([]InstalledRecord, error) {
	if kind != "" {
		k, err := ParseKind(string(kind))
		if err != nil {
			return nil, installKeyError("%v", err)
		}
		kind = k
	}
	if s.store == nil {
		return nil, errors.New("install store unavailable")
	}
	return s.store.List(ctx, tenantID, userID, kind)
}

func nonNilRef(ref map[string]any) map[string]any {
	if ref == nil {
		return map[string]any{}
	}
	return ref
}

func refString(ref map[string]any, key string) string {
	if ref == nil {
		return ""
	}
	if v, ok := ref[key].(string); ok {
		return v
	}
	return ""
}

func (s *InstallService) verify(ctx context.Context, item Item) (Item, Verification, error) {
	if s.opts.Verifier == nil {
		return item, Verification{}, nil
	}
	return s.opts.Verifier.Verify(ctx, item)
}

func needsUpdate(existing InstalledRecord, verification Verification) bool {
	if !verification.Verified || verification.ManifestSHA256 == "" {
		return false
	}
	recorded := refString(existing.Ref, "manifest_sha256")
	return !strings.EqualFold(recorded, verification.ManifestSHA256)
}

func mergeVerification(ref map[string]any, verification Verification) map[string]any {
	out := nonNilRef(ref)
	if !verification.Verified {
		return out
	}
	out["manifest_verified"] = true
	out["manifest_sha256"] = verification.ManifestSHA256
	if verification.KeyID != "" {
		out["signature_key_id"] = verification.KeyID
	}
	return out
}
