package runtime

import (
	"context"
	"os"
	"strings"
)

// EnvProvider 实现 tools.RuntimeEnvProvider。
//
// fail-closed：解析出错时返回 error，调用方（execute_command）会拒绝执行，
// 而不是让命令在半个环境里跑。
func (s *Service) EnvProvider(base map[string]string, workspace string) (map[string]string, map[string]any, error) {
	resolved, err := s.Resolve(context.Background(), Scope{Kind: ScopeWorkspace, ID: workspace})
	if err != nil {
		return nil, nil, err
	}
	if len(resolved.Sources) == 0 && len(resolved.Missing) == 0 && len(resolved.Env) == 0 {
		return base, nil, nil
	}
	out := make(map[string]string, len(base)+len(resolved.Env))
	for key, value := range base {
		out[key] = value
	}
	for key, value := range resolved.Env {
		if key == "PATH" {
			continue
		}
		out[key] = value
	}
	if managed := resolved.Env["PATH"]; managed != "" {
		if basePath := strings.TrimSpace(base["PATH"]); basePath != "" {
			out["PATH"] = managed + string(os.PathListSeparator) + basePath
		} else {
			out["PATH"] = managed
		}
	}
	summary := map[string]any{"runtime_sources": resolved.Sources}
	if len(resolved.Missing) > 0 {
		summary["runtime_missing"] = resolved.Missing
	}
	return out, summary, nil
}
