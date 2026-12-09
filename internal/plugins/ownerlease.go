package plugins

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/queue"
)

// MCP 归属租约的常量。对应 plugins/owner_lease.py。
const (
	// LeaseKeyOwnerPrefix 是归属键前缀。
	LeaseKeyOwnerPrefix = "mcp:owner:"
	// LeaseKeyToolsPrefix 是工具清单键前缀。
	LeaseKeyToolsPrefix = "mcp:tools:"
	// LeaseChannelInvokePrefix 是调用通道前缀。
	LeaseChannelInvokePrefix = "mcp:invoke:"
	// LeaseChannelReplyPrefix 是回复通道前缀。
	LeaseChannelReplyPrefix = "mcp:reply:"
	// LeaseMinTTLSeconds 是租约 TTL 的下限。
	//
	// **30 秒**：再短会让一次 GC 停顿就丢失所有权。
	LeaseMinTTLSeconds = 30
	// BridgeMinTimeoutSeconds 是跨实例调用超时的下限。
	BridgeMinTimeoutSeconds = 1.0
	// BridgeDefaultTimeoutSeconds 是跨实例调用的默认超时。
	BridgeDefaultTimeoutSeconds = 30.0
)

// LeaseAcquireLua 是获取租约的脚本。
//
// `SET key instance NX EX ttl` —— **原子**。分两步（先查再设）
// 会让两个实例同时判定"没人持有"然后都设成功。
const LeaseAcquireLua = `
if redis.call('SET', KEYS[1], ARGV[1], 'NX', 'EX', ARGV[2]) then
  return 1
end
return 0
`

// LeaseRenewLua 是续期的脚本。
//
// **先比对 `GET == instance` 才 `EXPIRE`**：没有这个比对，
// 任一实例都能续别人的租约，归属就失去意义。
const LeaseRenewLua = `
if redis.call('GET', KEYS[1]) == ARGV[1] then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
  return 1
end
return 0
`

// LeaseReleaseLua 是释放的脚本。
//
// **同样先比对**：否则一个已失去所有权的实例能删掉新主人的租约。
const LeaseReleaseLua = `
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`

// OwnerKey 返回归属键。
func OwnerKey(userID string) string {
	return queue.Rkey(LeaseKeyOwnerPrefix) + userID
}

// ToolsKey 返回工具清单键。
func ToolsKey(userID string) string {
	return queue.Rkey(LeaseKeyToolsPrefix) + userID
}

// InvokeChannel 返回调用通道名。
func InvokeChannel(instanceID string) string {
	return queue.Rkey(LeaseChannelInvokePrefix) + instanceID
}

// ReplyChannel 返回回复通道名。
func ReplyChannel(instanceID string) string {
	return queue.Rkey(LeaseChannelReplyPrefix) + instanceID
}

// LeaseEvaluator 执行一个 Lua 脚本。
//
// 参数是 (脚本, 键, 参数列表)，返回脚本的整数值。
type LeaseEvaluator func(script, key string, args []any) (int, error)

// LeaseGetter 读取一个字符串键。
type LeaseGetter func(key string) (string, error)

// LeaseSetter 写入一个带过期的字符串键。
type LeaseSetter func(key, value string, ttlSeconds int) error

// LeaseDeleter 删除一个键。
type LeaseDeleter func(key string) error

// MCPOwnerLease 维护「某个用户由哪个实例托管」的归属租约。
//
// 对应 MCPOwnerLease。**六个方法的行为在失败时不一致，
// 而那是有意的**：
//
//	Acquire → 失败 = 不接管（保守）
//	Renew   → 失败 = **保留**（激进）
//	Release → 失败 = 静默（最多留到 TTL 过期）
type MCPOwnerLease struct {
	instanceID string
	ttlSeconds int
	evaluate   LeaseEvaluator
	get        LeaseGetter
	set        LeaseSetter
	// enabled 表示 Redis 是否可用。
	//
	// **不可用时所有操作都"成功"**：单实例部署没有归属竞争，
	// 让每个调用都失败会把单机模式变成不可用。
	enabled bool
}

// LeaseOptions 是租约的构造参数。
type LeaseOptions struct {
	InstanceID string
	TTLSeconds int
	Evaluate   LeaseEvaluator
	Get        LeaseGetter
	Set        LeaseSetter
	// Enabled 表示 Redis 可用（对应 `redis is not None`）。
	Enabled bool
}

// NewMCPOwnerLease 返回一个归属租约。
func NewMCPOwnerLease(options LeaseOptions) *MCPOwnerLease {
	ttl := options.TTLSeconds
	if ttl < LeaseMinTTLSeconds {
		ttl = LeaseMinTTLSeconds
	}
	return &MCPOwnerLease{
		instanceID: options.InstanceID,
		ttlSeconds: ttl,
		evaluate:   options.Evaluate,
		get:        options.Get,
		set:        options.Set,
		enabled:    options.Enabled,
	}
}

// Enabled 报告租约是否生效。
func (l *MCPOwnerLease) Enabled() bool { return l.enabled }

// InstanceID 返回实例标识。
func (l *MCPOwnerLease) InstanceID() string { return l.instanceID }

// TTLSeconds 返回租约时长。
func (l *MCPOwnerLease) TTLSeconds() int { return l.ttlSeconds }

// Acquire 尝试接管某个用户。
//
// 对应 `acquire`。**失败时返回 false = 本轮不接管**：
//
// Redis 抖动时保守是对的——接管意味着要负责这个用户的工具调用，
// 在不确定自己是否唯一主人的情况下接手会造成双写。
func (l *MCPOwnerLease) Acquire(userID string) bool {
	if !l.enabled || userID == "" {
		return true
	}
	if l.evaluate == nil {
		return false
	}
	result, err := l.evaluate(LeaseAcquireLua, OwnerKey(userID),
		[]any{l.instanceID, l.ttlSeconds})
	if err != nil {
		return false
	}
	return result == 1
}

// Renew 尝试续期。
//
// 对应 `renew`。**三态返回**：
//
//	*true  → 续期成功，我仍是主人
//	*false → 已失去所有权（别人接管了）
//	**nil  → Redis 出错，**当作仍然持有**
//
// 第三态是这个方法最重要的设计：续期时 Redis 抖动不该让
// owner 立刻放弃所有权——否则一次网络波动就会让所有权震荡，
// 而震荡期间两边都不干活。宁可让租约自然过期（TTL 兜底），
// 也不要主动放弃。
func (l *MCPOwnerLease) Renew(userID string) *bool {
	trueValue := true
	if !l.enabled || userID == "" {
		return &trueValue
	}
	if l.evaluate == nil {
		return nil
	}
	result, err := l.evaluate(LeaseRenewLua, OwnerKey(userID),
		[]any{l.instanceID, l.ttlSeconds})
	if err != nil {
		// **出错保留所有权**
		return nil
	}
	renewed := result == 1
	return &renewed
}

// Release 释放归属。
//
// 对应 `release`。**失败静默**：删不掉最多留到 TTL 过期。
func (l *MCPOwnerLease) Release(userID string) {
	if !l.enabled || userID == "" {
		return
	}
	if l.evaluate == nil {
		return
	}
	_, _ = l.evaluate(LeaseReleaseLua, OwnerKey(userID), []any{l.instanceID})
}

// OwnerOf 返回某个用户当前的归属实例。
func (l *MCPOwnerLease) OwnerOf(userID string) string {
	if !l.enabled || userID == "" || l.get == nil {
		return ""
	}
	raw, err := l.get(OwnerKey(userID))
	if err != nil || raw == "" {
		return ""
	}
	return raw
}

// PublishTools 发布工具清单。
func (l *MCPOwnerLease) PublishTools(userID string, tools []map[string]any) {
	if !l.enabled || userID == "" || l.set == nil {
		return
	}
	encoded, err := json.Marshal(tools)
	if err != nil {
		return
	}
	_ = l.set(ToolsKey(userID), string(encoded), l.ttlSeconds)
}

// ReadTools 读取工具清单。
//
// 对应 `read_tools`。**三处容错**：读失败 → 空、
// 非法 JSON → 空、不是数组 → 空。
//
// 工具清单是缓存性质的数据，读不出来就当成"还没发布"，
// 让调用方自己重建——那比让整个 MCP 连接失败好。
func (l *MCPOwnerLease) ReadTools(userID string) []map[string]any {
	if !l.enabled || userID == "" || l.get == nil {
		return nil
	}
	raw, err := l.get(ToolsKey(userID))
	if err != nil || raw == "" {
		return nil
	}

	var parsed any
	if jsonErr := json.Unmarshal([]byte(raw), &parsed); jsonErr != nil {
		return nil
	}
	list, isList := parsed.([]any)
	if !isList {
		return nil
	}

	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if object, isObject := item.(map[string]any); isObject {
			out = append(out, object)
		}
	}
	return out
}

// ---------- 跨实例桥接 ----------

// InvokePayload 是跨实例调用的载荷。
type InvokePayload struct {
	RequestID string         `json:"req_id"`
	ReplyTo   string         `json:"reply_to"`
	Tool      string         `json:"tool"`
	Args      map[string]any `json:"args"`
}

// BuildInvokePayload 构造调用载荷。
//
// 对应 `invoke` 里的 json.dumps。**四个字段缺一不可**：
// 请求 id 用于配对回复，reply_to 用于回程路由，
// 缺任一都让调用无法完成。
func BuildInvokePayload(requestID, replyTo, toolName string,
	args map[string]any) (string, error) {

	if args == nil {
		args = map[string]any{}
	}
	encoded, err := json.Marshal(InvokePayload{
		RequestID: requestID,
		ReplyTo:   replyTo,
		Tool:      toolName,
		Args:      args,
	})
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// InvokeRequest 是解析出来的调用请求。
type InvokeRequest struct {
	RequestID string
	ReplyTo   string
	Tool      string
	Args      map[string]any
}

// ParseInvokeRequest 解析一条调用消息。
//
// 对应 `_serve_requests` 里的解析。**返回 nil 表示丢弃**：
// 非法 JSON、缺 reply_to、缺 req_id 都不该让服务循环停下。
func ParseInvokeRequest(message string) *InvokeRequest {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(message), &parsed); err != nil {
		return nil
	}

	replyTo := stringField(parsed, "reply_to")
	requestID := stringField(parsed, "req_id")
	if replyTo == "" || requestID == "" {
		return nil
	}

	args := map[string]any{}
	if raw, exists := parsed["args"].(map[string]any); exists {
		args = raw
	}

	return &InvokeRequest{
		RequestID: requestID,
		ReplyTo:   replyTo,
		Tool:      stringField(parsed, "tool"),
		Args:      args,
	}
}

// BuildReplyPayload 构造回复载荷。
//
// 对应两处 `json.dumps(resp)`。**失败也要如实回传**：
// 远端失败不能静默成空结果，调用方要知道发生了什么。
func BuildReplyPayload(requestID string, result any, cause error) (string, error) {
	payload := map[string]any{"req_id": requestID}
	if cause != nil {
		payload["ok"] = false
		payload["error"] = cause.Error()
	} else {
		payload["ok"] = true
		payload["result"] = result
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// ReplyPayload 是解析出来的回复。
type ReplyPayload struct {
	RequestID    string
	OK           bool
	Result       any
	ErrorMessage string
}

// ParseReplyPayload 解析一条回复消息。
//
// 对应 `_serve_replies` 里的解析。**返回 nil 表示丢弃**：
// 非法 JSON 与缺 req_id 的消息无法配对，直接丢。
func ParseReplyPayload(message string) *ReplyPayload {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(message), &parsed); err != nil {
		return nil
	}

	requestID := stringField(parsed, "req_id")
	if requestID == "" {
		return nil
	}

	ok, _ := parsed["ok"].(bool)
	reply := &ReplyPayload{
		RequestID: requestID,
		OK:        ok,
		Result:    parsed["result"],
	}
	if !ok {
		reply.ErrorMessage = stringField(parsed, "error")
		if reply.ErrorMessage == "" {
			reply.ErrorMessage = "remote MCP call failed"
		}
	}
	return reply
}

// stringField 取字符串字段。
func stringField(raw map[string]any, name string) string {
	value, exists := raw[name]
	if !exists || value == nil {
		return ""
	}
	if text, isString := value.(string); isString {
		return text
	}
	return fmt.Sprint(value)
}

// BridgeTimeout 归一跨实例调用超时。
func BridgeTimeout(timeoutSeconds float64) float64 {
	if timeoutSeconds < BridgeMinTimeoutSeconds {
		return BridgeMinTimeoutSeconds
	}
	return timeoutSeconds
}

// BridgeUnavailableMessage 是桥接不可用的消息。
const BridgeUnavailableMessage = "MCP bridge unavailable (no Redis or missing owner)"

// BridgeTimeoutMessage 构造跨实例调用超时的消息。
//
// 对应 `invoke` 里的超时错误。**要说明「owner 可能已下线」**：
// 超时的最常见原因不是网络慢，而是对端实例已经没了，
// 让调用方知道该去查什么。
func BridgeTimeoutMessage(ownerInstanceID, toolName string, timeoutSeconds float64) string {
	return fmt.Sprintf(
		"MCP 跨实例调用超时（owner=%s, tool=%s, timeout=%gs）——owner 可能已下线",
		ownerInstanceID, toolName, timeoutSeconds)
}

// DescribeOwnerLease 返回租约的一行描述。
func DescribeOwnerLease(lease *MCPOwnerLease) string {
	if lease == nil {
		return "mcp owner lease: none"
	}
	state := "disabled"
	if lease.Enabled() {
		state = "enabled"
	}
	return fmt.Sprintf("mcp owner lease: %s (instance=%s, ttl=%ds)",
		state, lease.InstanceID(), lease.TTLSeconds())
}

// DescribeBridge 返回桥接的一行描述（不涉及运行时状态）。
func DescribeBridge(instanceID string, timeoutSeconds float64) string {
	return fmt.Sprintf("mcp bridge: instance=%s, timeout=%gs",
		instanceID, BridgeTimeout(timeoutSeconds))
}

// trimLeaseID 去掉空白（供调用方归一 id）。
func trimLeaseID(value string) string { return strings.TrimSpace(value) }
