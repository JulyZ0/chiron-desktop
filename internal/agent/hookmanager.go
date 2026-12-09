package agent

import (
	"fmt"
	"regexp"
	"strings"
)

// 钩子的所有者与处理器类型。对应 manager.py:25-32。
const (
	// HookOwnerDeployment 表示部署级钩子。
	HookOwnerDeployment = "deployment"
	// HookOwnerUser 表示用户自定义钩子。
	HookOwnerUser = "user"

	// HookHandlerPython 是 Python 代码钩子。
	HookHandlerPython = "python"
	// HookHandlerCommand 是命令钩子。
	HookHandlerCommand = "command"
	// HookHandlerWebhook 是 webhook 钩子。
	HookHandlerWebhook = "webhook"
)

// HookHandlers 是三种处理器类型。
var HookHandlers = []string{HookHandlerPython, HookHandlerCommand, HookHandlerWebhook}

// 两种守卫决策。对应 DECISION_DENY / DECISION_ASK。
const (
	// HookDecisionDeny 表示否决。
	HookDecisionDeny = "deny"
	// HookDecisionAsk 表示请求确认。
	HookDecisionAsk = "ask"
)

// GuardDecisions 是合法的守卫决策。
//
// **只有 deny 与 ask，没有 allow**。这是关键设计：
// 如果允许钩子返回「放行」，那么一个后注册的放行钩子
// 会覆盖前面钩子的拒绝——**拒绝就不再是粘性的**。
//
// 钩子只能说「不行」或「先问一下」，不能说「可以」。
// 默认状态本来就是允许，不需要钩子确认。
var GuardDecisions = []string{HookDecisionDeny, HookDecisionAsk}

// IsValidGuardDecision 判断决策是否合法。
func IsValidGuardDecision(kind string) bool {
	for _, valid := range GuardDecisions {
		if kind == valid {
			return true
		}
	}
	return false
}

// HookGuardDecision 是一个守卫决策。
//
// 对应 HookDecision。**构造时就校验 kind**：
// 传 "allow" 会直接失败，而不是静默变成 deny——
// 静默改变语义会让配置错误难以发现。
type HookGuardDecision struct {
	Reason string
	Kind   string
}

// NewHookGuardDecision 构造一个决策。
//
// 对应 HookDecision.__new__。非法 kind 返回错误。
func NewHookGuardDecision(reason, kind string) (HookGuardDecision, error) {
	if kind == "" {
		kind = HookDecisionDeny
	}
	if !IsValidGuardDecision(kind) {
		return HookGuardDecision{}, fmt.Errorf(
			"守卫决策只有 %v；收到 %q —— 允许「放行」会让后注册的钩子覆盖前面的拒绝",
			GuardDecisions, kind)
	}
	return HookGuardDecision{Reason: reason, Kind: kind}, nil
}

// String 返回决策的文本形态（reason）。
func (d HookGuardDecision) String() string {
	return d.Reason
}

// IsDeny 判断是否否决。
func (d HookGuardDecision) IsDeny() bool {
	return d.Kind == HookDecisionDeny
}

// ---------- 钩子定义 ----------

// Hook 是一个已注册的钩子。对应 Hook。
type Hook struct {
	Event   string
	Name    string
	Code    string
	Owner   string
	Matcher string
	// MatcherRe 是编译后的 matcher（nil 表示不过滤）。
	MatcherRe *regexp.Regexp
	Handler   string
	Command   string
	URL       string
}

// Target 返回钩子的执行目标。
//
// 对应 target 属性。命令钩子用 Command，webhook 用 URL。
func (h Hook) Target() string {
	if h.Command != "" {
		return h.Command
	}
	return h.URL
}

// MatchesSubject 判断 matcher 是否匹配。
//
// 对应 `hook.matcher_re.fullmatch(subject) is None`。
// **用 fullmatch 不是 search**：matcher 是「整个工具名的模式」，
// 用 search 会让 `file` 匹配到 `read_file`——范围过大。
func (h Hook) MatchesSubject(subject string) bool {
	if h.MatcherRe == nil {
		return true
	}
	return h.MatcherRe.MatchString(subject) && h.MatchesWhole(subject)
}

// MatchesWhole 检查匹配是否覆盖整个字符串。
//
// Go 的 MatchString 是 search 语义，需要额外确认
// 匹配区间正好是 [0, len)。
func (h Hook) MatchesWhole(subject string) bool {
	if h.MatcherRe == nil {
		return true
	}
	loc := h.MatcherRe.FindStringIndex(subject)
	if loc == nil {
		return false
	}
	return loc[0] == 0 && loc[1] == len(subject)
}

// ---------- 注册表 ----------

// HookRegistry 是按事件索引的钩子注册表。
type HookRegistry struct {
	byEvent map[string][]Hook
}

// NewHookRegistry 返回一个空注册表。
func NewHookRegistry() *HookRegistry {
	return &HookRegistry{byEvent: map[string][]Hook{}}
}

// Add 添加一个钩子。
func (r *HookRegistry) Add(hook Hook) {
	if r.byEvent == nil {
		r.byEvent = map[string][]Hook{}
	}
	r.byEvent[hook.Event] = append(r.byEvent[hook.Event], hook)
}

// ForEvent 返回某个事件的钩子（副本）。
//
// **返回副本**：运行中修改切片会影响正在遍历的调用方。
func (r *HookRegistry) ForEvent(event string) []Hook {
	source := r.byEvent[event]
	if len(source) == 0 {
		return nil
	}
	out := make([]Hook, len(source))
	copy(out, source)
	return out
}

// All 返回全部钩子。
func (r *HookRegistry) All() []Hook {
	out := make([]Hook, 0)
	for _, hooks := range r.byEvent {
		out = append(out, hooks...)
	}
	return out
}

// Clear 清空。
func (r *HookRegistry) Clear() {
	r.byEvent = map[string][]Hook{}
}

// Count 返回总数。
func (r *HookRegistry) Count() int {
	total := 0
	for _, hooks := range r.byEvent {
		total += len(hooks)
	}
	return total
}

// ---------- 注册校验 ----------

// HookRegisterPolicy 是注册时的策略配置。
type HookRegisterPolicy struct {
	// AllowUserDefined 是用户自定义钩子的开关。
	AllowUserDefined bool
	// RunnerPolicy 是命令与 webhook 的策略。
	RunnerPolicy HookRunnerPolicy
}

// HookRegistrationError 是一次注册拒绝。
type HookRegistrationError struct {
	// Reason 是给用户看的原因。
	Reason string
	// Audit 表示是否要写审计。
	//
	// **未知事件不写审计**：那是调用方的编程错误，
	// 不是值得追溯的运行时事件。
	Audit bool
}

// RegisterHook 校验并注册一个钩子。
//
// 对应 HookManager.register。**七道检查，顺序不可换**：
//
//  1. 事件未知 → 拒绝（**不写审计**）
//  2. 处理器类型未知 → 拒绝 + 审计
//  3. 命令/webhook 策略 → 拒绝 + 审计
//  4. matcher 用在非工具事件 → 拒绝 + 审计
//  5. matcher 正则非法 → 拒绝 + 审计
//  6. 用户钩子且未开启 → 拒绝 + 审计
//  7. 通过 → 注册
//
// 第 1 条不写审计的理由：未知事件是代码写错了，
// 不是运行时该被追溯的行为。其余都是「配置层面的问题」，
// 值得记录以便排查。
func RegisterHook(registry *HookRegistry, hook Hook, policy HookRegisterPolicy,
	posix bool, isAbs func(string) bool, absIdentity func(string) string,
	normalize ExeNormalizer) *HookRegistrationError {

	// 1. 事件
	if !IsValidHookEvent(hook.Event) {
		return &HookRegistrationError{
			Reason: fmt.Sprintf("unknown event %q", hook.Event),
			Audit:  false,
		}
	}

	// 2. 处理器类型
	handler := hook.Handler
	if handler == "" {
		handler = HookHandlerPython
		hook.Handler = handler
	}
	if !isValidHookHandler(handler) {
		return &HookRegistrationError{
			Reason: fmt.Sprintf("unknown handler type %q", handler),
			Audit:  true,
		}
	}

	// 3. 命令 / webhook 策略
	if handler == HookHandlerCommand {
		if reason := CommandPolicyError(hook.Command, policy.RunnerPolicy, posix,
			isAbs, absIdentity, normalize); reason != "" {
			return &HookRegistrationError{Reason: reason, Audit: true}
		}
	} else if handler == HookHandlerWebhook {
		if reason := WebhookTargetError(hook.URL, policy.RunnerPolicy); reason != "" {
			return &HookRegistrationError{Reason: reason, Audit: true}
		}
	}

	// 4-5. matcher
	if hook.Matcher != "" {
		if !MatcherApplies(hook.Event) {
			return &HookRegistrationError{
				Reason: "matcher is only valid on tool events (PreToolUse, PostToolUse, PostToolUseFailure)",
				Audit:  true,
			}
		}
		compiled, err := regexp.Compile(hook.Matcher)
		if err != nil {
			return &HookRegistrationError{
				Reason: "invalid matcher regex: " + err.Error(),
				Audit:  true,
			}
		}
		hook.MatcherRe = compiled
	}

	// 6. 用户钩子开关
	owner := hook.Owner
	if owner == "" {
		owner = HookOwnerDeployment
		hook.Owner = owner
	}
	if owner == HookOwnerUser && !policy.AllowUserDefined {
		return &HookRegistrationError{
			Reason: "user-defined hooks are disabled (hooks_allow_user_defined=false)",
			Audit:  true,
		}
	}

	// 7. 通过
	registry.Add(hook)
	return nil
}

// isValidHookHandler 判断处理器类型是否合法。
func isValidHookHandler(handler string) bool {
	for _, known := range HookHandlers {
		if handler == known {
			return true
		}
	}
	return false
}

// ---------- 决策提取 ----------

// ParseHookArguments 解析工具调用里的参数。
//
// 对应 _parse_arguments。字符串尝试解析成 JSON，
// **解析失败时原样返回**——半截 JSON 也是调用方给的输入，
// 丢掉会让人不知道为什么钩子看到的参数是空的。
func ParseHookArguments(toolCall map[string]any) any {
	raw, exists := toolCall["arguments"]
	if !exists {
		return nil
	}
	text, isString := raw.(string)
	if !isString {
		return raw
	}
	if parsed, ok := parseHookJSONObject(text); ok {
		return parsed
	}
	return raw
}

// HookOutcomeLabel 返回结果的标签。
//
// 对应 _outcome_label。三种：timeout / error / ok。
func HookOutcomeLabel(outcome HookOutcomeFull) string {
	if outcome.TimedOut {
		return "timeout"
	}
	if !outcome.Success {
		return "error"
	}
	return "ok"
}

// DecisionOfOutcome 从钩子输出里提取守卫决策。
//
// 对应 _decision_of。**五种情形**：
//
//  1. 钩子失败 → 无决策
//  2. 输出不是字典 → 无决策
//  3. `decision` 是 deny/block 或 `block` 为真 → 否决
//  4. `decision` 是 ask → 请求确认
//  5. 其他 → 无决策
//
// 第 3 条里 `block: true` 与 `decision: "block"` 是同义：
// 有的钩子写 `decision`，有的写布尔字段，两种都要认。
//
// 理由的取值顺序是 reason → message → 默认文案：
// 不同钩子用不同的字段名，全部认下来再兜底。
func DecisionOfOutcome(outcome HookOutcomeFull) (*HookGuardDecision, error) {
	if !outcome.Success {
		return nil, nil
	}

	output, ok := outcome.Output.(map[string]any)
	if !ok {
		return nil, nil
	}

	decision := stringValue(output["decision"])
	blockFlag, _ := output["block"].(bool)

	if decision == "deny" || decision == "block" || blockFlag {
		reason := hookOutputReason(output, "denied by hook")
		result, err := NewHookGuardDecision(reason, HookDecisionDeny)
		if err != nil {
			return nil, err
		}
		return &result, nil
	}

	if decision == HookDecisionAsk {
		reason := hookOutputReason(output, "hook requests confirmation")
		result, err := NewHookGuardDecision(reason, HookDecisionAsk)
		if err != nil {
			return nil, err
		}
		return &result, nil
	}

	return nil, nil
}

// hookOutputReason 取决策理由。
//
// 顺序：reason → message → 默认文案。
func hookOutputReason(output map[string]any, fallback string) string {
	if reason := stringValue(output["reason"]); reason != "" {
		return reason
	}
	if message := stringValue(output["message"]); message != "" {
		return message
	}
	return fallback
}

// ---------- 事件预算 ----------

// HookBudgetState 追踪一次事件触发的预算。
//
// 对应 _trigger 里的 deadline 计算。
type HookBudgetState struct {
	deadline float64
	now      func() float64
}

// NewHookBudgetState 返回一个预算追踪器。
func NewHookBudgetState(budgetSeconds float64, now func() float64) *HookBudgetState {
	if now == nil {
		now = func() float64 { return 0 }
	}
	return &HookBudgetState{
		deadline: now() + budgetSeconds,
		now:      now,
	}
}

// Remaining 返回剩余秒数。
func (b *HookBudgetState) Remaining() float64 {
	remaining := b.deadline - b.now()
	if remaining < 0 {
		return 0
	}
	return remaining
}

// Exhausted 判断预算是否耗尽。
func (b *HookBudgetState) Exhausted() bool {
	return b.Remaining() <= 0
}

// HookTimeout 计算单个钩子的超时。
//
// 对应 `min(timeout, remaining)`。**取较小值**：
// 单个钩子的超时不该超过事件剩余预算，否则它会独占全部预算。
func HookTimeout(timeout, remaining float64) float64 {
	if remaining < timeout {
		return remaining
	}
	return timeout
}

// ---------- 决策聚合 ----------

// NormalizeUserPromptDecision 把 UserPromptSubmit 上的 ask 降级为 deny。
//
// 对应 user_prompt_submit 里的判断。**这个事件上没有可确认的对象**：
// 用户刚提交提示，「询问用户」没有意义——只能否决或放行。
//
// 降级而不是忽略：忽略会让一个要求确认的钩子变成静默放行，
// 那是安全边界上的实质漏洞。
func NormalizeUserPromptDecision(decision HookGuardDecision) HookGuardDecision {
	if decision.Kind == HookDecisionAsk {
		return HookGuardDecision{
			Reason: decision.Reason + "（ask 在 UserPromptSubmit 上没有可确认的对象，按拒绝处理）",
			Kind:   HookDecisionDeny,
		}
	}
	return decision
}

// FirstGuardDecision 返回第一个有效决策。
//
// 对应 `for hook, outcome in ...: decision = _decision_of(outcome); if decision is None: continue; ... return`。
//
// **第一个命中就返回**：钩子是「先到先得」，不做多数的聚合。
// 一个钩子说不行就是不行，不需要等其余钩子表态。
func FirstGuardDecision(outcomes []HookOutcomeFull) (*HookGuardDecision, error) {
	for _, outcome := range outcomes {
		decision, err := DecisionOfOutcome(outcome)
		if err != nil {
			return nil, err
		}
		if decision != nil {
			return decision, nil
		}
	}
	return nil, nil
}

// FormatBlockedMessage 构造阻断消息。
//
// 对应 `f"blocked by {event} hook '{name}': {decision}"`。
func FormatBlockedMessage(event, hookName string, decision HookGuardDecision) string {
	return fmt.Sprintf("blocked by %s hook %q: %s", event, hookName, decision.Reason)
}

// DescribeHook 返回钩子的一行描述。
func DescribeHook(hook Hook) string {
	parts := []string{hook.Event, hook.Name}
	if hook.Owner != "" {
		parts = append(parts, hook.Owner)
	}
	if hook.Handler != "" && hook.Handler != HookHandlerPython {
		parts = append(parts, hook.Handler)
	}
	return strings.Join(parts, "/")
}
