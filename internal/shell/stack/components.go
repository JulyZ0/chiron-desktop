package stack

// components.go：本地运行时的解析与准备，对应 components.cjs（789 行）。
//
// 02-shell.md 原先把它记成「原生菜单/对话框」，实测是 desktop-local 引导器的解析层：
// 决定用哪个解释器、在哪个 cwd 起 launcher/引擎/知识库服务，并在环境缺失时触发安装。
// 它是 2b 的落点，因为 local-stack 的启动顺序第一步就是 prepareCoreLaunch。
//
// 与源文件的差异只有一处是结构性的：Electron 用 `process.resourcesPath` 与
// `__dirname` 推路径，Go 里这两个值改成显式参数（ResourcesDir / RepoRoot），
// 默认值分别取可执行文件目录与「从可执行文件向上找仓库根」。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 组件名与环境变量名，与 components.cjs:10-37 一致。
var ComponentNames = []string{"core", "pageindex", "langextract"}

// CoreEnvNames 对应 CORE_ENV。
var CoreEnvNames = struct {
	DataDir        string
	Port           string
	DeviceToken    string
	InferenceProxy string
	Python         string
}{
	DataDir:        "CHIRON_DATA_DIR",
	Port:           "CHIRON_PORT",
	DeviceToken:    "CHIRON_DEVICE_TOKEN",
	InferenceProxy: "CHIRON_INFERENCE_PROXY",
	Python:         "CHIRON_PYTHON",
}

// CoreEnvAliases 对应 CORE_ENV_ALIASES。
var CoreEnvAliases = map[string][]string{
	"CHIRON_DATA_DIR":        {"CHIRON_LOCAL_DATA_DIR"},
	"CHIRON_PORT":            {"CHIRON_LOCAL_PORT"},
	"CHIRON_INFERENCE_PROXY": {"CHIRON_LOCAL_INFERENCE_PROXY"},
	"CHIRON_DEVICE_TOKEN":    {},
}

// CoreHealth 相关超时，与 defaults.cjs 一致（core 二进制那条链路复用）。
const (
	CoreHealthTimeout = 30 * time.Second
	CoreReadyTimeout  = 20 * time.Second
	CoreHealthTick    = 200 * time.Millisecond
	CoreProbeTimeout  = time.Second
	CoreStopTimeout   = 5 * time.Second
	CoreStderrTail    = 2000
	CoreComponentsAPI = "/v1/components"
	CoreListTimeout   = 5 * time.Second
	CoreInstallTime   = 120 * time.Second
	CoreActionTimeout = 60 * time.Second
)

// LaunchResolution 对应 resolveCoreLaunch / resolveEngineLaunch / resolveKnowledgeServiceLaunch
// 的返回对象（{ command, args, cwd, kind }），正好就是 StartOptions 需要的 LaunchSpec。
type LaunchResolution struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Cwd     string   `json:"cwd"`
	Kind    string   `json:"kind"` // binary / packaged / dev
}

// Spec 把解析结果转成启动用的 LaunchSpec。
func (l LaunchResolution) Spec() LaunchSpec {
	return LaunchSpec{Command: l.Command, Args: l.Args, Cwd: l.Cwd}
}

// RuntimeLaunchError 对应 resolveCoreLaunch 抛出的错误（带尝试记录与指引）。
type RuntimeLaunchError struct {
	Message   string
	Reason    string
	Guidance  string
	Attempts  []RuntimeAttempt
	Retryable bool
}

func (e *RuntimeLaunchError) Error() string { return e.Message }

// RuntimeAttempt 记录一次解释器尝试。
type RuntimeAttempt struct {
	Python string      `json:"python"`
	Probe  ProbeResult `json:"probe"`
}

// LocalRuntimeState 对应 inspectLocalRuntime 的返回。
type LocalRuntimeState struct {
	Ready       bool           `json:"ready"`
	Reason      string         `json:"reason"`
	Message     string         `json:"message"`
	VenvPython  string         `json:"venvPython,omitempty"`
	Target      string         `json:"target,omitempty"`
	TargetLabel string         `json:"targetLabel,omitempty"`
	Binding     RebindResult   `json:"binding"`
	Rebinds     []RebindResult `json:"rebinds,omitempty"`
	Knowledge   *InspectResult `json:"knowledge,omitempty"`
}

// RuntimeSetupResult 对应 ensureEngineRuntime / ensureKnowledgeServiceRuntime 的返回。
type RuntimeSetupResult struct {
	OK         bool   `json:"ok"`
	Reason     string `json:"reason"`
	VenvPython string `json:"venvPython"`
	Installed  bool   `json:"installed"`
	Message    string `json:"message,omitempty"`
}

// ComponentsOptions 是每个入口的调用参数。
type ComponentsOptions struct {
	UserDataPath string
	ResourcesDir string
	RepoRoot     string

	Ctx         context.Context
	IndexURL    string
	IdleTimeout time.Duration
	Force       bool

	OnRuntimeStage func(StageInfo)
	OnRuntimeLine  func(string)
	Probe          func(ctx context.Context, python, cwd, label string) ProbeResult
}

// Components 是 components.cjs 的 Go 版本（无全局可变状态，除探针缓存）。
type Components struct {
	opt ComponentsOptions
}

// NewComponents 构造解析器。
func NewComponents(opt ComponentsOptions) *Components {
	if opt.Probe == nil {
		opt.Probe = ProbeBundledRuntime
	}
	return &Components{opt: opt}
}

func (c *Components) ctx() context.Context { return orBackground(c.opt.Ctx) }

func (c *Components) userDataPath() (string, error) {
	if explicit := strings.TrimSpace(c.opt.UserDataPath); explicit != "" {
		return explicit, nil
	}
	if env := strings.TrimSpace(os.Getenv("CHIRON_DESKTOP_USER_DATA")); env != "" {
		return env, nil
	}
	if base, err := os.UserConfigDir(); err == nil {
		return filepath.Join(base, "Chiron"), nil
	}
	return "", errors.New("确定本地数据目录失败")
}

func (c *Components) resourcesDir() string { return ResolveResourcesDir(c.opt.ResourcesDir) }

// ComponentsRoot 对应 componentsRoot。
func (c *Components) ComponentsRoot() string {
	userData, err := c.userDataPath()
	if err != nil {
		return ""
	}
	return filepath.Join(userData, "components")
}

// ComponentDir 对应 componentDir（未知名直接报错，与 assertComponentName 一致）。
func (c *Components) ComponentDir(name string) (string, error) {
	for _, known := range ComponentNames {
		if known == name {
			return filepath.Join(c.ComponentsRoot(), name), nil
		}
	}
	return "", fmt.Errorf("未知组件：%s（可选：%s）", name, strings.Join(ComponentNames, " / "))
}

// CoreBinaryPath 对应 coreBinaryPath。
func (c *Components) CoreBinaryPath() string {
	exe := "chiron-local"
	if platformIsWindows() {
		exe = "chiron-local.exe"
	}
	return filepath.Join(c.ComponentsRoot(), "core", exe)
}

// RepoRoot 返回仓库根：显式值优先，否则从可执行文件向上找带源码的目录。
func (c *Components) RepoRoot() string {
	if explicit := strings.TrimSpace(c.opt.RepoRoot); explicit != "" {
		return explicit
	}
	dir := defaultResourcesDir()
	for depth := 0; depth < 5 && dir != ""; depth++ {
		// 用组件表判断"这是不是仓库根"：表里任何组件的入口存在就算。
		// 这样删掉 python-engine 之后，仅凭 desktop-local 仍然认得出仓库根。
		for _, component := range PythonSideComponents {
			entry := filepath.Join(dir, component.SourceDir, filepath.FromSlash(component.EntryRel))
			if fileExists(entry) {
				return dir
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

// CoreSourceDir 对应 coreSourceDir。
func (c *Components) CoreSourceDir() string {
	root := c.RepoRoot()
	if root == "" {
		return ""
	}
	// 语义与原来一致：**不校验入口文件**，只要有仓库根就给路径。
	// （入口校验由 PackagedCoreDir / devPythonComponentDir 负责。）
	component, ok := LookupPythonSideComponent("core")
	if !ok {
		return ""
	}
	return filepath.Join(root, component.SourceDir)
}

// PythonSideComponent 描述一个**随包的 Python 侧组件**。
//
// 为什么把它数据化：删除 python-engine 时，改动面应当只有"删掉一行 + 删掉目录"，
// 而不是散落在五六个 resolver 里各改一次。resolver 全部从这张表推导，
// 表里没有的目录在仓库/资源里出现也不会被当成组件。
type PythonSideComponent struct {
	// ID 是内部标识（也是安装目标名）。
	ID string
	// SourceDir 是仓库与 resources 下的目录名。
	SourceDir string
	// EntryRel 是判定"源码存在"的入口文件（相对 SourceDir）。
	EntryRel string
	// EnvName 是指向该组件 python 可执行文件的环境变量名（可空）。
	EnvName string
}

// PythonSideComponents 是随包的 Python 侧组件表。
//
// **engine 已移除**（P7-5）：python-engine 的内容已从仓库删除，职责由 Go 接管。
//
// **删除 python-engine 时只需要从这里删掉 engine 那一行**，
// 之后的 resolver 会自动把它当成"不存在"。
var PythonSideComponents = []PythonSideComponent{
	{ID: "core", SourceDir: "desktop-local", EntryRel: "app/launcher.py", EnvName: CoreEnvNames.Python},
	{ID: "pageindex", SourceDir: "pageindex-service", EntryRel: "app/search_api.py"},
}

// LookupPythonSideComponent 按 ID 查组件；未知返回 false。
func LookupPythonSideComponent(id string) (PythonSideComponent, bool) {
	for _, component := range PythonSideComponents {
		if component.ID == id {
			return component, true
		}
	}
	return PythonSideComponent{}, false
}

// packagedPythonComponentDir 在 resources 下解析组件源码目录。
func (c *Components) packagedPythonComponentDir(id string) string {
	component, ok := LookupPythonSideComponent(id)
	if !ok {
		return ""
	}
	resources := c.resourcesDir()
	if resources == "" {
		return ""
	}
	candidate := filepath.Join(resources, component.SourceDir)
	if fileExists(filepath.Join(candidate, filepath.FromSlash(component.EntryRel))) {
		return candidate
	}
	return ""
}

// devPythonComponentDir 在仓库根下解析组件源码目录。
func (c *Components) devPythonComponentDir(id string) string {
	component, ok := LookupPythonSideComponent(id)
	if !ok {
		return ""
	}
	root := c.RepoRoot()
	if root == "" {
		return ""
	}
	candidate := filepath.Join(root, component.SourceDir)
	if fileExists(filepath.Join(candidate, filepath.FromSlash(component.EntryRel))) {
		return candidate
	}
	return ""
}

// PackagedCoreDir 对应 packagedCoreDir。
func (c *Components) PackagedCoreDir() string {
	return c.packagedPythonComponentDir("core")
}

// PackagedEngineDir 对应 packagedEngineDir。
func (c *Components) PackagedEngineDir() string {
	return c.packagedPythonComponentDir("engine")
}

// DevEngineDir 对应 devEngineDir。
func (c *Components) DevEngineDir() string {
	return c.devPythonComponentDir("engine")
}

// PackagedKnowledgeServiceDir 对应 packagedKnowledgeServiceDir。
func (c *Components) PackagedKnowledgeServiceDir() string {
	return c.packagedPythonComponentDir("pageindex")
}

// DevKnowledgeServiceDir 对应 devKnowledgeServiceDir。
func (c *Components) DevKnowledgeServiceDir() string {
	return c.devPythonComponentDir("pageindex")
}

// InstalledRuntimePython 对应 installedRuntimePython：用户目录里装好的 core 解释器。
func (c *Components) InstalledRuntimePython() string {
	userData, err := c.userDataPath()
	if err != nil {
		return ""
	}
	venv := filepath.Join(userData, "local", "runtime", "venv")
	exe := filepath.Join(venv, "bin", "python3")
	if platformIsWindows() {
		exe = filepath.Join(venv, "Scripts", "python.exe")
	}
	if fileExists(exe) {
		return exe
	}
	return ""
}

// ---------------------------------------------------------------------------
// 探针（带缓存）
// ---------------------------------------------------------------------------

var (
	runtimeProbeMu    sync.Mutex
	runtimeProbeCache = map[string]ProbeResult{}
)

// ClearRuntimeProbeCache 对应 runtimeProbeCache.clear()：装完运行时后必须调。
func ClearRuntimeProbeCache() {
	runtimeProbeMu.Lock()
	runtimeProbeCache = map[string]ProbeResult{}
	runtimeProbeMu.Unlock()
}

// ProbeBundledRuntime 对应 probeBundledRuntime：成功结果缓存，失败每次重探。
func ProbeBundledRuntime(ctx context.Context, pythonPath, cwd, label string) ProbeResult {
	if strings.TrimSpace(pythonPath) == "" {
		return ProbeResult{OK: false, Reason: "missing", Message: "未找到随包 Python 运行时"}
	}
	key := pythonPath + "\x00" + cwd
	runtimeProbeMu.Lock()
	cached, hit := runtimeProbeCache[key]
	runtimeProbeMu.Unlock()
	if hit {
		return cached
	}

	result := ProbeRuntime(ctx, pythonPath, cwd, ProbeOptions{Timeout: VerifyTimeout})
	if result.OK {
		runtimeProbeMu.Lock()
		runtimeProbeCache[key] = result
		runtimeProbeMu.Unlock()
		return result
	}
	if label == "" {
		label = "本地核心"
	}
	detail := result.Message
	if detail == "" {
		detail = "未知原因"
	}
	result.Message = fmt.Sprintf("解释器 %s 导入%s失败：%s", pythonPath, label, detail)
	return result
}

// RuntimeGuidance 对应 runtimeGuidance：按探针原因给出可执行建议。
func RuntimeGuidance(probe ProbeResult) string {
	lines := []string{probe.Message}
	if lines[0] == "" {
		lines[0] = "本地运行时不可用"
	}
	switch probe.Reason {
	case "sources-missing":
		lines = append(lines,
			"安装包内缺少本地核心源码（resources/desktop-local）。这是安装包不完整，请重新安装。",
			"开发者请确认打包前 desktop-local/ 存在且 extraResources 覆盖了它。",
		)
	case "missing", "venv-missing":
		lines = append(lines,
			"本地 Python 环境尚未建好。首次启动会用随包解释器建环境并按依赖清单安装；",
			"装不起来多半是取依赖失败 —— 设好 CHIRON_PIP_INDEX_URL 指向可用镜像后重启会重试。",
			"开发者也可以设 CHIRON_PYTHON 指向一个已装好依赖的解释器，跳过自动安装。",
		)
	case "missing-dependency":
		lines = append(lines,
			"本地环境里缺少依赖包。重启应用会自动补齐（依赖声明变过时会重建环境）；",
			"网络不佳时可设置 CHIRON_PIP_INDEX_URL 指向可用镜像源后再重启。",
		)
	default:
		lines = append(lines,
			"可以在应用内点「重启本地后端」重试；仍失败请把日志（userData/logs/main.log）一起反馈。",
			"开发者可用 CHIRON_PYTHON 指定一个已装好依赖的解释器，跳过自动安装。",
		)
	}
	return strings.Join(lines, "\n")
}

// ---------------------------------------------------------------------------
// 解析启动方式
// ---------------------------------------------------------------------------

// ResolveCoreLaunch 对应 resolveCoreLaunch：组件二进制 → 随包源码 → 开发态源码。
func (c *Components) ResolveCoreLaunch() (LaunchResolution, error) {
	root := c.RepoRoot()
	exe := c.CoreBinaryPath()
	if fileExists(exe) {
		return LaunchResolution{Command: exe, Args: []string{}, Cwd: root, Kind: "binary"}, nil
	}

	if packaged := c.PackagedCoreDir(); packaged != "" {
		attempts := make([]RuntimeAttempt, 0, 3)
		installed := c.InstalledRuntimePython()
		if installed == "" {
			attempts = append(attempts, RuntimeAttempt{
				Python: "userData/local/runtime/venv",
				Probe: ProbeResult{
					OK:      false,
					Reason:  "venv-missing",
					Message: "本地运行时尚未创建（正常情况下首次启动会按需下载组件并安装）",
				},
			})
		}
		candidates := []string{installed, strings.TrimSpace(os.Getenv(CoreEnvNames.Python))}
		for _, candidate := range candidates {
			python := strings.TrimSpace(candidate)
			if python == "" {
				continue
			}
			duplicated := false
			for _, attempt := range attempts {
				if attempt.Python == python {
					duplicated = true
					break
				}
			}
			if duplicated {
				continue
			}
			probe := c.opt.Probe(c.ctx(), python, packaged, "本地核心")
			attempts = append(attempts, RuntimeAttempt{Python: python, Probe: probe})
			if !probe.OK {
				continue
			}
			if python != installed {
				fmt.Fprintf(os.Stderr, "[chiron] 未用自建运行时，改用 %s（已确认能 import 随包 desktop-local）\n", python)
			}
			return LaunchResolution{
				Command: python,
				Args:    []string{"-m", "app.launcher"},
				Cwd:     packaged,
				Kind:    "packaged",
			}, nil
		}

		details := make([]string, 0, len(attempts))
		for _, attempt := range attempts {
			details = append(details, "  - "+attempt.Python+"："+attempt.Probe.Message)
		}
		probe := ProbeResult{}
		if len(attempts) > 0 {
			probe = attempts[0].Probe
		}
		guidance := RuntimeGuidance(probe)
		return LaunchResolution{}, &RuntimeLaunchError{
			Message: fmt.Sprintf("本地运行时不可用（已尝试 %d 个解释器）：\n%s\n\n%s",
				len(attempts), strings.Join(details, "\n"), guidance),
			Reason:    "runtime-unavailable",
			Guidance:  guidance,
			Attempts:  attempts,
			Retryable: false,
		}
	}

	script := filepath.Join(root, "desktop-local", "app", "launcher.py")
	if root != "" && fileExists(script) {
		command := strings.TrimSpace(os.Getenv(CoreEnvNames.Python))
		if command == "" {
			command = "python"
		}
		return LaunchResolution{
			Command: command,
			Args:    []string{"-m", "app.launcher"},
			Cwd:     filepath.Join(root, "desktop-local"),
			Kind:    "dev",
		}, nil
	}
	return LaunchResolution{}, &RuntimeLaunchError{
		Message: fmt.Sprintf("未找到本地引导器：请安装 %s，或保留 desktop-local/app/launcher.py 以开发态启动", exe),
		Reason:  "launcher-missing",
	}
}

// installInFlight 让并发的准备调用共用同一次安装（源文件用模块级 Promise 去重）。
type installInFlight struct {
	mu    sync.Mutex
	slots map[string]chan struct{}
}

var runtimeInstalls = &installInFlight{slots: map[string]chan struct{}{}}

// beginInstall 返回 (等待通道, 是否是本次发起者)。
func (i *installInFlight) begin(key string) (chan struct{}, bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if existing, ok := i.slots[key]; ok {
		return existing, false
	}
	done := make(chan struct{})
	i.slots[key] = done
	return done, true
}

func (i *installInFlight) finish(key string, done chan struct{}) {
	i.mu.Lock()
	delete(i.slots, key)
	i.mu.Unlock()
	close(done)
}

func (i *installInFlight) wait(ctx context.Context, done chan struct{}) {
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// InstallRuntimeFor 按 target 走一次 ensureRuntime（带并发去重），供服务层按需调用。
func (c *Components) InstallRuntimeFor(target string, force bool) (EnsureResult, error) {
	spec, err := ResolveTarget(target)
	if err != nil {
		return EnsureResult{}, err
	}
	sources := ""
	switch spec.ID {
	case "core":
		sources = c.PackagedCoreDir()
	case "engine":
		sources = c.PackagedEngineDir()
	case "pageindex":
		sources = c.PackagedKnowledgeServiceDir()
	}
	if sources == "" {
		return EnsureResult{OK: true, Reason: "sources-missing", Target: spec.ID}, nil
	}
	return c.installRuntime(spec.ID, sources, force)
}

// installRuntime 是三段 ensure 的公共实现：先并发去重，再跑 EnsureRuntime。
func (c *Components) installRuntime(target, sources string, force bool) (EnsureResult, error) {
	userData, err := c.userDataPath()
	if err != nil {
		return EnsureResult{}, err
	}
	key := target + "\x00" + userData
	done, leader := runtimeInstalls.begin(key)
	if !leader {
		runtimeInstalls.wait(c.ctx(), done)
		return EnsureResult{OK: true, Target: target, VenvPython: VenvPython(userData, target)}, nil
	}
	defer runtimeInstalls.finish(key, done)

	result, err := EnsureRuntime(EnsureOptions{
		Target:       target,
		UserDataDir:  userData,
		ResourcesDir: c.resourcesDir(),
		Sources:      &sources,
		Force:        force,
		IndexURL:     c.opt.IndexURL,
		Ctx:          c.ctx(),
		OnStage:      c.opt.OnRuntimeStage,
		OnLine:       c.opt.OnRuntimeLine,
		IdleTimeout:  c.opt.IdleTimeout,
		Probe:        c.opt.Probe,
	})
	if err == nil {
		ClearRuntimeProbeCache()
	}
	return result, err
}

// InstallRuntimeIfPossible 对应 installRuntimeIfPossible：没有随包源码就当「无需安装」。
func (c *Components) InstallRuntimeIfPossible() bool {
	sources := c.PackagedCoreDir()
	if sources == "" {
		return false
	}
	if _, err := c.userDataPath(); err != nil {
		return false
	}
	if _, err := c.installRuntime("core", sources, c.opt.Force); err != nil {
		return false
	}
	return true
}

// PrepareCoreLaunch 对应 prepareCoreLaunch：能解析就直接用，否则装一次再解析。
func (c *Components) PrepareCoreLaunch() (LaunchResolution, error) {
	launch, err := c.ResolveCoreLaunch()
	if err == nil {
		return launch, nil
	}
	if !c.InstallRuntimeIfPossible() {
		return LaunchResolution{}, err
	}
	return c.ResolveCoreLaunch()
}

// InspectLocalRuntime 对应 inspectLocalRuntime：core → engine 逐层判定，附带知识库状态。
func (c *Components) InspectLocalRuntime() LocalRuntimeState {
	userData, err := c.userDataPath()
	if err != nil {
		return LocalRuntimeState{Reason: "no-userdata", Message: "确定本地数据目录失败"}
	}
	sources := c.PackagedCoreDir()
	if sources == "" {
		return LocalRuntimeState{Ready: true, Reason: "dev"}
	}

	rebinds := make([]RebindResult, 0, 2)
	keep := func(result InspectResult) InspectResult {
		if result.Binding.Rebound {
			rebinds = append(rebinds, result.Binding)
		}
		return result
	}

	core := keep(InspectRuntime(c.ctx(), InspectOptions{
		Target: "core", UserDataDir: userData, ResourcesDir: c.resourcesDir(),
		Sources: &sources, Probe: c.opt.Probe,
	}))
	knowledge := c.InspectKnowledgeServiceRuntime()

	state := LocalRuntimeState{
		Rebinds:     rebinds,
		Binding:     core.Binding,
		Ready:       core.Ready,
		Reason:      core.Reason,
		Message:     core.Message,
		VenvPython:  core.VenvPython,
		Target:      core.Target,
		TargetLabel: core.TargetLabel,
	}
	if knowledge != nil {
		state.Knowledge = knowledge
	}
	if !core.Ready {
		return state
	}

	engine := keep(c.inspectEngineRuntime(userData))
	state.Ready = engine.Ready
	state.Reason = engine.Reason
	state.Message = engine.Message
	state.VenvPython = engine.VenvPython
	state.Target = engine.Target
	state.TargetLabel = engine.TargetLabel
	state.Binding = engine.Binding
	state.Rebinds = rebinds
	return state
}

func (c *Components) inspectEngineRuntime(userData string) InspectResult {
	sources := c.PackagedEngineDir()
	if sources == "" {
		return InspectResult{Ready: true, Reason: "dev", Target: "engine"}
	}
	return InspectRuntime(c.ctx(), InspectOptions{
		Target: "engine", UserDataDir: userData, ResourcesDir: c.resourcesDir(),
		Sources: &sources, Probe: c.opt.Probe,
	})
}

// InspectKnowledgeServiceRuntime 对应 inspectKnowledgeServiceRuntime。
func (c *Components) InspectKnowledgeServiceRuntime() *InspectResult {
	sources := c.PackagedKnowledgeServiceDir()
	if sources == "" {
		return &InspectResult{Ready: true, Reason: "dev", Target: "pageindex"}
	}
	userData, err := c.userDataPath()
	if err != nil {
		return &InspectResult{Reason: "no-userdata", Message: "确定本地数据目录失败", Target: "pageindex"}
	}
	result := InspectRuntime(c.ctx(), InspectOptions{
		Target: "pageindex", UserDataDir: userData, ResourcesDir: c.resourcesDir(),
		Sources: &sources, Probe: c.opt.Probe,
	})
	return &result
}

// EnsureEngineRuntime 对应 ensureEngineRuntime：就绪即返回，缺失才装。
func (c *Components) EnsureEngineRuntime() (RuntimeSetupResult, error) {
	sources := c.PackagedEngineDir()
	if sources == "" {
		return RuntimeSetupResult{OK: true, Reason: "dev"}, nil
	}
	userData, err := c.userDataPath()
	if err != nil {
		return RuntimeSetupResult{}, errors.New("确定本地数据目录失败，引擎依赖无处可装")
	}

	inspect := func() InspectResult {
		return InspectRuntime(c.ctx(), InspectOptions{
			Target: "engine", UserDataDir: userData, ResourcesDir: c.resourcesDir(),
			Sources: &sources, Probe: c.opt.Probe,
		})
	}
	current := inspect()
	if current.Ready {
		return RuntimeSetupResult{OK: true, Reason: "ok", VenvPython: current.VenvPython}, nil
	}
	result, err := c.installRuntime("engine", sources, c.opt.Force)
	if err != nil {
		return RuntimeSetupResult{}, fmt.Errorf("AI 引擎的依赖没能装好：%s\n\n"+
			"本地模式的聊天、知识库、记忆与图谱原本由引擎实现，引擎已随迁移退场。\n"+
			"常见原因：\n"+
			"  - 网络不通或过慢：可设 CHIRON_PIP_INDEX_URL 指向可用的镜像源后重启；\n"+
			"  - 磁盘空间不足（引擎环境约需 1GB）：清理后重启应用会自动重试；\n"+
			"  - 安全软件拦截了 uv：请放行后重启。", err)
	}
	return RuntimeSetupResult{OK: true, Reason: "installed", VenvPython: result.VenvPython, Installed: true}, nil
}

// EnsureKnowledgeServiceRuntime 对应 ensureKnowledgeServiceRuntime：失败只降级，不抛。
func (c *Components) EnsureKnowledgeServiceRuntime() RuntimeSetupResult {
	sources := c.PackagedKnowledgeServiceDir()
	if sources == "" {
		return RuntimeSetupResult{OK: true, Reason: "dev"}
	}
	userData, err := c.userDataPath()
	if err != nil {
		return RuntimeSetupResult{Reason: "no-userdata", Message: "确定本地数据目录失败"}
	}
	inspect := func() InspectResult {
		return InspectRuntime(c.ctx(), InspectOptions{
			Target: "pageindex", UserDataDir: userData, ResourcesDir: c.resourcesDir(),
			Sources: &sources, Probe: c.opt.Probe,
		})
	}
	current := inspect()
	if current.Ready {
		return RuntimeSetupResult{OK: true, Reason: "ok", VenvPython: current.VenvPython}
	}
	result, err := c.installRuntime("pageindex", sources, c.opt.Force)
	if err != nil {
		return RuntimeSetupResult{
			Reason: "knowledge-deps-install-failed",
			Message: fmt.Sprintf("知识库索引服务的依赖没能装好：%s\n\n"+
				"没装好时，知识库仍可创建与上传文档，但「建立索引」和「检索」不可用。\n"+
				"常见原因：网络不通或过慢（可设 CHIRON_PIP_INDEX_URL 指向镜像源后重启）、"+
				"磁盘空间不足（该环境约需 400MB）、安全软件拦截了 uv。", err),
		}
	}
	return RuntimeSetupResult{OK: true, Reason: "installed", VenvPython: result.VenvPython, Installed: true}
}

// ResolveEngineLaunch 对应 resolveEngineLaunch：随包 venv 或 CHIRON_PYTHON，否则开发态。
func (c *Components) ResolveEngineLaunch() (LaunchResolution, bool) {
	explicit := strings.TrimSpace(os.Getenv(CoreEnvNames.Python))
	if packaged := c.PackagedEngineDir(); packaged != "" {
		userData, err := c.userDataPath()
		if err != nil {
			return LaunchResolution{}, false
		}
		venv := VenvPython(userData, "engine")
		command := explicit
		if command == "" && fileExists(venv) {
			command = venv
		}
		if command == "" {
			return LaunchResolution{}, false
		}
		return LaunchResolution{
			Command: command,
			Args:    []string{"-m", "app.main"},
			Cwd:     packaged,
			Kind:    "packaged",
		}, true
	}
	dev := c.DevEngineDir()
	if dev == "" {
		return LaunchResolution{}, false
	}
	command := explicit
	if command == "" {
		command = "python"
	}
	return LaunchResolution{
		Command: command,
		Args:    []string{"-m", "app.main"},
		Cwd:     dev,
		Kind:    "dev",
	}, true
}

// ResolveKnowledgeServiceLaunch 对应 resolveKnowledgeServiceLaunch。
func (c *Components) ResolveKnowledgeServiceLaunch() (LaunchResolution, bool) {
	explicit := strings.TrimSpace(os.Getenv("CHIRON_PAGEINDEX_PYTHON"))
	devPython := strings.TrimSpace(os.Getenv(CoreEnvNames.Python))
	args := []string{"-m", "uvicorn", "app.search_api:app", "--host", DefaultHost}

	if packaged := c.PackagedKnowledgeServiceDir(); packaged != "" {
		userData, err := c.userDataPath()
		if err != nil {
			return LaunchResolution{}, false
		}
		venv := VenvPython(userData, "pageindex")
		command := explicit
		if command == "" && fileExists(venv) {
			command = venv
		}
		if command == "" {
			return LaunchResolution{}, false
		}
		return LaunchResolution{Command: command, Args: args, Cwd: packaged, Kind: "packaged"}, true
	}
	dev := c.DevKnowledgeServiceDir()
	if dev == "" {
		return LaunchResolution{}, false
	}
	command := firstNonEmpty(explicit, devPython, "python")
	return LaunchResolution{Command: command, Args: args, Cwd: dev, Kind: "dev"}, true
}

// ResolveGatewayExe 对应 main.cjs 的 resolveGatewayExe：随包优先，其次仓库根。
func (c *Components) ResolveGatewayExe() string {
	exe := "chiron"
	if platformIsWindows() {
		exe = "chiron.exe"
	}
	candidates := make([]string, 0, 2)
	if resources := c.resourcesDir(); resources != "" {
		candidates = append(candidates, filepath.Join(resources, exe))
	}
	if root := c.RepoRoot(); root != "" {
		candidates = append(candidates, filepath.Join(root, exe))
	}
	for _, candidate := range candidates {
		if fileExists(candidate) {
			return candidate
		}
	}
	return ""
}

// BuildCoreEnv 对应 buildCoreEnv：CHIRON_* 与环境别名一起写。
func BuildCoreEnv(options map[string]any, overrides map[string]string) map[string]string {
	env := EnvMap(MergeEnv(os.Environ(), overrides))
	set := func(name string, value any) {
		text := strings.TrimSpace(fmt.Sprint(value))
		if value == nil || text == "" || text == "<nil>" {
			return
		}
		env[name] = text
		for _, alias := range CoreEnvAliases[name] {
			env[alias] = text
		}
	}
	set(CoreEnvNames.DataDir, options["dataDir"])
	set(CoreEnvNames.Port, options["port"])
	set(CoreEnvNames.DeviceToken, options["token"])
	set(CoreEnvNames.InferenceProxy, options["inferenceProxyUrl"])
	if env["CHIRON_LOCAL_AUTH_ENABLED"] == "" {
		disabled := false
		if flag, ok := options["authEnabled"].(bool); ok && !flag {
			disabled = true
		}
		if disabled {
			env["CHIRON_LOCAL_AUTH_ENABLED"] = "0"
		} else {
			env["CHIRON_LOCAL_AUTH_ENABLED"] = "1"
		}
	}
	return env
}

// CoreCliArgs 对应 coreCliArgs。
func CoreCliArgs(dataDir string, port int, inferenceProxyURL string) []string {
	args := make([]string, 0, 6)
	if dataDir != "" {
		args = append(args, "--data-dir", dataDir)
	}
	if port != 0 {
		args = append(args, "--port", fmt.Sprintf("%d", port))
	}
	if inferenceProxyURL != "" {
		args = append(args, "--inference-proxy", inferenceProxyURL)
	}
	return args
}

// KillProcessTree 对应 components.killProcessTree(child, pid)：只拿到 pid 也能树杀。
func KillProcessTree(pid int) bool {
	if pid <= 0 {
		return false
	}
	return killTreePID(pid)
}
