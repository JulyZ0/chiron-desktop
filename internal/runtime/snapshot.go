package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

type snapshotRuntime struct {
	Kind      string `json:"kind"`
	Version   string `json:"version"`
	EntryPath string `json:"entry_path"`
}

type snapshotComponent struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Version string `json:"version"`
}

// snapshotPayload 是参与 hash 的稳定部分；generated_at 不参与，
// 否则同一绑定每次生成都会得到不同 hash，无法比对。
type snapshotPayload struct {
	Schema     int                 `json:"schema"`
	Scope      Scope               `json:"scope"`
	Runtimes   []snapshotRuntime   `json:"runtimes"`
	Components []snapshotComponent `json:"components"`
}

type snapshotDocument struct {
	snapshotPayload
	GeneratedAt string `json:"generated_at"`
}

func (s *Service) buildSnapshot(ctx context.Context, scope Scope) (snapshotPayload, error) {
	payload := snapshotPayload{
		Schema:     1,
		Scope:      scope,
		Runtimes:   []snapshotRuntime{},
		Components: []snapshotComponent{},
	}
	resolved, err := s.Resolve(ctx, scope)
	if err != nil {
		return payload, err
	}
	for _, source := range resolved.Sources {
		kind, version, ok := strings.Cut(source, "@")
		if !ok {
			continue
		}
		payload.Runtimes = append(payload.Runtimes, snapshotRuntime{
			Kind:      kind,
			Version:   version,
			EntryPath: resolved.Entries[kind],
		})
	}
	bindings, err := s.resolveBindings(ctx, scope)
	if err != nil {
		return payload, err
	}
	for _, binding := range bindings {
		for name, raw := range binding.Components {
			version, ok := raw.(string)
			if !ok || strings.TrimSpace(version) == "" {
				continue
			}
			payload.Components = append(payload.Components, snapshotComponent{
				Kind: binding.Kind, Name: name, Version: version,
			})
		}
	}
	return payload, nil
}

func snapshotHash(payload snapshotPayload) (string, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// Snapshot 生成并保存一个作用域的环境快照。
func (s *Service) Snapshot(ctx context.Context, scope Scope) (Snapshot, error) {
	if s.Store == nil {
		return Snapshot{}, ErrNoStore
	}
	payload, err := s.buildSnapshot(ctx, scope)
	if err != nil {
		return Snapshot{}, err
	}
	hash, err := snapshotHash(payload)
	if err != nil {
		return Snapshot{}, err
	}
	document := snapshotDocument{
		snapshotPayload: payload,
		GeneratedAt:     s.now().UTC().Format(time.RFC3339),
	}
	data, err := json.Marshal(document)
	if err != nil {
		return Snapshot{}, err
	}
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		return Snapshot{}, err
	}
	record := Snapshot{
		ID:        s.newID(),
		ScopeKind: scope.Kind,
		ScopeID:   scope.ID,
		Manifest:  manifest,
		Hash:      hash,
		CreatedAt: s.now(),
	}
	if err := s.Store.SaveSnapshot(ctx, record); err != nil {
		return Snapshot{}, err
	}
	return record, nil
}

// SnapshotCurrentHash 重新计算当前绑定对应的 hash，用于比对快照是否过期。
func (s *Service) SnapshotCurrentHash(ctx context.Context, scope Scope) (string, error) {
	payload, err := s.buildSnapshot(ctx, scope)
	if err != nil {
		return "", err
	}
	return snapshotHash(payload)
}
