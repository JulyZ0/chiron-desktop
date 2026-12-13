package runtime

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

// scopeKey 是作用域在磁盘上的短标识：sha256(tenant:kind:id)[:16]。
// 避免路径过长与特殊字符。
func (s *Service) scopeKey(scope Scope) string {
	sum := sha256.Sum256([]byte(s.TenantID + ":" + scope.Kind + ":" + scope.ID))
	return hex.EncodeToString(sum[:])[:16]
}

func (s *Service) scopeDir(kind string, scope Scope) string {
	return filepath.Join(s.DataDir, kind, s.scopeKey(scope))
}

// VenvDir 是某个作用域的 Python venv 目录。
func (s *Service) VenvDir(scope Scope) string {
	return filepath.Join(s.DataDir, "venvs", s.scopeKey(scope))
}

// TempDir 是某个作用域子进程的 TEMP/TMP。
func (s *Service) TempDir(scope Scope) string {
	return s.scopeDir("tmp", scope)
}

// NpmPrefix 是某个作用域 `npm -g` 的落点。
func (s *Service) NpmPrefix(scope Scope) string {
	return s.scopeDir("npm-prefix", scope)
}

// GemHome 是某个作用域的 GEM_HOME/GEM_PATH。
func (s *Service) GemHome(scope Scope) string {
	return s.scopeDir("gems", scope)
}

// GoPath 是某个作用域的 GOPATH。
func (s *Service) GoPath(scope Scope) string {
	return s.scopeDir("gopath", scope)
}

// GoModCache 是全租户共享的模块缓存（只读内容寻址，可共享）。
func (s *Service) GoModCache() string {
	return filepath.Join(s.DataDir, "gomodcache")
}

func (s *Service) ensureScopeDir(path string) (string, error) {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return "", err
	}
	return path, nil
}

// sanitizedEnvironment 返回不含受管变量的子进程环境。
// 子进程 env 必须完全由本轮 Resolve 结果构造，不能继承上一轮残留。
func sanitizedEnvironment(extra map[string]string) []string {
	blocked := map[string]bool{
		"JAVA_HOME":         true,
		"VIRTUAL_ENV":       true,
		"GEM_HOME":          true,
		"GEM_PATH":          true,
		"GOPATH":            true,
		"GOMODCACHE":        true,
		"NPM_CONFIG_PREFIX": true,
		"PYTHONHOME":        true,
		"PYTHONPATH":        true,
		"PYTHONNOUSERSITE":  true,
		"CONDA_PREFIX":      true,
		"SCOOP":             true,
		"SCOOP_CACHE":       true,
		"SCOOP_CONFIG_HOME": true,
		"SCOOP_GLOBAL":      true,
	}
	var out []string
	for _, pair := range os.Environ() {
		key, _, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		if blocked[strings.ToUpper(key)] {
			continue
		}
		out = append(out, pair)
	}
	for key, value := range extra {
		out = append(out, key+"="+value)
	}
	return out
}
