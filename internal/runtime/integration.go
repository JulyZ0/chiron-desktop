package runtime

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// 集成层（P8-4，见 docs/plans.md §6）。
//
// 职责：把一个工作区的"需求"变成"可执行的注入"，即：
//
//	探测 → 解析 → （可选）安装 → 装配 overlay → 预检 → 交给 tools.Executor
//
// 它**不**决定要不要下载：`AutoInstall=false` 时只返回"需要安装"，
// 由上层（前端/用户确认）发起安装。静默下载几十到几百 MB 不可接受。

// SessionOptions 是一次会话绑定的输入。
type SessionOptions struct {
	// Manager 负责安装与索引；必需。
	Manager *Manager
	// Workspace 是项目根目录（绝对路径）。
	Workspace string
	// Scope 是作用域（决定 env 目录与锁文件归属）。
	Scope LockProfile
	// ProfileKey 覆盖默认的 profile 键（multi-root 时每个根一个）。
	ProfileKey string
	// Root 非 nil 时按该根探测与绑定（monorepo 子项目）。
	//
	// 不继承工作区根的声明：否则 monorepo 里每个子项目都会被根目录的
	// `.python-version` 覆盖，"两个子根各用不同版本"就无从实现。
	Root *RootEntry
	// Manifest 是可用运行时清单（含下载地址与校验）。
	Manifest Manifest
	// Policy 是策略；HasPolicy=false 表示从未下发（放行）。
	Policy    Policy
	HasPolicy bool
	// LTS 是标记为 LTS 的版本（Node）。
	LTS map[Kind][]string
	// AutoInstall 为真时对 required 项直接安装。
	AutoInstall bool
	// Venv 非 nil 时为 Python 建/复用一个 venv，并注入 VIRTUAL_ENV 与 Scripts。
	//
	// 不做"默认开"：建 venv 要执行子进程（可能几十秒），
	// 工作区没声明 Python 需求时不该付这个代价。
	Venv *VenvOptions
	// Logf 是可选日志。
	Logf func(format string, args ...any)
}

// VenvOptions 是 Python 环境（venv）的创建参数。
type VenvOptions struct {
	// UvPath / BundledUvDir 决定用哪个 uv（找不到就回落 `python -m venv`）。
	UvPath       string
	BundledUvDir string
	// RequirementsFile 非空时建完 venv 顺带装依赖（相对工作区或绝对路径）。
	RequirementsFile string
	// Run 覆盖子进程执行（测试用）。
	Run RunFunc
	// Timeout 是单条命令超时。
	Timeout time.Duration
}

// Session 是一个工作区绑定好的运行时集合。
type Session struct {
	manager  *Manager
	opts     SessionOptions
	Detected []Detected
	Resolved Resolution
	// Locations 是已就绪的运行时（可直接注入）。
	Locations []RuntimeLocation
	// Envs 是派生的环境（venv 等），按 PATH 优先级排在运行时之后。
	Envs []EnvLocation
	// Venv 是本次的 venv 结果（未启用时为 nil）。
	Venv *VenvResult
	// envKey 是 profile 键。
	envKey string
}

// 安装相关错误。
var (
	// ErrInstallRequired 表示有运行时未安装且未允许自动安装。
	ErrInstallRequired = fmt.Errorf("runtime install required")
	// ErrRuntimeBlockedByPolicy 表示被策略禁用。
	ErrRuntimeBlockedByPolicy = fmt.Errorf("runtime blocked by policy")
)

// Prepare 探测并解析工作区需求；`AutoInstall` 为真时顺带安装。
//
// 返回的 Session 即使有阻塞项也可用：调用方可以先用它能给的部分，
// 同时把 `Resolved.Reasons()` 报给用户。
func Prepare(ctx context.Context, opt SessionOptions) (*Session, error) {
	if opt.Manager == nil {
		return nil, fmt.Errorf("manager 为空")
	}
	if strings.TrimSpace(opt.Workspace) == "" {
		return nil, fmt.Errorf("工作区为空")
	}
	logf := opt.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}

	session := &Session{manager: opt.Manager, opts: opt}
	session.envKey = opt.ProfileKey
	if session.envKey == "" {
		if opt.Root != nil {
			// 每个根一个 key：两个子根要不同 Python 版本时，env 目录必须分开。
			session.envKey = ProfileKeyForRoot(opt.Workspace, opt.Root.Relative)
		} else {
			session.envKey = ProfileKey(opt.Scope.ScopeID)
		}
	}

	// 1) 探测（指定了 Root 就只探测该根）
	if opt.Root != nil {
		session.Detected = DetectForRoot(opt.Workspace, *opt.Root)
	} else {
		session.Detected = DetectRequirements(opt.Workspace)
	}
	if len(session.Detected) == 0 {
		// 没有声明 → 不绑定任何运行时。这是**正常**路径（多数项目没有声明）。
		return session, nil
	}
	// 显式配置写坏了要报出来（探测本身会跳过它）
	if err := ValidateExplicitConfig(opt.Workspace); err != nil {
		logf("`.chiron/runtimes.json` 不可用，已忽略：%v", err)
	}

	// 2) 本地已装 + 清单可用
	installed, available := session.inventory()

	// 3) 解析
	session.Resolved = ResolveRequirements(ResolveOptions{
		Detected:  session.Detected,
		Available: available,
		Installed: installed,
		LTS:       opt.LTS,
		Policy:    opt.Policy,
		HasPolicy: opt.HasPolicy,
		Scope:     opt.Scope,
	})

	// 4) 需要安装的：按需（或拒绝）
	if len(session.Resolved.NeedsInstall) > 0 {
		if !opt.AutoInstall {
			return session, fmt.Errorf("%w：%s", ErrInstallRequired, describeItems(session.Resolved.NeedsInstall))
		}
		for _, item := range session.Resolved.NeedsInstall {
			spec, ok := opt.Manifest.Lookup(item.Kind, item.Version, platform())
			if !ok {
				return session, fmt.Errorf("清单里没有 %s %s（来源 %s）",
					item.Kind, item.Version, item.Source)
			}
			if _, err := opt.Manager.Ensure(ctx, spec); err != nil {
				return session, fmt.Errorf("安装 %s %s 失败：%w", item.Kind, item.Version, err)
			}
			// 装完即视为可用，补进 Profile（顺序与探测一致）
			session.Resolved.Profile.Runtimes = append(session.Resolved.Profile.Runtimes,
				RuntimeRef{Kind: item.Kind, Version: item.Version})
		}
		session.Resolved.NeedsInstall = nil
	}

	// 4.5) 把作用域与键补进 Profile（锁文件与 env 目录都依赖它们）
	session.Resolved.Profile.Scope = opt.Scope.ScopeKind
	if session.Resolved.Profile.Scope == "" {
		session.Resolved.Profile.Scope = "workspace"
	}
	session.Resolved.Profile.ScopeID = opt.Scope.ScopeID
	session.Resolved.Profile.Key = session.envKey

	// 5) 装配运行时位置
	locations, err := session.buildLocations()
	if err != nil {
		return session, err
	}
	session.Locations = locations

	// 5.5) 子组件（pnpm 等）：Profile 里带 components 时按版本安装并暴露到 PATH
	if err := session.installComponents(ctx); err != nil {
		return session, err
	}

	// 6) Python venv（可选）
	if opt.Venv != nil {
		pythonLocation, hasPython := findLocation(locations, KindPython)
		if !hasPython {
			session.logf("没有绑定 Python 运行时，跳过 venv")
		} else if err := session.setupVenv(ctx, pythonLocation); err != nil {
			return session, err
		}
	}
	return session, nil
}

// installComponents 安装 Profile 里声明的子组件，并把它们加进注入位置。
//
// 组件的 PATH 排在**运行时之后**：`python`/`node` 必须先从运行时解析，
// 否则一个叫 `node` 的组件会把解释器抢走。
func (s *Session) installComponents(ctx context.Context) error {
	layout := s.manager.Layout()
	for _, ref := range s.Resolved.Profile.Runtimes {
		if len(ref.Components) == 0 {
			continue
		}
		names := make([]string, 0, len(ref.Components))
		for name := range ref.Components {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			version := ref.Components[name]
			spec, ok := s.opts.Manifest.LookupComponent(name, version, platform())
			if !ok {
				return fmt.Errorf("清单里没有子组件 %s %s（%s 需要）", name, version, ref.Kind)
			}
			if _, err := s.manager.Ensure(ctx, spec); err != nil {
				return fmt.Errorf("安装子组件 %s %s 失败：%w", name, version, err)
			}
			dir := layout.ComponentDir(name, version)
			s.Locations = append(s.Locations, RuntimeLocation{
				Kind:     ref.Kind,
				Version:  version,
				RootDir:  filepath.Join(dir, filepath.FromSlash(strings.Trim(spec.Root, "/"))),
				Entry:    filepath.Join(dir, spec.EntryPath()),
				PathDirs: spec.PathDirsFromRoot(dir),
				Env:      spec.Env,
			})
		}
	}
	return nil
}

// setupVenv 创建/复用 venv，并注册为注入位置。
func (s *Session) setupVenv(ctx context.Context, python RuntimeLocation) error {
	venvOpt := UvOptions{
		Layout:       s.manager.Layout(),
		Workspace:    workspaceSegment(s.opts.Scope.ScopeID),
		ProfileKey:   s.envKey,
		PythonEntry:  python.Entry,
		UvPath:       s.opts.Venv.UvPath,
		BundledUvDir: s.opts.Venv.BundledUvDir,
		Run:          s.opts.Venv.Run,
		Timeout:      s.opts.Venv.Timeout,
		Logf:         s.opts.Logf,
	}
	result, err := EnsureVenv(ctx, venvOpt)
	if err != nil {
		return err
	}
	s.Venv = &result
	s.Envs = append(s.Envs, EnvLocationFor(result.Dir))

	if requirements := strings.TrimSpace(s.opts.Venv.RequirementsFile); requirements != "" {
		path := requirements
		if !filepath.IsAbs(path) {
			path = filepath.Join(s.opts.Workspace, filepath.FromSlash(requirements))
		}
		if err := InstallRequirements(ctx, venvOpt, path); err != nil {
			return err
		}
	}
	return nil
}

// logf 是会话日志（opts.Logf 的容错封装）。
func (s *Session) logf(format string, args ...any) {
	if s.opts.Logf != nil {
		s.opts.Logf(format, args...)
	}
}

// findLocation 找某 kind 的运行时位置。
func findLocation(locations []RuntimeLocation, kind Kind) (RuntimeLocation, bool) {
	for _, location := range locations {
		if location.Kind == kind {
			return location, true
		}
	}
	return RuntimeLocation{}, false
}

// workspaceSegment 把工作区标识变成 env 目录的一段（空则用全局占位）。
func workspaceSegment(scopeID string) string {
	trimmed := strings.TrimSpace(scopeID)
	if trimmed == "" {
		return GlobalScopeID
	}
	return trimmed
}

// inventory 读"本地已装"与"清单可用"。
func (s *Session) inventory() (map[Kind][]string, map[Kind][]string) {
	installed := map[Kind][]string{}
	available := map[Kind][]string{}

	if index, err := ReadIndex(s.manager.Layout()); err == nil {
		installed = index.AvailableByKind()
	}
	for _, spec := range s.opts.Manifest.Runtimes {
		available[spec.Kind] = append(available[spec.Kind], spec.Version)
	}
	// 清单里没有某 kind 时用已装版本兜底（离线也能解析）
	for kind := range installed {
		if len(available[kind]) == 0 {
			available[kind] = append([]string(nil), installed[kind]...)
		}
	}
	for kind := range installed {
		installed[kind] = sortedVersions(installed[kind])
	}
	for kind := range available {
		available[kind] = sortedVersions(available[kind])
	}
	return installed, available
}

// buildLocations 把 Profile 里的绑定装配成 RuntimeLocation。
//
// 规格来源优先级：清单 → 索引记录（离线/清单缺失时仍能注入）。
func (s *Session) buildLocations() ([]RuntimeLocation, error) {
	out := make([]RuntimeLocation, 0, len(s.Resolved.Profile.Runtimes))
	layout := s.manager.Layout()
	for _, ref := range s.Resolved.Profile.Runtimes {
		spec, ok := s.opts.Manifest.Lookup(ref.Kind, ref.Version, platform())
		dir := layout.Dir(ref.Kind, ref.Version)
		if !ok {
			// 没有清单条目：至少给出根目录与子目录（entry 由调用方从索引补）
			entry := ""
			if index, err := ReadIndex(layout); err == nil {
				if record, found := findIndexEntry(index, ref.Kind, ref.Version, platform()); found {
					entry = filepath.Join(layout.Prefix, filepath.FromSlash(record.EntryPath))
					out = append(out, RuntimeLocation{
						Kind: ref.Kind, Version: ref.Version,
						RootDir: dir, Entry: entry,
						PathDirs: []string{dir},
					})
					continue
				}
			}
			return nil, fmt.Errorf("运行时 %s %s 既不在清单里也没有安装记录", ref.Kind, ref.Version)
		}
		out = append(out, RuntimeLocation{
			Kind:     ref.Kind,
			Version:  ref.Version,
			RootDir:  filepath.Join(dir, filepath.FromSlash(strings.Trim(spec.Root, "/"))),
			Entry:    filepath.Join(dir, spec.EntryPath()),
			PathDirs: spec.PathDirsFromRoot(dir),
			Env:      spec.Env,
		})
	}
	sort.SliceStable(out, func(a, b int) bool { return kindOrderFor(out[a].Kind) < kindOrderFor(out[b].Kind) })
	return out, nil
}

// kindOrderFor 与探测层保持同一固定次序。
func kindOrderFor(kind Kind) int { return kindOrder(string(kind)) }

// EnvKey 返回该会话的 profile 键（env 目录的最后一段）。
func (s *Session) EnvKey() string { return s.envKey }

// Overlay 构造注入 overlay（含 R1 校验）。
func (s *Session) Overlay(writableDir string) (Overlay, error) {
	if len(s.Locations) == 0 {
		return Overlay{}, nil
	}
	return BuildOverlay(OverlayOptions{
		Runtimes:     s.Locations,
		Envs:         s.Envs,
		RuntimesRoot: s.manager.Layout().Root(),
		EnvsRoot:     s.manager.Layout().EnvRoot(),
		WritableDir:  writableDir,
	})
}

// EnvProvider 返回可直接挂到 `tools.Executor.RuntimeEnv` 的回调。
//
// 语义：
//
//	没有绑定    → 返回 (nil, nil, nil)，执行路径与未接注入完全一致
//	预检失败    → 返回错误（fail-closed，命令不执行）
//	正常        → 返回合并后的 env + 摘要（R6）
func (s *Session) EnvProvider() func(base map[string]string, workspace string) (map[string]string, map[string]any, error) {
	return func(base map[string]string, workspace string) (map[string]string, map[string]any, error) {
		if len(s.Locations) == 0 {
			return nil, nil, nil
		}
		overlay, err := s.Overlay(workspace)
		if err != nil {
			return nil, nil, err
		}
		expected := make([]RuntimeRef, 0, len(s.Resolved.Profile.Runtimes))
		expected = append(expected, s.Resolved.Profile.Runtimes...)
		if _, err := Preflight(PreflightOptions{
			Overlay:       overlay,
			RuntimesRoot:  s.manager.Layout().Root(),
			EnvsRoot:      s.manager.Layout().EnvRoot(),
			WorkspaceRoot: workspace,
			Expected:      expected,
			Actual:        s.Locations,
		}); err != nil {
			return nil, nil, err
		}
		envDir := ""
		if s.Venv != nil {
			envDir = s.Venv.Dir
		}
		summary := BuildSummary(s.envKey, overlay, s.Locations, envDir)
		return Apply(base, overlay), summary.Dict(), nil
	}
}

// Lockfile 生成锁文件内容（可复现单位）。
func (s *Session) Lockfile(project LockProject) Lockfile {
	return NewLockfile(optLockProfile(s.opts.Scope), s.Resolved.Profile.Runtimes, project)
}

// WriteLock 把锁文件写到工作区（`<workspace>/.chiron/runtimes.lock.json`）。
func (s *Session) WriteLock(project LockProject) error {
	return WriteLockfile(s.opts.Workspace, s.Lockfile(project))
}

// VerifyAgainstLock 校验工作区锁文件与当前解析结果一致。
//
// 不一致时**不自动改写锁文件**：锁文件是"上次确认过的环境"，
// 悄悄改它等于把"复现"变成"每次都不一样"。
func (s *Session) VerifyAgainstLock() ([]LockMismatch, error) {
	lock, err := ReadLockfile(s.opts.Workspace)
	if err != nil {
		return nil, err
	}
	if lock == nil {
		return nil, nil
	}
	installed, _ := s.inventory()
	blocked := map[Kind]map[string]bool{}
	if s.opts.HasPolicy {
		blocked = s.opts.Policy.BlockedMap(installed)
	}
	return VerifyLock(*lock, installed, blocked)
}

// describeItems 把待安装项拼成一行，供错误信息使用。
func describeItems(items []ResolutionItem) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, fmt.Sprintf("%s %s（%s）", item.Kind, item.Version, item.Source))
	}
	return strings.Join(parts, "；")
}

// platform 返回当前平台标识（与清单/布局里的约定一致）。
func platform() string { return "windows-x86_64" }

// optLockProfile 归一化作用域。
func optLockProfile(scope LockProfile) LockProfile {
	if scope.ScopeKind == "" {
		scope.ScopeKind = "workspace"
	}
	if scope.Key == "" {
		scope.Key = ProfileKey(scope.ScopeID)
	}
	return scope
}
