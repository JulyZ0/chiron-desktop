package tools

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// ToolDiscoveryDefaultRefresh 是工具列表的默认刷新间隔（秒）。
//
// 对应 ToolDiscovery 的 refresh_interval 默认值 300。
// 5 分钟：工具注册表变动不频繁，但也不能永不刷新。
const ToolDiscoveryDefaultRefresh = 300

// ToolDiscoveryRetryDelay 是刷新失败后的重试延迟（秒）。
//
// 对应 `self._last_refresh = time.time() - self._refresh_interval + 30`。
// 30 秒：失败后不要立刻重试（会打爆上游），也不要等满一个周期。
const ToolDiscoveryRetryDelay = 30

// ToolFetcher 拉取工具列表。
type ToolFetcher func() ([]map[string]any, error)

// ToolDiscovery 缓存工具列表并按周期刷新。
//
// 对应 ToolDiscovery。**刷新失败时保留旧缓存**：
// 工具列表短暂不可用不该让所有工具调用失败。
type ToolDiscovery struct {
	mu sync.Mutex

	refreshInterval float64
	cache           map[string]map[string]any
	lastRefresh     float64
	fetcher         ToolFetcher
	now             func() float64
}

// NewToolDiscovery 返回一个发现器。
func NewToolDiscovery(fetcher ToolFetcher, refreshInterval int) *ToolDiscovery {
	if refreshInterval <= 0 {
		refreshInterval = ToolDiscoveryDefaultRefresh
	}
	return &ToolDiscovery{
		refreshInterval: float64(refreshInterval),
		cache:           map[string]map[string]any{},
		fetcher:         fetcher,
		now:             func() float64 { return float64(time.Now().UnixNano()) / 1e9 },
	}
}

// SetClock 注入时钟（测试用）。
func (d *ToolDiscovery) SetClock(clock func() float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if clock != nil {
		d.now = clock
	}
}

// shouldRefreshLocked 判断是否需要刷新。
//
// 调用方必须持有锁。
func (d *ToolDiscovery) shouldRefreshLocked() bool {
	return d.now()-d.lastRefresh > d.refreshInterval
}

// refreshLocked 刷新缓存。
//
// 调用方必须持有锁。**失败时三处处理**：
//   - 有旧缓存 → 保留，不更新 lastRefresh（下次还会试）
//   - 无旧缓存 → 把 lastRefresh 设成「30 秒后重试」
//
// 第二处的理由：一直失败会让每次 getTools 都打一次上游，
// 那比不刷新更糟。
func (d *ToolDiscovery) refreshLocked() {
	if d.fetcher == nil {
		return
	}

	tools, err := d.fetcher()
	if err != nil {
		if len(d.cache) == 0 {
			// 无缓存：延后 30 秒再试
			d.lastRefresh = d.now() - d.refreshInterval + ToolDiscoveryRetryDelay
		}
		return
	}

	rebuilt := make(map[string]map[string]any, len(tools))
	for _, tool := range tools {
		name, ok := tool["name"].(string)
		if !ok || name == "" {
			continue
		}
		rebuilt[name] = tool
	}
	d.cache = rebuilt
	d.lastRefresh = d.now()
}

// GetTools 返回全部工具。
//
// 对应 get_tools。到周期会先刷新。
func (d *ToolDiscovery) GetTools() []map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.shouldRefreshLocked() {
		d.refreshLocked()
	}

	out := make([]map[string]any, 0, len(d.cache))
	for _, tool := range d.cache {
		out = append(out, tool)
	}
	return out
}

// GetTool 返回单个工具。
//
// 对应 get_tool。
func (d *ToolDiscovery) GetTool(name string) (map[string]any, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.shouldRefreshLocked() {
		d.refreshLocked()
	}

	tool, ok := d.cache[name]
	return tool, ok
}

// Count 返回缓存的工具数。
func (d *ToolDiscovery) Count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.cache)
}

// HasCache 判断有没有缓存过成功的列表。
func (d *ToolDiscovery) HasCache() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.cache) > 0
}

// ForceRefresh 强制立即刷新（忽略周期）。
func (d *ToolDiscovery) ForceRefresh() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.refreshLocked()
}

// ToolNames 返回排序后的工具名。
func (d *ToolDiscovery) ToolNames() []string {
	d.mu.Lock()
	defer d.mu.Unlock()

	names := make([]string, 0, len(d.cache))
	for name := range d.cache {
		names = append(names, name)
	}
	return names
}

// ---------- tool broker 授权 ----------

// AuthorizeTimeoutSeconds 是授权请求的超时（秒）。
//
// 对应 AUTHORIZE_TIMEOUT_SECONDS。5 秒：授权是执行前的同步阻塞，
// 太久会让用户觉得卡住。
const AuthorizeTimeoutSeconds = 5.0

// AuthorizeRequest 是一次授权请求的载荷。
//
// 对应 authorize 里构造的 payload。
type AuthorizeRequest struct {
	TenantID   string
	UserID     string
	SessionID  string
	ToolCallID string
	ToolName   string
	Arguments  map[string]any
	ToolsMode  string
	PlanPhase  string
	PlanEpoch  int
}

// Dict 转成对外字典。
func (r AuthorizeRequest) Dict() map[string]any {
	arguments := r.Arguments
	if arguments == nil {
		arguments = map[string]any{}
	}
	return map[string]any{
		"tenant_id":    r.TenantID,
		"user_id":      r.UserID,
		"session_id":   r.SessionID,
		"tool_call_id": r.ToolCallID,
		"tool_name":    r.ToolName,
		"arguments":    arguments,
		"tools_mode":   r.ToolsMode,
		"plan_phase":   r.PlanPhase,
		"plan_epoch":   r.PlanEpoch,
	}
}

// AuthorizeResult 是授权结果。
type AuthorizeResult struct {
	Allowed bool
	Reason  string
	// Decision 是原始决策载荷（可能含确认提示等附加信息）。
	Decision map[string]any
}

// ParseAuthorizeResponse 解析授权响应。
//
// 对应 authorize 里对响应的处理。两处：
//   - 响应可能是 `{"data": {...}}` 包裹的，也可能是裸对象
//   - **必须含 `allowed` 字段**，否则视为格式错误
//
// 后一条是 fail-closed 的体现：看不懂的响应不能当成「允许」。
func ParseAuthorizeResponse(raw map[string]any) (AuthorizeResult, error) {
	if raw == nil {
		return AuthorizeResult{}, fmt.Errorf("tool broker returned an unexpected payload")
	}

	// 剥 data 包裹
	body := raw
	if data, ok := raw["data"].(map[string]any); ok {
		body = data
	}

	allowedValue, exists := body["allowed"]
	if !exists {
		return AuthorizeResult{}, fmt.Errorf("tool broker returned an unexpected payload")
	}

	allowed, ok := allowedValue.(bool)
	if !ok {
		return AuthorizeResult{}, fmt.Errorf("tool broker returned an unexpected payload")
	}

	reason, _ := body["reason"].(string)

	return AuthorizeResult{
		Allowed:  allowed,
		Reason:   reason,
		Decision: body,
	}, nil
}

// AuthorizeEndpoint 返回授权接口的路径。
func AuthorizeEndpoint() string {
	return "/v1/internal/tool-authorize"
}

// BrokerNotConfiguredError 是 broker 未配置的错误消息。
const BrokerNotConfiguredError = "tool broker not configured (gateway_internal_url / internal_token)"

// FormatBrokerHTTPError 格式化 HTTP 错误。
//
// 对应 `f"tool broker HTTP {resp.status_code}: {detail}".rstrip(": ")`。
// **截断 detail 到 500 字符**：上游的错误页可能有几 MB。
func FormatBrokerHTTPError(statusCode int, detail string) string {
	detail = truncateRunes(detail, 500)
	message := fmt.Sprintf("tool broker HTTP %d: %s", statusCode, detail)
	// rstrip(": ")：去掉末尾的冒号与空格
	return strings.TrimRight(message, ": ")
}
