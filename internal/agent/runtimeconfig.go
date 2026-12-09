package agent

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// 运行时配置的常量。对应 runtime_config.py:10-23。
const (
	// SettingsChangedChannel 是设置变更广播的频道。
	SettingsChangedChannel = "chiron:settings:changed"
	// AgentCategory 是本模块在广播里的分类。
	AgentCategory = "agent"
	// ConfigReconnectDelaySeconds 是订阅断开后的重连延迟。
	ConfigReconnectDelaySeconds = 5.0
	// ConfigCatchUpInitialDelay 是补拉的初始延迟。
	ConfigCatchUpInitialDelay = 1.0
	// ConfigCatchUpBackoff 是补拉退避的乘数。
	ConfigCatchUpBackoff = 1.5
	// ConfigCatchUpMaxDelay 是补拉退避的上限。
	ConfigCatchUpMaxDelay = 15.0
	// ConfigHydrateTimeoutSeconds 是拉取配置的超时（秒）。
	ConfigHydrateTimeoutSeconds = 2.0
)

// 计划审批的两种取值。对应 PLAN_APPROVAL_*。
const (
	// PlanApprovalNever 表示计划不需要审批。
	PlanApprovalNever = "never"
	// PlanApprovalAlways 表示计划总是需要审批。
	PlanApprovalAlways = "always"
)

// PlanApprovals 是合法取值。
var PlanApprovals = []string{PlanApprovalNever, PlanApprovalAlways}

// 叙述风格的三种取值。对应 NARRATION_*。
const (
	// NarrationOff 表示不叙述。
	NarrationOff = "off"
	// NarrationBrief 表示简短叙述（一句话）。
	NarrationBrief = "brief"
	// NarrationDetailed 表示详细叙述（做了什么 + 为什么 + 下一步）。
	NarrationDetailed = "detailed"
)

// Narrations 是合法取值。
var Narrations = []string{NarrationOff, NarrationBrief, NarrationDetailed}

// 六个可调字段的配置键名。对应 _FIELD_MAP 的键。
const (
	ConfigKeyPlanApproval        = "plan_approval"
	ConfigKeyInteractionWait     = "interaction_wait_seconds"
	ConfigKeyNarration           = "narration"
	ConfigKeyNoProgressNotice    = "no_progress_notice"
	ConfigKeyNoProgressThreshold = "no_progress_threshold"
	ConfigKeyTokenWindowRatio    = "token_window_ratio"
)

// 三个数值字段的取值范围。对应 _coerce_int / _coerce_float 的 lo/hi。
const (
	// NoProgressThresholdMin/Max：探测无进展的阈值范围。
	NoProgressThresholdMin = 0
	NoProgressThresholdMax = 100
	// TokenWindowRatioMin/Max：token 窗口倍数范围。
	//
	// 下限 0.5：小于 1 表示压缩得比窗口还小，有意义；
	// 上限 100：再大就等于不限。
	TokenWindowRatioMin = 0.5
	TokenWindowRatioMax = 100.0
	// InteractionWaitMin/Max：等待用户交互的秒数范围。
	InteractionWaitMin = 1.0
	InteractionWaitMax = 24 * 3600.0
)

// AgentSettings 是运行时配置的六个字段。
//
// 对应 settings 上的六个 agent_* 属性。用显式结构体而不是
// 全局可变的 settings 对象：Go 里没有 getattr，显式字段更好追踪。
type AgentSettings struct {
	PlanApproval        string
	InteractionWait     float64
	Narration           string
	NoProgressNotice    bool
	NoProgressThreshold int
	TokenWindowRatio    float64
}

// DefaultAgentSettings 返回默认配置。
//
// 对应 state() 里 getattr 的默认值。
func DefaultAgentSettings() AgentSettings {
	return AgentSettings{
		PlanApproval:        PlanApprovalNever,
		InteractionWait:     240.0,
		Narration:           NarrationOff,
		NoProgressNotice:    true,
		NoProgressThreshold: 3,
		TokenWindowRatio:    8.0,
	}
}

// SettingsStore 是可读写的配置存储。
type SettingsStore interface {
	// Get 读当前配置。
	Get() AgentSettings
	// Set 写回配置。
	Set(settings AgentSettings)
}

// MemorySettingsStore 是内存版配置存储。
type MemorySettingsStore struct {
	mu       sync.RWMutex
	settings AgentSettings
}

// NewMemorySettingsStore 返回一个内存存储。
func NewMemorySettingsStore(initial AgentSettings) *MemorySettingsStore {
	return &MemorySettingsStore{settings: initial}
}

// Get 实现 SettingsStore。
func (s *MemorySettingsStore) Get() AgentSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings
}

// Set 实现 SettingsStore。
func (s *MemorySettingsStore) Set(settings AgentSettings) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings = settings
}

// coerceChoice 把值归一成合法选项。
//
// 对应 _coerce_choice。大小写不敏感、去空白；不在集合里返回失败。
func coerceChoice(raw any, allowed []string) (string, bool) {
	text := strings.ToLower(strings.TrimSpace(fmt.Sprint(raw)))
	// nil 经 fmt.Sprint 会得到 "<nil>"，这里要排除
	if text == "" || text == "<nil>" {
		return "", false
	}
	for _, candidate := range allowed {
		if text == candidate {
			return text, true
		}
	}
	return "", false
}

// coerceBool 把值归一成布尔。
//
// 对应 _coerce_bool。四类输入：
//   - bool 直接用
//   - 数字：非零为真
//   - 四个真值词 / 四个假值词
//   - 其他 → 失败
func coerceBool(raw any) (bool, bool) {
	switch typed := raw.(type) {
	case bool:
		return typed, true
	case int:
		return typed != 0, true
	case int64:
		return typed != 0, true
	case float64:
		return typed != 0, true
	}

	text := strings.ToLower(strings.TrimSpace(fmt.Sprint(raw)))
	switch text {
	case "true", "1", "yes", "on":
		return true, true
	case "false", "0", "no", "off":
		return false, true
	}
	return false, false
}

// coerceInt 把值归一成区间内的整数。
//
// 对应 _coerce_int。**只接受字符串与数字**：
// bool 经 fmt 会变成 "true"，但 Python 的 isinstance 排除了它。
func coerceInt(raw any, lo, hi int) (int, bool) {
	switch raw.(type) {
	case bool:
		// bool 不算数字
		return 0, false
	case string, int, int64, float64, float32:
		// 继续
	}

	value, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(raw)))
	if err != nil {
		// 可能是浮点形态的字符串
		parsed, floatErr := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(raw)), 64)
		if floatErr != nil {
			return 0, false
		}
		value = int(parsed)
	}
	if value < lo || value > hi {
		return 0, false
	}
	return value, true
}

// coerceFloat 把值归一成区间内的浮点数。
//
// 对应 _coerce_float。**bool 被排除**。
func coerceFloat(raw any, lo, hi float64) (float64, bool) {
	switch raw.(type) {
	case bool:
		return 0, false
	}

	value, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(raw)), 64)
	if err != nil {
		return 0, false
	}
	if value < lo || value > hi {
		return 0, false
	}
	return value, true
}

// ApplyConfigResult 是一次配置应用的结果。
type ApplyConfigResult struct {
	// Applied 是成功应用的键。
	Applied []string
	// Rejected 是值非法被拒绝的键。
	Rejected []string
	// Changed 表示至少有一个字段被改动。
	Changed bool
}

// Dict 转成对外字典。
func (r ApplyConfigResult) Dict() map[string]any {
	applied := r.Applied
	if applied == nil {
		applied = []string{}
	}
	rejected := r.Rejected
	if rejected == nil {
		rejected = []string{}
	}
	return map[string]any{
		"applied":  applied,
		"rejected": rejected,
		"changed":  r.Changed,
	}
}

// ApplyAgentConfig 应用一份配置。
//
// 对应 apply。四处行为：
//
//  1. 空或非字典 → 不做任何事
//  2. **键不在 config 里 → 跳过**（不是拒绝）
//  3. **值为 nil → 跳过**（不是拒绝）——「显式传了 null」
//     与「传了非法值」是两回事
//  4. 值非法 → 拒绝并**保持当前值不变**
//
// 第 4 条的「保持当前值」是重要的：非法配置不该把设置重置成默认值，
// 那会让一次输入错误抹掉用户之前的正确设置。
func ApplyAgentConfig(config map[string]any, store SettingsStore) ApplyConfigResult {
	result := ApplyConfigResult{}

	if len(config) == 0 || store == nil {
		return result
	}

	current := store.Get()
	next := current
	changedAny := false

	// 按固定顺序处理，保证日志与测试的确定性
	type handler struct {
		key    string
		coerce func(map[string]any) (any, bool)
		assign func(AgentSettings, any) AgentSettings
	}

	handlers := []handler{
		{
			key: ConfigKeyPlanApproval,
			coerce: func(cfg map[string]any) (any, bool) {
				return coerceChoiceAny(cfg[ConfigKeyPlanApproval], PlanApprovals)
			},
			assign: func(s AgentSettings, v any) AgentSettings {
				s.PlanApproval = v.(string)
				return s
			},
		},
		{
			key: ConfigKeyNarration,
			coerce: func(cfg map[string]any) (any, bool) {
				return coerceChoiceAny(cfg[ConfigKeyNarration], Narrations)
			},
			assign: func(s AgentSettings, v any) AgentSettings {
				s.Narration = v.(string)
				return s
			},
		},
		{
			key: ConfigKeyNoProgressNotice,
			coerce: func(cfg map[string]any) (any, bool) {
				if value, ok := coerceBool(cfg[ConfigKeyNoProgressNotice]); ok {
					return value, true
				}
				return nil, false
			},
			assign: func(s AgentSettings, v any) AgentSettings {
				s.NoProgressNotice = v.(bool)
				return s
			},
		},
		{
			key: ConfigKeyNoProgressThreshold,
			coerce: func(cfg map[string]any) (any, bool) {
				if value, ok := coerceInt(cfg[ConfigKeyNoProgressThreshold],
					NoProgressThresholdMin, NoProgressThresholdMax); ok {
					return value, true
				}
				return nil, false
			},
			assign: func(s AgentSettings, v any) AgentSettings {
				s.NoProgressThreshold = v.(int)
				return s
			},
		},
		{
			key: ConfigKeyTokenWindowRatio,
			coerce: func(cfg map[string]any) (any, bool) {
				if value, ok := coerceFloat(cfg[ConfigKeyTokenWindowRatio],
					TokenWindowRatioMin, TokenWindowRatioMax); ok {
					return value, true
				}
				return nil, false
			},
			assign: func(s AgentSettings, v any) AgentSettings {
				s.TokenWindowRatio = v.(float64)
				return s
			},
		},
		{
			key: ConfigKeyInteractionWait,
			coerce: func(cfg map[string]any) (any, bool) {
				if value, ok := coerceFloat(cfg[ConfigKeyInteractionWait],
					InteractionWaitMin, InteractionWaitMax); ok {
					return value, true
				}
				return nil, false
			},
			assign: func(s AgentSettings, v any) AgentSettings {
				s.InteractionWait = v.(float64)
				return s
			},
		},
	}

	for _, entry := range handlers {
		raw, exists := config[entry.key]
		if !exists {
			continue // 键不存在 → 跳过
		}
		if raw == nil {
			continue // 值为 nil → 跳过
		}

		value, ok := entry.coerce(config)
		if !ok {
			result.Rejected = append(result.Rejected, entry.key)
			continue
		}

		next = entry.assign(next, value)
		result.Applied = append(result.Applied, entry.key)
		changedAny = true
	}

	if !changedAny {
		return result
	}

	store.Set(next)
	result.Changed = true
	return result
}

// coerceChoiceAny 是 coerceChoice 的 any 版（供 handler 使用）。
func coerceChoiceAny(raw any, allowed []string) (any, bool) {
	value, ok := coerceChoice(raw, allowed)
	if !ok {
		return nil, false
	}
	return value, true
}

// CurrentAgentState 返回当前配置的字典形态。
//
// 对应 state。
func CurrentAgentState(store SettingsStore) map[string]any {
	if store == nil {
		store = NewMemorySettingsStore(DefaultAgentSettings())
	}
	current := store.Get()

	return map[string]any{
		ConfigKeyPlanApproval:        current.PlanApproval,
		ConfigKeyInteractionWait:     current.InteractionWait,
		ConfigKeyNarration:           current.Narration,
		ConfigKeyNoProgressNotice:    current.NoProgressNotice,
		ConfigKeyNoProgressThreshold: current.NoProgressThreshold,
		ConfigKeyTokenWindowRatio:    current.TokenWindowRatio,
	}
}

// PlanApprovalRequired 判断计划是否需要审批。
func PlanApprovalRequired(store SettingsStore) bool {
	return store.Get().PlanApproval == PlanApprovalAlways
}

// NoProgressNoticeEnabled 判断是否启用无进展提示。
func NoProgressNoticeEnabled(store SettingsStore) bool {
	return store.Get().NoProgressNotice
}

// NoProgressThresholdValue 返回无进展阈值（下限 0）。
//
// 对应 no_progress_threshold。**负值夹到 0**。
func NoProgressThresholdValue(store SettingsStore) int {
	threshold := store.Get().NoProgressThreshold
	if threshold < 0 {
		return 0
	}
	return threshold
}

// TokenWindowRatioValue 返回 token 窗口倍数（必须为正）。
//
// 对应 token_window_ratio。**非正值回落 8.0**：
// 0 或负数会让窗口计算除零或得到负预算。
func TokenWindowRatioValue(store SettingsStore) float64 {
	ratio := store.Get().TokenWindowRatio
	if ratio <= 0 {
		return 8.0
	}
	return ratio
}

// narrationInstructions 是两种叙述风格的指令正文。
//
// 对应 _NARRATION_INSTRUCTIONS。**两种风格的差别在信息量**：
// brief 只说「做什么」，detailed 还要说「为什么」与「什么已验证」。
var narrationInstructions = map[string]string{
	NarrationBrief: "Before each tool call, say in one short sentence what you are about to do. " +
		"After a step finishes, say in one short sentence what it changed. Do not " +
		"narrate routine reads, and do not restate the same sentence twice.",
	NarrationDetailed: "Before each tool call, say what you are about to do and why it is the right " +
		"next step. After it finishes, report what actually changed (files, outputs, " +
		"what is now verified versus still assumed) and what comes next. Keep each " +
		"note to a couple of sentences — cut filler, not facts.",
}

// NarrationSuffixHeading 是叙述段落的标题。
const NarrationSuffixHeading = "## Progress narration"

// RenderNarrationSuffix 渲染叙述指令后缀。
//
// 对应 render_narration_suffix。**off 时返回空串**（不是空标题）：
// 一个空标题会让模型以为要写点什么。
func RenderNarrationSuffix(store SettingsStore) string {
	style := store.Get().Narration
	body, ok := narrationInstructions[style]
	if !ok || body == "" {
		return ""
	}
	return NarrationSuffixHeading + "\n\n" + body
}

// ConfigPayload 是一次广播消息的载荷。对应 listen_for_changes 里解析的结构。
type ConfigPayload struct {
	Category string
	Config   map[string]any
}

// ParseConfigBroadcast 解析广播消息。
//
// 对应 listen_for_changes 里的判断。**必须有 category 且为 agent**：
// 同一个频道上有其他分类的配置，混用会让别人的设置改到我们这里。
func ParseConfigBroadcast(raw []byte) (ConfigPayload, bool) {
	var payload map[string]any
	if err := jsonUnmarshal(raw, &payload); err != nil {
		return ConfigPayload{}, false
	}
	if payload == nil {
		return ConfigPayload{}, false
	}

	category, _ := payload["category"].(string)
	if category != AgentCategory {
		return ConfigPayload{}, false
	}

	config, _ := payload["config"].(map[string]any)

	return ConfigPayload{Category: category, Config: config}, true
}

// UnwrapConfigData 剥掉响应里的 data 包裹。
//
// 对应 `payload.get("data", payload)`。
// **两种形态都要认**：网关有的接口包 data，有的不包。
func UnwrapConfigData(payload map[string]any) map[string]any {
	if payload == nil {
		return nil
	}
	if data, ok := payload["data"].(map[string]any); ok {
		return data
	}
	return payload
}

// CatchUpDelay 计算补拉的退避延迟。
//
// 对应 `delay = min(delay * 1.5, 15.0)`。
func CatchUpDelay(previous float64) float64 {
	if previous <= 0 {
		return ConfigCatchUpInitialDelay
	}
	next := previous * ConfigCatchUpBackoff
	if next > ConfigCatchUpMaxDelay {
		return ConfigCatchUpMaxDelay
	}
	return next
}

// ConfigEndpoint 返回配置拉取的路径。
func ConfigEndpoint(baseURL string) string {
	return strings.TrimRight(baseURL, "/") + "/v1/internal/agent-config"
}

// DescribeConfigResult 返回应用结果的一行描述。
func DescribeConfigResult(result ApplyConfigResult) string {
	if !result.Changed {
		parts := []string{"no change"}
		if len(result.Rejected) > 0 {
			parts = append(parts, fmt.Sprintf("rejected: %s", strings.Join(result.Rejected, ", ")))
		}
		return strings.Join(parts, "; ")
	}
	out := fmt.Sprintf("applied: %s", strings.Join(result.Applied, ", "))
	if len(result.Rejected) > 0 {
		out += fmt.Sprintf("; rejected: %s", strings.Join(result.Rejected, ", "))
	}
	return out
}
