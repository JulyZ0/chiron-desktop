package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// Resolved 是一次作用域解析的结果。Env["PATH"] 只含受管目录，
// 由 EnvProvider 负责拼到原始 PATH 前面。
type Resolved struct {
	Env      map[string]string
	Sources  []string
	Missing  []string
	Entries  map[string]string
	Versions map[string]string
}

// Resolve 按 scope 回退（workspace → project-root → global）解析绑定，
// 生成受管 PATH 与声明的环境变量。
func (s *Service) Resolve(ctx context.Context, scope Scope) (Resolved, error) {
	resolved := Resolved{
		Env:      map[string]string{},
		Entries:  map[string]string{},
		Versions: map[string]string{},
	}
	if s.Store == nil {
		return resolved, nil
	}
	bindings, err := s.resolveBindings(ctx, scope)
	if err != nil {
		return Resolved{}, err
	}
	var pathDirs []string
	for _, binding := range bindings {
		install, found, lookupErr := s.Store.InstallByKey(ctx, binding.Kind, binding.Version, s.Platform)
		if lookupErr != nil {
			return Resolved{}, lookupErr
		}
		if !found || install.Status == "broken" || install.Status == "installing" {
			resolved.Missing = append(resolved.Missing, binding.Kind+"@"+binding.Version)
			continue
		}
		record, inIndex := s.Index.Find(binding.Kind, binding.Version)
		dirs := []string{"."}
		if inIndex {
			dirs = record.PathDirsOrDot()
		}
		for _, dir := range dirs {
			pathDirs = append(pathDirs, filepath.Join(install.RootPath, filepath.FromSlash(dir)))
		}
		if inIndex {
			for key, value := range record.EnvFor(install.RootPath) {
				resolved.Env[key] = value
			}
		}
		resolved.Entries[binding.Kind] = install.EntryPath
		resolved.Versions[binding.Kind] = binding.Version
		resolved.Sources = append(resolved.Sources, binding.Kind+"@"+binding.Version)
		for name, raw := range binding.Components {
			version, ok := raw.(string)
			if !ok || strings.TrimSpace(version) == "" {
				continue
			}
			component, found, componentErr := s.Store.ComponentByKey(ctx, binding.Kind, name, version)
			if componentErr != nil {
				return Resolved{}, componentErr
			}
			if !found {
				resolved.Missing = append(resolved.Missing, binding.Kind+"/"+name+"@"+version)
				continue
			}
			pathDirs = append(pathDirs, component.RootPath)
		}
	}
	if len(pathDirs) > 0 {
		// 逆序前插：position 越大越靠前（后声明的覆盖先声明的）。
		managed := make([]string, 0, len(pathDirs))
		for i := len(pathDirs) - 1; i >= 0; i-- {
			managed = append(managed, pathDirs[i])
		}
		resolved.Env["PATH"] = strings.Join(managed, string(os.PathListSeparator))
	}
	return resolved, nil
}

// resolveBindings 只取最近一层有绑定的作用域，不跨层合并。
func (s *Service) resolveBindings(ctx context.Context, scope Scope) ([]Binding, error) {
	chain := []Scope{scope}
	switch scope.Kind {
	case ScopeWorkspace:
		chain = append(chain,
			Scope{Kind: ScopeProjectRoot, ID: scope.ID},
			Scope{Kind: ScopeGlobal, ID: ""},
		)
	case ScopeProjectRoot:
		chain = append(chain, Scope{Kind: ScopeGlobal, ID: ""})
	}
	for _, candidate := range chain {
		bindings, err := s.Store.Bindings(ctx, candidate)
		if err != nil {
			return nil, err
		}
		if len(bindings) > 0 {
			return bindings, nil
		}
	}
	return nil, nil
}

// ResolveInterpreter 给 execute_python / run_code 用：
// 先按 workspace 绑定解析；没有绑定时回落到该 kind 最新安装的版本。
func (s *Service) ResolveInterpreter(ctx context.Context, workspace, kind string) (string, string, bool) {
	if s.Store == nil {
		return "", "", false
	}
	resolved, err := s.Resolve(ctx, Scope{Kind: ScopeWorkspace, ID: workspace})
	if err == nil {
		if entry := resolved.Entries[kind]; entry != "" {
			return entry, "managed:" + resolved.Versions[kind], true
		}
	}
	installs, err := s.Store.Installs(ctx)
	if err != nil {
		return "", "", false
	}
	var best Install
	for _, install := range installs {
		if install.Kind != kind {
			continue
		}
		if install.Status != "installed" && install.Status != "verified" {
			continue
		}
		if best.ID == "" || install.InstalledAt.After(best.InstalledAt) {
			best = install
		}
	}
	if best.ID == "" {
		return "", "", false
	}
	return best.EntryPath, "managed:" + best.Version, true
}
