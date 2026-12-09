package api

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// SessionOwnerKey 标识一个会话的归属。
//
// 对应 `SessionOwnerKey`。**三元组**：租户 + 用户 + 会话。
// 三者一起才能唯一确定一个会话——不同租户下同名的会话 ID
// 是完全不同的东西。
type SessionOwnerKey struct {
	TenantID  string
	UserID    string
	SessionID string
}

// SessionOwnerKeyOf 构造一个归属键。
//
// 对应 `_session_owner_key`。**租户 ID 转字符串**：
// 数据库里它可能是 int 也可能是 str，统一成字符串比较才不会
// 因为类型不同而误判。
func SessionOwnerKeyOf(tenantID int64, userID, sessionID string) SessionOwnerKey {
	return SessionOwnerKey{
		TenantID:  fmt.Sprint(tenantID),
		UserID:    userID,
		SessionID: sessionID,
	}
}

// SessionNotFoundPayload 构造「会话不存在」的响应。
//
// 对应 `_session_not_found`。**四个基础字段**，`trace_id`
// 非空时才加。
//
// 「不存在」与「不可用」是两个不同的错误码：前者是调用方的
// 会话 ID 错了（他该检查自己的请求），后者是服务端的问题
// （他该重试）。混成一个错误码会让排查方向完全跑偏。
func SessionNotFoundPayload(sessionID, traceID string) map[string]any {
	return sessionErrorPayload(sessionID, traceID,
		"not_found", "Session not found")
}

// SessionUnavailablePayload 构造「会话不可用」的响应。
//
// 对应 `_session_unavailable`。
func SessionUnavailablePayload(sessionID, traceID string) map[string]any {
	return sessionErrorPayload(sessionID, traceID,
		"session_unavailable", "Session unavailable")
}

// sessionErrorPayload 是两者的公共构造函数。
func sessionErrorPayload(sessionID, traceID, code, message string) map[string]any {
	payload := map[string]any{
		"success":    false,
		"error_code": code,
		"error":      message,
		"session_id": sessionID,
	}
	if traceID != "" {
		payload["trace_id"] = traceID
	}
	return payload
}

// SessionMatchesOwner 判断一行会话记录是否属于给定归属。
//
// 对应 `_session_matches_owner`。**两处都用字符串比较**：
//
//	`str(row["tenant_id"]) == str(tenant_id)`
//	`str(row["user_id"] or "") == user_id`
//
// 原因：数据库驱动可能把 `tenant_id` 返回成 int 或 int64，
// 而 `user_id` 可能返回成 `[]byte`。不统一成字符串的话，
// 一个 `int64(7)` 与 `"7"` 的比较会永远为假——**而那看起来
// 像「会话不属于你」**，一个极难定位的 bug。
//
// 注意右边的不对称：源实现里 `user_id` 参数**没有** `str()`
// 包裹。这里保持同样的语义——它本来就是字符串。
func SessionMatchesOwner(row map[string]any, tenantID int64, userID string) bool {
	if row == nil {
		return false
	}
	rowTenant := sessionText(row["tenant_id"])
	if rowTenant != fmt.Sprint(tenantID) {
		return false
	}
	// **缺失与空值都归一成空串**
	rowUser := sessionText(row["user_id"])
	return rowUser == userID
}

// sessionText 把值转成字符串。
func sessionText(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case []byte:
		return string(typed)
	case bool:
		// **布尔要在整数判断之前排掉**
		if typed {
			return "True"
		}
		return "False"
	default:
		return fmt.Sprint(value)
	}
}

// SessionTimestamp 把一行的时间值转成 Unix 时间戳。
//
// 对应 `_dt_to_ts`。**三支**：
//
//	nil        → **当前时刻**
//	time.Time  → Unix 时间戳
//	其他       → 尝试转成数字
//
// nil 走了「当前时刻」而不是 0：一个没写创建时间的会话按
// 「刚刚创建的」处理，比「1970 年创建的」更符合直觉，也避免
// 它在按时间排序时永远垫底。
func SessionTimestamp(value any) float64 {
	if value == nil {
		return float64(time.Now().Unix())
	}
	switch typed := value.(type) {
	case time.Time:
		return float64(typed.Unix())
	case float64:
		return typed
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case string:
		var parsed float64
		if _, err := fmt.Sscanf(strings.TrimSpace(typed), "%g", &parsed); err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

// ---------- JSON 列解码 ----------

// DecodeJSONColumn 解码一个可能是 JSON 文本的列值。
//
// 对应 `_decode_json_column`。**四支**：
//
//	nil              → nil
//	map / slice      → 原样返回（已经是解好的）
//	str / []byte     → JSON 解析，**失败返回 nil**
//	其他             → nil
//
// 「已经是解好的就原样返回」很关键：同一条记录可能来自不同的
// 数据源（有的驱动自动解码 jsonb，有的返回文本），工厂两种都
// 要能处理。
//
// 解析失败返回 nil 而不是原文本：调用方期望的是结构，给它一段
// 字符串只会让后续的类型断言失败得更晚、更难查。
func DecodeJSONColumn(value any) any {
	switch typed := value.(type) {
	case nil:
		return nil
	case map[string]any:
		return typed
	case []any:
		return typed
	case string:
		return decodeJSONText([]byte(typed))
	case []byte:
		return decodeJSONText(typed)
	default:
		return nil
	}
}

// decodeJSONText 解析 JSON 文本。
func decodeJSONText(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil
	}
	return decoded
}

// DecodeStringList 解码一个字符串列表列。
//
// 对应 `_string_list`。**三层过滤**：
//
//	解码后不是数组  → 空列表
//	元素不是字符串  → 跳过
//	**strip 后为空** → 跳过
//
// 最后的 `strip()` 很重要：一个 `"  "` 元素在数据库里是「有值」
// 但在业务上是「空的」。不过滤的话下游会拿到一个空名字的技能
// 或插件，然后去加载一个不存在的东西。
func DecodeStringList(value any) []string {
	decoded := DecodeJSONColumn(value)
	list, ok := decoded.([]any)
	if !ok {
		return []string{}
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		text, isString := item.(string)
		if !isString {
			continue
		}
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

// ---------- 智能体载荷 ----------

// AgentPayloadFromRow 从数据库行构造智能体载荷。
//
// 对应 `agent_payload_from_row`。**八处条件字段**，每个都只在
// 有值时才出现——这与「全字段都写，空的写 null」不同：下游用
// 「字段存在与否」判断用户是否显式配置了某项。
//
// 具体规则：
//
//	name / system_prompt / kb_id → strip 后非空
//	max_turns                    → **正整数**
//	model                        → llm_config 里 model 非空
//	tools                        → 列表里至少一个对象
//	skills / plugins             → 去空后的非空列表
//
// **`max_turns` 的布尔陷阱**：源实现写
// `isinstance(max_turns, int) and max_turns > 0`，而 Python 里
// `isinstance(True, int)` 为真——`max_turns: true` 会被接受并
// 原样传成 `True`。下游期望整数，拿到布尔会出错。
//
// Go 里我**只接受整数**，显式排除 bool。这是本轮唯一一处比
// 源实现更严的地方：把一个会流入算术的字段过滤干净。
func AgentPayloadFromRow(row map[string]any) map[string]any {
	payload := map[string]any{}
	if row == nil {
		return payload
	}

	if name := strings.TrimSpace(sessionText(row["name"])); name != "" {
		payload["name"] = name
	}
	if prompt := strings.TrimSpace(sessionText(row["system_prompt"])); prompt != "" {
		payload["system_prompt"] = prompt
	}

	if maxTurns, ok := agentPositiveInt(row["max_turns"]); ok {
		payload["max_turns"] = maxTurns
	}

	if config, isMap := DecodeJSONColumn(row["llm_config"]).(map[string]any); isMap {
		if model := sessionText(config["model"]); model != "" {
			payload["model"] = model
		}
	}

	if tools, isList := DecodeJSONColumn(row["tools"]).([]any); isList {
		dictTools := make([]any, 0, len(tools))
		for _, tool := range tools {
			if _, isDict := tool.(map[string]any); isDict {
				dictTools = append(dictTools, tool)
			}
		}
		if len(dictTools) > 0 {
			payload["tools"] = dictTools
		}
	}

	if kbID := strings.TrimSpace(sessionText(row["kb_id"])); kbID != "" {
		payload["kb_id"] = kbID
	}
	if skills := DecodeStringList(row["skills"]); len(skills) > 0 {
		payload["skills"] = skills
	}
	if plugins := DecodeStringList(row["plugins"]); len(plugins) > 0 {
		payload["plugins"] = plugins
	}

	return payload
}

// agentPositiveInt 取出一个正整数。
//
// **布尔被显式排除**：`isinstance(True, int)` 在 Python 里为真，
// 而一个布尔 `max_turns` 流进算术会变成 1 或 0。
func agentPositiveInt(value any) (int, bool) {
	switch typed := value.(type) {
	case bool:
		// **布尔不是整数**
		return 0, false
	case int:
		if typed > 0 {
			return typed, true
		}
	case int64:
		if typed > 0 {
			return int(typed), true
		}
	case float64:
		if typed > 0 && typed == float64(int(typed)) {
			return int(typed), true
		}
	}
	return 0, false
}

// ApplyAgentBindingsFromPayload 把智能体绑定应用到工作台上下文。
//
// 对应 `apply_agent_bindings`。**三处「只在空的时候填」**：
//
//	kb_id        尚为空 且 payload 有 kb_id  → 填
//	skill_names  尚为空 且 payload 有 skills → 填
//	plugin_names 尚为空 且 payload 有 plugins → 填
//
// 「只在空的时候填」是这套绑定机制的全部意义：**用户在界面里
// 手动选的资源优先于智能体的默认配置**。反过来覆盖会让用户的
// 每一次选择在下一轮都被重置。
//
// 与仓库里已有的 `applyAgentBindings` 的关系：那个接受
// `*Agent`，这个接受 payload map。两者语义一致，服务于不同的
// 调用点（前者是本地智能体对象，后者是跨进程传来的载荷）。
func ApplyAgentBindingsFromPayload(context, payload map[string]any) {
	if context == nil || payload == nil {
		return
	}

	// **kb_id 尚为空**
	if kb, _ := context["kb_id"].(string); strings.TrimSpace(kb) == "" {
		if bound, exists := payload["kb_id"]; exists && sessionTruthy(bound) {
			context["kb_id"] = bound
		}
	}

	// **skill_names 尚为空**
	if !sessionNonEmptyList(context["skill_names"]) {
		if bound, exists := payload["skills"]; exists && sessionNonEmptyList(bound) {
			context["skill_names"] = bound
		}
	}

	// **plugin_names 尚为空**
	if !sessionNonEmptyList(context["plugin_names"]) {
		if bound, exists := payload["plugins"]; exists && sessionNonEmptyList(bound) {
			context["plugin_names"] = bound
		}
	}
}

// sessionTruthy 按 Python 的真值规则判断。
func sessionTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	case []any:
		return len(typed) > 0
	case []string:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	default:
		return true
	}
}

// sessionNonEmptyList 判断一个值是否是非空列表。
func sessionNonEmptyList(value any) bool {
	switch typed := value.(type) {
	case []any:
		return len(typed) > 0
	case []string:
		return len(typed) > 0
	default:
		return false
	}
}

// ---------- 描述 ----------

// DescribeSessionOwnerKey 返回归属键的一行描述。
func DescribeSessionOwnerKey(key SessionOwnerKey) string {
	return fmt.Sprintf("session owner: tenant=%s user=%s session=%s",
		key.TenantID, key.UserID, key.SessionID)
}

// DescribeAgentPayload 返回智能体载荷的一行描述。
//
// **只报字段名，不报值**：载荷里可能有系统提示与工具定义。
func DescribeAgentPayload(payload map[string]any) string {
	if len(payload) == 0 {
		return "agent payload: empty"
	}
	keys := make([]string, 0, len(payload))
	for key := range payload {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return fmt.Sprintf("agent payload: %d fields [%s]",
		len(keys), strings.Join(keys, ", "))
}
