package knowledge

// localservice.go：本地知识库服务（pageindex-service）的子进程管理。
//
// 为什么要有这一层：桌面版把 Python 引擎整体移除了（打包契约
// internal/shell/stack/packaging_contract_test.go 明确禁止把
// pageindex-service / python-runtime / uv 塞进安装包），于是「本地知识库」
// 变成一个**可选的外部进程**：它不在安装包里，也不再由 local-stack 拉起。
// 用户装好桌面版后没有任何入口把它跑起来，后台只能填一个地址——这是本文件
// 要补的那块能力。
//
// 设计约束（照任务要求）：
//   - 不新增第三方 Go 依赖：只用 os/exec + net 做进程与端口。
//   - 不改数据库 schema：运行态只放在内存里，重启即「未启动」。
//   - 打包契约不动：服务目录**运行时从源码检出里找**，安装包里既没有也不需要。
//   - 前置缺失必须给人话：缺解释器 / 缺源码 / 缺依赖分别给出不同的 reason。

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 本地知识库服务的状态机。前端据此决定显示哪组按钮。
const (
	// LocalServiceNotInstalled 表示前置条件缺失（没有解释器或没有源码）。
	LocalServiceNotInstalled = "not_installed"
	// LocalServiceStopped 表示前置齐备但没有在跑。
	LocalServiceStopped = "stopped"
	// LocalServiceStarting 表示子进程已拉起、正在等就绪。
	LocalServiceStarting = "starting"
	// LocalServiceRunning 表示就绪，base_url 可用。
	LocalServiceRunning = "running"
	// LocalServiceFailed 表示启动失败或运行中退出，reason 里有具体原因。
	LocalServiceFailed = "failed"
)

// 本地服务的环境变量名。显式配置优先于自动探测。
const (
	// LocalServicePythonEnv 指定 Python 解释器。
	LocalServicePythonEnv = "CHIRON_KNOWLEDGE_PYTHON"
	// LocalServiceDirEnv 指定 pageindex-service 源码目录。
	LocalServiceDirEnv = "CHIRON_PAGEINDEX_SERVICE_DIR"
	// LocalServiceRepoRootEnv 指定仓库根（找 <repo>/pageindex-service 用）。
	LocalServiceRepoRootEnv = "CHIRON_REPO_ROOT"
)

// pageindex-service 的启动参数。与 Dockerfile 里的 CMD 一致，只把 host 收到回环。
const (
	localServiceAppModule = "uvicorn"
	localServiceAppPath   = "app.search_api:app"
	// LocalServiceEntryRelPath 是判断「这个目录是不是 pageindex-service」的依据。
	LocalServiceEntryRelPath = "app/search_api.py"
)

const (
	// localServiceDefaultReadyTimeout 是等就绪的上限。
	//
	// 45 秒：uvicorn 首次 import pageindex + litellm 大约 3–10 秒，冷启动的
	// Windows 机器见过 20 秒以上；再长就不该让 HTTP 请求挂着了。
	localServiceDefaultReadyTimeout = 45 * time.Second
	// localServiceStopTimeout 是 stop 等进程真正退出的上限。
	localServiceStopTimeout = 5 * time.Second
	// localServiceTailLimit 是 stdout/stderr 尾巴的上限（报错时贴给用户看）。
	localServiceTailLimit = 4096
	// localServiceReadyPollInterval 是 TCP 探测间隔。
	localServiceReadyPollInterval = 150 * time.Millisecond
	// localServicePathLookupDepth 是从可执行文件/工作目录向上找源码的层数。
	localServicePathLookupDepth = 6
)

// localServiceReadyMarkers 是「服务已就绪」的 stdout 标记（不区分大小写）。
//
// 三种都收：uvicorn 的正常日志两行、以及服务自己（或测试桩）显式打的标记。
var localServiceReadyMarkers = []string{
	"uvicorn running on",
	"application startup complete",
	"pageindex_ready",
}

// ErrLocalServiceStarting 表示已经有一个启动流程在跑。
var ErrLocalServiceStarting = errors.New("本地知识库服务正在启动中")

// LocalServiceOptions 是本地知识库服务的探测参数。
//
// 显式字段（PythonPath / ServiceDir）**优先且严格**：给了但不合规就报错，
// 不静默回落到自动探测——用户设了却写错路径，回退只会让错误更难查。
type LocalServiceOptions struct {
	// DataDir 是本地数据目录（<userData>/local），用于找受管 venv 与索引目录。
	DataDir string
	// RepoRoot 是仓库根；留空时从可执行文件与工作目录向上找。
	RepoRoot string
	// ServiceDir 显式指定 pageindex-service 目录。
	ServiceDir string
	// PythonPath 显式指定 Python 解释器。
	PythonPath string
	// Env 是额外塞给子进程的环境变量（INTERNAL_TOKEN / REDIS_URL / POSTGRES_DSN…）。
	Env map[string]string
	// ReadyTimeout 覆盖就绪等待上限。
	ReadyTimeout time.Duration
	// Now 便于测试注入时钟。
	Now func() time.Time
}

func (o LocalServiceOptions) withDefaults() LocalServiceOptions {
	if o.ReadyTimeout <= 0 {
		o.ReadyTimeout = localServiceDefaultReadyTimeout
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if strings.TrimSpace(o.RepoRoot) == "" {
		o.RepoRoot = strings.TrimSpace(os.Getenv(LocalServiceRepoRootEnv))
	}
	return o
}

// LocalServiceStatus 是状态接口的载荷。
type LocalServiceStatus struct {
	// State 是状态机取值。
	State string `json:"state"`
	// Running 是 state == running 的便利字段。
	Running bool `json:"running"`
	// BaseURL 是就绪后的服务地址（仅在 running 时有值）。
	BaseURL string `json:"base_url"`
	// Port 是本次随机分配的端口。
	Port int `json:"port"`
	// PID 是子进程 pid。
	PID int `json:"pid"`
	// Interpreter 是最终使用的 Python 解释器。
	Interpreter string `json:"interpreter"`
	// InterpreterSource 说明解释器来自哪里（configured / managed-venv / path:python）。
	InterpreterSource string `json:"interpreter_source"`
	// ServiceDir 是最终使用的 pageindex-service 目录。
	ServiceDir string `json:"service_dir"`
	// ServiceSource 说明源码目录来自哪里（configured / repo）。
	ServiceSource string `json:"service_source"`
	// Reason 是给人看的一行原因（失败时非空）。
	Reason string `json:"reason"`
	// Detail 是 stderr 尾巴，用于排障。
	Detail string `json:"detail"`
	// StartedAt 是就绪时间（RFC3339）。
	StartedAt string `json:"started_at"`
}

// LocalService 管理一个 pageindex-service 子进程。零值不可用，用 NewLocalService。
//
// 并发语义：Start/Stop/Status 之间用一把锁串行化状态迁移；子进程输出与退出
// 由 localServiceRun 自己加锁，不占用这把锁（否则 start 期间 schedule 会被卡住）。
type LocalService struct {
	mu   sync.Mutex
	opts LocalServiceOptions

	state        string
	reason       string
	detail       string
	baseURL      string
	port         int
	pid          int
	interpreter  string
	interpSource string
	serviceDir   string
	dirSource    string
	startedAt    time.Time

	proc     *os.Process
	run      *localServiceRun
	stopping bool
}

// NewLocalService 构造管理器（不启动任何进程）。
func NewLocalService(opts LocalServiceOptions) *LocalService {
	return &LocalService{opts: opts.withDefaults(), state: LocalServiceStopped}
}

// Options 返回生效后的参数（已套用默认值）。
func (s *LocalService) Options() LocalServiceOptions { return s.opts }

// Status 返回当前状态。已退出的子进程会在这里体现为 failed。
func (s *LocalService) Status() LocalServiceStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *LocalService) snapshotLocked() LocalServiceStatus {
	st := LocalServiceStatus{
		State:             s.state,
		Running:           s.state == LocalServiceRunning,
		BaseURL:           s.baseURL,
		Port:              s.port,
		PID:               s.pid,
		Interpreter:       s.interpreter,
		InterpreterSource: s.interpSource,
		ServiceDir:        s.serviceDir,
		ServiceSource:     s.dirSource,
		Reason:            s.reason,
		Detail:            s.detail,
	}
	if !s.startedAt.IsZero() {
		st.StartedAt = s.startedAt.UTC().Format(time.RFC3339)
	}
	return st
}

// Start 拉起本地知识库服务并等到就绪。
//
// 幂等语义：已在运行时直接返回当前状态（不重复拉起）；正在启动时返回
// ErrLocalServiceStarting，让重复点击看到一个明确的原因而不是第二个进程。
//
// ctx 只控制**等待就绪**这一步，不控制子进程生命周期：请求断开不该把服务杀掉。
func (s *LocalService) Start(ctx context.Context) (LocalServiceStatus, error) {
	s.mu.Lock()
	switch s.state {
	case LocalServiceStarting:
		st := s.snapshotLocked()
		s.mu.Unlock()
		return st, ErrLocalServiceStarting
	case LocalServiceRunning:
		if s.run != nil && !s.run.hasExited() {
			st := s.snapshotLocked()
			s.mu.Unlock()
			return st, nil
		}
	}
	// 进入启动态：清掉上一次的失败痕迹，但保留解析结果用于排障展示。
	s.state = LocalServiceStarting
	s.reason = ""
	s.detail = ""
	s.baseURL = ""
	s.port = 0
	s.pid = 0
	s.startedAt = time.Time{}
	s.mu.Unlock()

	// 前置缺失（没有解释器 / 没有源码）是 not_installed：它不是「跑挂了」，
	// 而是「还没装好」，前端的引导文案完全不同。
	interpreter, interpSource, err := s.resolveInterpreter()
	if err != nil {
		return s.failState(LocalServiceNotInstalled, err), err
	}
	serviceDir, dirSource, err := s.resolveServiceDir()
	if err != nil {
		return s.failState(LocalServiceNotInstalled, err), err
	}
	s.mu.Lock()
	s.interpreter, s.interpSource = interpreter, interpSource
	s.serviceDir, s.dirSource = serviceDir, dirSource
	s.mu.Unlock()

	port, err := localServiceFreePort()
	if err != nil {
		return s.fail(fmt.Errorf("找不到可用的回环端口：%w", err)), err
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	baseURL := "http://" + addr

	args := []string{
		"-m", localServiceAppModule,
		localServiceAppPath,
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"--log-level", "info",
	}
	cmd := exec.Command(interpreter, args...)
	cmd.Dir = serviceDir
	cmd.Env = s.childEnv(serviceDir, port, interpSource == "managed-venv")
	hideChildWindow(cmd)

	run := newLocalServiceRun(addr, baseURL)
	cmd.Stdout = localServiceWriter{run: run}
	cmd.Stderr = localServiceWriter{run: run, stderr: true}
	if startErr := cmd.Start(); startErr != nil {
		return s.fail(fmt.Errorf("拉起 Python 子进程失败（%s）：%w", interpreter, startErr)), startErr
	}
	run.cmd = cmd

	s.mu.Lock()
	s.proc = cmd.Process
	s.run = run
	s.pid = cmd.Process.Pid
	s.port = port
	s.baseURL = baseURL
	s.mu.Unlock()

	go run.wait()
	go s.watchExit(run)

	if waitErr := s.waitReady(ctx, run); waitErr != nil {
		// 超时或失败：杀掉残留进程，避免留下一个占用端口的孤儿。
		run.stop()
		<-run.exited
		return s.fail(waitErr), waitErr
	}

	s.mu.Lock()
	// 就绪与退出可能同时发生（进程刚打印完就崩）：以退出为准。
	if run.hasExited() {
		s.mu.Unlock()
		exitErr := run.exitError()
		return s.fail(exitErr), exitErr
	}
	s.state = LocalServiceRunning
	s.startedAt = s.opts.Now()
	s.reason = ""
	s.detail = ""
	st := s.snapshotLocked()
	s.mu.Unlock()
	return st, nil
}

// Stop 停掉子进程。**幂等**：没在跑时也返回 stopped。
func (s *LocalService) Stop(ctx context.Context) LocalServiceStatus {
	s.mu.Lock()
	run := s.run
	s.stopping = true
	s.mu.Unlock()

	if run != nil {
		run.stop()
		if ctx == nil {
			ctx = context.Background()
		}
		timer := time.NewTimer(localServiceStopTimeout)
		select {
		case <-run.exited:
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
	}

	s.mu.Lock()
	s.state = LocalServiceStopped
	s.reason = ""
	s.detail = ""
	s.baseURL = ""
	s.port = 0
	s.pid = 0
	s.proc = nil
	s.run = nil
	s.stopping = false
	s.startedAt = time.Time{}
	st := s.snapshotLocked()
	s.mu.Unlock()
	return st
}

// Shutdown 是应用退出路径上的收尸入口：幂等，不看调用方 ctx。
func (s *LocalService) Shutdown() {
	s.Stop(context.Background())
}

// fail 迁移到 failed 态并返回快照。reason 取错误的可读文本。
func (s *LocalService) fail(err error) LocalServiceStatus {
	return s.failState(LocalServiceFailed, err)
}

// failState 迁移到指定失败态（failed / not_installed）并清空运行态字段。
func (s *LocalService) failState(state string, err error) LocalServiceStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = state
	s.reason = err.Error()
	s.baseURL = ""
	s.port = 0
	s.pid = 0
	s.proc = nil
	s.run = nil
	s.startedAt = time.Time{}
	return s.snapshotLocked()
}

// watchExit 在运行中把「子进程退出」反映成 failed 状态。
func (s *LocalService) watchExit(run *localServiceRun) {
	<-run.exited
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run != run {
		return
	}
	if s.stopping || s.state == LocalServiceStopped {
		return
	}
	// 启动期的退出由 waitReady 处理（它会给出更细的原因），这里只管运行期。
	if s.state != LocalServiceRunning {
		return
	}
	s.state = LocalServiceFailed
	s.reason = "本地知识库服务已退出（" + run.exitSummary() + "）"
	s.detail = run.stderrTail()
	s.baseURL = ""
	s.port = 0
	s.pid = 0
	s.proc = nil
	s.run = nil
	s.startedAt = time.Time{}
}

// waitReady 等 stdout 标记或端口可连，取先到者。
func (s *LocalService) waitReady(ctx context.Context, run *localServiceRun) error {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := s.opts.ReadyTimeout
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	ticker := time.NewTicker(localServiceReadyPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-run.ready:
			return nil
		case <-run.exited:
			return run.exitError()
		case <-ctx.Done():
			return fmt.Errorf("等待本地知识库服务就绪被中断：%w", ctx.Err())
		case <-timer.C:
			if localServicePortOpen(run.addr, 500*time.Millisecond) {
				return nil
			}
			return fmt.Errorf("等待本地知识库服务就绪超时（%s）：%s",
				timeout, localServiceClassifyFailure(run.stderrTail()))
		case <-ticker.C:
			if localServicePortOpen(run.addr, 250*time.Millisecond) {
				return nil
			}
		}
	}
}

// resolveInterpreter 决定用哪个 Python。
//
// 优先级：显式配置（option/env）→ 受管 venv → PATH。
// 显式配置写了就用它：写错时报错比默默换一个解释器更容易发现问题。
func (s *LocalService) resolveInterpreter() (string, string, error) {
	explicit := strings.TrimSpace(s.opts.PythonPath)
	if explicit == "" {
		explicit = strings.TrimSpace(os.Getenv(LocalServicePythonEnv))
	}
	if explicit != "" {
		if path, ok := localServiceExistingExecutable(explicit); ok {
			return path, "configured", nil
		}
		return "", "", fmt.Errorf(
			"配置的 Python 解释器不存在或不可执行：%s（来自选项或 %s）",
			explicit, LocalServicePythonEnv)
	}

	var tried []string
	for _, candidate := range s.venvCandidates() {
		if path, ok := localServiceExistingExecutable(candidate); ok {
			return path, "managed-venv", nil
		}
		tried = append(tried, candidate)
	}

	// Windows 上 `python` 是正规入口，`python3` 常常是个转手 shim（scoop 的
	// python3.exe 就指向另一个解释器，装的包不一定一样），所以 python 先试。
	names := []string{"python", "python3", "py"}
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil {
			return path, "path:" + name, nil
		}
	}

	return "", "", fmt.Errorf(
		"找不到可用的 Python 解释器：本地知识库需要 Python 3.11+ 且已安装 pageindex-service/requirements.txt 里的依赖。"+
			"请安装 Python，或设置 %s 指向解释器。已查找：%s",
		LocalServicePythonEnv, strings.Join(tried, "、"))
}

// venvCandidates 列出受管 venv 里可能存在的解释器路径。
func (s *LocalService) venvCandidates() []string {
	roots := make([]string, 0, 3)
	if dir := strings.TrimSpace(s.opts.DataDir); dir != "" {
		roots = append(roots,
			filepath.Join(dir, "pageindex-venv"),
			filepath.Join(dir, "venvs", "pageindex"),
		)
	}
	if dir := strings.TrimSpace(s.opts.ServiceDir); dir != "" {
		roots = append(roots, filepath.Join(dir, ".venv"))
	}
	out := make([]string, 0, len(roots)*2)
	for _, root := range roots {
		out = append(out, filepath.Join(root, "Scripts", localServicePythonExeName()))
		out = append(out, filepath.Join(root, "bin", "python3"), filepath.Join(root, "bin", "python"))
	}
	return out
}

// resolveServiceDir 决定用哪个 pageindex-service 目录。
func (s *LocalService) resolveServiceDir() (string, string, error) {
	explicit := strings.TrimSpace(s.opts.ServiceDir)
	if explicit == "" {
		explicit = strings.TrimSpace(os.Getenv(LocalServiceDirEnv))
	}
	if explicit != "" {
		if dir, ok := localServiceSourceDir(explicit); ok {
			return dir, "configured", nil
		}
		return "", "", fmt.Errorf(
			"配置的 pageindex-service 目录里没有 %s：%s（来自选项或 %s）",
			LocalServiceEntryRelPath, explicit, LocalServiceDirEnv)
	}

	var tried []string
	bases := make([]string, 0, 3)
	if root := strings.TrimSpace(s.opts.RepoRoot); root != "" {
		bases = append(bases, root)
	}
	if exe, err := os.Executable(); err == nil {
		bases = append(bases, filepath.Dir(exe))
	}
	if wd, err := os.Getwd(); err == nil {
		bases = append(bases, wd)
	}

	for _, base := range bases {
		dir := filepath.Clean(base)
		for depth := 0; depth < localServicePathLookupDepth; depth++ {
			candidate := filepath.Join(dir, "pageindex-service")
			if found, ok := localServiceSourceDir(candidate); ok {
				return found, "repo", nil
			}
			tried = append(tried, candidate)
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}

	return "", "", fmt.Errorf(
		"找不到 pageindex-service 源码目录（需要包含 %s）：安装包里不包含它（打包契约禁止），"+
			"请把仓库里的 pageindex-service 目录放到应用目录旁，或设置 %s。已查找：%s",
		LocalServiceEntryRelPath, LocalServiceDirEnv, strings.Join(localServiceUnique(tried), "、"))
}

// childEnv 组装子进程环境：继承当前进程环境，再叠加显式配置。
//
// isolateUserSite 只在用受管 venv 时为真：venv 里的包必须自足，把用户级
// site-packages 串进来会让「临时装的包」掩盖缺失依赖。用系统解释器时反过来——
// 用户的 pageindex/uvicorn 常常就装在用户级 site-packages 里，
// 设了 PYTHONNOUSERSITE=1 会直接报 No module named 'pageindex'。
func (s *LocalService) childEnv(serviceDir string, port int, isolateUserSite bool) []string {
	env := make(map[string]string, len(os.Environ())+len(s.opts.Env)+8)
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			continue
		}
		env[key] = value
	}
	for key, value := range s.opts.Env {
		if strings.TrimSpace(value) == "" {
			continue
		}
		env[key] = value
	}

	// PYTHONPATH 用前插：保留用户原有路径，但保证 app 包优先解析到服务目录。
	pythonPath := serviceDir
	if existing := strings.TrimSpace(env["PYTHONPATH"]); existing != "" {
		pythonPath += string(os.PathListSeparator) + existing
	}
	env["PYTHONPATH"] = pythonPath
	env["PAGEINDEX_PORT"] = strconv.Itoa(port)
	env["PYTHONUNBUFFERED"] = "1"
	env["PIP_DISABLE_PIP_VERSION_CHECK"] = "1"
	// 受管 venv 才隔离用户 site-packages；显式配置过的值一律尊重。
	if isolateUserSite {
		if _, exists := env["PYTHONNOUSERSITE"]; !exists {
			env["PYTHONNOUSERSITE"] = "1"
		}
	}
	if dir := strings.TrimSpace(s.opts.DataDir); dir != "" {
		if strings.TrimSpace(env["KNOWLEDGE_LOCAL_PATH"]) == "" {
			env["KNOWLEDGE_LOCAL_PATH"] = filepath.Join(dir, "knowledge")
		}
		if strings.TrimSpace(env["KNOWLEDGE_SELFHOSTED_ROOT"]) == "" {
			env["KNOWLEDGE_SELFHOSTED_ROOT"] = filepath.Join(dir, "knowledge_index")
		}
	}

	out := make([]string, 0, len(env))
	for key, value := range env {
		out = append(out, key+"="+value)
	}
	// 固定顺序：同一份配置两次启动产出同样的 env，排障时可 diff。
	sort.Strings(out)
	return out
}

// ---------------------------------------------------------------------------
// 子进程句柄
// ---------------------------------------------------------------------------

// localServiceRun 是一个被托管的 pageindex-service 子进程。
type localServiceRun struct {
	addr    string
	baseURL string
	cmd     *exec.Cmd

	ready     chan struct{}
	readyOnce sync.Once
	exited    chan struct{}

	mu       sync.Mutex
	outTail  string
	errTail  string
	exitCode int
	exitErr  string
	stopped  bool
	waitErr  error
}

func newLocalServiceRun(addr, baseURL string) *localServiceRun {
	return &localServiceRun{
		addr:    addr,
		baseURL: baseURL,
		ready:   make(chan struct{}),
		exited:  make(chan struct{}),
	}
}

func (r *localServiceRun) markReady() { r.readyOnce.Do(func() { close(r.ready) }) }

// capture 收一行输出：进尾巴，顺手判断就绪标记。
func (r *localServiceRun) capture(chunk string, stderr bool) {
	r.mu.Lock()
	if stderr {
		r.errTail = localServiceTail(r.errTail+chunk, localServiceTailLimit)
	} else {
		r.outTail = localServiceTail(r.outTail+chunk, localServiceTailLimit)
	}
	r.mu.Unlock()
	if localServiceReadyText(chunk) {
		r.markReady()
	}
}

func (r *localServiceRun) stderrTail() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.TrimSpace(r.errTail)
}

func (r *localServiceRun) stdoutTail() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.TrimSpace(r.outTail)
}

// wait 收子进程退出。stdout/stderr 的 copy goroutine 在 Wait 之前结束，
// 所以这里拿到的尾巴是完整的。
func (r *localServiceRun) wait() {
	err := r.cmd.Wait()
	r.mu.Lock()
	r.waitErr = err
	// 只有"成功/失败"两态，用 if/else 比 switch 直白（也满足 QF1002）。
	if err == nil {
		r.exitCode = 0
	} else {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			r.exitCode = exitErr.ExitCode()
		} else {
			r.exitCode = -1
			r.exitErr = err.Error()
		}
	}
	r.mu.Unlock()
	close(r.exited)
}

func (r *localServiceRun) hasExited() bool {
	select {
	case <-r.exited:
		return true
	default:
		return false
	}
}

// stop 杀掉整棵进程树（幂等）。
func (r *localServiceRun) stop() {
	r.mu.Lock()
	already := r.stopped
	r.stopped = true
	r.mu.Unlock()
	if already || r.cmd == nil || r.cmd.Process == nil {
		return
	}
	killChildTree(r.cmd)
}

func (r *localServiceRun) exitSummary() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	summary := "exit code " + strconv.Itoa(r.exitCode)
	if r.exitErr != "" {
		summary += "：" + r.exitErr
	}
	return summary
}

// exitError 把「进程提前退出」翻译成人能读的原因。
func (r *localServiceRun) exitError() error {
	tail := r.stderrTail()
	if tail == "" {
		tail = r.stdoutTail()
	}
	return fmt.Errorf("本地知识库服务启动失败（%s）：%s", r.exitSummary(), localServiceClassifyFailure(tail))
}

// localServiceWriter 把子进程输出接到 run 的尾巴与就绪探测上。
type localServiceWriter struct {
	run    *localServiceRun
	stderr bool
}

func (w localServiceWriter) Write(p []byte) (int, error) {
	w.run.capture(string(p), w.stderr)
	return len(p), nil
}

// ---------------------------------------------------------------------------
// 工具函数
// ---------------------------------------------------------------------------

// localServiceReadyText 判断这段输出里是否出现了就绪标记。
func localServiceReadyText(chunk string) bool {
	lowered := strings.ToLower(chunk)
	for _, marker := range localServiceReadyMarkers {
		if strings.Contains(lowered, marker) {
			return true
		}
	}
	return false
}

// localServiceFreePort 在回环上拿一个空闲端口。
//
// 先 Listen 再 Close：中间有极小的竞争窗口，但比「固定端口 + 冲突重试」简单，
// 而且这里只有一个调用方（Start 串行）。
func localServiceFreePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		return 0, err
	}
	return port, nil
}

func localServicePortOpen(addr string, timeout time.Duration) bool {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// localServiceSourceDir 校验目录里是否有 app/search_api.py。
func localServiceSourceDir(dir string) (string, bool) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", false
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = filepath.Clean(dir)
	}
	entry := filepath.Join(append([]string{abs}, strings.Split(LocalServiceEntryRelPath, "/")...)...)
	if info, statErr := os.Stat(entry); statErr != nil || info.IsDir() {
		return "", false
	}
	return abs, true
}

// localServiceExistingExecutable 判断路径是否是可执行文件，返回绝对路径。
func localServiceExistingExecutable(path string) (string, bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", false
	}
	// 允许只写名字（python）时走 PATH。
	if !strings.ContainsAny(path, `/\`) {
		if resolved, err := exec.LookPath(path); err == nil {
			path = resolved
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	info, statErr := os.Stat(abs)
	if statErr != nil || info.IsDir() {
		return "", false
	}
	return abs, true
}

// localServicePythonExeName 返回 venv 里解释器的文件名。
func localServicePythonExeName() string {
	if runtime.GOOS == "windows" {
		return "python.exe"
	}
	return "python"
}

// localServiceTail 保留文本尾部。
func localServiceTail(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return "…" + text[len(text)-limit:]
}

func localServiceUnique(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

// localServiceClassifyFailure 把 stderr 尾巴翻成一句可执行的建议。
//
// 缺依赖是最常见的失败：解释器在、源码在，但没在这个解释器里装
// requirements.txt。不点明的话用户只会看到一坨 ModuleNotFoundError。
func localServiceClassifyFailure(tail string) string {
	trimmed := strings.TrimSpace(tail)
	lowered := strings.ToLower(trimmed)

	switch {
	case trimmed == "":
		return "子进程没有任何输出就退出了（可能是解释器不可用或参数不被接受）"
	case strings.Contains(lowered, "no module named") || strings.Contains(lowered, "modulenotfounderror"):
		return "缺少 Python 依赖（" + localServiceLastLine(trimmed) + "）：" +
			"请在 " + localServicePythonHint() + " 里执行 pip install -r pageindex-service/requirements.txt"
	case strings.Contains(lowered, "address already in use"):
		return "端口被占用（" + localServiceLastLine(trimmed) + "）：请重新启动以换一个端口"
	case strings.Contains(lowered, "permission denied") || strings.Contains(lowered, "winerror 5"):
		return "权限不足（" + localServiceLastLine(trimmed) + "）"
	default:
		return localServiceLastLine(trimmed)
	}
}

// localServiceLastLine 取最后一行非空输出。
func localServiceLastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return line
		}
	}
	return ""
}

func localServicePythonHint() string {
	return "pageindex-service 使用的 Python 解释器"
}
