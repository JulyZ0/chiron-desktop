package api

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// 记忆接口的响应消息。对应 api/memory.py:49-57。
const (
	// MemoryUnavailableMessage 是记忆服务不可用时的消息。
	MemoryUnavailableMessage = "memory service unavailable (PostgreSQL required)"
)

// 记忆作用域错误。
const (
	// MemoryErrUserRequired 表示缺少 user_id。
	MemoryErrUserRequired = "user_id is required"
	// MemoryErrTenantRequired 表示缺少 tenant_id。
	MemoryErrTenantRequired = "tenant_id is required"
)

// MemoryScope 是记忆操作的作用域。
type MemoryScope struct {
	TenantID int64
	UserID   string
}

// ResolveMemoryScope 从请求状态与查询参数里解析作用域。
//
// 对应 `_scope`。**五步回退，两处细节**：
//
//	tenant: state 值 → query 值 → int() → 0（失败时）
//	user:   state 值 → query 值 → ""（再 strip）
//
// 细节一：**空串与缺失等价，但 `0` 不等价**。
// 源实现的判据是 `raw_tenant in (None, "")`，所以一个显式的
// `tenant_id=0` 会被 `int(0)` 得 0 而**不回退**到 query——
// 这与「缺失」是两种情形。
//
// 细节二：user_id 要 `strip()`。查询参数里常有尾随空格。
//
// 这个回退顺序的设计意图：`request.state` 是**认证中间件注入
// 的可信值**，query 参数是客户端自报的。可信值优先。
func ResolveMemoryScope(stateTenant, queryTenant, stateUser, queryUser string) MemoryScope {
	rawTenant := stateTenant
	if rawTenant == "" {
		rawTenant = queryTenant
	}

	tenantID := int64(0)
	if rawTenant != "" {
		if parsed, err := strconv.ParseInt(strings.TrimSpace(rawTenant), 10, 64); err == nil {
			tenantID = parsed
		}
	}

	rawUser := stateUser
	if rawUser == "" {
		rawUser = queryUser
	}

	return MemoryScope{
		TenantID: tenantID,
		UserID:   strings.TrimSpace(rawUser),
	}
}

// ResolveMemoryConflictScope 解析冲突操作的作用域。
//
// 对应 `_conflict_scope`。**两道硬性要求**：
//
//	user_id 为空       → 错误
//	tenant_id <= 0     → 错误
//
// 比 `ResolveMemoryScope` 更严：普通查询允许 tenant_id 为 0
// （跨租户的聚合视图），但**冲突是租户内的事件**——一条没有
// 租户归属的冲突无法路由给任何人处理。
func ResolveMemoryConflictScope(stateTenant, queryTenant,
	stateUser, queryUser string) (MemoryScope, error) {

	scope := ResolveMemoryScope(stateTenant, queryTenant, stateUser, queryUser)

	if scope.UserID == "" {
		return MemoryScope{}, fmt.Errorf("%s", MemoryErrUserRequired)
	}
	if scope.TenantID <= 0 {
		return MemoryScope{}, fmt.Errorf("%s", MemoryErrTenantRequired)
	}
	return scope, nil
}

// ResolveMemoryProject 解析项目名。
//
// 对应 `_project`：`(request.query_params.get("project") or "").strip()`。
//
// 缺失、空串、纯空白都归一成空串（表示「不分项目」）。
func ResolveMemoryProject(queryProject string) string {
	return strings.TrimSpace(queryProject)
}

// MemoryErrorResponse 构造一个记忆接口的错误响应。
//
// 对应 `_unavailable` 与 `_bad_request`。**统一形状**
// `{"success": false, "error": ...}`：前端只需判 `success`。
func MemoryErrorResponse(message string, status int) map[string]any {
	return map[string]any{
		"success": false,
		"error":   message,
		"_status": status,
	}
}

// MemoryUnavailableResponse 构造 503 响应。
func MemoryUnavailableResponse() map[string]any {
	return MemoryErrorResponse(MemoryUnavailableMessage, 503)
}

// MemoryBadRequestResponse 构造 400 响应。
func MemoryBadRequestResponse(message string) map[string]any {
	return MemoryErrorResponse(message, 400)
}

// MemoryStatusResponse 构造状态响应。
//
// 对应 `memory_status` 的返回。`success: true` 与错误响应的
// `success: false` 对称，前端只需判一个字段。
func MemoryStatusResponse(fields map[string]any) map[string]any {
	out := map[string]any{"success": true}
	for key, value := range fields {
		out[key] = value
	}
	return out
}

// ---------- 超级智能体的请求头 ----------

// SuperagentUserID 解析用户 ID。
//
// 对应 `_user_id`：`request.headers.get("X-User-Id", "") or body_value`。
//
// **请求头优先于 body**。请求头是网关注入的可信值，body 是客户端
// 自报的。反过来（body 优先）会让客户端通过 body 冒充别人——
// **一个直接的越权**。
//
// 头为空时才用 body：那是本地开发或无网关部署的情形。
func SuperagentUserID(headerUserID, bodyUserID string) string {
	if headerUserID != "" {
		return headerUserID
	}
	return bodyUserID
}

// SuperagentTenantID 解析租户 ID。
//
// 对应 `_tenant_id`：`int(raw or 0)`，失败 0。
//
// **失败返回 0 而不是报错**：`0` 是「无租户」的既有表示，
// 而这条路径上的调用方都对 0 有处理。报错会让一个头部格式
// 错误变成整个请求失败。
func SuperagentTenantID(headerTenantID string) int64 {
	trimmed := strings.TrimSpace(headerTenantID)
	if trimmed == "" {
		return 0
	}
	parsed, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return 0
	}
	return parsed
}

// SuperagentPresenceResponse 构造在线状态响应。
//
// 对应 `post_presence` 的返回。**三个字段**：
//
//	ok         → 是否成功登记
//	user_id    → 回显实际使用的 ID（可能来自请求头）
//	ttl_seconds→ **ok 时是真实 TTL，否则 0**
//
// `ttl_seconds` 在失败时给 0 而不是省略：前端能无条件读这个
// 字段来判断「这次登记活了多久」。
func SuperagentPresenceResponse(ok bool, userID string,
	presenceTTLSeconds int) map[string]any {

	ttl := 0
	if ok {
		ttl = presenceTTLSeconds
	}
	return map[string]any{
		"ok":          ok,
		"user_id":     userID,
		"ttl_seconds": ttl,
	}
}

// SuperagentStatusLimits 是状态响应需要的常量。
type SuperagentStatusLimits struct {
	EngineEnabled         bool
	TickSeconds           int
	MaxSessions           int
	MinIntervalSeconds    int
	MaxOnceHorizonSeconds int
	PresenceTTLSeconds    int
	SegmentTTLSeconds     int
	UnattendedToolsMode   string
	UnsafeToolsMode       string
}

// SuperagentMinTickSeconds 是巡检间隔的下限。
//
// **30 秒**：配成 5 秒会让巡检循环把 CPU 与数据库打满，而
// 接管判断的时效性要求远低于这个量级。
const SuperagentMinTickSeconds = 30

// BuildSuperagentStatusResponse 构造状态响应。
//
// 对应 `get_status` 的返回。**九个字段，一处钳制**：
//
//	`tick_seconds` → `max(30, tick)`
//
// 钳制在**响应侧**而不是配置读取侧：配置里写 5 仍然会被记下来
// （便于排查），但对外报的是实际生效的 30。
func BuildSuperagentStatusResponse(limits SuperagentStatusLimits) map[string]any {
	tick := limits.TickSeconds
	if tick < SuperagentMinTickSeconds {
		tick = SuperagentMinTickSeconds
	}
	return map[string]any{
		"engine_enabled":           limits.EngineEnabled,
		"tick_seconds":             tick,
		"max_sessions":             limits.MaxSessions,
		"min_interval_seconds":     limits.MinIntervalSeconds,
		"max_once_horizon_seconds": limits.MaxOnceHorizonSeconds,
		"presence_ttl_seconds":     limits.PresenceTTLSeconds,
		"segment_ttl_seconds":      limits.SegmentTTLSeconds,
		"unattended_tools_mode":    limits.UnattendedToolsMode,
		"unsafe_tools_mode":        limits.UnsafeToolsMode,
	}
}

// ---------- 冷却判定 ----------

// SuperagentCooldownOutcome 是一次冷却判定的结果。
type SuperagentCooldownOutcome struct {
	// Disabled 表示应当永久禁用这个接管。
	Disabled bool
	// CooldownUntil 是冷却的截止时刻（Disabled 为真时无意义）。
	CooldownUntil float64
	// HasCooldown 表示有冷却期限。
	HasCooldown bool
	// Skip 表示本次不处理（查不到记录、库故障等）。
	Skip bool
}

// ClassifySuperagentCooldown 把中断计算的结果分类。
//
// 对应 `_apply_cooldown` 里对 `until` 的判定。**三支**：
//
//	`until` 是 +Inf → **永久禁用**（一次性接管被中断后没有下次）
//	`until` 是有限值 → 冷却到该时刻
//	查不到记录 / 库故障 → 跳过
//
// 判定用 `math.IsInf` 而不是与一个大数比较：`+Inf` 在 Go 里
// 是确切的值，而「比任何时间戳都大」的猜测会在时钟回拨或
// 极端值下出错。
func ClassifySuperagentCooldown(until float64, hasRecord bool) SuperagentCooldownOutcome {
	if !hasRecord {
		return SuperagentCooldownOutcome{Skip: true}
	}
	if math.IsInf(until, 1) {
		return SuperagentCooldownOutcome{Disabled: true}
	}
	return SuperagentCooldownOutcome{
		CooldownUntil: until,
		HasCooldown:   true,
	}
}

// ---------- 描述 ----------

// DescribeMemoryScope 返回作用域的一行描述。
//
// **不含 user_id 内容**：它可能是邮箱或手机号。
func DescribeMemoryScope(scope MemoryScope) string {
	userNote := "none"
	if scope.UserID != "" {
		userNote = fmt.Sprintf("%d chars", len([]rune(scope.UserID)))
	}
	return fmt.Sprintf("memory scope: tenant=%d user=%s", scope.TenantID, userNote)
}

// DescribeSuperagentCooldown 返回冷却判定的一行描述。
func DescribeSuperagentCooldown(outcome SuperagentCooldownOutcome) string {
	switch {
	case outcome.Skip:
		return "superagent cooldown: skipped (no record)"
	case outcome.Disabled:
		return "superagent cooldown: takeover disabled"
	case outcome.HasCooldown:
		return fmt.Sprintf("superagent cooldown: until %.0f", outcome.CooldownUntil)
	default:
		return "superagent cooldown: none"
	}
}
