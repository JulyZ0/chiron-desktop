package agent

import (
	"encoding/json"
	"fmt"
	"strings"
)

// RemoteWaitPollIntervalSeconds 是远程审批的轮询间隔（秒）。
//
// 对应 REMOTE_WAIT_POLL_INTERVAL_SECONDS。1.5 秒：审批是人在操作，
// 1.5 秒的延迟感知不到，而更短的间隔只会增加 Redis 压力。
const RemoteWaitPollIntervalSeconds = 1.5

// LuaTakeKey 是原子取出并删除的脚本。
//
// 对应 _TAKE_KEY_LUA。**必须先 GET 再 DEL 在一个脚本里**：
// 分成两次请求的话，两个消费者可能都拿到同一个决策，
// 导致同一个审批被执行两次。
const LuaTakeKey = `
local value = redis.call('GET', KEYS[1])
if value then
  redis.call('DEL', KEYS[1])
end
return value
`

// ApprovalScope 归一化审批的作用域。
//
// 对应 approval_scope。空用户 ID 表示「不限定」——
// 那种情况下的键不带用户段。
func ApprovalScope(userID string) string {
	return strings.TrimSpace(userID)
}

// ApprovalKey 返回审批决策的存储键。
//
// 对应 approval_key。**有用户时带用户段**：不同用户的审批
// 不能互相看到（一个用户批准的操作不该让另一个用户的调用通过）。
func ApprovalKey(toolCallID, userID string) string {
	scope := ApprovalScope(userID)
	if scope != "" {
		return fmt.Sprintf("approval:%s:%s", scope, toolCallID)
	}
	return "approval:" + toolCallID
}

// ApprovalWakeChannel 返回审批的唤醒频道。
func ApprovalWakeChannel(toolCallID, userID string) string {
	scope := ApprovalScope(userID)
	if scope != "" {
		return fmt.Sprintf("approval:wake:%s:%s", scope, toolCallID)
	}
	return "approval:wake:" + toolCallID
}

// TakeStrategy 描述取出策略（用于诊断）。
const (
	// TakeStrategyGetDel 表示原生 GETDEL（Redis 6.2+）。
	TakeStrategyGetDel = "getdel"
	// TakeStrategyLua 表示 Lua 脚本。
	TakeStrategyLua = "lua"
	// TakeStrategyDegraded 表示降级成 GET+DEL。
	//
	// **这个策略不保证单次消费**：两个消费者可能都拿到同一个值。
	// 之所以还保留，是因为拒绝工作比偶发重复更糟。
	TakeStrategyDegraded = "degraded"
)

// TakeKeyOnce 从存储里原子地取出一个键。
//
// 对应 _take_once。**三级降级**：
//
//  1. 原生 GETDEL（Redis 6.2+）——最快且原子
//  2. Lua 脚本——原子但多一次脚本解析
//  3. GET + DEL——**不保证单次消费**，但总比取不到好
//
// 第三级要记警告：偶发的重复执行审批比「审批永远拿不到」更糟。
func TakeKeyOnce(store KeyValueStore) (any, string) {
	if store == nil {
		return nil, TakeStrategyDegraded
	}

	// 第一级：原生 GETDEL
	if store.SupportsGetDel() {
		if value, err := store.GetDel(); err == nil {
			return value, TakeStrategyGetDel
		}
		// GETDEL 报错（老服务端）→ 继续降级
	}

	// 第二级：Lua
	if value, err := store.EvalTake(); err == nil {
		return value, TakeStrategyLua
	}

	// 第三级：GET + DEL
	value, err := store.Get()
	if err != nil {
		return nil, TakeStrategyDegraded
	}
	if value != nil {
		_ = store.Delete()
	}
	return value, TakeStrategyDegraded
}

// KeyValueStore 是取出审批所需的存储接口。
type KeyValueStore interface {
	// SupportsGetDel 判断是否支持原生 GETDEL。
	SupportsGetDel() bool
	// GetDel 原子取出并删除。
	GetDel() (any, error)
	// EvalTake 用 Lua 原子取出并删除。
	EvalTake() (any, error)
	// Get 读取。
	Get() (any, error)
	// Delete 删除。
	Delete() error
}

// PollDecisionResult 是一次远程审批轮询的结果。
type PollDecisionResult struct {
	// Decision 是解析出的决策，nil 表示没拿到。
	Decision *ApprovalDecision
	// Reason 说明为什么没拿到。
	Reason string
	// Mismatched 是用户不匹配而被丢弃的次数。
	//
	// **这个数字不是失败**：说明有人往错误的频道写了决策。
	// 记录它便于发现异常。
	Mismatched int
}

// ValidateDecisionOwnership 判断决策是否属于该用户。
//
// 对应 poll_remote_decision 里的所有权检查。**用户不匹配时
// 丢弃并继续轮询**，而不是直接失败——可能是别人误发了，
// 真正的决策还在路上。
func ValidateDecisionOwnership(decision ApprovalDecision, expectedUserID string) bool {
	// 不限定用户时任何决策都接受
	if expectedUserID == "" {
		return true
	}
	return decision.UserID == expectedUserID
}

// MismatchMessage 构造所有权不匹配的日志消息。
//
// 对应 `remote approval decision ownership mismatch ... dropped`。
func MismatchMessage(toolCallID, expected, got string) string {
	return fmt.Sprintf(
		"remote approval decision ownership mismatch (tc=%s expected=%s got=%s) — dropped",
		toolCallID, expected, got)
}

// ParseRemoteDecision 解析远程决策的原始值。
//
// 对 ApprovalDecision.from_raw 的封装，返回 (决策, 是否成功)。
// 无法解析时返回失败——**不能被当成「用户拒绝了」**：
// 拒绝与「还没决定」的语义不同。
func ParseRemoteDecision(raw any) (ApprovalDecision, bool) {
	return ParseApprovalDecision(raw)
}

// ---------- 子代理档案 ----------

// 档案的默认值。对应 profile.py:12-17。
const (
	// DefaultProfileMaxTurns 是子代理的默认轮数。
	//
	// 5：子代理是「做一件具体的事」，比主代理（40）少得多。
	DefaultProfileMaxTurns = 5
	// DefaultProfileTimeoutSeconds 是默认超时（120 秒）。
	DefaultProfileTimeoutSeconds = 120
	// DefaultProfileMaxDepth 是默认嵌套深度。
	//
	// 1：子代理不能再派子代理。需要更深时要显式配置。
	DefaultProfileMaxDepth = 1
	// DefaultProfileOutputMaxChars 是输出上限。
	DefaultProfileOutputMaxChars = 2000
	// DefaultProfileSummaryMaxChars 是摘要上限。
	DefaultProfileSummaryMaxChars = 4000
	// ProfileKind 是档案的类型标识。
	ProfileKind = "subagent"
)

// DefaultProfileIsolation 是默认的隔离级别。
const DefaultProfileIsolation = "none"

// ProfileSpec 是一个子代理档案。对应 ProfileSpec。
//
// 22 个字段描述了一个子代理的完整能力边界：能用什么工具、
// 能写哪些路径、用哪个模型、跑多久、能不能再派子代理。
type ProfileSpec struct {
	ID           string
	Name         string
	Description  string
	SystemPrompt string

	AllowedTools    []string
	DisallowedTools []string
	ReadOnly        bool
	WritePaths      []string

	Model  string
	Effort string

	MaxTurns        int
	TimeoutSeconds  int
	MaxDepth        int
	OutputMaxChars  int
	SummaryMaxChars int

	Isolation string

	Skills  []string
	Plugins []string
	KBID    string
}

// LLMConfig 返回模型配置。
//
// 对应 llm_config 方法。空字段不输出：
// 让调用方的 provider 选择逻辑用默认值，而不是被空串覆盖。
func (p ProfileSpec) LLMConfig() map[string]any {
	out := map[string]any{}
	if p.Model != "" {
		out["model"] = p.Model
	}
	if p.Effort != "" {
		out["effort"] = p.Effort
	}
	return out
}

// Dict 转成对外字典。
func (p ProfileSpec) Dict() map[string]any {
	return map[string]any{
		"id":                p.ID,
		"name":              p.Name,
		"description":       p.Description,
		"system_prompt":     p.SystemPrompt,
		"allowed_tools":     nonNilStrings(p.AllowedTools),
		"disallowed_tools":  nonNilStrings(p.DisallowedTools),
		"read_only":         p.ReadOnly,
		"write_paths":       nonNilStrings(p.WritePaths),
		"model":             p.Model,
		"effort":            p.Effort,
		"max_turns":         p.MaxTurns,
		"timeout_seconds":   p.TimeoutSeconds,
		"max_depth":         p.MaxDepth,
		"output_max_chars":  p.OutputMaxChars,
		"summary_max_chars": p.SummaryMaxChars,
		"isolation":         p.Isolation,
		"skills":            nonNilStrings(p.Skills),
		"plugins":           nonNilStrings(p.Plugins),
		"kb_id":             p.KBID,
	}
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

// AsStringSlice 把各种输入形态转成去重保序的字符串切片。
//
// 对应 _as_tuple。三种输入：
//   - 字符串 → 按逗号拆
//   - 数组 → 逐个转字符串
//   - 其他 → 空
func AsStringSlice(value any) []string {
	switch typed := value.(type) {
	case nil:
		return nil

	case string:
		parts := strings.Split(typed, ",")
		out := make([]string, 0, len(parts))
		for _, part := range parts {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out

	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			text := strings.TrimSpace(fmt.Sprint(item))
			if text != "" && text != "<nil>" {
				out = append(out, text)
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out

	case []string:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out

	default:
		return nil
	}
}

// AsIntWithDefault 取整数，非法或低于下限时用默认值。
//
// 对应 _as_int。**有下限**：max_turns 为 0 会让子代理立刻结束，
// max_depth 为负会导致无限递归。
//
// 用 toInt64Value 而不是 toIntOrZero：后者不处理字符串，
// 而数据库查出来的数字常常是字符串形态。
func AsIntWithDefault(value any, defaultValue, minimum int) int {
	parsed := int(toInt64Value(value))
	if parsed < minimum {
		return defaultValue
	}
	return parsed
}

// AsBoolWithDefault 取布尔，无法判断时用默认值。
//
// 对应 _as_bool。认四种真值与四种假值（大小写不敏感）。
func AsBoolWithDefault(value any, defaultValue bool) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "true", "1", "yes", "on":
			return true
		case "false", "0", "no", "off":
			return false
		}
	}
	return defaultValue
}

// AsMapping 把值转成字典。
//
// 对应 _as_mapping。字符串尝试解析 JSON。
func AsMapping(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key] = item
		}
		return out
	case string:
		if strings.TrimSpace(typed) == "" {
			return map[string]any{}
		}
		var parsed map[string]any
		if err := jsonUnmarshal([]byte(typed), &parsed); err != nil {
			return map[string]any{}
		}
		if parsed == nil {
			return map[string]any{}
		}
		return parsed
	default:
		return map[string]any{}
	}
}

// ParseProfileRow 解析一行档案数据。
//
// 对应 parse_profile_row。**`llm_config.subagent` 优先于
// `llm_config` 顶层**：子代理的专属配置可以覆盖通用配置，
// 但不影响主代理。
func ParseProfileRow(row map[string]any) ProfileSpec {
	if row == nil {
		return defaultProfile()
	}

	llm := AsMapping(row["llm_config"])
	sub := AsMapping(llm["subagent"])

	// pick 从 sub 优先取值，回落到 llm 顶层
	pick := func(key string) any {
		if value, exists := sub[key]; exists {
			return value
		}
		return llm[key]
	}

	isolation := stringValue(pick("isolation"))
	if isolation == "" {
		isolation = DefaultProfileIsolation
	}

	return ProfileSpec{
		ID:           stringValue(row["id"]),
		Name:         stringValue(row["name"]),
		Description:  stringValue(row["description"]),
		SystemPrompt: stringValue(row["system_prompt"]),

		AllowedTools:    AsStringSlice(pick("allowed_tools")),
		DisallowedTools: AsStringSlice(pick("disallowed_tools")),
		ReadOnly:        AsBoolWithDefault(pick("read_only"), false),
		WritePaths:      AsStringSlice(pick("write_paths")),

		Model:  stringValue(pick("model")),
		Effort: stringValue(pick("effort")),

		MaxTurns:       AsIntWithDefault(row["max_turns"], DefaultProfileMaxTurns, 1),
		TimeoutSeconds: AsIntWithDefault(row["timeout_seconds"], DefaultProfileTimeoutSeconds, 1),
		// **max_depth 的下限是 0**：0 表示不能派子代理，是合法值
		MaxDepth:        AsIntWithDefault(pick("max_depth"), DefaultProfileMaxDepth, 0),
		OutputMaxChars:  AsIntWithDefault(pick("output_max_chars"), DefaultProfileOutputMaxChars, 1),
		SummaryMaxChars: AsIntWithDefault(pick("summary_max_chars"), DefaultProfileSummaryMaxChars, 1),

		Isolation: isolation,

		Skills:  AsStringSlice(row["skills"]),
		Plugins: AsStringSlice(row["plugins"]),
		KBID:    stringValue(row["kb_id"]),
	}
}

// defaultProfile 返回全默认值的档案。
func defaultProfile() ProfileSpec {
	return ProfileSpec{
		MaxTurns:        DefaultProfileMaxTurns,
		TimeoutSeconds:  DefaultProfileTimeoutSeconds,
		MaxDepth:        DefaultProfileMaxDepth,
		OutputMaxChars:  DefaultProfileOutputMaxChars,
		SummaryMaxChars: DefaultProfileSummaryMaxChars,
		Isolation:       DefaultProfileIsolation,
	}
}

// FinalizeProfile 补全档案的缺失字段。
//
// 对应 load_profile 里的 `if not spec.name: spec = ... name=spec.id`。
// **名字缺失时用 ID 兜底**：没有名字的档案在日志里无法辨识。
func FinalizeProfile(spec ProfileSpec) ProfileSpec {
	if spec.Name == "" {
		spec.Name = spec.ID
	}
	return spec
}

// ProfileLoadSQL 是加载档案的查询语句。
//
// 对应 LOAD_PROFILE_SQL。**四个条件**：
//   - kind = subagent（只查子代理档案）
//   - id 或 name 匹配（两种引用方式）
//   - tenant 隔离
//   - **用户匹配或公开**（`user_id IS NULL OR visibility = 'public'`）
//
// 最后一条让公共档案能被所有用户使用。
const ProfileLoadSQL = `
SELECT id, name, description, system_prompt, llm_config, max_turns, timeout_seconds,
       skills, plugins, kb_id
  FROM agents
 WHERE kind = $1
   AND (id = $2 OR name = $2)
   AND tenant_id = $3
   AND (user_id = $4 OR user_id IS NULL OR visibility = 'public')
 LIMIT 1
`

// jsonUnmarshal 是 json.Unmarshal 的包装（便于统一错误处理）。
func jsonUnmarshal(data []byte, target any) error {
	return json.Unmarshal(data, target)
}
