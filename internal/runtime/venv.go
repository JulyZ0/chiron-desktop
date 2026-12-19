package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
)

var (
	// ErrVenvBroken 表示 pyvenv.cfg 指向的 base 解释器已不存在。
	ErrVenvBroken = errors.New("venv.broken")
	// ErrVenvBaseInUse 表示卸载 base 前仍有 venv 引用。
	ErrVenvBaseInUse = errors.New("venv.base_in_use")
	// ErrVenvUnsupported 表示当前 kind 不支持 venv（只有 python）。
	ErrVenvUnsupported = errors.New("venv.unsupported")
)

type venvMetadata struct {
	BaseKind    string    `json:"base_kind"`
	BaseVersion string    `json:"base_version"`
	CreatedAt   time.Time `json:"created_at"`
}

// VenvStatus 是 venv 的校验结果，管理页据此提示重建。
type VenvStatus struct {
	Venv
	Valid bool   `json:"valid"`
	Error string `json:"error,omitempty"`
}

// VenvByScope 返回作用域当前的 venv（不校验）。
func (s *Service) VenvByScope(ctx context.Context, scope Scope) (Venv, bool, error) {
	if s.Store == nil {
		return Venv{}, false, ErrNoStore
	}
	return s.Store.VenvByScope(ctx, scope)
}

// EnsureVenv 为作用域创建（或复用）Python venv。
//
// 只在首次/显式调用时创建；已有 venv 但损坏时返回 ErrVenvBroken，
// 不自动重建，避免用户无感知丢包。
func (s *Service) EnsureVenv(ctx context.Context, scope Scope, kind, version string) (Venv, error) {
	if s.Store == nil {
		return Venv{}, ErrNoStore
	}
	if kind != "python" {
		return Venv{}, fmt.Errorf("%w: %s", ErrVenvUnsupported, kind)
	}
	if err := validateScope(scope); err != nil {
		return Venv{}, err
	}
	if existing, found, err := s.Store.VenvByScope(ctx, scope); err != nil {
		return Venv{}, err
	} else if found {
		if err := ValidateVenv(existing.VenvPath); err == nil {
			return existing, nil
		} else if existing.BaseVersion == version {
			return existing, fmt.Errorf("%w: %s（请调用 rebuild）", ErrVenvBroken, existing.VenvPath)
		}
		return existing, fmt.Errorf("%w: 现有 venv 基于 python@%s，与请求的 %s 不同（请调用 rebuild）",
			ErrVenvBroken, existing.BaseVersion, version)
	}

	install, found, err := s.Store.InstallByKey(ctx, kind, version, s.Platform)
	if err != nil {
		return Venv{}, err
	}
	if !found || (install.Status != "installed" && install.Status != "verified") {
		return Venv{}, fmt.Errorf("%w: %s@%s", ErrNotInManifest, kind, version)
	}
	python := install.EntryPath
	if python == "" {
		python = filepath.Join(install.RootPath, "python.exe")
	}
	if info, statErr := os.Stat(python); statErr != nil || info.IsDir() {
		return Venv{}, fmt.Errorf("%w: %s", ErrEntryMissing, python)
	}

	venvPath := s.VenvDir(scope)
	if _, err := s.ensureScopeDir(filepath.Dir(venvPath)); err != nil {
		return Venv{}, err
	}
	if err := s.createVenv(ctx, scope, python, version, venvPath); err != nil {
		return Venv{}, err
	}
	record := Venv{
		ID:          s.newID(),
		ScopeKind:   scope.Kind,
		ScopeID:     scope.ID,
		BaseKind:    kind,
		BaseVersion: version,
		VenvPath:    venvPath,
		CreatedAt:   s.now(),
	}
	if err := s.Store.UpsertVenv(ctx, record); err != nil {
		return Venv{}, err
	}
	return record, nil
}

func (s *Service) createVenv(ctx context.Context, scope Scope, python, version, venvPath string) error {
	temp, err := s.ensureScopeDir(s.TempDir(scope))
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := execwin.Hide(exec.CommandContext(runCtx, python, "-m", "venv", venvPath))
	cmd.Env = sanitizedEnvironment(map[string]string{
		"TEMP":                          temp,
		"TMP":                           temp,
		"PYTHONNOUSERSITE":              "1",
		"PIP_DISABLE_PIP_VERSION_CHECK": "1",
	})
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("创建 venv 失败：%w：%s", err, tailText(string(output), 2048))
	}
	metadata, err := json.MarshalIndent(venvMetadata{
		BaseKind:    "python",
		BaseVersion: version,
		CreatedAt:   s.now(),
	}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(venvPath, ".chiron-venv.json"), metadata, 0o600)
}

// ValidateVenv 检查 pyvenv.cfg 的 home/executable 是否还存在。
func ValidateVenv(path string) error {
	cfgPath := filepath.Join(path, "pyvenv.cfg")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return fmt.Errorf("%w: 读取 %s 失败：%v", ErrVenvBroken, cfgPath, err)
	}
	home := ""
	executable := ""
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "home":
			home = strings.TrimSpace(value)
		case "executable":
			executable = strings.TrimSpace(value)
		}
	}
	if executable != "" {
		if info, statErr := os.Stat(executable); statErr != nil || info.IsDir() {
			return fmt.Errorf("%w: base 解释器不存在：%s", ErrVenvBroken, executable)
		}
		return nil
	}
	if home == "" {
		return fmt.Errorf("%w: %s 缺少 home", ErrVenvBroken, cfgPath)
	}
	if info, statErr := os.Stat(home); statErr != nil || !info.IsDir() {
		return fmt.Errorf("%w: base 目录不存在：%s", ErrVenvBroken, home)
	}
	return nil
}

// RebuildVenv 显式重建作用域的 venv（会丢弃已装的包）。
func (s *Service) RebuildVenv(ctx context.Context, scope Scope) (Venv, error) {
	if s.Store == nil {
		return Venv{}, ErrNoStore
	}
	existing, found, err := s.Store.VenvByScope(ctx, scope)
	if err != nil {
		return Venv{}, err
	}
	if !found {
		return Venv{}, fmt.Errorf("%w: 作用域 %s/%s 没有 venv", ErrVenvBroken, scope.Kind, scope.ID)
	}
	if _, installed, lookupErr := s.Store.InstallByKey(ctx, existing.BaseKind, existing.BaseVersion, s.Platform); lookupErr != nil {
		return Venv{}, lookupErr
	} else if !installed {
		return Venv{}, fmt.Errorf("%w: base python@%s 已不存在，先重装运行时",
			ErrNotInManifest, existing.BaseVersion)
	}
	if err := os.RemoveAll(existing.VenvPath); err != nil {
		return Venv{}, err
	}
	if err := s.Store.DeleteVenv(ctx, scope); err != nil {
		return Venv{}, err
	}
	return s.EnsureVenv(ctx, scope, existing.BaseKind, existing.BaseVersion)
}

// VenvStatuses 列出某个 base 上所有 venv 的校验状态。
func (s *Service) VenvStatuses(ctx context.Context, kind, version string) ([]VenvStatus, error) {
	if s.Store == nil {
		return nil, ErrNoStore
	}
	venvs, err := s.Store.VenvsByBase(ctx, kind, version)
	if err != nil {
		return nil, err
	}
	out := make([]VenvStatus, 0, len(venvs))
	for _, venv := range venvs {
		status := VenvStatus{Venv: venv}
		if err := ValidateVenv(venv.VenvPath); err != nil {
			status.Error = err.Error()
		} else {
			status.Valid = true
		}
		out = append(out, status)
	}
	return out, nil
}

// checkVenvReferences 在卸载 Python 前拒绝仍有 venv 引用的删除。
func (s *Service) checkVenvReferences(ctx context.Context, kind, version string) error {
	if s.Store == nil || kind != "python" {
		return nil
	}
	venvs, err := s.Store.VenvsByBase(ctx, kind, version)
	if err != nil {
		return err
	}
	if len(venvs) == 0 {
		return nil
	}
	scopes := make([]string, 0, len(venvs))
	for _, venv := range venvs {
		scopes = append(scopes, venv.ScopeKind+"/"+venv.ScopeID)
	}
	return fmt.Errorf("%w: python@%s 仍被 %d 个 venv 引用：%s",
		ErrVenvBaseInUse, version, len(venvs), strings.Join(scopes, ", "))
}

func validateScope(scope Scope) error {
	switch scope.Kind {
	case ScopeWorkspace, ScopeProjectRoot:
		if strings.TrimSpace(scope.ID) == "" {
			return fmt.Errorf("scope %s 缺少 scope_id", scope.Kind)
		}
	case ScopeGlobal:
	default:
		return fmt.Errorf("未知 scope_kind：%q", scope.Kind)
	}
	return nil
}

func tailText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return "…" + text[len(text)-limit:]
}
