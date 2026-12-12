// Package stack 是 P2 2b 组：本地栈编排（PostgreSQL / Redis 引导器、Go 网关、
// Python 引擎、知识库检索服务、xerj 的启动、停止与自愈）。
//
// 包内对外只有两个入口：Services()（交给 application.Options.Services）与
// Service 上的方法（10 条 IPC 通道的 Go 对等物）。其余导出符号是给 2a/主控
// 复用的纯函数（运行时安装、环境构造、端口工具），组内不 import 其它 2x 包。
package stack

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// 两条 M→R 通道的 Wails 事件名，与 inventory-ipc.md 的通道名一致：
// desktop:runtime-stage、desktop:engine-crash。
const (
	RuntimeStageEvent = "desktop:runtime-stage"
	EngineCrashEvent  = "desktop:engine-crash"
)

// Services 返回本组注册进 application.Options.Services 的服务。
func Services() []application.Service {
	return []application.Service{
		application.NewService(&Service{}),
	}
}

// StartOptions 是 StartLocalBackend 的入参。
//
// 命令路径默认由 components.go（prepareCoreLaunch / resolveEngineLaunch /
// resolveKnowledgeServiceLaunch）解析；显式传入的字段优先，供主控覆盖。
type StartOptions struct {
	DataDir      string
	ResourcesDir string
	RepoRoot     string
	WebRoot      string

	Launcher   LaunchSpec
	GatewayExe string
	Port       int
	AppSecret  string

	Engine        *LaunchSpec
	EnginePort    int
	Knowledge     *LaunchSpec
	KnowledgePort int

	KnowledgeSecrets *KnowledgeSecrets
	Env              map[string]string
	DisableXerj      bool

	// SkipGateway 为 true 时不拉起网关子进程（网关跑在 Wails 进程内）。
	// 端口仍会被分配并回传，供引擎回调使用。见 docs/plans.md 附录 A 第 2 条。
	SkipGateway bool

	// LocalStackMode 见 Options.LocalStackMode（""/"native"/"launcher"）。
	LocalStackMode string

	// EnsureRuntimes 额外要求先跑 ensureRuntime 的目标（core / engine / pageindex）。
	// 默认按 Electron 的路径自动做：core 缺就装，engine / knowledge 缺失就装。
	EnsureRuntimes []string
	// SkipRuntimeInstall 跳过运行时准备（只给排障与测试用）。
	SkipRuntimeInstall bool
	// IndexURL 覆盖依赖源（对应 runtimeInstallControl.indexUrl）。
	IndexURL string
	// Force 强制重建环境（对应 reinstallRuntime）。
	Force bool
}

// Service 是 2b 组的 Wails Service。
//
// 10 条通道的对应关系：
//
//	desktop:restart-local-backend        → RestartLocalBackend
//	desktop:restart-component            → RestartComponent
//	desktop:get-engine-env-settings      → GetEngineEnvSettings
//	desktop:save-engine-env-settings     → SaveEngineEnvSettings
//	desktop:mount-deps-status            → MountDepsStatus
//	desktop:install-mount-dep            → InstallMountDep
//	desktop:runtime-cancel               → CancelRuntimeInstall
//	desktop:runtime-mirror               → RetryRuntimeInstallWithMirror
//	desktop:runtime-stage（M→R）         → RuntimeStageEvent 事件
//	desktop:engine-crash（M→R）          → EngineCrashEvent 事件
type Service struct {
	mu      sync.Mutex
	stack   *Stack
	deps    *MountDeps
	control installControl
	dataDir string
	emit    func(name string, data any)
	ctx     context.Context
}

// ServiceName 覆盖 Wails 日志里的服务名。
func (s *Service) ServiceName() string { return "Stack" }

// ServiceStartup 只做两件事：接上事件出口、记住应用上下文。
func (s *Service) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	s.mu.Lock()
	s.ctx = ctx
	if s.emit == nil {
		s.emit = func(name string, data any) {
			app := application.Get()
			if app == nil || app.Event == nil {
				return
			}
			app.Event.Emit(name, data)
		}
	}
	s.mu.Unlock()
	return nil
}

// ServiceShutdown 按逆序收尸：与 Stop 同一条路径（网关 → 引擎 → 知识库 → xerj → 引导器）。
func (s *Service) ServiceShutdown() error {
	s.mu.Lock()
	instance := s.stack
	ctx := s.ctx
	s.mu.Unlock()
	if instance == nil {
		return nil
	}
	instance.Stop(orBackground(ctx))
	return nil
}

// LocalDataDir 返回本地数据目录（Electron 的 userData/local）。
func (s *Service) LocalDataDir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dataDir == "" {
		s.dataDir = defaultLocalDataDir()
	}
	return s.dataDir
}

func defaultLocalDataDir() string {
	if explicit := os.Getenv("CHIRON_DESKTOP_LOCAL_DATA_DIR"); explicit != "" {
		return explicit
	}
	base, err := os.UserConfigDir()
	if err != nil {
		base = os.TempDir()
	}
	return filepath.Join(base, "Chiron", "local")
}

// UserDataDir 返回 Electron 的 userData（本地数据目录的父目录）。
// components.cjs / runtime-install.cjs 的 userDataPath 指的就是它。
func (s *Service) UserDataDir() string {
	if explicit := strings.TrimSpace(os.Getenv("CHIRON_DESKTOP_USER_DATA")); explicit != "" {
		return explicit
	}
	return filepath.Dir(s.LocalDataDir())
}

// StartLocalBackend 拉起整条本地栈，返回值形状与 main.cjs startLocalBackend 对齐。
//
// 与 Electron 一致的顺序：先准备运行时（缺就装，阶段事件边装边发），
// 再解析四条命令（引导器 / 网关 / 引擎 / 知识库），最后进 Stack.Start。
func (s *Service) StartLocalBackend(opts StartOptions) map[string]any {
	dataDir := opts.DataDir
	if dataDir == "" {
		dataDir = s.LocalDataDir()
	}

	ctx, cancel := s.control.Reset()
	defer func() {
		cancel()
		s.control.Finish()
	}()

	components := NewComponents(ComponentsOptions{
		UserDataPath:   s.UserDataDir(),
		ResourcesDir:   opts.ResourcesDir,
		RepoRoot:       opts.RepoRoot,
		Ctx:            ctx,
		IndexURL:       firstNonEmpty(opts.IndexURL, s.control.IndexURL()),
		Force:          false,
		OnRuntimeStage: s.emitStage,
		OnRuntimeLine:  s.logRuntimeLine,
	})

	if !opts.SkipRuntimeInstall {
		for _, target := range opts.EnsureRuntimes {
			if _, err := components.InstallRuntimeFor(target, opts.Force); err != nil {
				return map[string]any{
					"ok":      false,
					"reason":  "runtime-install-failed",
					"message": fmt.Sprintf("%s 环境准备失败：%v", target, err),
				}
			}
		}
	}

	launcher := opts.Launcher
	if launcher.Command == "" {
		// **只在"没有内置 PG/Redis、必须回退 Python 引导器"时才要求 launcher。**
		//
		// launcher 的唯一用途是 `startLauncher`（见 localstack_select.go）：
		// 内置 PG/Redis 缺失时的兜底。安装包自带 resources/pg 与 resources/redis，
		// 走的是 native 路径，launcher 一行代码都用不到。
		//
		// 之前这里无条件要求 `PrepareCoreLaunch()`，于是**带内置 PG/Redis 的安装包
		// 也起不来**：解析 core 失败 → `runtime-unavailable` → 栈不启动 → 网关不注入
		// → 前端满屏 `gateway not ready`。而 dev 模式因为仓库里有 desktop-local，
		// 从来没暴露过这个问题。
		resources := ResolveResourcesDir(opts.ResourcesDir)
		if !nativeStackAvailable(resources) {
			resolved, err := components.PrepareCoreLaunch()
			if err != nil {
				// 两条路都不通。**必须把 native 具体缺什么说出来**：
				// 只报"未找到本地引导器"会把人引向 Python 引导器（早已删除），
				// 而真实原因往往是安装包里的 PG 不完整（比如只有 bin/initdb.exe，
				// 缺 postgres.exe 与 lib/share）。实测踩过：残缺 PG 的安装包装完
				// 只报 gateway not ready，日志里却提示去找 chiron-local.exe。
				return map[string]any{
					"ok":     false,
					"reason": "runtime-unavailable",
					"message": fmt.Sprintf(
						"内置 PG/Redis 不可用（%s），且找不到回退用的 Python 引导器（%v）；"+
							"请用完整的安装包（resources/pg 需含 bin/postgres.exe 与 lib、share）",
						describeNativeUnavailable(resources), err),
				}
			}
			launcher = resolved.Spec()
		}
	}
	gatewayExe := opts.GatewayExe
	if gatewayExe == "" {
		gatewayExe = components.ResolveGatewayExe()
	}

	engine := opts.Engine
	if engine == nil && !opts.SkipGateway {
		// 进程内网关模式不解析引擎：它不会被启动（见 Stack.Start），
		// 解析出来只会让人以为"引擎配好了"，实际上一步都用不到。
		if resolved, ok := components.ResolveEngineLaunch(); ok {
			spec := resolved.Spec()
			engine = &spec
		}
	}
	knowledge := opts.Knowledge
	if knowledge == nil {
		if resolved, ok := components.ResolveKnowledgeServiceLaunch(); ok {
			spec := resolved.Spec()
			knowledge = &spec
		}
	}

	effective := opts
	effective.Launcher = launcher
	effective.GatewayExe = gatewayExe
	effective.Engine = engine
	effective.Knowledge = knowledge
	// APP_SECRET 是引擎的启动前置条件（< 32 字符直接拒绝启动），stack 自己不生成，
	// 对应 main.cjs:807 的 ensureAppSecret。调用方没给就现读/现生成一个。
	if strings.TrimSpace(effective.AppSecret) == "" {
		secret, secretErr := EnsureAppSecret(dataDir)
		if secretErr != nil {
			s.logf(fmt.Sprintf("[local-stack] APP_SECRET 落盘失败（本次启动仍可用）：%v", secretErr))
		}
		effective.AppSecret = secret
	}

	instance := s.newStack(effective, dataDir)
	// 子进程不能绑在安装控制的 ctx 上：上面那个 defer cancel() 会在本函数返回时执行，
	// 而 spawnProcess 用 exec.CommandContext 管生命周期——一 cancel 就把引擎、知识库、
	// 引导器一起杀掉（实测：engine.ready 之后 1 秒 code=1，stderr 只剩最后一条 warning）。
	// 进程的停止由 instance.Stop() 显式负责，不靠 ctx 取消。
	started, err := instance.Start(context.WithoutCancel(ctx))
	if err != nil {
		return map[string]any{
			"ok":      false,
			"reason":  "stack-failed",
			"code":    string(CodeOf(err)),
			"message": err.Error(),
		}
	}
	return map[string]any{
		"ok":             true,
		"baseUrl":        started.BaseURL,
		"port":           started.Port,
		"dataDir":        dataDir,
		"via":            "go-stack",
		"token":          "",
		"reason":         "",
		"message":        "",
		"schemaMismatch": started.SchemaMismatch,
		// SkipGateway 模式下网关不 spawn，环境变量（含 DSN/密钥）交出去给
		// 进程内的 gatewayboot 用。非 SkipGateway 时为 nil。
		"gatewayEnv": instance.GatewayEnv(),
	}
}

func (s *Service) newStack(opts StartOptions, dataDir string) *Stack {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stack != nil {
		return s.stack
	}
	instance := New(Options{
		DataDir:          dataDir,
		ResourcesDir:     opts.ResourcesDir,
		RepoRoot:         opts.RepoRoot,
		WebRoot:          opts.WebRoot,
		Launcher:         opts.Launcher,
		GatewayExe:       opts.GatewayExe,
		Port:             opts.Port,
		AppSecret:        opts.AppSecret,
		Engine:           opts.Engine,
		EnginePort:       opts.EnginePort,
		Knowledge:        opts.Knowledge,
		KnowledgePort:    opts.KnowledgePort,
		KnowledgeSecrets: opts.KnowledgeSecrets,
		Env:              opts.Env,
		DisableXerj:      opts.DisableXerj,
		LocalStackMode:   opts.LocalStackMode,
		SkipGateway:      opts.SkipGateway,
		OnEngineExit: func(info EngineExitInfo) {
			// 带上 stderr 尾巴：引擎退出 code 非 0 时，原因基本只在它的 stderr 里。
			// 不打印的话现场只剩「退出 code=1」，无法判断是端口、配置还是门禁。
			s.logf(fmt.Sprintf("[local-stack] 引擎运行中退出（code=%s）：%s",
				describeCode(info.Code), tailOf(strings.TrimSpace(info.StderrTail), 6000)))
		},
		OnSupervisorGiveUp: func(role string, info GiveUpInfo) {
			s.logf(fmt.Sprintf("[local-stack] %s 连续崩溃已达上限，停止自愈（reason=%s）", role, info.Reason))
			if info.CrashLog != nil {
				s.emitEvent(EngineCrashEvent, map[string]any{
					"path":     info.CrashLog.Path,
					"lastLine": info.CrashLog.LastLine,
					"at":       info.CrashLog.At,
				})
			}
		},
		OnRuntimeStage: func(info StageInfo) { s.emitStage(info) },
		OnRuntimeLine:  s.logRuntimeLine,
		Logf:           s.logf,
	})
	s.stack = instance
	return instance
}

func describeCode(code *int) string {
	if code == nil {
		return "null"
	}
	return fmt.Sprintf("%d", *code)
}

func (s *Service) stackInstance() *Stack {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stack
}

func (s *Service) logf(message string) {
	fmt.Fprintf(os.Stderr, "%s\n", message)
}

func (s *Service) logRuntimeLine(line string) {
	s.logf("[runtime] " + line)
}

func (s *Service) emitStage(info StageInfo) {
	s.emitEvent(RuntimeStageEvent, map[string]any{
		"stage":       info.Stage,
		"message":     info.Message,
		"target":      info.Target,
		"targetLabel": info.TargetLabel,
	})
}

func (s *Service) emitEvent(name string, payload any) {
	s.mu.Lock()
	emit := s.emit
	s.mu.Unlock()
	if emit == nil {
		return
	}
	emit(name, payload)
}

// RestartLocalBackend 对应 desktop:restart-local-backend。
func (s *Service) RestartLocalBackend() map[string]any {
	instance := s.stackInstance()
	if instance == nil {
		return map[string]any{"ok": false, "reason": "not-started", "message": "本地后端尚未启动"}
	}
	ctx := orBackground(s.context())
	instance.Stop(ctx)
	started, err := instance.Start(ctx)
	if err != nil {
		return map[string]any{"ok": false, "reason": "restart-failed", "message": err.Error()}
	}
	return map[string]any{
		"ok":        true,
		"baseUrl":   started.BaseURL,
		"reloading": false,
	}
}

// RestartComponent 对应 desktop:restart-component（只允许 engine / gateway / knowledge）。
func (s *Service) RestartComponent(name string) map[string]any {
	allowed := map[string]bool{"engine": true, "gateway": true, "knowledge": true}
	if !allowed[name] {
		return map[string]any{
			"ok": false, "reason": "unknown-component",
			"message": fmt.Sprintf("不支持重启的组件：%s", firstNonEmpty(name, "(空)")),
		}
	}
	instance := s.stackInstance()
	if instance == nil {
		return map[string]any{"ok": false, "reason": "unsupported", "message": "本地栈尚未启动"}
	}
	result := instance.RestartProcess(s.context(), name)
	return map[string]any{"ok": result.OK, "reason": result.Reason, "message": result.Message}
}

// GetEngineEnvSettings 对应 desktop:get-engine-env-settings。
func (s *Service) GetEngineEnvSettings() map[string]any {
	dataDir := s.LocalDataDir()
	toggles := make([]EngineToggle, len(EngineToggles))
	copy(toggles, EngineToggles)
	return map[string]any{
		"ok":      true,
		"dataDir": dataDir,
		"toggles": toggles,
		"values":  ReadEngineEnvSettings(dataDir),
	}
}

// SaveEngineEnvSettings 对应 desktop:save-engine-env-settings。
func (s *Service) SaveEngineEnvSettings(toggles map[string]bool) map[string]any {
	dataDir := s.LocalDataDir()
	saved, err := WriteEngineEnvSettings(dataDir, toggles)
	if err != nil {
		return map[string]any{"ok": false, "reason": "write-failed", "message": err.Error()}
	}
	s.logf(fmt.Sprintf("[local-stack] engine env toggles saved: %v", SortedToggleNames(saved)))
	return map[string]any{"ok": true, "values": saved}
}

// MountDepsStatus 对应 desktop:mount-deps-status。
func (s *Service) MountDepsStatus() map[string]any {
	deps := s.mountDeps()
	status := deps.Status(s.context())
	return map[string]any{
		"platform":  status.Platform,
		"arch":      status.Arch,
		"supported": status.Supported,
		"depsRoot":  status.DepsRoot,
		"rclone":    status.Rclone,
		"winfsp":    status.WinFSP,
	}
}

// InstallMountDep 对应 desktop:install-mount-dep。
func (s *Service) InstallMountDep(name string) map[string]any {
	deps := s.mountDeps()
	result := deps.Install(s.context(), name)
	return map[string]any{
		"ok":       result.OK,
		"already":  result.Already,
		"launched": result.Launched,
		"path":     result.Path,
		"reason":   result.Reason,
		"message":  result.Message,
	}
}

func (s *Service) mountDeps() *MountDeps {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deps == nil {
		s.deps = NewMountDeps(MountDepsOptions{
			UserDataDir: filepath.Dir(s.dataDirOrLocal()),
			Logf:        func(level, message string) { s.logf("[" + level + "] " + message) },
		})
	}
	return s.deps
}

func (s *Service) dataDirOrLocal() string {
	if s.dataDir != "" {
		return s.dataDir
	}
	return s.LocalDataDir()
}

// CancelRuntimeInstall 对应 desktop:runtime-cancel。
func (s *Service) CancelRuntimeInstall() map[string]any {
	ok := s.control.Cancel("用户取消了这次安装")
	if ok {
		s.emitEvent(RuntimeStageEvent, map[string]any{
			"stage":               "cancelled",
			"message":             "已取消安装。可以重试，或改用镜像源后重试。",
			"failed":              true,
			"retryableWithMirror": true,
		})
		s.logf("[local-stack] 运行时安装已取消")
		return map[string]any{"ok": true}
	}
	return map[string]any{"ok": false, "reason": "not-running"}
}

// RetryRuntimeInstallWithMirror 对应 desktop:runtime-mirror。
func (s *Service) RetryRuntimeInstallWithMirror() map[string]any {
	if len(PipIndexMirrors) == 0 {
		return map[string]any{"ok": false, "reason": "no-mirror"}
	}
	mirror := PipIndexMirrors[0]
	s.control.SetIndexURL(mirror.URL)
	s.logf(fmt.Sprintf("[local-stack] 运行时安装改用镜像源：%s %s", mirror.Label, mirror.URL))
	s.control.Cancel("改用镜像源 " + mirror.Label + " 重试")
	return map[string]any{
		"ok":     true,
		"mirror": map[string]any{"id": mirror.ID, "label": mirror.Label, "url": mirror.URL},
	}
}

// StackState 暴露编排状态，排障与控制台用（不占 IPC 通道号）。
func (s *Service) StackState() map[string]any {
	instance := s.stackInstance()
	if instance == nil {
		return map[string]any{"started": false}
	}
	state := instance.StackState()
	state["started"] = true
	return state
}

func (s *Service) context() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	return orBackground(s.ctx)
}

// ---------------------------------------------------------------------------
// 运行时安装控制（main.cjs:1097 runtimeInstallControl 的 Go 形态）
// ---------------------------------------------------------------------------

type installControl struct {
	mu       sync.Mutex
	cancelFn context.CancelFunc
	indexURL string
	running  bool
}

// Reset 中断上一次安装并开一份新的 context。
func (c *installControl) Reset() (context.Context, context.CancelFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancelFn != nil {
		c.cancelFn()
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancelFn = cancel
	c.running = true
	return ctx, cancel
}

// Cancel 对应 runtimeInstallControl.cancel：没在装就返回 false。
func (c *installControl) Cancel(_ string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.running || c.cancelFn == nil {
		return false
	}
	c.cancelFn()
	c.running = false
	return true
}

// SetIndexURL / IndexURL 维护镜像源的覆盖值。
func (c *installControl) SetIndexURL(url string) {
	c.mu.Lock()
	c.indexURL = url
	c.mu.Unlock()
}

func (c *installControl) IndexURL() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.indexURL
}

// Finish 在安装流程结束时清掉运行态。
func (c *installControl) Finish() {
	c.mu.Lock()
	c.running = false
	c.cancelFn = nil
	c.mu.Unlock()
}

// describeNativeUnavailable 说清内置 PG/Redis 到底缺什么。
//
// 为什么值得单独写：`nativeStackAvailable` 只回一个 bool，而用户/维护者需要知道
// 是 PG 缺文件、Redis 缺文件，还是资源目录整个没找对。残缺的安装包（PG 只有
// bin/ 的一部分）是最常见的情况，报"缺 postgres.exe"比报"引导器未找到"有用得多。
func describeNativeUnavailable(resourcesDir string) string {
	if strings.TrimSpace(resourcesDir) == "" {
		return "资源目录未解析出来"
	}
	var problems []string
	if _, err := LocalPGBinaries(resourcesDir); err != nil {
		problems = append(problems, err.Error())
	}
	if _, err := LocalRedisBinary(resourcesDir); err != nil {
		problems = append(problems, err.Error())
	}
	if len(problems) == 0 {
		return "PG/Redis 均已就绪（不该走到这里）"
	}
	return strings.Join(problems, "；")
}

// nativeStackAvailable 判断资源目录里是否备齐了内置 PG 与 Redis。
//
// 与 `Stack.useNativeLocalStack` 同一判据（都走 LocalPGBinaries / LocalRedisBinary），
// 但这里需要在不构造 Stack 之前就知道答案：决定"要不要去找 Python 引导器"。
func nativeStackAvailable(resourcesDir string) bool {
	if strings.TrimSpace(resourcesDir) == "" {
		return false
	}
	if _, err := LocalPGBinaries(resourcesDir); err != nil {
		return false
	}
	if _, err := LocalRedisBinary(resourcesDir); err != nil {
		return false
	}
	return true
}
