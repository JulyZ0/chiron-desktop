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
	// SharedDirs 是本轮解析里只读共享的目录（如 GOMODCACHE），
	// 供快照/诊断展示，不参与 PATH。
	SharedDirs []string
}

// Resolve 按 scope 回退（workspace → project-root → global）解析绑定，
// 生成受管 PATH 与按作用域隔离的环境变量（见 docs/scoop-depsManager.md §5）。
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
	boundKinds := make(map[string]bool, len(bindings))
	var pathDirs []string
	for _, binding := range bindings {
		boundKinds[binding.Kind] = true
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
		switch {
		case len(install.BinDirs) > 0:
			// scoop 安装以磁盘 manifest 为准，不经过 shims。
			dirs = install.BinDirs
		case inIndex:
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

	venvPath, err := s.applyScopeEnv(ctx, scope, boundKinds, &resolved)
	if err != nil {
		return Resolved{}, err
	}
	// 逆序前插：position 越大越靠前（后声明的覆盖先声明的）；
	// venv 的 Scripts 永远在最前，保证 python/pip 走作用域隔离环境。
	managed := make([]string, 0, len(pathDirs)+1)
	if venvPath != "" {
		managed = append(managed, filepath.Join(venvPath, "Scripts"))
	}
	for i := len(pathDirs) - 1; i >= 0; i-- {
		managed = append(managed, pathDirs[i])
	}
	if len(managed) > 0 {
		resolved.Env["PATH"] = strings.Join(managed, string(os.PathListSeparator))
	}
	return resolved, nil
}

// applyScopeEnv 注入 §5 的环境变量表，返回 venv 目录（没有则为空）。
func (s *Service) applyScopeEnv(ctx context.Context, scope Scope, boundKinds map[string]bool, resolved *Resolved) (string, error) {
	temp, err := s.ensureScopeDir(s.TempDir(scope))
	if err != nil {
		return "", err
	}
	resolved.Env["TEMP"] = temp
	resolved.Env["TMP"] = temp

	venvPath := ""
	venv, found, err := s.Store.VenvByScope(ctx, scope)
	if err != nil {
		return "", err
	}
	if found {
		venvPath = venv.VenvPath
		resolved.Env["VIRTUAL_ENV"] = venv.VenvPath
		resolved.Env["PYTHONNOUSERSITE"] = "1"
		resolved.Env["PIP_DISABLE_PIP_VERSION_CHECK"] = "1"
	}

	if boundKinds["node"] {
		prefix, err := s.ensureScopeDir(s.NpmPrefix(scope))
		if err != nil {
			return "", err
		}
		// NODE_PATH 不设：依赖解析交给项目内 node_modules。
		resolved.Env["npm_config_prefix"] = prefix
	}
	if boundKinds["ruby"] {
		gems, err := s.ensureScopeDir(s.GemHome(scope))
		if err != nil {
			return "", err
		}
		resolved.Env["GEM_HOME"] = gems
		resolved.Env["GEM_PATH"] = gems
	}
	if boundKinds["go"] {
		gopath, err := s.ensureScopeDir(s.GoPath(scope))
		if err != nil {
			return "", err
		}
		modCache, err := s.ensureScopeDir(s.GoModCache())
		if err != nil {
			return "", err
		}
		resolved.Env["GOPATH"] = gopath
		resolved.Env["GOMODCACHE"] = modCache
		resolved.SharedDirs = append(resolved.SharedDirs, modCache)
	}
	// JAVA_HOME 由 Index.EnvFor 注入（单值、per-scope），这里不再兜底，
	// 避免继承残留把上一个 workspace 的 JDK 串进来。
	return venvPath, nil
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
