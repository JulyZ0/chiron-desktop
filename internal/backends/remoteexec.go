package backends

import (
	"fmt"
	"strings"
	"sync"
)

// 远程执行的常量。对应 backends/remote_exec.py:26-29。
const (
	// RemoteExecRunPath 是执行接口的路径。
	RemoteExecRunPath = "/v1/internal/exec/run"
	// RemoteExecHealthPath 是健康检查接口的路径。
	RemoteExecHealthPath = "/v1/internal/exec/health"
	// RemoteExecDefaultTimeoutSeconds 是默认超时。
	RemoteExecDefaultTimeoutSeconds = 60.0
	// RemoteExecAnyTenant 表示「所有租户」的通配符。
	RemoteExecAnyTenant = "*"
	// RemoteExecOptOutEnv 是显式退出远程执行的配置名。
	RemoteExecOptOutEnv = "SANDBOX_BACKEND"
)

// RemoteExecUnavailableMessage 构造服务不可用的消息。
//
// 对应 `_unavailable`。**核心是不回退**：
//
//	refusing to fall back to in-process execution
//	(set SANDBOX_BACKEND=local to opt out explicitly)
//
// 远程沙箱不可用时，进程内执行会**失去隔离**——那是安全降级，
// 不能静默发生。必须由用户显式声明「我知道我在做什么」。
func RemoteExecUnavailableMessage(detail string) string {
	return "sandbox service unavailable (" + detail + "); " +
		"refusing to fall back to in-process execution " +
		"(set " + RemoteExecOptOutEnv + "=local to opt out explicitly)"
}

// RemoteExecRemoteCall 是远程调用的注入点。
//
// 参数是 (run_path, payload, headers, timeoutSeconds)。
// 返回 (HTTP 状态码, 解析后的响应体, 错误)。
//
// 注入而不是内嵌 HTTP 客户端：让「什么算连不上」这类判断
// 可以被测试完整覆盖。
type RemoteExecRemoteCall func(
	path string,
	payload map[string]any,
	headers map[string]string,
	timeoutSeconds float64,
) (int, map[string]any, error)

// RemoteExecOptions 是远程执行后端的构造参数。
type RemoteExecOptions struct {
	// URL 是沙箱服务地址（空表示不分流）。
	URL string
	// Token 是内部令牌。
	Token string
	// Tenants 是需要走远程的租户。
	//
	// **空集合或含 `*` 表示所有租户**。这两个值等价：
	// 运维既可以不填（默认全走），也可以显式写 `*`。
	Tenants []string
	// TimeoutSeconds 是默认超时。
	TimeoutSeconds float64
	// MaxConcurrency 是并发上限（0 表示不限）。
	MaxConcurrency int
}

// RemoteExecBackend 把命令执行分流转发到远程沙箱服务。
//
// 对应 RemoteExecBackend。**只转发执行**：文件系统操作
// 全部委托给内层后端——远程沙箱提供的是命令执行隔离，
// 工作区仍然是本地的那一份。
type RemoteExecBackend struct {
	inner    ExecutingBackend
	url      string
	token    string
	tenants  map[string]struct{}
	timeout  float64
	sem      chan struct{}
	call     RemoteExecRemoteCall
	identity func() (tenant, user, session string)
}

// NewRemoteExecBackend 构造远程执行后端。
//
// `call` 与 `identity` 都可以为 nil（测试或降级时）。
func NewRemoteExecBackend(inner ExecutingBackend, options RemoteExecOptions,
	call RemoteExecRemoteCall, identity func() (string, string, string)) *RemoteExecBackend {

	tenants := make(map[string]struct{}, len(options.Tenants))
	for _, raw := range options.Tenants {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		tenants[trimmed] = struct{}{}
	}

	timeout := options.TimeoutSeconds
	if timeout <= 0 {
		timeout = RemoteExecDefaultTimeoutSeconds
	}

	backend := &RemoteExecBackend{
		inner:    inner,
		url:      strings.TrimRight(strings.TrimSpace(options.URL), "/"),
		token:    options.Token,
		tenants:  tenants,
		timeout:  timeout,
		call:     call,
		identity: identity,
	}
	if options.MaxConcurrency > 0 {
		backend.sem = make(chan struct{}, options.MaxConcurrency)
	}
	return backend
}

// ShouldUseService 判断是否应走远程服务。
//
// 对应 should_use_service。**三条规则**：
//
//  1. 没有地址 → 不分流
//  2. **租户集合为空或含 `*` → 全部分流**
//  3. 否则只有**在集合里的非空租户**才分流
//
// 第 3 条的「非空」很重要：没有租户身份的调用不该走共享服务——
// 那既无法计费也无法隔离。
func (b *RemoteExecBackend) ShouldUseService(tenantOverride *string) bool {
	if b.url == "" {
		return false
	}

	if len(b.tenants) == 0 {
		return true
	}
	if _, any := b.tenants[RemoteExecAnyTenant]; any {
		return true
	}

	who := ""
	if tenantOverride != nil {
		who = *tenantOverride
	} else if b.identity != nil {
		tenant, _, _ := b.identity()
		who = tenant
	}
	if who == "" {
		return false
	}
	_, in := b.tenants[who]
	return in
}

// Execute 执行命令。
//
// 对应 `execute`。分流决策在 ShouldUseService 里，
// 这里只做路径选择。
func (b *RemoteExecBackend) Execute(command string, timeoutSeconds float64) ExecuteResult {
	if !b.ShouldUseService(nil) {
		if b.inner == nil {
			return ExecuteResult{Error: "no inner backend for local execution"}
		}
		return b.inner.Execute(command, timeoutSeconds)
	}
	return b.CallService(command, timeoutSeconds)
}

// CallService 调用远程服务（带并发限制）。
func (b *RemoteExecBackend) CallService(command string, timeoutSeconds float64) ExecuteResult {
	if b.sem == nil {
		return b.CallServiceUnbounded(command, timeoutSeconds)
	}
	b.sem <- struct{}{}
	defer func() { <-b.sem }()
	return b.CallServiceUnbounded(command, timeoutSeconds)
}

// CallServiceUnbounded 调用远程服务（无并发限制）。
//
// 对应 `_call_service_unbounded`。**五道失败路径**：
//
//  1. 未配置调用器
//  2. 连接类失败
//  3. 非 200 状态
//  4. 响应体无法解析
//  5. 响应形状不是对象
//
// 每一条都返回同一个 `_unavailable` 结果——**拒绝回退**。
func (b *RemoteExecBackend) CallServiceUnbounded(
	command string, timeoutSeconds float64) ExecuteResult {

	if b.call == nil {
		return unavailableResult("no remote executor configured")
	}

	tenant, user, session := "", "", ""
	if b.identity != nil {
		tenant, user, session = b.identity()
	}

	payload := map[string]any{
		"command":    command,
		"tenant_id":  tenant,
		"user_id":    user,
		"session_id": session,
	}

	wait := timeoutSeconds
	if wait <= 0 {
		wait = b.timeout
	}

	headers := map[string]string{FilestoreInternalTokenHeader: b.token}

	status, data, err := b.call(RemoteExecRunPath, payload, headers, wait)
	if err != nil {
		return unavailableResult(fmt.Sprintf("%T: %v", err, err))
	}
	if status != 200 {
		return unavailableResult(fmt.Sprintf("HTTP %d", status))
	}
	if data == nil {
		return unavailableResult("invalid response shape")
	}

	output := stringValueOfPayload(data["stdout"]) + stringValueOfPayload(data["stderr"])

	result := ExecuteResult{Output: output}
	if code, ok := toRemoteInt(data["exit_code"]); ok {
		result.HasExitCode = true
		result.ExitCode = code
	}
	if truncated, ok := data["truncated"].(bool); ok {
		result.Truncated = truncated
	}
	return result
}

// unavailableResult 构造「服务不可用」的结果。
func unavailableResult(detail string) ExecuteResult {
	message := RemoteExecUnavailableMessage(detail)
	return ExecuteResult{Output: message, Error: message}
}

// toRemoteInt 把值转成整数。
func toRemoteInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		if typed != float64(int64(typed)) {
			return 0, false
		}
		return int(typed), true
	default:
		return 0, false
	}
}

// ---------- 委托给内层 ----------

// Read 读取文本（本地）。
func (b *RemoteExecBackend) Read(path string, offset, limit int) ReadResult {
	if b.inner == nil {
		return ErrorResult(path, "no inner backend")
	}
	return b.inner.Read(path, offset, limit)
}

// ReadBytes 读取二进制（本地）。
func (b *RemoteExecBackend) ReadBytes(path string) ReadBytesResult {
	if b.inner == nil {
		return ReadBytesResult{Path: path, Error: "no inner backend"}
	}
	return b.inner.ReadBytes(path)
}

// Stat 读取元信息（本地）。
func (b *RemoteExecBackend) Stat(path string) *FileStat {
	if b.inner == nil {
		return nil
	}
	return b.inner.Stat(path)
}

// Write 写入（本地）。
func (b *RemoteExecBackend) Write(path, content string) WriteResult {
	if b.inner == nil {
		return WriteResult{Path: path, Error: "no inner backend"}
	}
	return b.inner.Write(path, content)
}

// Edit 编辑（本地）。
func (b *RemoteExecBackend) Edit(path, oldText, newText string) EditResult {
	if b.inner == nil {
		return EditResult{Path: path, Error: "no inner backend"}
	}
	return b.inner.Edit(path, oldText, newText)
}

// Delete 删除（本地）。
func (b *RemoteExecBackend) Delete(path string) DeleteResult {
	if b.inner == nil {
		return DeleteResult{Path: path, Error: "no inner backend"}
	}
	return b.inner.Delete(path)
}

// Ls 列举（本地）。
func (b *RemoteExecBackend) Ls(path string) LsResult {
	if b.inner == nil {
		return LsResult{Error: "no inner backend"}
	}
	return b.inner.Ls(path)
}

// Glob 匹配（本地）。
func (b *RemoteExecBackend) Glob(pattern, searchPath string) GlobResult {
	if b.inner == nil {
		return GlobResult{Error: "no inner backend"}
	}
	return b.inner.Glob(pattern, searchPath)
}

// Grep 搜索（本地）。
func (b *RemoteExecBackend) Grep(pattern, searchPath string, maxResults int) GrepResult {
	if b.inner == nil {
		return GrepResult{Error: "no inner backend"}
	}
	return b.inner.Grep(pattern, searchPath, maxResults)
}

// SupportsExecution 报告能否执行命令。
//
// 对应 `supports_execution`。**直接采信内层**：
// 这个类型不新增能力，只是把执行换个地方跑。
func (b *RemoteExecBackend) SupportsExecution() bool {
	if b.inner == nil {
		return false
	}
	return b.inner.SupportsExecution()
}

// DescribeRemoteExec 返回远程执行后端的一行描述。
func DescribeRemoteExec(b *RemoteExecBackend) string {
	if b == nil || b.url == "" {
		return "remote exec: disabled (no service url)"
	}
	scope := "all tenants"
	if len(b.tenants) > 0 {
		if _, any := b.tenants[RemoteExecAnyTenant]; !any {
			names := make([]string, 0, len(b.tenants))
			for name := range b.tenants {
				names = append(names, name)
			}
			sortStrings(names)
			scope = "tenants [" + strings.Join(names, ", ") + "]"
		}
	}
	limit := "unbounded"
	if b.sem != nil {
		limit = fmt.Sprintf("max %d concurrent", cap(b.sem))
	}
	return fmt.Sprintf("remote exec: %s for %s (%s)", b.url, scope, limit)
}

// sortStrings 就地排序。
func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

// remoteExecOnce 用于并发测试的计数器。
type remoteExecOnce struct {
	mu    sync.Mutex
	count int
}

// Inc 递增计数。
func (r *remoteExecOnce) Inc() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.count++
}

// Get 读取计数。
func (r *remoteExecOnce) Get() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.count
}
