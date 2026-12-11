package stack

// stack.go：本地栈编排，对应 local-stack.cjs（1 932 行）。
//
// 三条铁律原样保留，顺序写死在 Start / Stop 里：
//  1. 先引导器（PG + Redis + 迁移），拿到 launcher-ready 的 JSON 行之后才起网关；
//  2. 引导器的就绪信号只认 stdout 里「以 { 开头的整行 JSON」，别的行一律当噪声；
//  3. 停止顺序与启动严格相反：额外引擎 → 网关 → 引擎 → 知识库 → xerj → 引导器。

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 与 local-stack.cjs:55-102 一致的常量。
const (
	LauncherReadyEvent = "launcher-ready"
	LauncherErrorEvent = "launcher-error"

	LauncherTimeout   = 180 * time.Second
	LauncherExitGrace = 20 * time.Second

	GatewayTimeout    = 90 * time.Second
	GatewayHealthPath = "/health"
	GatewayReadyPath  = "/ready"
	GatewaySchemaPath = "/healthz"

	EngineHealthPath = "/healthz"
	EngineTimeout    = 120 * time.Second
	IdleExitCode     = 75

	KnowledgeServiceHealthPath     = "/healthz"
	KnowledgeServiceTimeout        = 120 * time.Second
	KnowledgeServiceIdentity       = "pageindex-search"
	KnowledgeServiceSchema         = "1"
	KnowledgeServiceProbeTimeout   = 1500 * time.Millisecond
	KnowledgeServiceMaxRestarts    = 3
	KnowledgeWorkerMaxRestarts     = 3
	KnowledgeWorkerRestartDelay    = 5 * time.Second
	KnowledgeServiceRestartDelayMs = 3000

	AppSecretMinLength   = 32
	SecretDomainJWT      = "chiron-jwt"
	SecretDomainInternal = "chiron-internal"

	LocalBootstrapEnv      = "LOCAL_BOOTSTRAP"
	DisableRegistrationEnv = "DISABLE_REGISTRATION"

	// PortAttempts 与 defaults.cjs 的 CORE_PORT_ATTEMPTS 一致。
	PortAttempts = 3

	// DefaultHost 与 defaults.cjs 的 DEFAULT_HOST 一致。
	DefaultHost = "127.0.0.1"

	// GatewayPortPrefFilename 来自 main.cjs:970（沿用既有偏好文件，不新造格式）。
	GatewayPortPrefFilename = "gateway-port.pref"

	crashLogTailBytes   = 16 * 1024
	faulthandlerLogName = "engine-faulthandler.log"
	crashReportEndMark  = "=== end ==="
)

// LocalDataSubdirs 与 LOCAL_DATA_SUBDIRS 一致（顺序无关，键名即注入的环境变量名）。
var LocalDataSubdirs = []struct {
	Env string
	Sub string
}{
	{"SKILL_STORE_PATH", "skills"},
	{"MEDIA_STORE_PATH", "media"},
	{"KNOWLEDGE_LOCAL_PATH", "knowledge"},
	{"KNOWLEDGE_SELFHOSTED_ROOT", "knowledge_index"},
	{"PLUGIN_DATA_DIR", "plugins"},
	{"SANDBOX_ROOT", "sandbox"},
	{"SPEECH_LOCAL_MODEL_DIR", "models"},
	{"LOG_DIR", "logs"},
}

// ---------------------------------------------------------------------------
// 类型
// ---------------------------------------------------------------------------

// LaunchSpec 对应 { command, cwd, args }。
type LaunchSpec struct {
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
	Cwd     string   `json:"cwd,omitempty"`
}

// LauncherInfo 是 launcher-ready 事件里的连接信息。
type LauncherInfo struct {
	PgDSN        string         `json:"pgDsn"`
	RedisAddr    string         `json:"redisAddr"`
	DataDir      string         `json:"dataDir,omitempty"`
	PgBackend    string         `json:"pgBackend,omitempty"`
	PgPort       int            `json:"pgPort,omitempty"`
	RedisBackend string         `json:"redisBackend,omitempty"`
	RedisPort    int            `json:"redisPort,omitempty"`
	Migration    map[string]any `json:"migration,omitempty"`
	StartupMS    int            `json:"startupMs,omitempty"`
}

// LauncherEvent 是解析后的事件（error 事件只带 error 字段）。
type LauncherEvent struct {
	Event string
	Error string
	Info  LauncherInfo
}

// ReadyState 对应网关 /ready 摘要。
type ReadyState struct {
	Postgres       string `json:"postgres"`
	Redis          string `json:"redis"`
	SchemaMismatch bool   `json:"schemaMismatch,omitempty"`
}

// SchemaMismatch 对应 /healthz 的 schema_mismatch 载荷。
type SchemaMismatch struct {
	Expected string   `json:"expected"`
	Actual   string   `json:"actual"`
	Reason   string   `json:"reason,omitempty"`
	Missing  []string `json:"missing,omitempty"`
	Fix      string   `json:"fix"`
}

// EngineState 对应 startLocalStack 返回值里的 engine 字段。
type EngineState struct {
	OK      bool   `json:"ok"`
	Address string `json:"address,omitempty"`
	Port    int    `json:"port,omitempty"`
	// Reason/Message 区分"未配置（纯 Go 运行）"与"配置了但起不来"。
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// KnowledgeSecrets 对应 knowledgeSecrets（模型名 / baseUrl / apiKey）。
type KnowledgeSecrets struct {
	Model   string `json:"model,omitempty"`
	BaseURL string `json:"baseUrl,omitempty"`
	APIKey  string `json:"apiKey,omitempty"`
}

// EngineExitInfo 是 onEngineExit 的载荷（与 watchEngineExit 的字段一致）。
type EngineExitInfo struct {
	Code       *int   `json:"code"`
	Signal     string `json:"signal"`
	Address    string `json:"address"`
	StderrTail string `json:"stderrTail"`
	At         string `json:"at"`
}

// GiveUpInfo 是 onSupervisorGiveUp 的载荷，含崩溃日志摘要。
type GiveUpInfo struct {
	Code            *int            `json:"code"`
	Signal          string          `json:"signal"`
	StderrTail      string          `json:"stderrTail,omitempty"`
	At              string          `json:"at,omitempty"`
	Reason          string          `json:"reason,omitempty"`
	CrashesInWindow int             `json:"crashesInWindow,omitempty"`
	CrashLog        *EngineCrashLog `json:"crashLog,omitempty"`
}

// EngineCrashLog 对应 engineCrashLogInfo 的返回。
type EngineCrashLog struct {
	Path     string `json:"path"`
	LastLine string `json:"lastLine"`
	At       string `json:"at"`
	Size     int64  `json:"size"`
}

// Timings 把源文件的 options.timeoutMs / intervalMs 集中成一份可注入配置。
type Timings struct {
	Launcher      time.Duration
	LauncherGrace time.Duration
	Gateway       time.Duration
	Engine        time.Duration
	Knowledge     time.Duration
	Poll          time.Duration
}

func (t Timings) withDefaults() Timings {
	if t.Launcher <= 0 {
		t.Launcher = LauncherTimeout
	}
	if t.LauncherGrace <= 0 {
		t.LauncherGrace = LauncherExitGrace
	}
	if t.Gateway <= 0 {
		t.Gateway = GatewayTimeout
	}
	if t.Engine <= 0 {
		t.Engine = EngineTimeout
	}
	if t.Knowledge <= 0 {
		t.Knowledge = KnowledgeServiceTimeout
	}
	if t.Poll <= 0 {
		t.Poll = 500 * time.Millisecond
	}
	return t
}

// Options 是 startLocalStack(options) 的 Go 形态：字段名对齐源文件的键。
type Options struct {
	DataDir      string
	ResourcesDir string
	// RepoRoot 是开发态仓库根（用于定位 migrations/sql 与源码态资源）。
	RepoRoot string
	WebRoot  string

	Launcher   LaunchSpec
	GatewayExe string
	Port       int
	AppSecret  string

	Engine        *LaunchSpec
	EnginePort    int
	Knowledge     *LaunchSpec
	KnowledgePort int

	KnowledgeSecrets *KnowledgeSecrets

	Env map[string]string

	// LocalStackMode 选择本地栈的实现：
	//
	//	""        → 自动：resources/pg 与 resources/redis 都在就用原生，否则回退 Python 引导器
	//	"native"  → 强制 Go 原生（PG/Redis 由本进程拉起）
	//	"launcher"→ 强制 Python 引导器（迁移期的回退路径）
	LocalStackMode string

	// DisableXerj 对应 options.xerj === false。
	DisableXerj bool
	// NoReuseExisting 对应 options.reuseExisting === false。
	NoReuseExisting bool

	// SkipGateway 为 true 时不拉起网关子进程：P4-2 之后网关 handler 树跑在 Wails
	// 进程内（gatewayboot 构建，前端走绑定、引擎走回环 HTTP）。端口仍然分配，
	// 因为引擎要用 GATEWAY_INTERNAL_URL 回调。见 docs/plans.md 附录 A 第 2 条。
	SkipGateway bool

	OnEngineExit       func(EngineExitInfo)
	OnSupervisorGiveUp func(role string, info GiveUpInfo)
	OnRuntimeStage     func(StageInfo)
	OnRuntimeLine      func(string)

	Timings    Timings
	HTTPClient *http.Client
	Logf       func(string)
}

// PortAttempt 记录一次端口重试。
type PortAttempt struct {
	Attempt      int    `json:"attempt"`
	Port         int    `json:"port"`
	PortConflict bool   `json:"portConflict"`
	Message      string `json:"message"`
}

// PortConflictError 是端口冲突重试用尽后的错误（带每次尝试）。
type PortConflictError struct {
	Message      string
	Reason       string
	StderrTail   string
	StdoutTail   string
	Attempts     []PortAttempt
	PortConflict bool
}

func (e *PortConflictError) Error() string { return e.Message }

// knowledgeRecord 对应 state.knowledge。
type knowledgeRecord struct {
	service  *process
	worker   *process
	port     int
	baseURL  string
	ready    bool
	adopted  bool
	health   map[string]any
	attempts int
}

type attachedInfo struct {
	dataDir string
	baseURL string
	port    int
}

// restartContext 对应 state.restartCtx。
type restartContext struct {
	info                 LauncherInfo
	options              Options
	enginePort           int
	gatewayPort          int
	knowledgeServicePort int
	engineAddress        string
	onEngineExit         func(EngineExitInfo)
}

// Started 是 Start 的返回值（对应 startLocalStack 的对象字面量）。
type Started struct {
	// LocalStackPath 是本次启动实际走的本地栈实现：
	//   "native"   Go 原生（PG/Redis 由 Go 拉起）
	//   "launcher" Python 引导器（**已弃用**，仅存量资源环境回退时出现）
	LocalStackPath string           `json:"localStackPath,omitempty"`
	BaseURL        string           `json:"baseUrl"`
	Port           int              `json:"port"`
	Ready          ReadyState       `json:"ready"`
	SchemaMismatch *SchemaMismatch  `json:"schemaMismatch,omitempty"`
	Launcher       LauncherInfo     `json:"launcher"`
	Engine         EngineState      `json:"engine"`
	Reused         bool             `json:"reused,omitempty"`
	Knowledge      *KnowledgeResult `json:"knowledge,omitempty"`
}

// StopResult 对应 stopLocalStack 的返回。
type StopResult struct {
	GatewayStopped   bool `json:"gatewayStopped"`
	EngineStopped    bool `json:"engineStopped"`
	KnowledgeStopped bool `json:"knowledgeStopped"`
	LauncherStopped  bool `json:"launcherStopped"`
	Detached         bool `json:"detached,omitempty"`
}

// Stack 是本地栈编排器。所有状态都在 mu 后面，方法可并发调用。
type Stack struct {
	mu  sync.Mutex
	opt Options
	tr  Timings

	launcher    *process
	nativeStack *nativeStack
	// localStackPath 记录本次启动实际走的路（native / launcher）。
	localStackPath string
	engine         *process
	extraEngines   []*process
	knowledge      *knowledgeRecord
	xerj           *process
	gateway        *process
	attached       *attachedInfo
	supervisor     *Supervisor
	restartCtx     *restartContext

	stopping      bool
	engineFailure *EngineResult
	ownedDataDir  string
	// gatewayEnv 是 SkipGateway 模式下构建好的网关环境变量（含 POSTGRES_DSN /
	// APP_SECRET / JWT_SECRET 等），交给进程内的 gatewayboot 使用。
	// 只在内存里，不落盘——DSN 里带口令。
	gatewayEnv map[string]string

	trace []string

	ctx    context.Context
	cancel context.CancelFunc

	clientOnce sync.Once
	client     *http.Client
}

// New 构造编排器。零值 Options 不可用，至少要有 Launcher / GatewayExe。
func New(opt Options) *Stack {
	if opt.Logf == nil {
		opt.Logf = func(string) {}
	}
	return &Stack{opt: opt, tr: opt.Timings.withDefaults(), trace: make([]string, 0, 16)}
}

// Trace 返回启动/停止轨迹（测试断言顺序用，也是排障时的实际发生顺序）。
func (s *Stack) Trace() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.trace))
	copy(out, s.trace)
	return out
}

func (s *Stack) logf(format string, args ...any) {
	s.opt.Logf(fmt.Sprintf(format, args...))
}

// note 记一个编排步骤：进轨迹、进日志。
func (s *Stack) note(step string) {
	s.mu.Lock()
	s.trace = append(s.trace, step)
	s.mu.Unlock()
	s.logf("[local-stack] %s", step)
}

func (s *Stack) ensureCtx() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx == nil {
		s.ctx, s.cancel = context.WithCancel(context.Background())
	}
	return s.ctx
}

func (s *Stack) httpClient() *http.Client {
	s.clientOnce.Do(func() {
		if s.opt.HTTPClient != nil {
			s.client = s.opt.HTTPClient
			return
		}
		s.client = &http.Client{Timeout: 5 * time.Second}
	})
	return s.client
}

// ---------------------------------------------------------------------------
// 纯函数：路径、密钥、环境、解析
// ---------------------------------------------------------------------------

// LocalDataPaths 对应 localDataPaths。
func LocalDataPaths(dataDir string) map[string]string {
	root := strings.TrimSpace(dataDir)
	if root == "" {
		return map[string]string{}
	}
	out := make(map[string]string, len(LocalDataSubdirs))
	for _, item := range LocalDataSubdirs {
		out[item.Env] = filepath.Join(root, item.Sub)
	}
	return out
}

// ResolveResourcesDir 对应 resolveResourcesDir。
func ResolveResourcesDir(explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	return defaultResourcesDir()
}

// ResolveWebRoot 对应 resolveWebRoot：<resources>/web 优先，其次 devDist，都要求有 index.html。
func ResolveWebRoot(resourcesDir, devDist string) string {
	candidates := make([]string, 0, 2)
	if strings.TrimSpace(resourcesDir) != "" {
		candidates = append(candidates, filepath.Join(resourcesDir, "web"))
	}
	if strings.TrimSpace(devDist) != "" {
		candidates = append(candidates, devDist)
	}
	for _, candidate := range candidates {
		if fileExists(filepath.Join(candidate, "index.html")) {
			return candidate
		}
	}
	return ""
}

// DeriveSubsecret 对应 deriveSubsecret：HMAC-SHA256 + base64url（无 padding）。
func DeriveSubsecret(appSecret, domain string) string {
	mac := hmac.New(sha256.New, []byte(appSecret))
	mac.Write([]byte(domain))
	return base64RawURL(mac.Sum(nil))
}

// ApplyLocalModeSecrets 对应 applyLocalModeSecrets。
func ApplyLocalModeSecrets(env map[string]string, appSecret string) {
	env["JWT_SECRET"] = DeriveSubsecret(appSecret, SecretDomainJWT)
	env["INTERNAL_TOKEN"] = DeriveSubsecret(appSecret, SecretDomainInternal)
}

// IsValidPort 对应 isValidPort。
func IsValidPort(port int) bool { return port > 0 && port <= 65535 }

// IsPortConflict 对应 defaults.cjs 的 isPortConflict（同一串匹配模式）。
var portConflictPatterns = []string{
	"address already in use",
	"address in use",
	"eaddrinuse",
	"only one usage of each socket address",
	"port is already allocated",
	"could not bind",
	"failed to bind",
	"cannot bind",
	"bind failed",
	"another server might be running",
	"port already in use",
}

func IsPortConflict(text string) bool {
	value := strings.ToLower(text)
	if value == "" {
		return false
	}
	for _, pattern := range portConflictPatterns {
		if strings.Contains(value, pattern) {
			return true
		}
	}
	return false
}

// PickFreePort 对应 components.pickFreePort：绑 0 端口取号再关掉。
func PickFreePort() (int, error) {
	listener, err := net.Listen("tcp", DefaultHost+":0")
	if err != nil {
		return 0, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		return 0, err
	}
	return port, nil
}

// IsPortListening 对应 components.isPortListening。
func IsPortListening(port int, timeout time.Duration) bool {
	if !IsValidPort(port) {
		return false
	}
	if timeout <= 0 {
		timeout = 500 * time.Millisecond
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", DefaultHost, port), timeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// DataDirKeyOf 对应 dataDirKeyOf：规范化路径的 sha256 前 16 位。
func DataDirKeyOf(dataDir string) string {
	text := strings.TrimSpace(dataDir)
	if text == "" {
		return ""
	}
	normalized := strings.ToLower(strings.ReplaceAll(text, "\\", "/"))
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])[:16]
}

// ParseLauncherLine 对应 parseLauncherLine：只认整行 JSON，别的行返回 false。
func ParseLauncherLine(line string) (LauncherEvent, bool) {
	text := strings.TrimSpace(line)
	if !strings.HasPrefix(text, "{") {
		return LauncherEvent{}, false
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil || parsed == nil {
		return LauncherEvent{}, false
	}
	if event, _ := parsed["event"].(string); event == LauncherErrorEvent {
		message, _ := parsed["error"].(string)
		if message == "" {
			message = "未知错误"
		}
		return LauncherEvent{Event: LauncherErrorEvent, Error: message}, true
	}
	if event, _ := parsed["event"].(string); event != LauncherReadyEvent {
		return LauncherEvent{}, false
	}

	stringField := func(key string) string {
		value, _ := parsed[key].(string)
		return value
	}
	migration, _ := parsed["migration"].(map[string]any)
	info := LauncherInfo{
		PgDSN:        strings.TrimSpace(stringField("pg_dsn")),
		RedisAddr:    strings.TrimSpace(stringField("redis_addr")),
		DataDir:      stringField("data_dir"),
		PgBackend:    stringField("pg_backend"),
		PgPort:       intField(parsed["pg_port"]),
		RedisBackend: stringField("redis_backend"),
		RedisPort:    intField(parsed["redis_port"]),
		Migration:    migration,
		StartupMS:    intField(parsed["startup_ms"]),
	}
	return LauncherEvent{Event: LauncherReadyEvent, Info: info}, true
}

// GatewayEnvOptions 对应 buildGatewayEnv 的 options。
type GatewayEnvOptions struct {
	Env                 map[string]string
	Port                int
	AppSecret           string
	DataDir             string
	InstanceID          string
	InstanceProtocol    int
	DataDirKey          string
	PythonEngineAddress string
	ResourcesDir        string
	WebRoot             string
}

// BuildGatewayEnv 对应 buildGatewayEnv：逐键照抄，含 LOCAL_BOOTSTRAP / DISABLE_REGISTRATION 的默认值。
func BuildGatewayEnv(info LauncherInfo, opt GatewayEnvOptions) (map[string]string, error) {
	if info.PgDSN == "" {
		return nil, errors.New("引导器未提供 PostgreSQL DSN，网关起不来")
	}
	appSecret := strings.TrimSpace(opt.AppSecret)
	if len(appSecret) < AppSecretMinLength {
		return nil, fmt.Errorf("APP_SECRET 至少需要 %d 个字符（网关会拒绝启动），当前 %d 个", AppSecretMinLength, len(appSecret))
	}
	if !IsValidPort(opt.Port) {
		return nil, fmt.Errorf("网关端口非法：%d", opt.Port)
	}

	env := EnvMap(MergeEnv(os.Environ(), opt.Env))
	env["POSTGRES_DSN"] = info.PgDSN
	env["PORT"] = strconv.Itoa(opt.Port)
	env["APP_SECRET"] = appSecret
	if _, ok := opt.Env["BIND_HOST"]; !ok {
		env["BIND_HOST"] = DefaultHost
	}
	ApplyLocalModeSecrets(env, appSecret)

	if instanceID := strings.TrimSpace(opt.InstanceID); instanceID != "" {
		env["CHIRON_INSTANCE_ID"] = instanceID
		protocol := opt.InstanceProtocol
		if protocol == 0 {
			protocol = InstanceProtocol
		}
		env["CHIRON_INSTANCE_PROTOCOL"] = strconv.Itoa(protocol)
		if key := strings.TrimSpace(opt.DataDirKey); key != "" {
			env["CHIRON_DATA_DIR_KEY"] = key
		}
	}

	gatewayDataDir := strings.TrimSpace(opt.DataDir)
	dataPaths := LocalDataPaths(gatewayDataDir)
	if dataPaths["PLUGIN_DATA_DIR"] != "" {
		env["CHIRON_DATA_DIR"] = gatewayDataDir
		env["STORAGE_ROOT"] = gatewayDataDir
		env["PLUGIN_DATA_DIR"] = dataPaths["PLUGIN_DATA_DIR"]
	}

	if strings.TrimSpace(info.RedisAddr) != "" {
		env["REDIS_ADDR"] = strings.TrimSpace(info.RedisAddr)
	}
	if addr := strings.TrimSpace(opt.PythonEngineAddress); addr != "" {
		env["PYTHON_ENGINE_ADDRESS"] = addr
	}
	if _, ok := opt.Env["AGENT_SUBMIT_TIMEOUT"]; !ok {
		env["AGENT_SUBMIT_TIMEOUT"] = "15m"
	}
	if _, ok := opt.Env["AGENT_GOAL_TIMEOUT"]; !ok {
		env["AGENT_GOAL_TIMEOUT"] = "72h"
	}

	resourcesDir := ResolveResourcesDir(opt.ResourcesDir)
	if resourcesDir != "" {
		migrations := filepath.Join(resourcesDir, "migrations", "versions")
		if fileExists(migrations) {
			if env["CHIRON_RESOURCES_DIR"] == "" {
				env["CHIRON_RESOURCES_DIR"] = resourcesDir
			}
			if env["MIGRATIONS_DIR"] == "" {
				env["MIGRATIONS_DIR"] = migrations
			}
		}
	}

	webRoot := strings.TrimSpace(opt.WebRoot)
	if webRoot == "" {
		webRoot = ResolveWebRoot(resourcesDir, "")
	}
	if webRoot != "" {
		env["CHIRON_WEB_ROOT"] = webRoot
	}

	if env[LocalBootstrapEnv] == "" {
		env[LocalBootstrapEnv] = "1"
	}
	env[DisableRegistrationEnv] = "1"
	return env, nil
}

// EngineEnvOptions 对应 buildEngineEnv 的 options。
type EngineEnvOptions struct {
	Env                  map[string]string
	Port                 int
	AppSecret            string
	DataDir              string
	AdvertiseURL         string
	ResourcesDir         string
	GatewayPort          int
	KnowledgeServicePort int
	EngineToggles        *map[string]bool
}

// BuildEngineEnv 对应 buildEngineEnv：开关、数据目录、沙箱降级、Playwright 路径、内部地址。
func BuildEngineEnv(info LauncherInfo, opt EngineEnvOptions) (map[string]string, error) {
	if info.PgDSN == "" {
		return nil, errors.New("引导器未提供 PostgreSQL DSN，引擎起不来")
	}
	appSecret := strings.TrimSpace(opt.AppSecret)
	if len(appSecret) < AppSecretMinLength {
		return nil, fmt.Errorf("APP_SECRET 至少需要 %d 个字符（引擎会拒绝启动），当前 %d 个", AppSecretMinLength, len(appSecret))
	}
	if !IsValidPort(opt.Port) {
		return nil, fmt.Errorf("引擎端口非法：%d", opt.Port)
	}

	engineToggles := ReadEngineEnvSettings(opt.DataDir)
	if opt.EngineToggles != nil {
		engineToggles = *opt.EngineToggles
	}

	env := EnvMap(MergeEnv(os.Environ(), TogglesToEnv(engineToggles)))
	env = EnvMap(MergeEnv(envSlice(env), opt.Env))
	env["APP_SECRET"] = appSecret
	env["POSTGRES_DSN"] = info.PgDSN
	ApplyLocalModeSecrets(env, appSecret)
	env["HTTP_HOST"] = DefaultHost
	env["HTTP_PORT"] = strconv.Itoa(opt.Port)
	if _, ok := opt.Env["ENGINE_ADVERTISE_URL"]; !ok {
		advertise := strings.TrimSpace(opt.AdvertiseURL)
		if advertise == "" {
			advertise = fmt.Sprintf("http://%s:%d", DefaultHost, opt.Port)
		}
		env["ENGINE_ADVERTISE_URL"] = advertise
	}
	env["DEGRADED_MODE"] = "true"
	if _, ok := opt.Env["SANDBOX_BACKEND"]; !ok {
		env["SANDBOX_BACKEND"] = "local"
	}
	if _, ok := opt.Env["SANDBOX_ISOLATION_ALLOW_DOWNGRADE"]; !ok {
		env["SANDBOX_ISOLATION_ALLOW_DOWNGRADE"] = "true"
	}

	// **Playwright 已移除**（按迁移目标：浏览器能力后续由扩展实现）。
	//
	// 原来这里会在 `<resources>/playwright-browsers/<platform>` 存在时注入
	// `PLAYWRIGHT_BROWSERS_PATH`。现在不再注入——安装包也不再打包浏览器。
	// 若旧资源目录里还留着那批文件，只是**被忽略**，这里留一条 WARN 免得用户
	// 以为"浏览器还在用"，同时也方便排查"为什么浏览器工具没了"。
	if resourcesDir := ResolveResourcesDir(opt.ResourcesDir); resourcesDir != "" {
		if legacy := filepath.Join(resourcesDir, "playwright-browsers"); fileExists(legacy) {
			// 只在**显式传入**资源目录残留时提示一次，不阻断启动。
			env["CHIRON_LEGACY_PLAYWRIGHT_DIR"] = legacy
		}
	}

	dataPaths := LocalDataPaths(opt.DataDir)
	for _, name := range []string{
		"SKILL_STORE_PATH", "MEDIA_STORE_PATH", "KNOWLEDGE_LOCAL_PATH",
		"PLUGIN_DATA_DIR", "SANDBOX_ROOT", "SPEECH_LOCAL_MODEL_DIR",
	} {
		if dataPaths[name] != "" {
			if _, ok := opt.Env[name]; !ok {
				env[name] = dataPaths[name]
			}
		}
	}

	resourcesDir := ResolveResourcesDir(opt.ResourcesDir)
	if resourcesDir != "" {
		if _, ok := opt.Env["CHIRON_RESOURCES_DIR"]; !ok {
			env["CHIRON_RESOURCES_DIR"] = resourcesDir
		}
	}
	if dataPaths["LOG_DIR"] != "" {
		if _, ok := opt.Env["LOG_DIR"]; !ok {
			env["LOG_DIR"] = dataPaths["LOG_DIR"]
		}
	}
	if resourcesDir != "" {
		if _, ok := opt.Env["CHIRON_ZCODE_PLUGINS_PATH"]; !ok {
			env["CHIRON_ZCODE_PLUGINS_PATH"] = filepath.Join(resourcesDir, "zcode-plugins")
		}
	}

	if IsValidPort(opt.GatewayPort) {
		env["GATEWAY_INTERNAL_URL"] = fmt.Sprintf("http://%s:%d", DefaultHost, opt.GatewayPort)
	}
	if IsValidPort(opt.KnowledgeServicePort) {
		env["KNOWLEDGE_SERVICE_URL"] = fmt.Sprintf("http://%s:%d", DefaultHost, opt.KnowledgeServicePort)
	}
	if redisAddr := strings.TrimSpace(info.RedisAddr); redisAddr != "" {
		if strings.Contains(redisAddr, "://") {
			env["REDIS_URL"] = redisAddr
		} else {
			env["REDIS_URL"] = "redis://" + redisAddr
		}
	}
	return env, nil
}

// KnowledgeEnvOptions 对应 buildKnowledgeServiceEnv 的 options。
type KnowledgeEnvOptions struct {
	Env              map[string]string
	Port             int
	AppSecret        string
	DataDir          string
	GatewayPort      int
	KnowledgeSecrets *KnowledgeSecrets
}

// BuildKnowledgeServiceEnv 对应 buildKnowledgeServiceEnv：密钥、端口、内部地址、模型来源三级回退。
func BuildKnowledgeServiceEnv(info LauncherInfo, opt KnowledgeEnvOptions) map[string]string {
	env := EnvMap(MergeEnv(os.Environ(), opt.Env))

	if appSecret := strings.TrimSpace(opt.AppSecret); appSecret != "" {
		env["APP_SECRET"] = appSecret
		applyLocalModeSecretsMap(env, appSecret)
	}
	if strings.TrimSpace(info.PgDSN) != "" {
		env["POSTGRES_DSN"] = strings.TrimSpace(info.PgDSN)
	}
	if redisAddr := strings.TrimSpace(info.RedisAddr); redisAddr != "" {
		if strings.Contains(redisAddr, "://") {
			env["REDIS_URL"] = redisAddr
		} else {
			env["REDIS_URL"] = "redis://" + redisAddr
		}
	}
	if IsValidPort(opt.Port) {
		env["PAGEINDEX_PORT"] = strconv.Itoa(opt.Port)
	}
	if IsValidPort(opt.GatewayPort) {
		env["GATEWAY_INTERNAL_URL"] = fmt.Sprintf("http://%s:%d", DefaultHost, opt.GatewayPort)
	}

	dataPaths := LocalDataPaths(opt.DataDir)
	for _, name := range []string{"KNOWLEDGE_LOCAL_PATH", "KNOWLEDGE_SELFHOSTED_ROOT"} {
		if dataPaths[name] != "" {
			if _, ok := opt.Env[name]; !ok {
				env[name] = dataPaths[name]
			}
		}
	}

	if secrets := opt.KnowledgeSecrets; secrets != nil {
		if model := strings.TrimSpace(secrets.Model); model != "" {
			if env["KNOWLEDGE_SELFHOSTED_CHAT_MODEL"] == "" {
				env["KNOWLEDGE_SELFHOSTED_CHAT_MODEL"] = model
			}
			if env["KNOWLEDGE_SELFHOSTED_INDEX_MODEL"] == "" {
				env["KNOWLEDGE_SELFHOSTED_INDEX_MODEL"] = model
			}
		}
		if baseURL := strings.TrimSpace(secrets.BaseURL); baseURL != "" && env["KNOWLEDGE_SELFHOSTED_LLM_BASE_URL"] == "" {
			env["KNOWLEDGE_SELFHOSTED_LLM_BASE_URL"] = baseURL
		}
		if apiKey := strings.TrimSpace(secrets.APIKey); apiKey != "" && env["KNOWLEDGE_SELFHOSTED_LLM_API_KEY"] == "" {
			env["KNOWLEDGE_SELFHOSTED_LLM_API_KEY"] = apiKey
		}
	}

	pickEnv := func(names ...string) string {
		for _, name := range names {
			if value, ok := opt.Env[name]; ok {
				if trimmed := strings.TrimSpace(value); trimmed != "" {
					return trimmed
				}
			}
			if trimmed := strings.TrimSpace(os.Getenv(name)); trimmed != "" {
				return trimmed
			}
		}
		return ""
	}
	if chatModel := pickEnv("OPENAI_MODEL", "LLM_MODEL"); chatModel != "" {
		if env["KNOWLEDGE_SELFHOSTED_CHAT_MODEL"] == "" {
			env["KNOWLEDGE_SELFHOSTED_CHAT_MODEL"] = chatModel
		}
		if env["KNOWLEDGE_SELFHOSTED_INDEX_MODEL"] == "" {
			env["KNOWLEDGE_SELFHOSTED_INDEX_MODEL"] = chatModel
		}
	}
	if baseURL := pickEnv("LLM_BASE_URL", "OPENAI_BASE_URL"); baseURL != "" && env["KNOWLEDGE_SELFHOSTED_LLM_BASE_URL"] == "" {
		env["KNOWLEDGE_SELFHOSTED_LLM_BASE_URL"] = baseURL
	}
	if apiKey := pickEnv("LLM_API_KEY", "OPENAI_API_KEY"); apiKey != "" && env["KNOWLEDGE_SELFHOSTED_LLM_API_KEY"] == "" {
		env["KNOWLEDGE_SELFHOSTED_LLM_API_KEY"] = apiKey
	}
	return env
}

// ---------------------------------------------------------------------------
// 引导器
// ---------------------------------------------------------------------------

func (s *Stack) startLauncher(ctx context.Context) (LauncherInfo, error) {
	spec := s.opt.Launcher
	if strings.TrimSpace(spec.Command) == "" {
		return LauncherInfo{}, errors.New("缺少引导器启动信息（command）")
	}
	args := materializeArgs(spec.Args, []string{"-m", "app.launcher"})
	if strings.TrimSpace(s.opt.DataDir) != "" {
		args = append(args, "--data-dir", s.opt.DataDir)
	}
	env := MergeEnv(os.Environ(), map[string]string{
		"PYTHONUTF8":       "1",
		"PYTHONIOENCODING": "utf-8",
	})
	env = MergeEnv(env, s.opt.Env)

	events := make(chan LauncherEvent, 1)
	p, err := spawnProcess(ctx, spawnSpec{
		Command:   spec.Command,
		Args:      args,
		Dir:       spec.Cwd,
		Env:       env,
		WantStdin: true,
		OnLine: func(line string) {
			parsed, ok := ParseLauncherLine(line)
			if !ok {
				return
			}
			select {
			case events <- parsed:
			default:
			}
		},
	})
	if err != nil {
		return LauncherInfo{}, fmt.Errorf("引导器启动失败：%w", err)
	}

	s.mu.Lock()
	s.launcher = p
	s.mu.Unlock()
	s.note("launcher.start")

	timer := time.NewTimer(s.tr.Launcher)
	defer timer.Stop()

	select {
	case event := <-events:
		if event.Event == LauncherErrorEvent {
			s.note("launcher.error")
			return LauncherInfo{}, &LauncherError{Message: "引导器内部错误：" + event.Error, StderrTail: p.stderr()}
		}
		s.note("launcher.ready")
		return event.Info, nil
	case <-p.done:
		code, _ := p.exitStatus()
		return LauncherInfo{}, &LauncherError{
			Message:    fmt.Sprintf("引导器未就绪即退出（退出码 %d）%s", code, describeTail(p.stderr())),
			StderrTail: p.stderr(),
		}
	case <-timer.C:
		return LauncherInfo{}, &LauncherError{
			Message: fmt.Sprintf("引导器在 %ds 内没有就绪%s%s",
				int(s.tr.Launcher/time.Second), describeTail(p.stderr()), describeStdout(p.stdout())),
			StderrTail: p.stderr(),
		}
	case <-ctx.Done():
		return LauncherInfo{}, fmt.Errorf("引导器启动被取消：%w", ctx.Err())
	}
}

// LauncherError 是引导器阶段的错误，带 stderr 尾巴。
type LauncherError struct {
	Message    string
	StderrTail string
}

func (e *LauncherError) Error() string { return e.Message }

func describeTail(stderrTail string) string {
	tail := strings.TrimSpace(stderrTail)
	if tail == "" {
		return ""
	}
	return "\n\n引导器输出（尾部）：\n" + tail
}

func describeStdout(stdoutTail string) string {
	tail := strings.TrimSpace(stdoutTail)
	if tail == "" {
		return ""
	}
	return "\n\n引导器 stdout（尾部）：\n" + tail
}

// stopLauncher 对应 stopLauncher：先关 stdin 等它自己退，超时才树杀。
func (s *Stack) stopLauncher(grace time.Duration) bool {
	s.mu.Lock()
	p := s.launcher
	s.launcher = nil
	s.mu.Unlock()
	if p == nil {
		return false
	}
	s.note("launcher.stop")
	if p.hasExited() {
		return true
	}
	p.closeStdin()
	if p.waitExit(grace) {
		return true
	}
	if !killTree(p) {
		_ = killProcess(p)
	}
	p.waitExit(5 * time.Second)
	return false
}

// ---------------------------------------------------------------------------
// 网关
// ---------------------------------------------------------------------------

// GatewayStartOptions 对应 startGateway 的 options。
type GatewayStartOptions struct {
	Port                int
	PythonEngineAddress string
	InstanceID          string
	InstanceProtocol    int
	DataDirKey          string
	RetryPortConflict   bool
	Timeout             time.Duration
}

// GatewayResult 对应 spawnGatewayOnce 的返回。
type GatewayResult struct {
	Record         *process
	BaseURL        string
	Port           int
	Ready          ReadyState
	SchemaMismatch *SchemaMismatch
	StderrTail     string
}

func (s *Stack) startGateway(ctx context.Context, info LauncherInfo, opt GatewayStartOptions) (*GatewayResult, error) {
	if strings.TrimSpace(s.opt.GatewayExe) == "" {
		return nil, errors.New("未找到 Go 网关可执行文件")
	}
	attempts := PortAttempts
	if !opt.RetryPortConflict {
		attempts = 1
	}
	if opt.Timeout <= 0 {
		opt.Timeout = s.tr.Gateway
	}

	tried := make([]PortAttempt, 0, attempts)
	var lastErr error
	for index := 0; index < attempts; index++ {
		port := opt.Port
		if index > 0 {
			free, err := PickFreePort()
			if err != nil {
				return nil, err
			}
			port = free
		}
		oneShot := opt
		oneShot.Port = port
		result, err := s.spawnGatewayOnce(ctx, info, oneShot)
		if err == nil {
			return result, nil
		}
		lastErr = err
		text := ""
		var conflictErr *PortConflictError
		if errors.As(err, &conflictErr) {
			text = conflictErr.StderrTail + "\n" + conflictErr.Message
		} else {
			text = err.Error()
		}
		portConflict := IsPortConflict(text)
		s.stopGateway(ctx)
		tried = append(tried, PortAttempt{
			Attempt:      index + 1,
			Port:         port,
			PortConflict: portConflict,
			Message:      err.Error(),
		})
		s.note(fmt.Sprintf("gateway.retry attempt=%d port=%d conflict=%t", index+1, port, portConflict))
		if !portConflict {
			break
		}
	}

	message := "网关启动失败"
	if lastErr != nil {
		message = lastErr.Error()
	}
	portConflict := false
	if len(tried) > 0 {
		portConflict = tried[len(tried)-1].PortConflict
	}
	return nil, &PortConflictError{Message: message, Reason: "gateway-failed", Attempts: tried, PortConflict: portConflict}
}

func (s *Stack) spawnGatewayOnce(ctx context.Context, info LauncherInfo, opt GatewayStartOptions) (*GatewayResult, error) {
	if !IsValidPort(opt.Port) {
		return nil, &PortConflictError{Message: fmt.Sprintf("网关端口非法：%d", opt.Port), Reason: "bad-port"}
	}
	env, err := BuildGatewayEnv(info, GatewayEnvOptions{
		Env:                 s.opt.Env,
		Port:                opt.Port,
		AppSecret:           s.opt.AppSecret,
		DataDir:             s.opt.DataDir,
		InstanceID:          opt.InstanceID,
		InstanceProtocol:    opt.InstanceProtocol,
		DataDirKey:          opt.DataDirKey,
		PythonEngineAddress: opt.PythonEngineAddress,
		ResourcesDir:        s.opt.ResourcesDir,
		WebRoot:             s.opt.WebRoot,
	})
	if err != nil {
		return nil, &PortConflictError{Message: err.Error(), Reason: "gateway-env"}
	}

	baseURL := fmt.Sprintf("http://%s:%d", DefaultHost, opt.Port)
	p, err := spawnProcess(ctx, spawnSpec{
		Command: s.opt.GatewayExe,
		Dir:     s.opt.DataDir,
		Env:     envSlice(env),
	})
	if err != nil {
		return nil, &PortConflictError{Message: fmt.Sprintf("网关启动失败：%v", err), Reason: "spawn-failed"}
	}
	p.port = opt.Port
	p.baseURL = baseURL

	s.mu.Lock()
	s.gateway = p
	s.mu.Unlock()
	s.note("gateway.start")

	deadline := time.Now().Add(opt.Timeout)
	for time.Now().Before(deadline) {
		if p.hasExited() {
			code, _ := p.exitStatus()
			return nil, &PortConflictError{
				Message:    fmt.Sprintf("网关启动后立即退出（退出码 %d）%s", code, describeTail(p.stderr())),
				Reason:     "exited",
				StderrTail: p.stderr(),
				StdoutTail: p.stdout(),
			}
		}
		if mismatch := s.probeSchemaMismatch(ctx, baseURL); mismatch != nil {
			s.logf("[local-stack] 网关 schema 漂移：expected=%s actual=%s（由前端 /schema-mismatch 页展示修复命令）",
				mismatch.Expected, mismatch.Actual)
			return &GatewayResult{
				Record:         p,
				BaseURL:        baseURL,
				Port:           opt.Port,
				Ready:          ReadyState{Postgres: "unknown", Redis: "unknown", SchemaMismatch: true},
				SchemaMismatch: mismatch,
				StderrTail:     p.stderr(),
			}, nil
		}
		if s.probeHTTP(ctx, baseURL, GatewayHealthPath) {
			if ready, ok := s.probeReadyJSON(ctx, baseURL); ok {
				s.note(fmt.Sprintf("gateway.ready port=%d", opt.Port))
				return &GatewayResult{
					Record: p, BaseURL: baseURL, Port: opt.Port, Ready: ready, StderrTail: p.stderr(),
				}, nil
			}
		}
		if !sleepCtx(ctx, s.tr.Poll) {
			break
		}
	}

	return nil, &PortConflictError{
		Message:    fmt.Sprintf("网关在 %ds 内未就绪%s", int(opt.Timeout/time.Second), describeTail(p.stderr())),
		Reason:     "timeout",
		StderrTail: p.stderr(),
		StdoutTail: p.stdout(),
	}
}

func (s *Stack) probeSchemaMismatch(ctx context.Context, baseURL string) *SchemaMismatch {
	var body struct {
		Status        string   `json:"status"`
		Expected      string   `json:"expected"`
		Actual        string   `json:"actual"`
		Reason        string   `json:"reason"`
		MissingTables []string `json:"missing_tables"`
		Fix           string   `json:"fix"`
	}
	if err := s.getJSON(ctx, baseURL+GatewaySchemaPath, &body); err != nil {
		return nil
	}
	if body.Status != "schema_mismatch" {
		return nil
	}
	fix := body.Fix
	if fix == "" {
		fix = "schema 由 Go 侧 bootstrap 建立；确认 resources/migrations/sql 随包"
	}
	return &SchemaMismatch{
		Expected: body.Expected,
		Actual:   body.Actual,
		Reason:   body.Reason,
		Missing:  body.MissingTables,
		Fix:      fix,
	}
}

func (s *Stack) probeHTTP(ctx context.Context, baseURL, path string) bool {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		return false
	}
	res, err := s.httpClient().Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = res.Body.Close() }()
	return res.StatusCode >= 200 && res.StatusCode < 300
}

func (s *Stack) probeReadyJSON(ctx context.Context, baseURL string) (ReadyState, bool) {
	var body struct {
		Data map[string]any `json:"data"`
	}
	if err := s.getJSON(ctx, baseURL+GatewayReadyPath, &body); err != nil {
		return ReadyState{}, false
	}
	postgres, _ := body.Data["postgres"].(string)
	redis, _ := body.Data["redis"].(string)
	state := ReadyState{Postgres: postgres, Redis: redis}
	return state, postgres == "up" && redis == "up"
}

func (s *Stack) getJSON(ctx context.Context, url string, out any) error {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := s.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// stopGateway 对应 stopGateway：先 terminate，5s 内不退就树杀。
func (s *Stack) stopGateway(ctx context.Context) bool {
	s.mu.Lock()
	p := s.gateway
	s.gateway = nil
	s.mu.Unlock()
	if p == nil {
		return false
	}
	p.markStopping()
	s.note("gateway.stop")
	if p.hasExited() {
		return true
	}
	_ = terminateProcess(p)
	if p.waitExit(5 * time.Second) {
		return true
	}
	if !killTree(p) {
		_ = killProcess(p)
	}
	p.waitExit(5 * time.Second)
	return true
}

// ---------------------------------------------------------------------------
// 知识库检索服务
// ---------------------------------------------------------------------------

// KnowledgeHealthVerdict 对应 evaluateKnowledgeHealth 的返回。
type KnowledgeHealthVerdict struct {
	Trusted bool
	Reason  string
	Detail  string
	Service string
	Engine  string
	Schema  string
}

// EvaluateKnowledgeHealth 对应 evaluateKnowledgeHealth：身份、版本、索引布局三项都对才复用。
func EvaluateKnowledgeHealth(body map[string]any) KnowledgeHealthVerdict {
	if body == nil {
		return KnowledgeHealthVerdict{Reason: "not-pageindex", Detail: "响应不是 JSON 对象"}
	}
	service, _ := body["service"].(string)
	service = strings.TrimSpace(service)
	if service != KnowledgeServiceIdentity {
		detail := "响应里没有服务身份字段"
		if service != "" {
			detail = "占用方自报服务名 " + service
		}
		return KnowledgeHealthVerdict{Reason: "not-pageindex", Detail: detail}
	}
	engine, _ := body["engine"].(string)
	engine = strings.TrimSpace(engine)
	if engine == "" || engine == "pageindex==unknown" {
		return KnowledgeHealthVerdict{Reason: "unknown-version", Detail: "服务身份相符但没有可用版本", Service: service, Engine: engine}
	}
	schema := ""
	if raw, ok := body["schema"]; ok && raw != nil {
		schema = strings.TrimSpace(fmt.Sprint(raw))
	}
	if schema != "" && schema != KnowledgeServiceSchema {
		return KnowledgeHealthVerdict{
			Reason:  "schema-mismatch",
			Detail:  "索引布局版本 " + schema + " ≠ " + KnowledgeServiceSchema,
			Service: service,
			Engine:  engine,
			Schema:  schema,
		}
	}
	return KnowledgeHealthVerdict{Trusted: true, Service: service, Engine: engine, Schema: schema}
}

// KnowledgeProbe 对应 probeKnowledgeEndpoint 的返回。
type KnowledgeProbe struct {
	State      string `json:"state"`
	Port       int    `json:"port"`
	BaseURL    string `json:"baseUrl"`
	Reason     string `json:"reason,omitempty"`
	Detail     string `json:"detail,omitempty"`
	HTTPStatus int    `json:"httpStatus,omitempty"`
	Engine     string `json:"engine,omitempty"`
	Health     map[string]any
}

// ProbeKnowledgeEndpoint 对应 probeKnowledgeEndpoint：free / foreign / trusted 三态。
func (s *Stack) probeKnowledgeEndpoint(ctx context.Context, port int) KnowledgeProbe {
	baseURL := fmt.Sprintf("http://%s:%d", DefaultHost, port)
	if !IsValidPort(port) {
		return KnowledgeProbe{State: "free", Port: port, BaseURL: baseURL}
	}
	if !IsPortListening(port, 500*time.Millisecond) {
		return KnowledgeProbe{State: "free", Port: port, BaseURL: baseURL}
	}

	reqCtx, cancel := context.WithTimeout(ctx, KnowledgeServiceProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, baseURL+KnowledgeServiceHealthPath, nil)
	if err != nil {
		return KnowledgeProbe{State: "foreign", Port: port, BaseURL: baseURL, Reason: "not-http"}
	}
	res, err := s.httpClient().Do(req)
	if err != nil {
		return KnowledgeProbe{
			State: "foreign", Port: port, BaseURL: baseURL, Reason: "not-http",
			Detail: "端口已监听但 /healthz 无响应（" + err.Error() + "）",
		}
	}
	defer func() { _ = res.Body.Close() }()

	var body map[string]any
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		body = nil
	}
	verdict := EvaluateKnowledgeHealth(body)
	if verdict.Trusted {
		return KnowledgeProbe{
			State: "trusted", Port: port, BaseURL: baseURL,
			Engine: verdict.Engine, Health: body,
		}
	}
	return KnowledgeProbe{
		State: "foreign", Port: port, BaseURL: baseURL,
		HTTPStatus: res.StatusCode, Reason: verdict.Reason, Detail: verdict.Detail,
	}
}

// KnowledgePortOccupiedMessage 对应 knowledgePortOccupiedMessage。
func KnowledgePortOccupiedMessage(port int, probe KnowledgeProbe) string {
	detail := ""
	if probe.Detail != "" {
		detail = "（" + probe.Detail + "）"
	}
	foreign := probe.Reason == "not-pageindex" || probe.Reason == "not-http"
	headline := fmt.Sprintf("端口 %d 上的知识库服务没办法复用%s（需要重启它才能与新版本协同）", port, detail)
	if foreign {
		headline = fmt.Sprintf("知识库服务端口 %d 已被其它程序占用%s，它不是本应用的知识库索引服务", port, detail)
	}
	return headline + "。为避免打断那个程序，没有终止它。请结束占用该端口的进程后点「重启」；" +
		fmt.Sprintf("引擎仍指向 http://%s:%d，换端口不会自动同步。", DefaultHost, port)
}

// KnowledgeResult 对应 startKnowledgeService / spawnKnowledgeServiceOnce 的返回。
type KnowledgeResult struct {
	OK         bool           `json:"ok"`
	Reason     string         `json:"reason,omitempty"`
	Message    string         `json:"message,omitempty"`
	StderrTail string         `json:"stderrTail,omitempty"`
	Port       int            `json:"port,omitempty"`
	BaseURL    string         `json:"baseUrl,omitempty"`
	Address    string         `json:"address,omitempty"`
	Reused     bool           `json:"reused,omitempty"`
	Health     map[string]any `json:"health,omitempty"`
}

// KnowledgeStartOptions 对应 startKnowledgeService 的 options。
type KnowledgeStartOptions struct {
	Port              int
	GatewayPort       int
	ReuseExisting     bool
	RetryPortConflict bool
	Timeout           time.Duration
}

func (s *Stack) startKnowledgeService(ctx context.Context, info LauncherInfo, opt KnowledgeStartOptions) KnowledgeResult {
	launch := s.opt.Knowledge
	if launch == nil || strings.TrimSpace(launch.Command) == "" {
		return KnowledgeResult{Reason: "not-installed", Message: "知识库检索服务未安装"}
	}
	attempts := PortAttempts
	if !opt.RetryPortConflict {
		attempts = 1
	}
	if opt.Timeout <= 0 {
		opt.Timeout = s.tr.Knowledge
	}

	var last KnowledgeResult
	for index := 0; index < attempts; index++ {
		port := opt.Port
		if index > 0 {
			free, err := PickFreePort()
			if err != nil {
				return KnowledgeResult{Reason: "port-pick-failed", Message: err.Error()}
			}
			port = free
		}

		if index == 0 && opt.ReuseExisting && IsValidPort(port) {
			probe := s.probeKnowledgeEndpoint(ctx, port)
			if probe.State == "trusted" {
				adoptOpts := opt
				adoptOpts.Port = port
				return s.adoptKnowledgeService(ctx, info, adoptOpts, probe)
			}
			if probe.State == "foreign" {
				if !opt.RetryPortConflict {
					return KnowledgeResult{
						Reason:  "port-occupied",
						Message: KnowledgePortOccupiedMessage(port, probe),
						Port:    port,
						BaseURL: probe.BaseURL,
					}
				}
				s.logf("[local-stack] 知识库端口 %d 已被占用（%s），首次启动改用其它端口", port, firstNonEmpty(probe.Detail, probe.Reason))
				free, err := PickFreePort()
				if err != nil {
					return KnowledgeResult{Reason: "port-pick-failed", Message: err.Error()}
				}
				port = free
			}
		}

		oneShot := opt
		oneShot.Port = port
		result := s.spawnKnowledgeServiceOnce(ctx, info, oneShot)
		if result.OK {
			return result
		}
		last = result
		s.stopKnowledgeService(ctx)
		if !IsPortConflict(result.StderrTail + "\n" + result.Message) {
			break
		}
	}
	return last
}

func (s *Stack) adoptKnowledgeService(ctx context.Context, info LauncherInfo, opt KnowledgeStartOptions, probe KnowledgeProbe) KnowledgeResult {
	baseURL := probe.BaseURL
	if baseURL == "" {
		baseURL = fmt.Sprintf("http://%s:%d", DefaultHost, opt.Port)
	}
	workerAlive := false
	if probe.Health != nil {
		if value, ok := probe.Health["worker_alive"].(bool); ok {
			workerAlive = value
		}
	}
	record := &knowledgeRecord{
		port: opt.Port, baseURL: baseURL, ready: true, adopted: true, health: probe.Health,
	}
	s.mu.Lock()
	s.knowledge = record
	s.mu.Unlock()

	if !workerAlive {
		s.superviseKnowledgeWorker(ctx, info, opt, record, 0)
	}
	workerNote := "补齐索引 worker"
	if workerAlive {
		workerNote = "索引 worker 也在，不重复拉起"
	}
	s.logf("[local-stack] 复用已在运行的 pageindex（:%d，%s）：%s", opt.Port, firstNonEmpty(probe.Engine, "版本未知"), workerNote)
	s.note(fmt.Sprintf("knowledge.adopt port=%d", opt.Port))

	return KnowledgeResult{
		OK:      true,
		Reused:  true,
		Port:    opt.Port,
		BaseURL: baseURL,
		Address: fmt.Sprintf("%s:%d", DefaultHost, opt.Port),
		Health:  probe.Health,
	}
}

func (s *Stack) spawnKnowledgeServiceOnce(ctx context.Context, info LauncherInfo, opt KnowledgeStartOptions) KnowledgeResult {
	launch := s.opt.Knowledge
	baseURL := fmt.Sprintf("http://%s:%d", DefaultHost, opt.Port)
	env := BuildKnowledgeServiceEnv(info, KnowledgeEnvOptions{
		Env:              s.opt.Env,
		Port:             opt.Port,
		AppSecret:        s.opt.AppSecret,
		DataDir:          s.opt.DataDir,
		GatewayPort:      opt.GatewayPort,
		KnowledgeSecrets: s.opt.KnowledgeSecrets,
	})

	args := append([]string{}, launch.Args...)
	if len(args) == 0 {
		args = []string{}
	}
	args = append(args, "--port", strconv.Itoa(opt.Port))

	p, err := spawnProcess(ctx, spawnSpec{
		Command: launch.Command,
		Args:    args,
		Dir:     launch.Cwd,
		Env:     envSlice(env),
	})
	if err != nil {
		return KnowledgeResult{
			Reason: "spawn-failed", Message: err.Error(), Port: opt.Port, BaseURL: baseURL,
		}
	}
	p.port = opt.Port
	p.baseURL = baseURL

	record := &knowledgeRecord{service: p, port: opt.Port, baseURL: baseURL}
	s.mu.Lock()
	s.knowledge = record
	s.mu.Unlock()
	s.note(fmt.Sprintf("knowledge.start port=%d", opt.Port))

	// 运行中退出 → 按 3 次上限重启（源文件的 child.once('exit') 分支）。
	go s.watchKnowledgeExit(ctx, info, opt, record, p)

	deadline := time.Now().Add(opt.Timeout)
	for time.Now().Before(deadline) {
		if p.hasExited() {
			code, _ := p.exitStatus()
			return KnowledgeResult{
				Reason: "exited", Message: fmt.Sprintf("知识库服务启动后立即退出（退出码 %d）", code),
				StderrTail: p.stderr(), Port: opt.Port, BaseURL: baseURL,
			}
		}
		if s.probeHTTP(ctx, baseURL, KnowledgeServiceHealthPath) {
			p.setReady(true)
			s.superviseKnowledgeWorker(ctx, info, opt, record, 0)
			s.note(fmt.Sprintf("knowledge.ready port=%d", opt.Port))
			return KnowledgeResult{OK: true, Port: opt.Port, BaseURL: baseURL, Address: fmt.Sprintf("%s:%d", DefaultHost, opt.Port)}
		}
		if !sleepCtx(ctx, s.tr.Poll) {
			break
		}
	}
	return KnowledgeResult{
		Reason:     "timeout",
		Message:    fmt.Sprintf("知识库服务在 %ds 内未开始监听", int(opt.Timeout/time.Second)),
		StderrTail: p.stderr(), Port: opt.Port, BaseURL: baseURL,
	}
}

func (s *Stack) watchKnowledgeExit(ctx context.Context, info LauncherInfo, opt KnowledgeStartOptions, record *knowledgeRecord, p *process) {
	<-p.done
	if !p.isReady() || p.isStopping() {
		return
	}
	s.mu.Lock()
	current := s.knowledge == record
	s.mu.Unlock()
	if !current {
		return
	}
	code, _ := p.exitStatus()
	tail := tailOf(strings.TrimSpace(p.stderr()), 400)
	s.logf("[knowledge] 检索服务退出（code %d）%s", code, tail)
	s.restartKnowledgeService(ctx, info, opt, 1)
}

func (s *Stack) restartKnowledgeService(ctx context.Context, info LauncherInfo, opt KnowledgeStartOptions, attempt int) {
	if attempt > KnowledgeServiceMaxRestarts {
		return
	}
	s.stopKnowledgeService(ctx)
	delay := opt.Timeout
	_ = delay
	time.Sleep(time.Duration(KnowledgeServiceRestartDelayMs) * time.Millisecond)
	retry := opt
	retry.RetryPortConflict = false
	result := s.startKnowledgeService(ctx, info, retry)
	if result.OK {
		return
	}
	tail := tailOf(strings.TrimSpace(result.StderrTail), 400)
	s.logf("[knowledge] 重启失败（%d/%d）：%s%s", attempt, KnowledgeServiceMaxRestarts,
		firstNonEmpty(result.Message, result.Reason, "unknown"), tail)
	if result.Reason == "port-occupied" {
		return
	}
	s.restartKnowledgeService(ctx, info, opt, attempt+1)
}

func (s *Stack) superviseKnowledgeWorker(ctx context.Context, info LauncherInfo, opt KnowledgeStartOptions, record *knowledgeRecord, attempt int) {
	launch := s.opt.Knowledge
	if launch == nil {
		return
	}
	env := BuildKnowledgeServiceEnv(info, KnowledgeEnvOptions{
		Env:              s.opt.Env,
		Port:             opt.Port,
		AppSecret:        s.opt.AppSecret,
		DataDir:          s.opt.DataDir,
		GatewayPort:      opt.GatewayPort,
		KnowledgeSecrets: s.opt.KnowledgeSecrets,
	})
	args := materializeArgs(launch.Args, []string{"-m", "app.index_worker"})
	if len(launch.Args) > 0 {
		// 源文件对 worker 固定用 -m app.index_worker。
		args = []string{"-m", "app.index_worker"}
	}
	worker, err := spawnProcess(ctx, spawnSpec{
		Command: launch.Command,
		Args:    args,
		Dir:     launch.Cwd,
		Env:     envSlice(env),
	})
	if err != nil {
		s.mu.Lock()
		record.worker = nil
		s.mu.Unlock()
		s.logf("[knowledge] 索引 worker 启动失败：%v", err)
		return
	}
	s.mu.Lock()
	record.worker = worker
	record.attempts = attempt
	s.mu.Unlock()
	s.note("knowledge.worker.start")

	go func() {
		<-worker.done
		if worker.isStopping() {
			return
		}
		s.mu.Lock()
		sameRecord := s.knowledge == record
		sameWorker := record.worker == worker
		s.mu.Unlock()
		if !sameRecord || !sameWorker {
			return
		}
		code, _ := worker.exitStatus()
		tail := strings.TrimSpace(worker.stderr())
		s.mu.Lock()
		record.worker = nil
		s.mu.Unlock()
		s.logf("[knowledge] 索引 worker 退出（code %d）%s", code, tailOf(tail, 400))
		if attempt >= KnowledgeWorkerMaxRestarts {
			return
		}
		time.Sleep(KnowledgeWorkerRestartDelay)
		s.superviseKnowledgeWorker(ctx, info, opt, record, attempt+1)
	}()
}

// stopKnowledgeService 对应 stopKnowledgeService：worker 先停，再停检索服务。
func (s *Stack) stopKnowledgeService(ctx context.Context) bool {
	s.mu.Lock()
	record := s.knowledge
	s.knowledge = nil
	s.mu.Unlock()
	if record == nil {
		return false
	}
	s.note("knowledge.stop")

	for _, p := range []*process{record.worker, record.service} {
		if p == nil {
			continue
		}
		p.markStopping()
		if p.hasExited() {
			continue
		}
		_ = terminateProcess(p)
		if p.waitExit(5 * time.Second) {
			continue
		}
		if !killTree(p) {
			_ = killProcess(p)
		}
		p.waitExit(3 * time.Second)
	}
	return true
}

// ---------------------------------------------------------------------------
// Python 引擎
// ---------------------------------------------------------------------------

// EngineStartOptions 对应 startEngine / spawnEngineOnce 的 options。
type EngineStartOptions struct {
	Port                 int
	GatewayPort          int
	KnowledgeServicePort int
	AdvertiseURL         string
	TrackAsPrimary       bool
	RetryPortConflict    bool
	Timeout              time.Duration
	Env                  map[string]string
}

// EngineResult 对应 startEngine / spawnEngineOnce 的返回。
type EngineResult struct {
	OK         bool
	Reason     string
	Message    string
	StderrTail string
	Record     *process
	Port       int
	Address    string
	BaseURL    string
	Attempts   []PortAttempt
}

func (s *Stack) startEngine(ctx context.Context, info LauncherInfo, opt EngineStartOptions) EngineResult {
	launch := s.opt.Engine
	if launch == nil || strings.TrimSpace(launch.Command) == "" {
		return EngineResult{Reason: "no-launch", Message: "未找到引擎启动信息"}
	}
	attempts := PortAttempts
	if !opt.RetryPortConflict {
		attempts = 1
	}
	if opt.Timeout <= 0 {
		opt.Timeout = s.tr.Engine
	}

	tried := make([]PortAttempt, 0, attempts)
	var last EngineResult
	for index := 0; index < attempts; index++ {
		port := opt.Port
		if index > 0 {
			free, err := PickFreePort()
			if err != nil {
				return EngineResult{Reason: "port-pick-failed", Message: err.Error()}
			}
			port = free
		}
		oneShot := opt
		oneShot.Port = port
		result := s.spawnEngineOnce(ctx, info, oneShot)
		if result.OK {
			return result
		}
		tried = append(tried, PortAttempt{
			Attempt: index + 1, Port: port, PortConflict: IsPortConflict(result.StderrTail + "\n" + result.Message),
			Message: result.Message,
		})
		last = result
		if !IsPortConflict(result.StderrTail + "\n" + result.Message) {
			break
		}
		s.stopEngine(ctx)
	}
	last.Attempts = tried
	return last
}

// EnginePoolSize 对应 enginePoolSize：CHIRON_ENGINE_POOL_SIZE，夹在 1..4。
func EnginePoolSize() int {
	value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("CHIRON_ENGINE_POOL_SIZE")))
	if err != nil {
		return 1
	}
	if value < 1 {
		return 1
	}
	if value > 4 {
		return 4
	}
	return value
}

func (s *Stack) startExtraEngines(ctx context.Context, info LauncherInfo, opt EngineStartOptions, ports []int) {
	if len(ports) == 0 {
		return
	}
	s.mu.Lock()
	s.extraEngines = nil
	s.mu.Unlock()
	for _, port := range ports {
		go s.spawnExtraEngine(ctx, info, opt, port)
	}
}

func (s *Stack) spawnExtraEngine(ctx context.Context, info LauncherInfo, opt EngineStartOptions, port int) {
	idleSeconds := 1800
	if parsed, err := strconv.Atoi(strings.TrimSpace(os.Getenv("CHIRON_ENGINE_IDLE_SECONDS"))); err == nil && parsed > 0 {
		idleSeconds = parsed
	}
	if idleSeconds < 60 {
		idleSeconds = 60
	}

	env := map[string]string{
		"ENGINE_REPLICA":               "true",
		"ENGINE_IDLE_SHUTDOWN_SECONDS": strconv.Itoa(idleSeconds),
	}
	for key, value := range opt.Env {
		env[key] = value
	}
	replicaOpt := opt
	replicaOpt.Port = port
	replicaOpt.AdvertiseURL = fmt.Sprintf("http://%s:%d", DefaultHost, port)
	replicaOpt.TrackAsPrimary = false
	replicaOpt.RetryPortConflict = false
	replicaOpt.Env = env

	result := s.startEngine(ctx, info, replicaOpt)
	if !result.OK {
		s.logf("[engine-pool] 额外引擎 :%d 启动失败（%s）：%s", port, firstNonEmpty(result.Reason, "unknown"), result.Message)
		return
	}
	s.mu.Lock()
	s.extraEngines = append(s.extraEngines, result.Record)
	s.mu.Unlock()
	s.note(fmt.Sprintf("engine.extra.ready port=%d", port))

	if result.Record == nil {
		return
	}
	go func(record *process) {
		<-record.done
		if record.isStopping() {
			return
		}
		s.mu.Lock()
		stopping := s.stopping
		s.mu.Unlock()
		if stopping {
			return
		}
		code, _ := record.exitStatus()
		if code == IdleExitCode {
			s.mu.Lock()
			kept := make([]*process, 0, len(s.extraEngines))
			for _, item := range s.extraEngines {
				if item != record {
					kept = append(kept, item)
				}
			}
			s.extraEngines = kept
			s.mu.Unlock()
			return
		}
		time.Sleep(2 * time.Second)
		s.mu.Lock()
		stopping = s.stopping
		s.mu.Unlock()
		if stopping {
			return
		}
		s.spawnExtraEngine(ctx, info, opt, port)
	}(result.Record)
}

func (s *Stack) stopExtraEngines(ctx context.Context) {
	s.mu.Lock()
	records := s.extraEngines
	s.extraEngines = nil
	s.mu.Unlock()
	for _, record := range records {
		if record == nil || record.hasExited() {
			continue
		}
		record.markStopping()
		_ = terminateProcess(record)
		record.waitExit(5 * time.Second)
	}
}

func (s *Stack) spawnEngineOnce(ctx context.Context, info LauncherInfo, opt EngineStartOptions) EngineResult {
	launch := s.opt.Engine
	// 源文件 buildEngineEnv 的 env = {...process.env, ...options.env}，options.env 就是
	// startLocalStack 的顶层 env；副本引擎再叠加 ENGINE_REPLICA 之类的覆盖。
	mergedEnv := make(map[string]string, len(s.opt.Env)+len(opt.Env))
	for key, value := range s.opt.Env {
		mergedEnv[key] = value
	}
	for key, value := range opt.Env {
		mergedEnv[key] = value
	}
	env, err := BuildEngineEnv(info, EngineEnvOptions{
		Env:                  mergedEnv,
		Port:                 opt.Port,
		AppSecret:            s.opt.AppSecret,
		DataDir:              s.opt.DataDir,
		AdvertiseURL:         opt.AdvertiseURL,
		ResourcesDir:         s.opt.ResourcesDir,
		GatewayPort:          opt.GatewayPort,
		KnowledgeServicePort: opt.KnowledgeServicePort,
	})
	if err != nil {
		return EngineResult{Reason: "env-failed", Message: err.Error()}
	}

	args := launch.Args
	if len(args) == 0 {
		args = []string{"-m", "app.main"}
	}
	p, err := spawnProcess(ctx, spawnSpec{
		Command: launch.Command,
		Args:    args,
		Dir:     launch.Cwd,
		Env:     envSlice(env),
	})
	if err != nil {
		return EngineResult{Reason: "spawn-failed", Message: err.Error()}
	}
	p.port = opt.Port
	p.address = fmt.Sprintf("%s:%d", DefaultHost, opt.Port)
	p.baseURL = fmt.Sprintf("http://%s:%d", DefaultHost, opt.Port)

	if opt.TrackAsPrimary {
		s.mu.Lock()
		s.engine = p
		s.mu.Unlock()
	}
	s.note(fmt.Sprintf("engine.start port=%d primary=%t", opt.Port, opt.TrackAsPrimary))

	deadline := time.Now().Add(opt.Timeout)
	for time.Now().Before(deadline) {
		if p.hasExited() {
			code, _ := p.exitStatus()
			return EngineResult{
				Reason: "exited", Message: fmt.Sprintf("引擎启动后立即退出（退出码 %d）", code),
				StderrTail: p.stderr(), Record: p, Port: opt.Port, Address: p.address, BaseURL: p.baseURL,
			}
		}
		if s.probeHTTP(ctx, p.baseURL, EngineHealthPath) {
			s.note(fmt.Sprintf("engine.ready port=%d primary=%t", opt.Port, opt.TrackAsPrimary))
			return EngineResult{
				OK: true, Record: p, Port: opt.Port, Address: p.address, BaseURL: p.baseURL,
			}
		}
		if !sleepCtx(ctx, s.tr.Poll) {
			break
		}
	}
	return EngineResult{
		Reason: "timeout", Message: fmt.Sprintf("引擎在 %ds 内未开始监听", int(opt.Timeout/time.Second)),
		StderrTail: p.stderr(), Record: p, Port: opt.Port, Address: p.address, BaseURL: p.baseURL,
	}
}

// stopEngine 对应 stopEngine：terminate 8s，超时树杀 5s。
func (s *Stack) stopEngine(ctx context.Context) bool {
	s.mu.Lock()
	p := s.engine
	s.engine = nil
	s.mu.Unlock()
	if p == nil {
		return false
	}
	p.markStopping()
	s.note("engine.stop")
	if p.hasExited() {
		return true
	}
	_ = terminateProcess(p)
	if p.waitExit(8 * time.Second) {
		return true
	}
	if !killTree(p) {
		_ = killProcess(p)
	}
	p.waitExit(5 * time.Second)
	return true
}

func (s *Stack) watchEngineExit(record *process, onExit func(EngineExitInfo)) {
	if record == nil || onExit == nil {
		return
	}
	go func() {
		<-record.done
		if record.isStopping() {
			return
		}
		code, _ := record.exitStatus()
		value := code
		onExit(EngineExitInfo{
			Code:       &value,
			Address:    record.address,
			StderrTail: record.stderr(),
			At:         time.Now().UTC().Format(time.RFC3339Nano),
		})
	}()
}

func (s *Stack) watchEngineRestart(record *process, supervisor *Supervisor) {
	if record == nil || supervisor == nil {
		return
	}
	go func() {
		<-record.done
		if record.isStopping() {
			return
		}
		code, _ := record.exitStatus()
		value := code
		supervisor.HandleExit("engine", ExitInfo{
			Code:       &value,
			StderrTail: record.stderr(),
			At:         time.Now().UTC(),
		})
	}()
}

func (s *Stack) watchGatewayExit(record *process, supervisor *Supervisor) {
	if record == nil || supervisor == nil {
		return
	}
	go func() {
		<-record.done
		if record.isStopping() {
			return
		}
		code, _ := record.exitStatus()
		value := code
		supervisor.HandleExit("gateway", ExitInfo{
			Code: &value,
			At:   time.Now().UTC(),
		})
	}()
}

// ---------------------------------------------------------------------------
// 单组件重启
// ---------------------------------------------------------------------------

// RestartResult 对应 restartProcess 的返回。
type RestartResult struct {
	OK      bool   `json:"ok"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	Address string `json:"address,omitempty"`
	Port    int    `json:"port,omitempty"`
	BaseURL string `json:"baseUrl,omitempty"`
	Reused  bool   `json:"reused,omitempty"`
}

// RestartProcess 对应 restartProcess：engine / gateway / knowledge 三条分支。
func (s *Stack) RestartProcess(ctx context.Context, role string) RestartResult {
	ctx = orBackground(ctx)
	s.mu.Lock()
	restart := s.restartCtx
	supervisor := s.supervisor
	s.mu.Unlock()
	if restart == nil {
		return RestartResult{Reason: "no-context"}
	}

	switch role {
	case "engine":
		result := s.startEngine(ctx, restart.info, EngineStartOptions{
			Port:                 restart.enginePort,
			GatewayPort:          restart.gatewayPort,
			KnowledgeServicePort: restart.knowledgeServicePort,
			TrackAsPrimary:       true,
			RetryPortConflict:    false,
		})
		if !result.OK {
			return RestartResult{Reason: firstNonEmpty(result.Reason, "engine-failed"), Message: result.Message}
		}
		s.watchEngineExit(result.Record, restart.onEngineExit)
		s.watchEngineRestart(result.Record, supervisor)
		return RestartResult{OK: true, Address: result.Address, Port: result.Port}

	case "gateway":
		result, err := s.startGateway(ctx, restart.info, GatewayStartOptions{
			Port:                restart.gatewayPort,
			PythonEngineAddress: restart.engineAddress,
			InstanceProtocol:    InstanceProtocol,
			RetryPortConflict:   false,
		})
		if err != nil {
			return RestartResult{Reason: "gateway-failed", Message: err.Error()}
		}
		s.watchGatewayExit(result.Record, supervisor)
		return RestartResult{OK: true, BaseURL: result.BaseURL, Port: result.Port}

	case "knowledge":
		port := restart.knowledgeServicePort
		if !IsValidPort(port) {
			return RestartResult{
				Reason:  "no-endpoint",
				Message: "启动时没预留知识库服务端口，需要重启本地后端",
			}
		}
		s.stopKnowledgeService(ctx)
		result := s.startKnowledgeService(ctx, restart.info, KnowledgeStartOptions{
			Port: port, GatewayPort: restart.gatewayPort, ReuseExisting: true, RetryPortConflict: false,
		})
		if !result.OK {
			return RestartResult{
				Reason: firstNonEmpty(result.Reason, "knowledge-failed"),
				Message: firstNonEmpty(result.Message, "知识库服务重启失败") +
					fmt.Sprintf("（保持引擎 endpoint :%d，未切换端口）", port),
			}
		}
		s.mu.Lock()
		restart.knowledgeServicePort = result.Port
		s.mu.Unlock()
		return RestartResult{OK: true, Port: result.Port, BaseURL: result.BaseURL, Reused: result.Reused}
	}
	return RestartResult{Reason: "not-supervised"}
}

// ---------------------------------------------------------------------------
// 崩溃日志
// ---------------------------------------------------------------------------

var engineCrashLogPattern = "engine-crash-"

var faulthandlerMarkers = []string{
	"Fatal Python error",
	"Windows fatal exception",
	"Current thread 0x",
}

// EngineCrashLogInfo 对应 engineCrashLogInfo：挑最新的崩溃日志，取最后一行非空内容。
func EngineCrashLogInfo(logDir string) *EngineCrashLog {
	dir := strings.TrimSpace(logDir)
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var best *EngineCrashLog
	var bestMTime time.Time
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		isFaulthandler := entry.Name() == faulthandlerLogName
		if !isFaulthandler && !(strings.HasPrefix(entry.Name(), engineCrashLogPattern) && strings.HasSuffix(entry.Name(), ".log")) {
			continue
		}
		full := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.Size() == 0 {
			continue
		}
		if isFaulthandler && !hasFaulthandlerDump(full) {
			continue
		}
		if best == nil || !info.ModTime().Before(bestMTime) {
			bestMTime = info.ModTime()
			best = &EngineCrashLog{
				Path:     full,
				LastLine: readLastNonEmptyLine(full),
				At:       info.ModTime().UTC().Format(time.RFC3339Nano),
				Size:     info.Size(),
			}
		}
	}
	return best
}

func readCrashTail(file string) string {
	info, err := os.Stat(file)
	if err != nil {
		return ""
	}
	start := info.Size() - crashLogTailBytes
	if start < 0 {
		start = 0
	}
	handle, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer func() { _ = handle.Close() }()
	buf := make([]byte, info.Size()-start)
	if _, err := handle.ReadAt(buf, start); err != nil {
		return ""
	}
	return string(buf)
}

func readLastNonEmptyLine(file string) string {
	text := readCrashTail(file)
	if text == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || line == crashReportEndMark {
			continue
		}
		if len(line) > 300 {
			line = line[:300]
		}
		return line
	}
	return ""
}

func hasFaulthandlerDump(file string) bool {
	text := readCrashTail(file)
	if text == "" {
		return false
	}
	for _, marker := range faulthandlerMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func (s *Stack) engineLogDir() string {
	s.mu.Lock()
	restart := s.restartCtx
	s.mu.Unlock()
	if restart == nil {
		return ""
	}
	if value, ok := restart.options.Env["LOG_DIR"]; ok && value != "" {
		return value
	}
	return LocalDataPaths(restart.options.DataDir)["LOG_DIR"]
}

// ---------------------------------------------------------------------------
// 监督器装配
// ---------------------------------------------------------------------------

func (s *Stack) installSupervisor(ctx context.Context) *Supervisor {
	s.mu.Lock()
	if s.supervisor != nil {
		existing := s.supervisor
		s.mu.Unlock()
		return existing
	}
	s.mu.Unlock()

	sup := NewSupervisor(SupervisorOptions{
		Restart: func(role string, attempt int, info ExitInfo) (RestartOutcome, error) {
			result := s.RestartProcess(ctx, role)
			return RestartOutcome{OK: result.OK, Reason: result.Reason, Message: result.Message}, nil
		},
		OnGiveUp: func(role string, info ExitInfo) {
			var crashLog *EngineCrashLog
			if role == "engine" {
				crashLog = EngineCrashLogInfo(s.engineLogDir())
			}
			if crashLog != nil {
				s.logf("[local-stack] engine crash log: %s | last: %s", crashLog.Path, firstNonEmpty(crashLog.LastLine, "(empty)"))
			}
			if s.opt.OnSupervisorGiveUp != nil {
				payload := GiveUpInfo{
					Code:            info.Code,
					Signal:          info.Signal,
					StderrTail:      info.StderrTail,
					Reason:          info.Reason,
					CrashesInWindow: info.CrashesInWindow,
					CrashLog:        crashLog,
				}
				if !info.At.IsZero() {
					payload.At = info.At.UTC().Format(time.RFC3339Nano)
				}
				s.opt.OnSupervisorGiveUp(role, payload)
			}
			s.logf("[local-stack] supervisor gave up on %s", role)
		},
		Logf: func(msg string) { s.logf("[local-stack] %s", msg) },
	})

	s.mu.Lock()
	s.supervisor = sup
	s.mu.Unlock()
	return sup
}

// ---------------------------------------------------------------------------
// Xerj（编码检索，可选）
// ---------------------------------------------------------------------------

// ResolveXerjExe 对应 resolveXerjExe。
func ResolveXerjExe(resourcesDir string) string {
	resources := ResolveResourcesDir(resourcesDir)
	if resources == "" {
		return ""
	}
	exe := "xerj"
	if platformIsWindows() {
		exe = "xerj.exe"
	}
	bundled := filepath.Join(resources, "xerj", resourcePlatformKey(), exe)
	if fileExists(bundled) {
		return bundled
	}
	return ""
}

// ResolveXerjConfig 对应 resolveXerjConfig：随包优先，其次仓库根。
func ResolveXerjConfig(resourcesDir, repoRoot string) string {
	if resources := ResolveResourcesDir(resourcesDir); resources != "" {
		bundled := filepath.Join(resources, "xerj.toml")
		if fileExists(bundled) {
			return bundled
		}
	}
	if repoRoot != "" {
		dev := filepath.Join(repoRoot, "xerj.toml")
		if fileExists(dev) {
			return dev
		}
	}
	return ""
}

func waitForTCP(ctx context.Context, port int, host string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", host, port), time.Second)
		if err == nil {
			_ = conn.Close()
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		if !sleepCtx(ctx, 250*time.Millisecond) {
			return false
		}
	}
}

func (s *Stack) startXerj(ctx context.Context) (bool, string) {
	if s.opt.DisableXerj {
		return false, "disabled"
	}
	exe := ResolveXerjExe(s.opt.ResourcesDir)
	if exe == "" {
		return false, "not-installed"
	}
	dataDir := filepath.Join(s.opt.DataDir, "xerj")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return false, "data-dir"
	}
	args := []string{"--insecure", "--bind", DefaultHost, "--data-dir", dataDir}
	if config := ResolveXerjConfig(s.opt.ResourcesDir, ""); config != "" {
		args = append(args, "--config", config)
	}
	p, err := spawnProcess(ctx, spawnSpec{
		Command: exe, Args: args, Env: os.Environ(),
	})
	if err != nil {
		return false, "spawn-failed"
	}
	s.mu.Lock()
	s.xerj = p
	s.mu.Unlock()
	s.note("xerj.start")

	up := waitForTCP(ctx, 9200, DefaultHost, 8*time.Second)
	if !up {
		s.logf("[local-stack] Xerj 未在 8s 内监听 9200（%s）：编码检索降级；插件页会显示不可用", exe)
	} else {
		s.logf("[local-stack] Xerj 已就绪：http://%s:9200", DefaultHost)
	}
	return true, ""
}

func (s *Stack) stopXerj() bool {
	s.mu.Lock()
	p := s.xerj
	s.xerj = nil
	s.mu.Unlock()
	if p == nil || p.hasExited() {
		return false
	}
	s.note("xerj.stop")
	if err := killProcess(p); err != nil {
		return false
	}
	return true
}

// ---------------------------------------------------------------------------
// 生命周期
// ---------------------------------------------------------------------------

// Start 对应 startLocalStack：引导器 → xerj → 知识库 → 引擎 → 监督器 → 网关 → 额外引擎 → 存档。
//
// 重复调用会被挡下：源文件的 startLocalStack 靠 main.cjs 的 localBackend 状态避免重复启动，
// 这里把同一条约束放进编排器自身，避免误用造成两套进程都在跑。
func (s *Stack) Start(ctx context.Context) (*Started, error) {
	ctx = orBackground(ctx)
	s.ensureCtx()

	s.mu.Lock()
	if s.launcher != nil || s.gateway != nil || s.engine != nil || s.attached != nil {
		s.mu.Unlock()
		return nil, errors.New("本地栈已经在运行，先停止再启动")
	}
	s.stopping = false
	s.mu.Unlock()

	dataDir := s.opt.DataDir
	instanceID := NewInstanceID()
	dataDirKey := DataDirKeyOf(dataDir)

	if dataDir != "" && !s.opt.NoReuseExisting {
		if existing, ok := ReadRuntimeState(dataDir); ok {
			probe := ProbeExistingStack(ctx, existing, ExistingProbeOptions{Timeout: DefaultExistingProbeTimeout, Client: s.httpClient()})
			if probe.Alive {
				s.logf("[local-stack] 复用既有栈：%s（instance %s）", probe.BaseURL, firstNonEmpty(stringField(existing, "instanceId"), "?"))
				s.mu.Lock()
				s.attached = &attachedInfo{dataDir: dataDir, baseURL: probe.BaseURL, port: probe.Port}
				s.mu.Unlock()
				started := &Started{
					BaseURL:  probe.BaseURL,
					Port:     probe.Port,
					Ready:    ReadyState{Postgres: "up", Redis: "up"},
					Reused:   true,
					Launcher: launcherInfoFromState(existing),
					Engine:   EngineState{OK: true},
				}
				if launcher, ok := existing["launcher"].(map[string]any); ok {
					_ = launcher
				}
				return started, nil
			}
		}
	}

	info, err := s.startLocalStack(ctx)
	if err != nil {
		return nil, err
	}

	started, err := s.startAfterLauncher(ctx, info, dataDir, instanceID, dataDirKey)
	if err != nil {
		// 源文件 catch 分支：先收引擎再收引导器，再抛。
		s.note("start.failed")
		s.stopEngine(ctx)
		s.stopLocalStack(s.tr.LauncherGrace)
		return nil, err
	}
	return started, nil
}

func (s *Stack) startAfterLauncher(ctx context.Context, info LauncherInfo, dataDir, instanceID, dataDirKey string) (*Started, error) {
	if ok, reason := s.startXerj(ctx); !ok && reason != "disabled" {
		s.logf("[local-stack] Xerj 未启动（%s）：编码检索降级，其余功能不受影响", reason)
	}

	enginePort := 0
	if s.opt.Engine != nil {
		enginePort = s.opt.EnginePort
		if enginePort == 0 {
			free, err := PickFreePort()
			if err != nil {
				return nil, err
			}
			enginePort = free
		}
	}
	extraPorts := make([]int, 0, 3)
	if s.opt.Engine != nil {
		for i := 1; i < EnginePoolSize(); i++ {
			free, err := PickFreePort()
			if err != nil {
				return nil, err
			}
			extraPorts = append(extraPorts, free)
		}
	}

	gatewayPort := s.opt.Port
	if !IsValidPort(gatewayPort) {
		free, err := PickFreePort()
		if err != nil {
			return nil, err
		}
		gatewayPort = free
	}

	knowledgePort := 0
	if s.opt.Knowledge != nil {
		knowledgePort = s.opt.KnowledgePort
		if knowledgePort == 0 {
			free, err := PickFreePort()
			if err != nil {
				return nil, err
			}
			knowledgePort = free
		}
	}
	knowledgeResult := KnowledgeResult{Reason: "not-installed"}
	if s.opt.Knowledge != nil {
		knowledgeResult = s.startKnowledgeService(ctx, info, KnowledgeStartOptions{
			Port: knowledgePort, GatewayPort: gatewayPort, ReuseExisting: true, RetryPortConflict: true,
		})
	}
	knowledgeServicePort := knowledgePort
	if knowledgeResult.OK {
		knowledgeServicePort = knowledgeResult.Port
	} else if IsValidPort(knowledgeResult.Port) {
		knowledgeServicePort = knowledgeResult.Port
	}
	if !knowledgeResult.OK {
		tail := tailOf(strings.TrimSpace(knowledgeResult.StderrTail), 600)
		s.logf("[knowledge] 检索服务未启动（%s）：%s%s", firstNonEmpty(knowledgeResult.Reason, "unknown"), knowledgeResult.Message, tail)
	}

	// Python 引擎：**进程内网关模式下整段跳过**。
	//
	// engine 原本只提供两件事：给网关提供 agent 执行、给前端暴露引擎状态。
	// P7 之后 handler 树在 gatewayboot 里就地构建、agent loop 在 internal/agent 里跑，
	// 进程内网关一个都不需要它。所以这里不是"启动失败后放行"，而是根本不启动、
	// 不探测、不等待——安装包里没有 python-engine，任何探测都只会白等一轮超时。
	//
	// 非 SkipGateway（外部网关子进程）时保持原逻辑：`no-launch` + 开关打开 → 纯 Go 运行；
	// 其余失败仍致命（引擎明明有启动信息却起不来，沉默会把问题暴露给用户）。
	var engineResult EngineResult
	if s.opt.SkipGateway {
		engineResult = EngineResult{
			Reason:  EngineReasonNoLaunch,
			Message: "进程内网关模式：不启动 Python 引擎（agent loop 在 Go 侧）",
		}
		s.logf("[local-stack] 进程内网关模式：跳过 Python 引擎启动与检查")
	} else {
		engineResult = s.startEngine(ctx, info, EngineStartOptions{
			Port: enginePort, GatewayPort: gatewayPort, KnowledgeServicePort: knowledgeServicePort,
			TrackAsPrimary: true, RetryPortConflict: true,
		})
		if !engineResult.OK && engineFailureIsFatal(engineResult, allowNoEngine()) {
			s.mu.Lock()
			copied := engineResult
			s.engineFailure = &copied
			s.mu.Unlock()
			return nil, fmt.Errorf("引擎未能启动（%s）：%s%s",
				firstNonEmpty(engineResult.Reason, "unknown"),
				firstNonEmpty(engineResult.Message, "原因未知"),
				withStderr(engineResult.StderrTail))
		}
	}
	allowNoEngineNow := allowNoEngine() || s.opt.SkipGateway
	s.mu.Lock()
	s.engineFailure = nil
	s.restartCtx = &restartContext{
		info:                 info,
		options:              s.opt,
		enginePort:           enginePort,
		gatewayPort:          gatewayPort,
		knowledgeServicePort: knowledgeServicePort,
		engineAddress:        engineResult.Address,
		onEngineExit:         s.opt.OnEngineExit,
	}
	s.mu.Unlock()

	supervisor := s.installSupervisor(ctx)
	if engineResult.OK {
		// 只有真起了引擎才登记：否则 supervisor 会盯一个永远不存在的角色，
		// 进程退出时还会去打"engine 异常退出"的日志。
		s.watchEngineExit(engineResult.Record, s.opt.OnEngineExit)
		supervisor.MarkAlive("engine")
		s.watchEngineRestart(engineResult.Record, supervisor)
	}

	var gatewayResult *GatewayResult
	if s.opt.SkipGateway {
		// P4-2：网关 handler 树跑在本进程内，不再 spawn 子进程。
		// 端口照旧占用：引擎通过 GATEWAY_INTERNAL_URL 回调它（见 04-gateway.md「双通道」）。
		// 环境变量照旧构造——原本是塞给子进程的，现在交给 gatewayboot 走 config.Load()。
		env, envErr := BuildGatewayEnv(info, GatewayEnvOptions{
			Env:                 s.opt.Env,
			Port:                gatewayPort,
			AppSecret:           s.opt.AppSecret,
			DataDir:             s.opt.DataDir,
			InstanceID:          instanceID,
			InstanceProtocol:    InstanceProtocol,
			DataDirKey:          dataDirKey,
			PythonEngineAddress: engineResult.Address,
			ResourcesDir:        s.opt.ResourcesDir,
			WebRoot:             s.opt.WebRoot,
		})
		if envErr != nil {
			return nil, fmt.Errorf("gateway env: %w", envErr)
		}
		s.mu.Lock()
		s.gatewayEnv = env
		s.mu.Unlock()
		gatewayResult = &GatewayResult{
			Port:    gatewayPort,
			BaseURL: fmt.Sprintf("http://127.0.0.1:%d", gatewayPort),
		}
		s.logf("[local-stack] 网关跳过 spawn（进程内模式），端口 %d 留给引擎回调", gatewayPort)
	} else {
		var err error
		gatewayResult, err = s.startGateway(ctx, info, GatewayStartOptions{
			Port:                gatewayPort,
			PythonEngineAddress: engineResult.Address,
			InstanceID:          instanceID,
			InstanceProtocol:    InstanceProtocol,
			DataDirKey:          dataDirKey,
			RetryPortConflict:   true,
		})
		if err != nil {
			return nil, err
		}
		s.watchGatewayExit(gatewayResult.Record, supervisor)
		supervisor.MarkAlive("gateway")
	}

	if gatewayResult.Port != gatewayPort {
		return nil, fmt.Errorf("网关没能落在预定端口 %d（实际 %d）：引擎已按前者配置 GATEWAY_INTERNAL_URL，换号会让它回调到不存在的地址",
			gatewayPort, gatewayResult.Port)
	}

	s.startExtraEngines(ctx, info, EngineStartOptions{
		GatewayPort: gatewayPort, KnowledgeServicePort: knowledgeServicePort,
	}, extraPorts)

	if dataDir != "" {
		WriteRuntimeState(dataDir, RuntimeStatePayload(RuntimeStateInput{
			InstanceID:    instanceID,
			DataDirKey:    dataDirKey,
			GatewayPort:   gatewayResult.Port,
			EnginePort:    engineResult.Port,
			EnginePorts:   append([]int{engineResult.Port}, extraPorts...),
			EngineAddress: engineResult.Address,
			Launcher:      info,
		}))
	}
	s.mu.Lock()
	s.ownedDataDir = dataDir
	s.mu.Unlock()

	started := &Started{
		LocalStackPath: s.LocalStackPath(),
		BaseURL:        gatewayResult.BaseURL,
		Port:           gatewayResult.Port,
		Ready:          gatewayResult.Ready,
		SchemaMismatch: gatewayResult.SchemaMismatch,
		Launcher:       info,
		Engine: EngineState{
			OK: engineResult.OK, Address: engineResult.Address, Port: engineResult.Port,
			// Reason/Message 让前端能区分"没配引擎"与"引擎挂了"。
			Reason:  expectedReason(engineResult, allowNoEngineNow),
			Message: expectedMessage(engineResult, allowNoEngineNow),
		},
	}
	if s.opt.Knowledge != nil {
		copied := knowledgeResult
		started.Knowledge = &copied
	}
	return started, nil
}

// Stop 对应 stopLocalStack：顺序与启动严格相反。
// GatewayEnv 返回 SkipGateway 模式下构造好的网关环境变量（含 DSN / 密钥）。
// 只在内存里、不落盘；供进程内的 gatewayboot 走 config.Load() 使用。
func (s *Stack) GatewayEnv() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gatewayEnv == nil {
		return nil
	}
	out := make(map[string]string, len(s.gatewayEnv))
	for k, v := range s.gatewayEnv {
		out[k] = v
	}
	return out
}
func (s *Stack) Stop(ctx context.Context) StopResult {
	ctx = orBackground(ctx)
	s.mu.Lock()
	if s.attached != nil {
		s.attached = nil
		s.mu.Unlock()
		return StopResult{Detached: true}
	}
	supervisor := s.supervisor
	s.supervisor = nil
	s.restartCtx = nil
	s.stopping = true
	s.mu.Unlock()

	if supervisor != nil {
		supervisor.Stop()
	}

	s.stopExtraEngines(ctx)
	gatewayStopped := s.stopGateway(ctx)
	engineStopped := s.stopEngine(ctx)
	knowledgeStopped := s.stopKnowledgeService(ctx)
	s.stopXerj()
	launcherStopped := s.stopLocalStack(s.tr.LauncherGrace)

	s.mu.Lock()
	owned := s.ownedDataDir
	s.ownedDataDir = ""
	s.mu.Unlock()
	if owned != "" {
		ClearRuntimeState(owned)
	}

	return StopResult{
		GatewayStopped:   gatewayStopped,
		EngineStopped:    engineStopped,
		KnowledgeStopped: knowledgeStopped,
		LauncherStopped:  launcherStopped,
	}
}

// StackState 对应 getStackState。
func (s *Stack) StackState() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]any{}
	if s.launcher != nil {
		out["launcher"] = map[string]any{"pid": s.launcher.pid()}
	} else {
		out["launcher"] = nil
	}
	if s.engine != nil {
		out["engine"] = map[string]any{"pid": s.engine.pid(), "port": s.engine.port, "address": s.engine.address}
	} else {
		out["engine"] = nil
	}
	if s.engineFailure != nil {
		out["engineFailure"] = map[string]any{
			"reason": s.engineFailure.Reason, "message": s.engineFailure.Message,
			"stderrTail": s.engineFailure.StderrTail,
		}
	} else {
		out["engineFailure"] = nil
	}
	if s.gateway != nil {
		out["gateway"] = map[string]any{"pid": s.gateway.pid(), "port": s.gateway.port, "baseUrl": s.gateway.baseURL}
	} else {
		out["gateway"] = nil
	}
	if s.knowledge != nil {
		pid := 0
		if s.knowledge.service != nil {
			pid = s.knowledge.service.pid()
		}
		out["knowledge"] = map[string]any{
			"pid": pid, "port": s.knowledge.port, "baseUrl": s.knowledge.baseURL, "adopted": s.knowledge.adopted,
		}
	} else {
		out["knowledge"] = nil
	}
	return out
}

// Supervisor 返回当前监督器（未装配时为 nil），供服务层查询快照。
func (s *Stack) Supervisor() *Supervisor {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.supervisor
}

// ---------------------------------------------------------------------------
// 小工具
// ---------------------------------------------------------------------------

func orBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func envSlice(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for key, value := range env {
		out = append(out, key+"="+value)
	}
	return out
}

func materializeArgs(args []string, fallback []string) []string {
	if len(args) > 0 {
		return append([]string{}, args...)
	}
	return append([]string{}, fallback...)
}

func withStderr(stderrTail string) string {
	tail := strings.TrimSpace(stderrTail)
	if tail == "" {
		return ""
	}
	return "\n\n输出（尾部）：\n" + tail
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func stringField(state map[string]any, key string) string {
	value, _ := state[key].(string)
	return value
}

func launcherInfoFromState(state map[string]any) LauncherInfo {
	raw, ok := state["launcher"].(map[string]any)
	if !ok {
		return LauncherInfo{}
	}
	return LauncherInfo{
		PgPort:       intField(raw["pgPort"]),
		RedisPort:    intField(raw["redisPort"]),
		PgBackend:    stringField(raw, "pgBackend"),
		RedisBackend: stringField(raw, "redisBackend"),
	}
}

func applyLocalModeSecretsMap(env map[string]string, appSecret string) {
	env["JWT_SECRET"] = DeriveSubsecret(appSecret, SecretDomainJWT)
	env["INTERNAL_TOKEN"] = DeriveSubsecret(appSecret, SecretDomainInternal)
}

func base64RawURL(buf []byte) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	var out strings.Builder
	for i := 0; i < len(buf); i += 3 {
		var chunk uint32
		remaining := len(buf) - i
		chunk |= uint32(buf[i]) << 16
		if remaining > 1 {
			chunk |= uint32(buf[i+1]) << 8
		}
		if remaining > 2 {
			chunk |= uint32(buf[i+2])
		}
		out.WriteByte(alphabet[(chunk>>18)&0x3F])
		out.WriteByte(alphabet[(chunk>>12)&0x3F])
		if remaining > 1 {
			out.WriteByte(alphabet[(chunk>>6)&0x3F])
		}
		if remaining > 2 {
			out.WriteByte(alphabet[chunk&0x3F])
		}
	}
	return out.String()
}

// AllowNoEngineEnv 是"允许无 python engine 运行"的开关名。
//
// **与 `internal/shell/gatewayboot.AllowNoEngineEnv` 是同一个变量名**：
// 两处都读同一环境，否则会出现"启动器允许、网关拒绝"的割裂。
// 这里不 import 那个包，是为了避免 stack ↔ gatewayboot 的依赖方向倒置。
const AllowNoEngineEnv = "CHIRON_ALLOW_NO_ENGINE"

// allowNoEngine 判断是否允许在没有引擎的情况下启动。
func allowNoEngine() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(AllowNoEngineEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// EngineReasonNoLaunch 表示"没有引擎启动信息"。
const EngineReasonNoLaunch = "no-launch"

// engineFailureIsFatal 判断一次引擎启动失败是否应当终止整个栈。
//
// 判据只有两条，刻意写得窄：
//
//  1. `no-launch` + 开关打开 → 不致命（纯 Go 运行是合法形态）
//  2. 其它一切失败 → 致命（配了却起不来，静默降级会让用户以为功能坏了）
func engineFailureIsFatal(result EngineResult, allowNo bool) bool {
	if result.OK {
		return false
	}
	if allowNo && result.Reason == EngineReasonNoLaunch {
		return false
	}
	return true
}

// expectedReason 计算对外暴露的引擎状态原因。
func expectedReason(result EngineResult, allowNo bool) string {
	if result.OK {
		return ""
	}
	if allowNo && result.Reason == EngineReasonNoLaunch {
		return "not-configured"
	}
	return result.Reason
}

// expectedMessage 计算对外暴露的引擎状态说明。
func expectedMessage(result EngineResult, allowNo bool) string {
	if result.OK {
		return ""
	}
	if allowNo && result.Reason == EngineReasonNoLaunch {
		return "以纯 Go 模式运行（未配置引擎）"
	}
	return result.Message
}
