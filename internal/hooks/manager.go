package hooks

import (
	"encoding/json"
	"fmt"
	"regexp"
)

// 钩子所有者与处理器类型。对应 hooks/manager.py:25-37。
const (
	// HookOwnerDeployment 是部署方定义的钩子。
	HookOwnerDeployment = "deployment"
	// HookOwnerUser 是用户定义的钩子。
	HookOwnerUser = "user"

	// HookHandlerPython 是 Python 代码处理器。
	HookHandlerPython = "python"
	// HookHandlerCommand 是命令处理器。
	HookHandlerCommand = "command"
	// HookHandlerWebhook 是 webhook 处理器。
	HookHandlerWebhook = "webhook"
)

// HookHandlers 是合法处理器。对应 HANDLERS。
var HookHandlers = map[string]struct{}{
	HookHandlerPython: {}, HookHandlerCommand: {}, HookHandlerWebhook: {},
}

// 守卫决定。对应 DECISION_DENY / DECISION_ASK。
const (
	// HookDecisionDeny 表示拒绝。
	HookDecisionDeny = "deny"
	// HookDecisionAsk 表示要求用户确认。
	HookDecisionAsk = "ask"
)

// HookGuardDecisions 是允许的守卫决定。
//
// **只有拒绝与询问，没有「放行」**。源实现的消息说得明白：
// 允许「放行」会让后注册的钩子覆盖前面的拒绝——一个钩子说
// 「可以」，另一个说「不行」，前者就把后者盖掉了。
//
// 安全守卫只能收紧，不能放宽。
var HookGuardDecisions = map[string]struct{}{
	HookDecisionDeny: {}, HookDecisionAsk: {},
}

// HookDecision 是一个守卫决定。
type HookDecision struct {
	// Reason 是给人看的原因。
	Reason string
	// Kind 是 deny 或 ask。
	Kind string
}

// NewHookDecision 构造一个守卫决定。
//
// 对应 `HookDecision.__new__`。**`allow` 会被拒绝**：那是
// 唯一一个会让守卫变宽松的决定类型，接受它等于让守卫失效。
func NewHookDecision(reason, kind string) (HookDecision, error) {
	if _, valid := HookGuardDecisions[kind]; !valid {
		return HookDecision{}, fmt.Errorf(
			"守卫决定只有 [ask deny]；收到 %q —— 允许'放行'会让后注册的 hook 覆盖前面的拒绝",
			kind)
	}
	return HookDecision{Reason: reason, Kind: kind}, nil
}

// Hook 是一条已注册的钩子。
type Hook struct {
	Event   string
	Name    string
	Code    string
	Owner   string
	Matcher string
	// MatcherRe 是编译后的 matcher（可能为 nil）。
	MatcherRe *regexp.Regexp
	Handler   string
	Command   string
	URL       string
}

// Target 返回钩子的执行目标。
//
// 对应 `target` 属性。命令优先——一个钩子不该同时有两者，
// 出现时按命令处理（它是先被检查的那个）。
func (h Hook) Target() string {
	if h.Command != "" {
		return h.Command
	}
	return h.URL
}

// MatchesHookSubject 判断 matcher 是否命中一个工具名。
//
// 没有 matcher 时**总是命中**（该事件上所有调用都触发）。
// 有 matcher 但没编译成功时也命中——那是 `Register` 阶段该
// 拒绝的情况，走到这里说明有人绕过了校验，此时宁可多触发。
func (h Hook) MatchesHookSubject(toolName string) bool {
	if h.Matcher == "" {
		return true
	}
	if h.MatcherRe == nil {
		return true
	}
	return h.MatcherRe.MatchString(toolName)
}

// HookRegistry 按事件索引钩子。
type HookRegistry struct {
	byEvent map[string][]Hook
}

// NewHookRegistry 返回一个空注册表。
func NewHookRegistry() *HookRegistry {
	return &HookRegistry{byEvent: map[string][]Hook{}}
}

// Add 注册一条钩子。
//
// **同一事件内保持注册顺序**：钩子按注册顺序执行，而顺序
// 会影响「谁先拒绝」。排序会破坏这个语义。
func (r *HookRegistry) Add(hook Hook) {
	r.byEvent[hook.Event] = append(r.byEvent[hook.Event], hook)
}

// ForEvent 返回一个事件的全部钩子（副本）。
//
// 返回副本：调用方遍历时追加注册不该导致并发修改。
func (r *HookRegistry) ForEvent(event string) []Hook {
	source := r.byEvent[event]
	out := make([]Hook, len(source))
	copy(out, source)
	return out
}

// All 返回全部钩子。
func (r *HookRegistry) All() []Hook {
	total := 0
	for _, list := range r.byEvent {
		total += len(list)
	}
	out := make([]Hook, 0, total)
	for _, list := range r.byEvent {
		out = append(out, list...)
	}
	return out
}

// Clear 清空注册表。
func (r *HookRegistry) Clear() {
	r.byEvent = map[string][]Hook{}
}

// Count 返回钩子总数。
func (r *HookRegistry) Count() int {
	total := 0
	for _, list := range r.byEvent {
		total += len(list)
	}
	return total
}

// ---------- 结果判定 ----------

// ParseHookArguments 解析工具调用的参数。
//
// 对应 `_parse_arguments`。**字符串会尝试 JSON 解析**：
// 工具调用经过序列化后参数可能是 JSON 文本，钩子期望的是
// 对象。解析失败时**返回原字符串**而不是报错——钩子至少能
// 看到原始文本，比什么都拿不到强。
func ParseHookArguments(toolCall map[string]any) any {
	raw, exists := toolCall["arguments"]
	if !exists {
		return nil
	}
	text, isString := raw.(string)
	if !isString {
		return raw
	}
	var parsed any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return text
	}
	return parsed
}

// HookOutcomeLabel 返回钩子结果的三态标签。
//
// 对应 `_outcome_label`。**超时优先**：超时的钩子 `success`
// 通常也是 false，但「超时」是更有用的信息——它说明钩子卡住了
// 而不是逻辑出错。
func HookOutcomeLabel(timedOut, success bool) string {
	if timedOut {
		return "timeout"
	}
	if !success {
		return "error"
	}
	return "ok"
}

// DecisionOf 从钩子结果里提取守卫决定。
//
// 对应 `_decision_of`。**四支，第三支有两种写法**：
//
//	不成功            → 无决定
//	output 非对象     → 无决定
//	`decision` 是 deny/block **或** `block` 为 true → 拒绝
//	`decision` 是 ask  → 询问
//
// 第 3 支接受 `block: true` 是因为它是更直白的写法——不熟悉
// `decision` 字段的人会写它，而**静默忽略一个拒绝意图是最糟的
// 结果**。
//
// 原因字段三级回退：`reason` → `message` → 固定文案。
func DecisionOf(success bool, output map[string]any) (HookDecision, bool) {
	if !success || output == nil {
		return HookDecision{}, false
	}

	decision, _ := output["decision"].(string)
	block, hasBlock := output["block"]

	isDeny := decision == HookDecisionDeny || decision == "block"
	if !isDeny && hasBlock {
		if asBool, isBool := block.(bool); isBool && asBool {
			isDeny = true
		}
	}

	if isDeny {
		return HookDecision{
			Reason: hookReasonText(output, "denied by hook"),
			Kind:   HookDecisionDeny,
		}, true
	}
	if decision == HookDecisionAsk {
		return HookDecision{
			Reason: hookReasonText(output, "hook requests confirmation"),
			Kind:   HookDecisionAsk,
		}, true
	}
	return HookDecision{}, false
}

// hookReasonText 取原因文本，三级回退。
//
// 对应 `str(output.get("reason") or output.get("message") or 默认)`。
// **`or` 而不是 `??`**：空字符串也算缺失，否则会返回一个空的
// 拒绝原因，界面上一片空白。
func hookReasonText(output map[string]any, fallback string) string {
	if raw, exists := output["reason"]; exists && hookTruthy(raw) {
		return fmt.Sprint(raw)
	}
	if raw, exists := output["message"]; exists && hookTruthy(raw) {
		return fmt.Sprint(raw)
	}
	return fallback
}

// ---------- 注册校验 ----------

// HookRegisterInput 是一次钩子注册请求。
type HookRegisterInput struct {
	Event   string
	Name    string
	Owner   string
	Handler string
	Matcher string
	Command string
	URL     string
}

// HookRegisterPolicy 是注册校验需要的策略快照。
type HookRegisterPolicy struct {
	// AllowUserDefined 表示是否允许用户定义钩子。
	AllowUserDefined bool
	// CommandPolicyError 是命令策略的拒绝原因（空表示通过）。
	CommandPolicyError string
	// WebhookPolicyError 是 webhook 策略的拒绝原因（空表示通过）。
	WebhookPolicyError string
}

// ValidateHookRegistration 校验一次注册请求。
//
// 对应 `HookManager.register`。**六道，顺序即优先级**：
//
//  1. 未知事件 → 拒
//  2. 未知 handler → 拒
//  3. command / webhook 的策略检查 → 拒
//  4. **matcher 非空但事件不支持 matcher → 拒**
//  5. matcher 非法正则 → 拒
//  6. **owner 是 user 且不允许用户钩子 → 拒**
//
// 第 4 道在策略检查之后：先确认「这个钩子能不能跑」，再确认
// 「它按什么条件跑」。
//
// 第 6 道在最后：用户钩子的开关是最后一道闸。它默认关着——
// 用户钩子能执行任意代码。
//
// 返回 `(reason, ok)`；ok 为真表示可以注册。
func ValidateHookRegistration(input HookRegisterInput,
	policy HookRegisterPolicy) (string, bool) {

	if !IsKnownHookEvent(input.Event) {
		return fmt.Sprintf("unknown event %q", input.Event), false
	}
	if _, valid := HookHandlers[input.Handler]; !valid {
		return fmt.Sprintf("unknown handler type %q", input.Handler), false
	}

	switch input.Handler {
	case HookHandlerCommand:
		if policy.CommandPolicyError != "" {
			return policy.CommandPolicyError, false
		}
	case HookHandlerWebhook:
		if policy.WebhookPolicyError != "" {
			return policy.WebhookPolicyError, false
		}
	}

	if input.Matcher != "" {
		// **matcher 只在工具事件上有效**
		if !MatcherApplies(input.Event) {
			return "matcher is only valid on tool events", false
		}
		if _, err := regexp.Compile(input.Matcher); err != nil {
			return "invalid matcher regex: " + err.Error(), false
		}
	}

	if input.Owner == HookOwnerUser && !policy.AllowUserDefined {
		return "user-defined hooks are disabled (hooks_allow_user_defined=false)", false
	}

	return "", true
}

// DescribeHookRegistry 返回注册表的一行描述。
func DescribeHookRegistry(registry *HookRegistry) string {
	if registry == nil {
		return "hook registry: none"
	}
	total := registry.Count()
	if total == 0 {
		return "hook registry: empty"
	}
	return fmt.Sprintf("hook registry: %d hook(s)", total)
}

// DescribeHookDecision 返回守卫决定的一行描述。
func DescribeHookDecision(decision HookDecision) string {
	return "hook decision: " + decision.Kind + " (" + decision.Reason + ")"
}
