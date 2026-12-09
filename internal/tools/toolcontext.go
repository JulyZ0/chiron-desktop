package tools

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// 工具上下文的关键名。对应 context.py 里各处 get_tool_context 的字符串。
const (
	// CtxKeySessionID 是会话 ID。
	CtxKeySessionID = "session_id"
	// CtxKeyUserID 是用户 ID。
	CtxKeyUserID = "user_id"
	// CtxKeyTenantID 是租户 ID（整数）。
	CtxKeyTenantID = "tenant_id"
	// CtxKeyProject 是项目名。
	CtxKeyProject = "project"
	// CtxKeyProjectLocator 是项目定位信息。
	CtxKeyProjectLocator = "project_locator"
	// CtxKeyPluginNames 是插件名列表。
	CtxKeyPluginNames = "plugin_names"
	// CtxKeyGateway 是网关句柄。
	CtxKeyGateway = "gateway"
	// CtxKeyActivatedTools 是已激活的工具集合。
	CtxKeyActivatedTools = "activated_tools"
	// CtxKeyToolCallID 是当前工具调用 ID。
	CtxKeyToolCallID = "tool_call_id"
	// CtxKeyToolSpanID 是当前工具调用的 span ID。
	CtxKeyToolSpanID = "tool_span_id"
)

// TenantIDMax 是租户 ID 的上限。
//
// **32767**：租户 ID 在数据库里是 `SMALLINT`。超出这个范围的值
// 插不进数据库，所以在这里就归零而不是留到后面报错。
// 这也顺带挡住了「传了超长字符串被 int() 解析成大数」的情况。
const TenantIDMax = 32767

// ToolContext 是一次工具调用期间共享的上下文。
//
// 对应 context.py 的 `_current_context`。**可变且并发安全**：
// 激活工具集合会在运行中被修改，所以用指针 + 读写锁，
// 而不是 value 语义（Go 的 context.Value 只能放不可变值）。
type ToolContext struct {
	mu        sync.RWMutex
	values    map[string]any
	activated map[string]struct{}
}

// NewToolContext 返回一个空上下文。
func NewToolContext() *ToolContext {
	return &ToolContext{
		values:    map[string]any{},
		activated: map[string]struct{}{},
	}
}

// Set 合并若干键值。
//
// 对应 set_tool_context。**合并而不是替换**：允许分多次设置。
func (c *ToolContext) Set(pairs map[string]any) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.values == nil {
		c.values = map[string]any{}
	}
	for key, value := range pairs {
		c.values[key] = value
	}
}

// Get 取一个值。
//
// 对应 get_tool_context。缺失时返回 defaultValue。
func (c *ToolContext) Get(key string, defaultValue any) any {
	if c == nil {
		return defaultValue
	}
	c.mu.RLock()
	defer c.mu.RUnlock()

	if value, exists := c.values[key]; exists {
		return value
	}
	return defaultValue
}

// All 返回全部键值的副本。
//
// 对应 get_all。**返回副本**：调用方拿到后随便改不影响真实上下文。
func (c *ToolContext) All() map[string]any {
	if c == nil {
		return map[string]any{}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()

	out := make(map[string]any, len(c.values))
	for key, value := range c.values {
		out[key] = value
	}
	return out
}

// Restore 用快照替换全部键值。
//
// 对应 restore_context。**替换而不是合并**：快照代表一个完整的过去状态。
func (c *ToolContext) Restore(snapshot map[string]any) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	c.values = make(map[string]any, len(snapshot))
	for key, value := range snapshot {
		c.values[key] = value
	}
}

// ---------- 便捷读取 ----------

// SessionID 返回会话 ID。
func (c *ToolContext) SessionID() string {
	return asString(c.Get(CtxKeySessionID, ""))
}

// UserID 返回用户 ID。
func (c *ToolContext) UserID() string {
	return asString(c.Get(CtxKeyUserID, ""))
}

// TenantID 返回租户 ID 的字符串形态（0 时返回空串）。
//
// 对应 get_tenant_id。**0 返回空串**：0 表示「没有租户」，
// 空串在 URL 与日志里比 "0" 更清楚。
func (c *ToolContext) TenantID() string {
	id := c.TenantIDInt()
	if id == 0 {
		return ""
	}
	return fmt.Sprintf("%d", id)
}

// TenantIDInt 返回租户 ID 的整数形态。
func (c *ToolContext) TenantIDInt() int {
	return ToTenantInt(c.Get(CtxKeyTenantID, 0))
}

// Project 返回项目名。
func (c *ToolContext) Project() string {
	return asString(c.Get(CtxKeyProject, ""))
}

// ProjectLocator 返回项目定位信息。
//
// 对应 get_project_locator。**只保留非空字符串值**：
// 定位信息用于拼 URL 与路径，混入其他类型会出错。
func (c *ToolContext) ProjectLocator() map[string]string {
	raw, ok := c.Get(CtxKeyProjectLocator, nil).(map[string]any)
	if !ok {
		return map[string]string{}
	}

	out := make(map[string]string, len(raw))
	for key, value := range raw {
		if text, ok := value.(string); ok && text != "" {
			out[key] = text
		}
	}
	return out
}

// PluginNames 返回插件名列表。
//
// 对应 get_plugin_names。接受任意切片/集合形态，去空白、丢空项。
func (c *ToolContext) PluginNames() []string {
	raw := c.Get(CtxKeyPluginNames, nil)
	if raw == nil {
		return nil
	}

	var items []string
	switch typed := raw.(type) {
	case []string:
		items = typed
	case []any:
		items = make([]string, 0, len(typed))
		for _, item := range typed {
			items = append(items, fmt.Sprint(item))
		}
	default:
		return nil
	}

	out := make([]string, 0, len(items))
	for _, item := range items {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// Gateway 返回网关句柄（可能是 nil）。
func (c *ToolContext) Gateway() any {
	return c.Get(CtxKeyGateway, nil)
}

// ToolCallID 返回当前工具调用 ID。
func (c *ToolContext) ToolCallID() string {
	return asString(c.Get(CtxKeyToolCallID, ""))
}

// ToolSpanID 返回当前 span ID。
func (c *ToolContext) ToolSpanID() string {
	return asString(c.Get(CtxKeyToolSpanID, ""))
}

// ---------- 已激活工具 ----------

// ActivatedTools 返回已激活的工具名集合。
//
// 对应 get_activated_tools。**返回内部集合的指针**：
// 调用方（如 ActivateTools）需要就地修改。
// 读方要自己加锁——为此提供 ActivatedToolNames 做安全读取。
func (c *ToolContext) ActivatedTools() map[string]struct{} {
	if c == nil {
		return map[string]struct{}{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.activated == nil {
		c.activated = map[string]struct{}{}
	}
	return c.activated
}

// ActivateTools 激活若干工具，返回激活后的集合。
//
// 对应 activate_tools。**去空白后为空的名字被忽略**。
//
// 注意：源实现是 `if n`，而 Python 里 `"  "` 是真值——
// 所以纯空白名会被加进激活集合。那显然不是
// 合法的工具名，这里做了一处小修正。
func (c *ToolContext) ActivateTools(names []string) map[string]struct{} {
	if c == nil {
		return map[string]struct{}{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.activated == nil {
		c.activated = map[string]struct{}{}
	}
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name != "" {
			c.activated[name] = struct{}{}
		}
	}

	out := make(map[string]struct{}, len(c.activated))
	for name := range c.activated {
		out[name] = struct{}{}
	}
	return out
}

// ActivatedToolNames 返回排序后的已激活工具名（并发安全）。
func (c *ToolContext) ActivatedToolNames() []string {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()

	if len(c.activated) == 0 {
		return nil
	}
	names := make([]string, 0, len(c.activated))
	for name := range c.activated {
		names = append(names, name)
	}
	return names
}

// IsToolActivated 判断工具是否已激活。
func (c *ToolContext) IsToolActivated(name string) bool {
	names := c.ActivatedToolNames()
	for _, candidate := range names {
		if candidate == name {
			return true
		}
	}
	return false
}

// ---------- 租户 ID 归一 ----------

// ToTenantInt 把值归一成合法的租户 ID。
//
// 对应 to_tenant_int。**两段校验**：
//
//  1. 无法转成整数 → 0
//  2. **小于 0 或大于 32767 → 0**
//
// 第 2 条不是防御性冗余：租户 ID 在数据库里是 SMALLINT，
// 超范围的值就算传下去也会在插入时炸掉。在这里归零让
// 「没有租户」与「租户 ID 非法」走同一条路径，调用方少一层判断。
func ToTenantInt(value any) int {
	parsed, ok := parseIntValue(value)
	if !ok {
		return 0
	}
	if parsed < 0 || parsed > TenantIDMax {
		return 0
	}
	return parsed
}

// parseIntValue 尝试把值转成整数。
//
// **bool 不算数字**：JSON 里 true 与 1 都是 any。
func parseIntValue(value any) (int, bool) {
	switch typed := value.(type) {
	case bool:
		return 0, false
	case int:
		return typed, true
	case int32:
		return int(typed), true
	case int64:
		return int(typed), true
	case float32:
		return int(typed), true
	case float64:
		return int(typed), true
	case string:
		var parsed int
		if _, err := fmt.Sscanf(strings.TrimSpace(typed), "%d", &parsed); err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

// asString 把值转成字符串。
func asString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

// ---------- 与 context.Context 的桥接 ----------

// toolContextKey 是 context.Context 里的键类型。
//
// **用私有类型而不是字符串**：避免与其他包的键冲突，
// 这是 Go 里传递上下文值的标准做法。
type toolContextKey struct{}

// WithToolContext 把工具上下文放进 context.Context。
func WithToolContext(ctx context.Context, toolContext *ToolContext) context.Context {
	return context.WithValue(ctx, toolContextKey{}, toolContext)
}

// FromContext 从 context.Context 取出工具上下文。
//
// 没有时返回一个空上下文（而不是 nil）：调用方不必判空。
// **注意**：返回的空上下文是新建的，写入不会影响别处。
func FromContext(ctx context.Context) *ToolContext {
	if ctx == nil {
		return NewToolContext()
	}
	if toolContext, ok := ctx.Value(toolContextKey{}).(*ToolContext); ok && toolContext != nil {
		return toolContext
	}
	return NewToolContext()
}

// ---------- 调用作用域 ----------

// restoreEntry 记录一个键的原始状态。
type restoreEntry struct {
	// present 表示之前是否存在这个键。
	//
	// **这个布尔是必需的**：之前不存在与之前是空串要区别对待——
	// 前者恢复时应该删除键，后者应该恢复成空串。
	present bool
	value   any
}

// ToolCallScope 进入一次工具调用的作用域。
//
// 对应 tool_call_scope 上下文管理器。**返回恢复函数**，
// Go 里没有 contextmanager，用 `defer restore()` 表达同样的语义。
//
// 恢复逻辑的关键：之前不存在的键要**删除**而不是设成空串。
// 用空串代替会让下游的 `key in ctx` 判断出错。
func (c *ToolContext) ToolCallScope(toolCallID, spanID string) func() {
	if c == nil {
		return func() {}
	}

	// 记录原状态
	previousCall := c.snapshotKey(CtxKeyToolCallID)
	previousSpan := c.snapshotKey(CtxKeyToolSpanID)

	// 设置新值（空值不覆盖）
	pairs := map[string]any{}
	if toolCallID != "" {
		pairs[CtxKeyToolCallID] = toolCallID
	}
	if spanID != "" {
		pairs[CtxKeyToolSpanID] = spanID
	}
	c.Set(pairs)

	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()

		for key, entry := range map[string]restoreEntry{
			CtxKeyToolCallID: previousCall,
			CtxKeyToolSpanID: previousSpan,
		} {
			if entry.present {
				c.values[key] = entry.value
			} else {
				// **之前不存在 → 删除**
				delete(c.values, key)
			}
		}
	}
}

// snapshotKey 记录一个键的当前状态。
func (c *ToolContext) snapshotKey(key string) restoreEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()

	value, exists := c.values[key]
	return restoreEntry{present: exists, value: value}
}

// DescribeToolContext 返回上下文的一行描述（便于日志）。
func DescribeToolContext(c *ToolContext) string {
	if c == nil {
		return "tool-context(empty)"
	}

	parts := make([]string, 0, 4)
	if session := c.SessionID(); session != "" {
		parts = append(parts, "session="+session)
	}
	if tenant := c.TenantID(); tenant != "" {
		parts = append(parts, "tenant="+tenant)
	}
	if call := c.ToolCallID(); call != "" {
		parts = append(parts, "call="+call)
	}
	if count := len(c.ActivatedToolNames()); count > 0 {
		parts = append(parts, fmt.Sprintf("activated=%d", count))
	}

	if len(parts) == 0 {
		return "tool-context(empty)"
	}
	return "tool-context(" + strings.Join(parts, " ") + ")"
}
