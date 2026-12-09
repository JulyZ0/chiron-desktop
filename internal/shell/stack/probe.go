package stack

// probe.go：运行时解释器探针 + 栈状态存档。
//
// 对应 runtime-probe.cjs（解释器能否 import 随包 app 包）与
// runtime-state.cjs（runtime-state.json 的读写 + 复用既有栈的存活判定）。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// RuntimeProbeCode 与 runtime-probe.cjs:5-24 逐字一致：逐个子模块 import，坏一个就报 MISS。
const RuntimeProbeCode = `import importlib, pkgutil, sys
missing = []
try:
    import app
except Exception as e:
    print("MISS app: %s: %s" % (type(e).__name__, e))
    sys.exit(1)
def _onerror(name):
    print("MISS %s: %s" % (name, sys.exc_info()[1]))
    missing.append(name)
mods = list(pkgutil.walk_packages(app.__path__, "app.", onerror=_onerror))
for m in mods:
    try:
        importlib.import_module(m.name)
    except Exception as e:
        print("MISS %s: %s: %s" % (m.name, type(e).__name__, e))
        missing.append(m.name)
sys.exit(1 if missing else 0)`

// ProbeEnv / 探针默认超时，来自 runtime-probe.cjs:26-29。
const (
	ProbeAppSecret = "chiron-runtime-probe-placeholder-secret-0000000000"
	ProbeJWTSecret = "chiron-runtime-probe-placeholder-jwt-secret-00000000"
	ProbeTimeout   = 30 * time.Second
)

// ProbeDataEnv 对应 probeDataEnv：把探针的落盘位置指向临时目录，不碰真实数据。
func ProbeDataEnv(baseDir string) map[string]string {
	root := filepath.Join(baseDir, "chiron-runtime-probe")
	return map[string]string{
		"SKILL_STORE_PATH":     filepath.Join(root, "skills"),
		"MEDIA_STORE_PATH":     filepath.Join(root, "media"),
		"KNOWLEDGE_LOCAL_PATH": filepath.Join(root, "knowledge"),
		"PLUGIN_DATA_DIR":      filepath.Join(root, "plugins"),
		"SANDBOX_ROOT":         filepath.Join(root, "sandbox"),
		"LOG_DIR":              filepath.Join(root, "logs"),
	}
}

var missingModulePattern = regexp.MustCompile(`No module named ['"]?([A-Za-z_][\w.]*)`)

// ExtractMissingModule 对应 extractMissingModule。
func ExtractMissingModule(output string) string {
	m := missingModulePattern.FindStringSubmatch(output)
	if m == nil {
		return ""
	}
	return m[1]
}

// ProbeResult 是 probeRuntime 的返回。
type ProbeResult struct {
	OK            bool   `json:"ok"`
	Reason        string `json:"reason"`
	MissingModule string `json:"missingModule,omitempty"`
	Message       string `json:"message"`
}

// ProbeOptions 暴露 probeRuntime 的可调项（源文件只开放 timeout / env / cwd）。
type ProbeOptions struct {
	Timeout time.Duration
	Env     map[string]string
}

// ProbeRuntime 在指定解释器里跑 RuntimeProbeCode。
// 返回的 reason 取值与源文件一致：ok / unverified / missing / probe-failed / missing-dependency。
func ProbeRuntime(ctx context.Context, pythonPath, cwd string, opt ProbeOptions) ProbeResult {
	if strings.TrimSpace(pythonPath) == "" {
		return ProbeResult{OK: false, Reason: "missing", Message: "未提供解释器路径"}
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = ProbeTimeout
	}

	env := MergeEnv(os.Environ(), map[string]string{
		"APP_SECRET":       ProbeAppSecret,
		"JWT_SECRET":       ProbeJWTSecret,
		"PYTHONNOUSERSITE": "1",
	})
	env = MergeEnv(env, ProbeDataEnv(os.TempDir()))
	env = MergeEnv(env, opt.Env)

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, pythonPath, "-c", RuntimeProbeCode)
	cmd.Env = env
	if cwd != "" {
		cmd.Dir = cwd
	}
	hideWindow(cmd)

	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return ProbeResult{OK: true, Reason: "ok"}
	}

	// 源文件先拼 stderr 再拼 stdout。
	output := stderr.String() + stdout.String()
	missing := ExtractMissingModule(output)
	lastLine := lastNonEmptyLine(output)
	if lastLine == "" {
		lastLine = "未知原因"
	}
	if missing != "" {
		return ProbeResult{
			OK:            false,
			Reason:        "missing-dependency",
			MissingModule: missing,
			Message:       fmt.Sprintf("解释器 %s 缺少模块 %s", pythonPath, missing),
		}
	}
	if runCtx.Err() == context.DeadlineExceeded {
		return ProbeResult{
			OK:      false,
			Reason:  "probe-failed",
			Message: fmt.Sprintf("解释器 %s 的探针超时（%s）", pythonPath, timeout),
		}
	}
	return ProbeResult{
		OK:      false,
		Reason:  "probe-failed",
		Message: fmt.Sprintf("解释器 %s 导入随包的本地代码失败：%s", pythonPath, lastLine),
	}
}

func lastNonEmptyLine(text string) string {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" {
			return line
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// runtime-state.cjs
// ---------------------------------------------------------------------------

const (
	// InstanceProtocol 与 runtime-state.cjs:6 一致。
	InstanceProtocol = 1
	// StateSchema 与 runtime-state.cjs:13 一致。
	StateSchema = 1
	// StateFilename 与 runtime-state.cjs:15 一致。
	StateFilename = "runtime-state.json"
	// DefaultExistingProbeTimeout 对应 probeExistingStack 的 800ms。
	DefaultExistingProbeTimeout = 800 * time.Millisecond
)

// NewInstanceID 对应 newInstanceId：16 字节随机数的 hex。
func NewInstanceID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		// 随机源不可用时退回时间戳，保证栈仍能起来（源文件没有这个分支）。
		return fmt.Sprintf("%032x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

// StatePathFor 对应 statePathFor。
func StatePathFor(dataDir string) string {
	return filepath.Join(dataDir, StateFilename)
}

// ReadRuntimeState 对应 readRuntimeState：schema 不符按「没有存档」处理。
func ReadRuntimeState(dataDir string) (map[string]any, bool) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, false
	}
	raw, err := os.ReadFile(StatePathFor(dataDir))
	if err != nil {
		return nil, false
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, false
	}
	if parsed == nil {
		return nil, false
	}
	if intField(parsed["schema"]) != StateSchema {
		return nil, false
	}
	return parsed, true
}

// WriteRuntimeState 对应 writeRuntimeState：先写临时文件再 rename，权限 0600。
// payload 的键覆盖默认值（与源文件的对象展开顺序一致）。
func WriteRuntimeState(dataDir string, payload map[string]any) (map[string]any, bool) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, false
	}
	target := StatePathFor(dataDir)
	tmp := fmt.Sprintf("%s.%d.tmp", target, os.Getpid())

	body := map[string]any{
		"schema":           StateSchema,
		"instanceId":       NewInstanceID(),
		"instanceProtocol": InstanceProtocol,
		"pid":              os.Getpid(),
		"startedAt":        time.Now().UTC().Format(time.RFC3339Nano),
	}
	if raw, ok := payload["instanceId"]; ok {
		if text, isText := raw.(string); isText && text != "" {
			body["instanceId"] = text
		}
	}
	for key, value := range payload {
		body[key] = value
	}

	encoded, err := json.MarshalIndent(body, "", "  ")
	if err != nil {
		return nil, false
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return nil, false
	}
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		_ = os.Remove(tmp)
		return nil, false
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return nil, false
	}
	return body, true
}

// ClearRuntimeState 对应 clearRuntimeState。
func ClearRuntimeState(dataDir string) bool {
	if strings.TrimSpace(dataDir) == "" {
		return false
	}
	// 源文件用 rmSync(..., { force: true })：文件不存在也算清干净，其它错误才算失败。
	if err := os.Remove(StatePathFor(dataDir)); err != nil && !os.IsNotExist(err) {
		return false
	}
	return true
}

// ExistingStack 是 probeExistingStack 的结果。
type ExistingStack struct {
	Alive   bool   `json:"alive"`
	BaseURL string `json:"baseUrl,omitempty"`
	Port    int    `json:"port,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// ExistingProbeOptions 暴露 probeExistingStack 的超时与 HTTP 客户端（测试注入用）。
type ExistingProbeOptions struct {
	Timeout time.Duration
	Client  *http.Client
}

// ProbeExistingStack 判定上一次写的 runtime-state 是否还指向一个健康的栈：
// /ready 的 postgres/redis 都 up，且 instance_id / protocol 与存档一致。
func ProbeExistingStack(ctx context.Context, state map[string]any, opt ExistingProbeOptions) ExistingStack {
	if state == nil {
		return ExistingStack{Alive: false, Reason: "no-state"}
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = DefaultExistingProbeTimeout
	}
	port := intField(state["gatewayPort"])
	if port <= 0 {
		return ExistingStack{Alive: false, Reason: "no-gateway-port"}
	}

	client := opt.Client
	if client == nil {
		client = &http.Client{}
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	url := fmt.Sprintf("http://127.0.0.1:%d/ready", port)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return ExistingStack{Alive: false, Reason: "unreachable", Message: err.Error()}
	}
	res, err := client.Do(req)
	if err != nil {
		return ExistingStack{Alive: false, Reason: "unreachable", Message: err.Error()}
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return ExistingStack{Alive: false, Reason: "gateway-unhealthy"}
	}

	var body struct {
		Data map[string]any `json:"data"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		return ExistingStack{Alive: false, Reason: "gateway-unhealthy"}
	}
	data := body.Data
	if text, _ := data["postgres"].(string); text != "up" {
		return ExistingStack{Alive: false, Reason: "dependencies-down"}
	}
	if text, _ := data["redis"].(string); text != "up" {
		return ExistingStack{Alive: false, Reason: "dependencies-down"}
	}

	expectedID, _ := state["instanceId"].(string)
	if expectedID == "" {
		return ExistingStack{Alive: false, Reason: "state-without-instance-id"}
	}
	actualID, _ := data["instance_id"].(string)
	if actualID == "" {
		return ExistingStack{Alive: false, Reason: "identity-not-echoed"}
	}
	if actualID != expectedID {
		return ExistingStack{Alive: false, Reason: "instance-mismatch"}
	}

	expectedProtocol := intField(state["instanceProtocol"])
	if expectedProtocol == 0 {
		expectedProtocol = InstanceProtocol
	}
	if raw, ok := data["protocol"]; ok {
		if actualProtocol := intField(raw); actualProtocol != 0 && actualProtocol != expectedProtocol {
			return ExistingStack{Alive: false, Reason: "protocol-mismatch"}
		}
	}

	return ExistingStack{
		Alive:   true,
		BaseURL: fmt.Sprintf("http://127.0.0.1:%d", port),
		Port:    port,
	}
}

func intField(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case json.Number:
		n, err := typed.Int64()
		if err != nil {
			return 0
		}
		return int(n)
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return 0
		}
		return n
	default:
		return 0
	}
}

// MergeEnv 把 overrides 叠到 base 上（键名大小写不敏感：Windows 环境变量不区分大小写）。
func MergeEnv(base []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		return base
	}
	upper := make(map[string]string, len(overrides))
	canonical := make(map[string]string, len(overrides))
	for key, value := range overrides {
		upper[strings.ToUpper(key)] = value
		canonical[strings.ToUpper(key)] = key
	}
	out := make([]string, 0, len(base)+len(overrides))
	seen := make(map[string]bool, len(overrides))
	for _, entry := range base {
		idx := strings.IndexByte(entry, '=')
		if idx <= 0 {
			out = append(out, entry)
			continue
		}
		key := strings.ToUpper(entry[:idx])
		value, ok := upper[key]
		if !ok {
			out = append(out, entry)
			continue
		}
		seen[key] = true
		out = append(out, canonical[key]+"="+value)
	}
	rest := make([]string, 0, len(upper))
	for key := range upper {
		if !seen[key] {
			rest = append(rest, key)
		}
	}
	sort.Strings(rest)
	for _, key := range rest {
		out = append(out, canonical[key]+"="+upper[key])
	}
	return out
}

// EnvMap 把 []string 环境变量切成 map（键名大写），便于断言与查值。
func EnvMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, entry := range env {
		idx := strings.IndexByte(entry, '=')
		if idx <= 0 {
			continue
		}
		out[strings.ToUpper(entry[:idx])] = entry[idx+1:]
	}
	return out
}

func jsonUnmarshalMap(raw []byte, out *map[string]any) error {
	return json.Unmarshal(raw, out)
}

func marshalIndent(value any) ([]byte, error) {
	return json.MarshalIndent(value, "", "  ")
}

func randomRead(buf []byte) (int, error) {
	return rand.Read(buf)
}
