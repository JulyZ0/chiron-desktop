package api

import (
	"crypto/subtle"
	"fmt"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

// 桌面推理接口的常量。对应 api/desktop_infer.py:16-24。
const (
	// DesktopInferIdemTTLSeconds 是幂等记录的存活时长。
	//
	// **60 秒**：幂等只防「同一个 request_id 在短时间内重发
	// 两次」（网络重试、双击）。一分钟足够覆盖这些场景，而更长
	// 的 TTL 会让「用户真心想重跑一次」被误判成重复。
	DesktopInferIdemTTLSeconds = 60
	// DesktopInferUsageTTLSeconds 是用量记录的存活时长。
	//
	// **40 天**：比一个自然月多几天，让「上月同期」的对比
	// 查询仍能命中。
	DesktopInferUsageTTLSeconds = 40 * 24 * 3600
	// DesktopInferInflight 是进行中的占位值。
	DesktopInferInflight = "pending"
	// DesktopInferMaxTotalChars 是消息总字符上限。
	DesktopInferMaxTotalChars = 2_000_000
	// DesktopInferMaxOutputTokens 是输出 token 上限。
	//
	// **4096**：桌面端是轻量调用（自动补全、快捷问答），
	// 不需要长文生成。
	DesktopInferMaxOutputTokens = 4096
	// DesktopInferDefaultMaxTokens 是缺省输出 token 数。
	DesktopInferDefaultMaxTokens = 1024
	// DesktopInferMaxModelChars 是模型名的字符上限。
	DesktopInferMaxModelChars = 200
	// DesktopInferMaxMessages 是消息条数上限。
	DesktopInferMaxMessages = 200
	// DesktopInferMaxRequestIDChars 是请求 ID 的字符上限。
	DesktopInferMaxRequestIDChars = 128
)

// 桌面推理的键前缀。
const (
	DesktopInferIdemKeyPrefix  = "desktop:infer:idem:"
	DesktopInferUsageKeyPrefix = "desktop:infer:usage:"
)

// DesktopInferIdempotencyKey 构造幂等键。
//
// 对应 `_idem_key`。**租户 + 请求 ID**：不同租户可以有相同的
// request_id（它是客户端生成的），加租户前缀才不会串。
func DesktopInferIdempotencyKey(tenantID int64, requestID string) string {
	return db.RedisKey(fmt.Sprintf("%s%d:%s", DesktopInferIdemKeyPrefix, tenantID, requestID))
}

// DesktopInferUsageKey 构造用量键。
//
// 对应 `_usage_key`。**按天分桶**：一个租户一个键会随使用量
// 无限增长，而按天分桶让每个键只在 40 天的窗口里有值。
func DesktopInferUsageKey(tenantID int64, day string) string {
	return db.RedisKey(fmt.Sprintf("%s%d:%s", DesktopInferUsageKeyPrefix, tenantID, day))
}

// ---------- 请求校验 ----------

// DesktopInferMessage 是一条桌面推理消息。
type DesktopInferMessage struct {
	Role    string
	Content string
}

// DesktopInferRequest 是一次桌面推理请求。
type DesktopInferRequest struct {
	Model          string
	Messages       []DesktopInferMessage
	MaxTokens      int
	Temperature    float64
	ResponseFormat map[string]any
	RequestID      string
}

// ValidateDesktopInferRequest 校验一次桌面推理请求。
//
// 对应 `DesktopInferRequest` 的字段约束加 `_enforce_total_chars`。
// **五道，顺序即代价**：
//
//  1. model 非空且不超 200 字符
//  2. messages 条数 1..200
//  3. **每条消息的 role 必须是 `user`**
//  4. max_tokens 1..4096，temperature 0..2
//  5. **消息总字符 ≤ 2000000**
//
// 第 3 道是这里最特别的地方：源实现的
// `role: Literal["user"] = "user"` 只接受 `user`。
//
// **桌面端不该能注入 system prompt**——那个通道只给受控的
// 服务端调用方使用。放行 `system` 等于让桌面应用重写模型的
// 行为准则。
//
// 第 5 道放在最后：字符统计要遍历所有消息，是这里最贵的检查。
func ValidateDesktopInferRequest(request DesktopInferRequest) (DesktopInferRequest, error) {
	// **1. model**
	model := strings.TrimSpace(request.Model)
	if model == "" {
		return DesktopInferRequest{}, fmt.Errorf("model is required")
	}
	if len([]rune(model)) > DesktopInferMaxModelChars {
		return DesktopInferRequest{}, fmt.Errorf(
			"model is too long (max %d characters)", DesktopInferMaxModelChars)
	}

	// **2. messages 条数**
	if len(request.Messages) == 0 {
		return DesktopInferRequest{}, fmt.Errorf("messages must not be empty")
	}
	if len(request.Messages) > DesktopInferMaxMessages {
		return DesktopInferRequest{}, fmt.Errorf(
			"too many messages (max %d)", DesktopInferMaxMessages)
	}

	// **3. role 只能是 user**
	for index, message := range request.Messages {
		role := message.Role
		if role == "" {
			role = "user"
		}
		if role != "user" {
			return DesktopInferRequest{}, fmt.Errorf(
				"messages[%d]: role must be 'user' (this endpoint does not accept system or assistant messages)",
				index)
		}
	}

	// **4. max_tokens 与 temperature**
	maxTokens := request.MaxTokens
	if maxTokens == 0 {
		maxTokens = DesktopInferDefaultMaxTokens
	}
	if maxTokens < 1 || maxTokens > DesktopInferMaxOutputTokens {
		return DesktopInferRequest{}, fmt.Errorf(
			"max_tokens must be between 1 and %d", DesktopInferMaxOutputTokens)
	}
	if request.Temperature < 0 || request.Temperature > 2 {
		return DesktopInferRequest{}, fmt.Errorf(
			"temperature must be between 0 and 2")
	}

	// **5. request_id**
	requestID := strings.TrimSpace(request.RequestID)
	if len([]rune(requestID)) > DesktopInferMaxRequestIDChars {
		return DesktopInferRequest{}, fmt.Errorf(
			"request_id is too long (max %d characters)",
			DesktopInferMaxRequestIDChars)
	}

	// **6. 总字符（最贵的检查放最后）**
	total := DesktopInferTotalChars(request.Messages)
	if total > DesktopInferMaxTotalChars {
		return DesktopInferRequest{}, fmt.Errorf(
			"messages too large: %d chars > %d", total, DesktopInferMaxTotalChars)
	}

	normalized := make([]DesktopInferMessage, len(request.Messages))
	for index, message := range request.Messages {
		role := message.Role
		if role == "" {
			role = "user"
		}
		normalized[index] = DesktopInferMessage{Role: role, Content: message.Content}
	}

	return DesktopInferRequest{
		Model:          model,
		Messages:       normalized,
		MaxTokens:      maxTokens,
		Temperature:    request.Temperature,
		ResponseFormat: request.ResponseFormat,
		RequestID:      requestID,
	}, nil
}

// DesktopInferTotalChars 统计消息的总字符数。
//
// **按字符而不是字节**：与桌面端界面上显示的长度一致，避免
// 中文用户看到一个比预期大 3 倍的数字。
func DesktopInferTotalChars(messages []DesktopInferMessage) int {
	total := 0
	for _, message := range messages {
		total += len([]rune(message.Content))
	}
	return total
}

// ---------- 响应 ----------

// DesktopInferUsage 是一条用量记录。
type DesktopInferUsage struct {
	InputTokens  int
	OutputTokens int
	CachedTokens int
}

// Dict 转成对外字典。
func (u DesktopInferUsage) Dict() map[string]any {
	return map[string]any{
		"input_tokens":  u.InputTokens,
		"output_tokens": u.OutputTokens,
		"cached_tokens": u.CachedTokens,
	}
}

// DesktopInferResponse 是一次桌面推理的响应。
type DesktopInferResponse struct {
	Content  string
	Usage    DesktopInferUsage
	Provider string
	Model    string
}

// Dict 转成对外字典。
func (r DesktopInferResponse) Dict() map[string]any {
	return map[string]any{
		"content":  r.Content,
		"usage":    r.Usage.Dict(),
		"provider": r.Provider,
		"model":    r.Model,
	}
}

// DesktopInferDecision 是一次幂等判定的结果。
type DesktopInferDecision struct {
	// Replay 是已经完成的响应（非 nil 时直接返回它）。
	Replay *DesktopInferResponse
	// InFlight 表示另一个请求正在处理同一个 request_id。
	InFlight bool
	// Acquired 表示本次请求拿到了执行权。
	Acquired bool
}

// DecideDesktopInferIdempotency 判断一次请求该不该执行。
//
// 对应 `_begin_request`。**三支**：
//
//	已有缓存响应 → 重放（不执行）
//	值是 "pending" → 进行中（不执行）
//	键不存在      → 抢到执行权
//
// 重放优先于进行中：缓存响应是**已完成**的结果，直接返回它
// 比让客户端等更好。
//
// **request_id 为空时不参与幂等**：那样每次请求都会执行。
// 源实现里 `request_id` 缺省是空串，而空串做键会让所有不带
// ID 的请求共用一个幂等槽——**第二个请求会拿到第一个的响应**。
func DecideDesktopInferIdempotency(cached *DesktopInferResponse,
	rawValue string, hasValue bool) DesktopInferDecision {

	// **request_id 为空的情形由调用方处理**，这里只处理有值的
	if !hasValue {
		return DesktopInferDecision{Acquired: true}
	}
	if cached != nil {
		return DesktopInferDecision{Replay: cached}
	}
	if rawValue == DesktopInferInflight {
		return DesktopInferDecision{InFlight: true}
	}
	return DesktopInferDecision{Acquired: true}
}

// ---------- 插件池 ----------

// PluginPoolDisabledReason 是插件池未启用时的固定消息。
//
// 对应 `_POOL_DISABLED_REASON`。
var PluginPoolDisabledReason = "plugin pool not enabled on this instance " +
	"(mcp_pool_enabled=false or not started)"

// GatewayKeyError 是网关密钥校验的失败原因。
type GatewayKeyError struct {
	// Status 是建议的 HTTP 状态码。
	Status int
	// Message 是给调用方的说明。
	Message string
}

// Error 实现 error。
func (e GatewayKeyError) Error() string { return e.Message }

// VerifyGatewayKey 校验网关密钥。
//
// 对应 `_verify_gateway_key`。**两道，状态码不同**：
//
//	服务端未配置密钥 → **503**（not configured）
//	提供的密钥不匹配 → **401**（invalid key）
//
// 混淆两者的代价：把「没配密钥」报成 401 会让运维去查认证
// 日志，而真正的问题是配置缺失。
//
// **比较用常数时间**：源实现里是 `provided != expected`，那会
// 在第一个不同的字符处短路。网关密钥是长期凭据，逐字符的时序
// 侧信道是真实的——这里用 `subtle.ConstantTimeCompare` 加固。
//
// 这是本轮唯一一处比源实现更严的地方，但它不改变任何功能语义：
// 相等的密钥仍然通过，不等的仍然被拒。
func VerifyGatewayKey(configured, provided string) error {
	if configured == "" {
		return GatewayKeyError{
			Status:  503,
			Message: "LLM_GATEWAY_KEY not configured",
		}
	}
	// **常数时间比较**
	if subtle.ConstantTimeCompare([]byte(provided), []byte(configured)) != 1 {
		return GatewayKeyError{
			Status:  401,
			Message: "invalid gateway key",
		}
	}
	return nil
}

// BuildPluginPoolDisabledResponse 构造插件池未启用时的响应。
//
// 对应 `{"ok": False, "enabled": False, "reason": _POOL_DISABLED_REASON}`。
//
// **三个字段都要有**：`enabled: false` 让前端知道这是功能性
// 关闭而不是错误，`reason` 让用户知道为什么。
func BuildPluginPoolDisabledResponse() map[string]any {
	return map[string]any{
		"ok":      false,
		"enabled": false,
		"reason":  PluginPoolDisabledReason,
	}
}

// BuildPluginPoolEnabledResponse 构造插件池状态响应。
//
// 对应 `{"ok": True, **pool.status()}`。**status 的字段直接
// 展开进顶层**，不嵌套在 `status` 键下。
func BuildPluginPoolEnabledResponse(status map[string]any) map[string]any {
	out := map[string]any{"ok": true}
	for key, value := range status {
		out[key] = value
	}
	return out
}

// BuiltinPluginItem 是一个内置插件条目。
type BuiltinPluginItem struct {
	Name        string
	Command     string
	Args        []string
	Description string
	Version     string
	ReadOnly    bool
	Available   bool
	InstallHint string
}

// Dict 转成对外字典。
//
// **九个字段**，其中 `available` 取决于该插件是否在当前环境
// 可用（比如依赖已安装）。
func (i BuiltinPluginItem) Dict() map[string]any {
	args := make([]any, 0, len(i.Args))
	for _, arg := range i.Args {
		args = append(args, arg)
	}
	return map[string]any{
		"name":         i.Name,
		"command":      i.Command,
		"args":         args,
		"description":  i.Description,
		"version":      i.Version,
		"read_only":    i.ReadOnly,
		"available":    i.Available,
		"install_hint": i.InstallHint,
	}
}

// ---------- 描述 ----------

// DescribeDesktopInferRequest 返回请求的一行描述。
//
// **不含消息内容**：那是用户的输入。
func DescribeDesktopInferRequest(request DesktopInferRequest) string {
	roles := map[string]int{}
	for _, message := range request.Messages {
		roles[message.Role]++
	}
	roleParts := make([]string, 0, len(roles))
	for role, count := range roles {
		roleParts = append(roleParts, fmt.Sprintf("%s=%d", role, count))
	}
	return fmt.Sprintf("desktop infer: model=%s %d msg(s) [%s] %d chars, max_tokens=%d",
		request.Model, len(request.Messages), strings.Join(roleParts, ","),
		DesktopInferTotalChars(request.Messages), request.MaxTokens)
}

// DescribeDesktopInferDecision 返回幂等判定的一行描述。
func DescribeDesktopInferDecision(decision DesktopInferDecision) string {
	switch {
	case decision.Replay != nil:
		return "desktop infer: replay cached response"
	case decision.InFlight:
		return "desktop infer: request already in flight"
	case decision.Acquired:
		return "desktop infer: proceed"
	default:
		return "desktop infer: no decision"
	}
}
