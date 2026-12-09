package agent

import (
	"encoding/json"
	"fmt"
	"strings"
)

// InterruptTTLSeconds 是中断标记的存活时间。对应 INTERRUPT_TTL_SECONDS。
//
// 5 分钟：中断是「现在停下来」的信号，过期的标记没有意义。
// 但也不能太短——发起中断到 agent 下次轮询之间可能隔着一次
// 长工具调用。
const InterruptTTLSeconds = 300

// InterruptKeyPrefix 是中断标记的键前缀。
const InterruptKeyPrefix = "engine:interrupt:"

// LegacyInterruptValue 是旧格式的中断标记值。
//
// 旧版本没有围栏概念，直接写 "1" 表示「这个会话该停了」。
// 新格式是 JSON `{"run_token": ..., "generation": ...}`。
const LegacyInterruptValue = "1"

// InterruptFence 是一次运行的围栏。
//
// 围栏解决的是「中断打到了错的那一轮」：用户点停止时，
// 上一轮可能刚结束、下一轮刚开始。只按 session_id 标记的话，
// 中断会打在新一轮上——用户看到的是「我明明没让它停」。
type InterruptFence struct {
	RunToken   string
	Generation int
}

// IsEmpty 判断围栏是否为空（旧格式）。
func (f InterruptFence) IsEmpty() bool {
	return f.RunToken == "" && f.Generation == 0
}

// IsValid 判断围栏是否可用于新格式判定。
func (f InterruptFence) IsValid() bool {
	return f.RunToken != "" && f.Generation > 0
}

// InterruptKey 返回中断标记的键。
func InterruptKey(sessionID string) string {
	return InterruptKeyPrefix + sessionID
}

// IsLegacyLocal 判断一个本地标记是否是旧格式。
//
// 对应 _is_legacy_local。旧格式的围栏是空，判定时走另一条路径。
func IsLegacyLocal(fence InterruptFence) bool {
	return fence.IsEmpty()
}

// MatchesInterrupt 判断一个标记值是否匹配给定的围栏。
//
// 对应 _matches。要处理的输入形态有五种：
//
//  1. `[token, generation, timestamp]`——本地标记（三元素）
//  2. `[token, generation]`——已裁剪的本地标记
//  3. bytes——Redis 返回的原始字节
//  4. `"1"`——旧格式，只在围栏为空时匹配
//  5. JSON 字符串——新格式
//
// **旧格式与空围栏是两个方向的条件**：
// 旧标记只匹配空围栏，空围栏只匹配旧标记。
// 混着判会让一次老的中断打在新一轮上。
func MatchesInterrupt(value any, fence InterruptFence) bool {
	switch typed := value.(type) {
	case InterruptFence:
		return typed == fence

	case []any:
		// 三元素取前两个（第三个是时间戳）
		if len(typed) == 3 {
			typed = typed[:2]
		}
		if len(typed) != 2 {
			return false
		}
		token, _ := typed[0].(string)
		generation := toInt(typed[1])
		return token == fence.RunToken && generation == fence.Generation

	case []string:
		if len(typed) != 2 {
			return false
		}
		return typed[0] == fence.RunToken && toInt(typed[1]) == fence.Generation

	case []byte:
		return matchesString(string(typed), fence)

	case string:
		return matchesString(typed, fence)

	case nil:
		return false

	default:
		return false
	}
}

// matchesString 判定字符串形态的标记值。
func matchesString(value string, fence InterruptFence) bool {
	// 旧格式：只在围栏为空时匹配
	if value == LegacyInterruptValue {
		return fence.IsEmpty()
	}
	if value == "" {
		return false
	}

	var data map[string]any
	if err := json.Unmarshal([]byte(value), &data); err != nil {
		return false
	}

	// 新格式要求围栏有效
	if !fence.IsValid() {
		return false
	}
	token, _ := data["run_token"].(string)
	generation := toInt(data["generation"])
	return token == fence.RunToken && generation == fence.Generation
}

func toInt(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0
		}
		return int(parsed)
	case string:
		var parsed int
		if _, err := fmt.Sscanf(typed, "%d", &parsed); err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

// EncodeInterruptValue 生成要写进 Redis 的标记值。
//
// 对应 request_interrupt 里的 `json.dumps(...) if token else "1"`。
// 空围栏写旧格式——那是给尚未升级的读取方看的。
func EncodeInterruptValue(fence InterruptFence) string {
	if fence.IsEmpty() {
		return LegacyInterruptValue
	}
	encoded, err := json.Marshal(map[string]any{
		"run_token":  fence.RunToken,
		"generation": fence.Generation,
	})
	if err != nil {
		return LegacyInterruptValue
	}
	return string(encoded)
}

// 中断探测的三种结果。
const (
	// ProbeInterrupted 明确已中断。
	ProbeInterrupted = "interrupted"
	// ProbeClear 明确未中断。
	ProbeClear = "clear"
	// ProbeUnknown 不知道（读取失败或存储不可用）。
	ProbeUnknown = "unknown"
)

// ProbeResultFrom 把三态探测结果转成字符串。
//
// 对应 probe_interrupt 的 bool | None 返回值。
//
// **三态而不是布尔**：读取失败时不能报「未中断」——
// 那会让取消逻辑继续跑下去。必须区分「确认没有」与「不知道」。
func ProbeResultFrom(interrupted bool, known bool) string {
	if !known {
		return ProbeUnknown
	}
	if interrupted {
		return ProbeInterrupted
	}
	return ProbeClear
}

// IsProbeInterrupted 判断探测结果是否表示已中断。
func IsProbeInterrupted(result string) bool {
	return result == ProbeInterrupted
}

// ShouldKeepPolling 判断探测结果是否要求继续轮询。
//
// unknown 与 clear 都要继续轮——unknown 是「还没查清」，
// clear 是「还没中断」。
func ShouldKeepPolling(result string) bool {
	return result != ProbeInterrupted
}

// RequestRejectedReason 说明一次中断请求为什么被拒。
//
// 对应 request_interrupt 里的四个 `return False` 分支。
// 逐个区分的原因：用户点了停止但没生效时，需要知道是
// 「围栏过期了」还是「Redis 挂了」——前者重新点一次就行，
// 后者要检查基础设施。
const (
	// RejectNoSession 会话 ID 为空。
	RejectNoSession = "no session id"
	// RejectFenceStale 围栏已过期（那一轮已经结束）。
	RejectFenceStale = "fence is stale (run already finished)"
	// RejectOwnerMismatch 当前运行的持有者与本请求不符。
	RejectOwnerMismatch = "current run owner does not match this request"
	// RejectLegacyConflict 新请求撞上了已有的旧格式标记。
	RejectLegacyConflict = "a legacy interrupt flag is already set"
	// RejectStoreUnavailable 中断存储不可用。
	RejectStoreUnavailable = "interrupt store unavailable"
	// RejectWriteFailed 写入失败。
	RejectWriteFailed = "failed to write interrupt flag"
)

// RequestOutcome 是一次中断请求的结果。
type RequestOutcome struct {
	// OK 表示中断已成功设置。
	OK bool
	// Reason 说明失败原因（成功时为空）。
	Reason string
	// LocalOnly 表示只设了本地标记（Redis 不可用）。
	//
	// 这不是失败——同一个进程里的 agent 会看到本地标记。
	// 但跨进程的 agent 看不到，所以要标记出来。
	LocalOnly bool
}

// NewRequestOutcome 构造成功结果。
func NewRequestOutcome(localOnly bool) RequestOutcome {
	return RequestOutcome{OK: true, LocalOnly: localOnly}
}

// RejectedRequest 构造失败结果。
func RejectedRequest(reason string) RequestOutcome {
	return RequestOutcome{OK: false, Reason: reason}
}

// Dict 转成对外字典。
func (o RequestOutcome) Dict() map[string]any {
	out := map[string]any{
		"ok":         o.OK,
		"local_only": o.LocalOnly,
	}
	if o.Reason != "" {
		out["reason"] = o.Reason
	}
	return out
}

// LuaInterruptRequest 是设置中断标记的原子脚本。
//
// 对应 _REQUEST_LUA。**必须是原子的**：先 GET 校验围栏、
// 再 SET 标记。分成两次请求的话，中间那一轮可能刚好结束，
// 标记就打在了新一轮上。
//
// 参数：KEYS[1]=运行持有者键，KEYS[2]=中断键
//
//	ARGV[1]=run_token，ARGV[2]=generation，ARGV[3]=value，ARGV[4]=ttl
const LuaInterruptRequest = `
local cur = redis.call('GET', KEYS[1])
if not cur then return 0 end
local ok, data = pcall(cjson.decode, cur)
if not ok or type(data) ~= 'table' or data['run_token'] ~= ARGV[1]
   or data['generation'] ~= tonumber(ARGV[2]) then
  return 0
end
redis.call('SET', KEYS[2], ARGV[3], 'EX', ARGV[4])
return 1
`

// LuaInterruptRequestLegacy 是旧格式的原子设置脚本。
//
// 对应 _REQUEST_LEGACY_LUA。**不能覆盖已有的新格式标记**：
// `cur ~= '1'` 那个条件就是干这个的。
const LuaInterruptRequestLegacy = `
local cur = redis.call('GET', KEYS[1])
if cur and cur ~= '1' then return 0 end
redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
return 1
`

// LuaInterruptClear 是清除中断标记的原子脚本。
//
// 对应 _CLEAR_LUA。**先校验持有者再校验标记**：
// 持有者已经换了说明这一轮结束了，旧标记不该被清——
// 它可能属于新一轮。
const LuaInterruptClear = `
local owner = redis.call('GET', KEYS[1])
if owner then
  local ok, data = pcall(cjson.decode, owner)
  if not ok or type(data) ~= 'table' or data['run_token'] ~= ARGV[1]
     or data['generation'] ~= tonumber(ARGV[2]) then
    return 0
  end
end
local cur = redis.call('GET', KEYS[2])
if not cur then return 0 end
local ok, data = pcall(cjson.decode, cur)
if ok and type(data) == 'table' and data['run_token'] == ARGV[1]
   and data['generation'] == tonumber(ARGV[2]) then
  return redis.call('DEL', KEYS[2])
end
return 0
`

// LuaInterruptClearLegacy 是旧格式的原子清除脚本。
const LuaInterruptClearLegacy = `
local cur = redis.call('GET', KEYS[1])
if cur == '1' then
  return redis.call('DEL', KEYS[1])
end
return 0
`

// LuaScriptFor 选择该用哪段脚本。
//
// 空围栏用旧脚本，有效围栏用新脚本。
// 围栏「部分有效」（有 token 但 generation 为 0）也是错误——
// 返回空串让调用方拒绝请求，而不是猜一个脚本。
func LuaScriptFor(fence InterruptFence, clear bool) string {
	if fence.IsEmpty() {
		if clear {
			return LuaInterruptClearLegacy
		}
		return LuaInterruptRequestLegacy
	}
	if !fence.IsValid() {
		return ""
	}
	if clear {
		return LuaInterruptClear
	}
	return LuaInterruptRequest
}

// DescribeFence 返回围栏的可读描述。
func DescribeFence(fence InterruptFence) string {
	if fence.IsEmpty() {
		return "legacy (no fence)"
	}
	return fmt.Sprintf("%s#%d", fence.RunToken, fence.Generation)
}

// ParseFence 从 map 里解析围栏。
//
// 对应 owner_of 返回值的解析。缺字段时返回空围栏。
func ParseFence(raw map[string]any) InterruptFence {
	if raw == nil {
		return InterruptFence{}
	}
	token, _ := raw["run_token"].(string)
	return InterruptFence{
		RunToken:   strings.TrimSpace(token),
		Generation: toInt(raw["generation"]),
	}
}
