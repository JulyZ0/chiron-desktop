package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Bind 整体替换一个作用域的绑定。
//
// position 按数组顺序写入，客户端不需要自己算；kind 重复、版本既不在
// 清单也没安装时整体拒绝，避免留下半套绑定。
func (s *Service) Bind(ctx context.Context, scope Scope, bindings []Binding) error {
	if s.Store == nil {
		return ErrNoStore
	}
	if strings.TrimSpace(scope.Kind) == "" {
		return errors.New("scope_kind 不能为空")
	}
	seen := make(map[string]bool, len(bindings))
	normalized := make([]Binding, 0, len(bindings))
	for index, binding := range bindings {
		binding.Kind = strings.TrimSpace(binding.Kind)
		binding.Version = strings.TrimSpace(binding.Version)
		if binding.Kind == "" || binding.Version == "" {
			return fmt.Errorf("第 %d 条绑定缺少 kind/version", index+1)
		}
		if seen[binding.Kind] {
			return fmt.Errorf("kind %s 重复绑定", binding.Kind)
		}
		seen[binding.Kind] = true
		if _, inManifest := s.Index.Find(binding.Kind, binding.Version); !inManifest {
			_, installed, err := s.Store.InstallByKey(ctx, binding.Kind, binding.Version, s.Platform)
			if err != nil {
				return err
			}
			if !installed {
				return fmt.Errorf("%w: %s@%s", ErrNotInManifest, binding.Kind, binding.Version)
			}
		}
		binding.Position = index
		normalized = append(normalized, binding)
	}
	return s.Store.ReplaceBindings(ctx, scope, normalized)
}

// Bindings 返回某个作用域的绑定（不回溯）。
func (s *Service) Bindings(ctx context.Context, scope Scope) ([]Binding, error) {
	if s.Store == nil {
		return nil, ErrNoStore
	}
	return s.Store.Bindings(ctx, scope)
}

// Catalog 合并清单、已安装项与策略，给管理 API/UI 用。
func (s *Service) Catalog(ctx context.Context) ([]CatalogEntry, error) {
	if s.Store == nil {
		return nil, ErrNoStore
	}
	installs, err := s.Store.Installs(ctx)
	if err != nil {
		return nil, err
	}
	summaries := make([]InstalledSummary, 0, len(installs))
	for _, install := range installs {
		summary := InstalledSummary{
			ID:              install.ID,
			Kind:            install.Kind,
			Version:         install.Version,
			Platform:        install.Platform,
			Status:          install.Status,
			Backend:         install.Backend,
			SizeOnDiskBytes: install.SizeOnDiskBytes,
			Error:           install.Error,
		}
		if install.LastUsedAt != nil {
			summary.LastUsedAt = install.LastUsedAt.Format(time.RFC3339)
		}
		if install.VerifiedAt != nil {
			summary.VerifiedAt = install.VerifiedAt.Format(time.RFC3339)
		}
		summaries = append(summaries, summary)
	}
	policy := make(map[string]string, len(s.Index.Runtimes))
	for _, record := range s.Index.Runtimes {
		state, err := s.Store.PolicyState(ctx, s.TenantID, record.Kind, record.Version)
		if err != nil {
			return nil, err
		}
		if state != "" {
			policy[record.Kind+"@"+record.Version] = state
		}
	}
	return BuildCatalog(s.Index, summaries, policy), nil
}

// Components 返回某个安装的子组件。
func (s *Service) Components(ctx context.Context, installID string) ([]Component, error) {
	if s.Store == nil {
		return nil, ErrNoStore
	}
	installs, err := s.Store.Installs(ctx)
	if err != nil {
		return nil, err
	}
	install, ok := findInstall(installs, installID)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrInstallNotFound, installID)
	}
	return s.Store.Components(ctx, install.Kind, install.Version)
}

// Snapshots 返回环境快照列表。
func (s *Service) Snapshots(ctx context.Context) ([]Snapshot, error) {
	if s.Store == nil {
		return nil, ErrNoStore
	}
	return s.Store.Snapshots(ctx)
}
