package subagent

import (
	"fmt"
	"sort"
	"strings"
)

// 子 Agent 目标注册表的常量。对应 subagent/registry_targets.py:11 与 target.py。
const (
	// SubagentTargetPrefixProfile 是 Profile 目标前缀。
	SubagentTargetPrefixProfile = "profile"
	// SubagentTargetPrefixSkill 是 Skill 目标前缀。
	SubagentTargetPrefixSkill = "skill"
	// SubagentTargetPrefixRemote 是远程目标前缀。
	SubagentTargetPrefixRemote = "remote"
	// SubagentTargetSpecSeparator 是 spec 里前缀与引用的分隔符。
	SubagentTargetSpecSeparator = ":"
	// SubagentAllowedSpecsNone 是「没有可用前缀」时的占位。
	SubagentAllowedSpecsNone = "(none)"
	// SubagentAllowedSpecsJoiner 是 allowed_specs 的连接符。
	SubagentAllowedSpecsJoiner = " | "
	// SubagentDefaultRunStatus 是 payload 缺状态时的默认值。
	SubagentDefaultRunStatus = "completed"
)

// SubagentBuiltinTargetPrefixes 是允许注册的目标前缀。
//
// **只有三个**：`profile` / `skill` / `remote`。
//
// 目标类型能决定「如何执行一次委派」，第三方插件不该能注册
// 新的目标类型——那等于让它绕过委派的策略与沙箱。
var SubagentBuiltinTargetPrefixes = map[string]struct{}{
	SubagentTargetPrefixProfile: {},
	SubagentTargetPrefixSkill:   {},
	SubagentTargetPrefixRemote:  {},
}

// ---------- spec 解析 ----------

// SubagentTargetSpec 是解析后的目标声明。
type SubagentTargetSpec struct {
	// Prefix 是前缀（已小写去空白）。
	Prefix string
	// Ref 是引用（已去空白）。
	Ref string
	// HasColon 表示原串里有冒号。
	HasColon bool
}

// IsValid 判断 spec 是否有前缀。
func (s SubagentTargetSpec) IsValid() bool { return s.Prefix != "" }

// ParseSubagentTargetSpec 解析 `prefix:ref` 形式的目标声明。
//
// 对应 `parse_target_spec`。**三条规则**：
//
//  1. 空串 → `("", "")`
//  2. **没有冒号 → `("", 整串)`** —— 前缀为空但保留原文，
//     让上层能把它当成「不是一个合法 spec」而不是「未知前缀」
//  3. 有冒号 → 前缀小写去空白，引用去空白
//
// **只按第一个冒号切分**：`profile:a:b` 的引用是 `a:b`。
// 按全部冒号切会让带冒号的 profile 名（如 `team:backend`）失效。
func ParseSubagentTargetSpec(spec string) SubagentTargetSpec {
	text := strings.TrimSpace(spec)
	if text == "" {
		return SubagentTargetSpec{}
	}

	index := strings.Index(text, SubagentTargetSpecSeparator)
	if index < 0 {
		return SubagentTargetSpec{Ref: text}
	}
	return SubagentTargetSpec{
		Prefix:   strings.ToLower(strings.TrimSpace(text[:index])),
		Ref:      strings.TrimSpace(text[index+1:]),
		HasColon: true,
	}
}

// ---------- 目标接口 ----------

// SubagentContext 是一次委派的上下文。
type SubagentContext struct {
	Task      string
	TenantID  int64
	UserID    string
	SessionID string
	Depth     int
	Mode      string
	// RunChild 是跑子 Agent 的回调（可为空）。
	RunChild func(task, profileRef string) (SubagentRunResult, error)
	Args     map[string]any
}

// SubagentTarget 是一个可委派的目标。
type SubagentTarget interface {
	// TargetName 返回目标的全名（`prefix:ref`）。
	TargetName() string
	// TargetDescription 返回一句话说明。
	TargetDescription() string
}

// SubagentTargetFactory 按引用构造目标。
type SubagentTargetFactory func(ref string) SubagentTarget

// ---------- 注册表 ----------

// SubagentTargetRegistry 是目标工厂的注册表。
type SubagentTargetRegistry struct {
	factories map[string]SubagentTargetFactory
}

// NewSubagentTargetRegistry 返回一个空注册表。
func NewSubagentTargetRegistry() *SubagentTargetRegistry {
	return &SubagentTargetRegistry{factories: map[string]SubagentTargetFactory{}}
}

// Register 注册一个目标工厂。
//
// 对应 `register`。**两道拒绝，缺一不可**：
//
//  1. 前缀**不在三个白名单里** → 拒绝
//  2. **`builtin` 为假** → 拒绝（即使前缀合法）
//
// 第 2 道是关键：白名单只说明「这是个内置类型名」，`builtin`
// 才说明「这次注册来自内置代码」。第三方代码写
// `register("skill", factory)` 会被第 2 道挡下——否则它就能
// 用一个合法的名字覆盖内置实现。
//
// 返回 false 表示被拒（不报错：注册是模块初始化路径，
// 抛异常会让整个包加载失败）。
func (r *SubagentTargetRegistry) Register(prefix string,
	factory SubagentTargetFactory, builtin bool) bool {

	key := strings.ToLower(strings.TrimSpace(prefix))
	if _, known := SubagentBuiltinTargetPrefixes[key]; !known {
		return false
	}
	if !builtin {
		return false
	}
	r.factories[key] = factory
	return true
}

// Prefixes 返回已注册的前缀（**已排序**）。
//
// 排序让 `AllowedSpecs()` 的输出稳定可测。
func (r *SubagentTargetRegistry) Prefixes() []string {
	out := make([]string, 0, len(r.factories))
	for prefix := range r.factories {
		out = append(out, prefix)
	}
	sort.Strings(out)
	return out
}

// AllowedSpecs 返回可用 spec 的一行说明。
//
// 对应 `allowed_specs`。**空表给 `(none)`**：
// 空串在错误消息里看起来像「消息被截断了」。
func (r *SubagentTargetRegistry) AllowedSpecs() string {
	prefixes := r.Prefixes()
	if len(prefixes) == 0 {
		return SubagentAllowedSpecsNone
	}
	parts := make([]string, 0, len(prefixes))
	for _, prefix := range prefixes {
		parts = append(parts, prefix+":<ref>")
	}
	return strings.Join(parts, SubagentAllowedSpecsJoiner)
}

// SubagentTargetResolution 是一次解析的结果。
type SubagentTargetResolution struct {
	// Target 非空表示解析成功。
	Target SubagentTarget
	// Error 非空表示失败（给用户看的一句话）。
	Error string
	// Spec 是原始的 spec。
	Spec string
	// Prefix / Ref 是解析出的部分。
	Prefix string
	Ref    string
}

// OK 判断是否解析成功。
func (r SubagentTargetResolution) OK() bool { return r.Error == "" && r.Target != nil }

// Resolve 把一个 spec 解析成目标。
//
// 对应 `resolve`。**四道，顺序决定消息质量**：
//
//  1. **无前缀** → `invalid target '<spec>': expected '<prefix>:<ref>'`
//  2. **前缀未注册** → `unknown target prefix '<p>'`
//  3. **引用为空** → `target '<spec>' is missing its reference`
//  4. 通过 → 调工厂
//
// 第 3 道放在最后：`profile:` 这种写法要先确认 `profile` 是
// 已知前缀，否则报「未知前缀」比报「缺引用」更贴切——用户
// 可能是拼错了前缀而不是忘了引用。
//
// **错误用字符串返回而不是 error**：调用方要把这句话直接交给
// 父模型，一个 Go error 会被包成 `something failed: ...`，
// 读起来像系统故障而不是用法提示。
//
// 每种错误都附上 `allowed: ...`，让用户当场知道能用什么。
func (r *SubagentTargetRegistry) Resolve(spec string) SubagentTargetResolution {
	parsed := ParseSubagentTargetSpec(spec)
	resolution := SubagentTargetResolution{Spec: spec, Prefix: parsed.Prefix, Ref: parsed.Ref}

	if parsed.Prefix == "" {
		resolution.Error = fmt.Sprintf(
			"invalid target '%s': expected '<prefix>:<ref>' (allowed: %s)",
			spec, r.AllowedSpecs())
		return resolution
	}

	factory, known := r.factories[parsed.Prefix]
	if !known {
		resolution.Error = fmt.Sprintf("unknown target prefix '%s' (allowed: %s)",
			parsed.Prefix, r.AllowedSpecs())
		return resolution
	}

	if parsed.Ref == "" {
		resolution.Error = fmt.Sprintf(
			"target '%s' is missing its reference (expected '%s:<ref>')",
			spec, parsed.Prefix)
		return resolution
	}

	resolution.Target = factory(parsed.Ref)
	return resolution
}

// ---------- 两个内置目标 ----------

// SubagentProfileTarget 委派给一个 Profile 定义的子 Agent。
type SubagentProfileTarget struct {
	Ref string
}

// TargetName 返回目标全名。
func (t SubagentProfileTarget) TargetName() string {
	return SubagentTargetPrefixProfile + SubagentTargetSpecSeparator + t.Ref
}

// TargetDescription 返回说明。
func (t SubagentProfileTarget) TargetDescription() string {
	return "Delegate to a Profile-defined sub-agent (same path as profile=<ref>)"
}

// SubagentSkillTarget 把一个已安装 skill 当子 Agent 跑。
type SubagentSkillTarget struct {
	SkillName string
}

// TargetName 返回目标全名。
func (t SubagentSkillTarget) TargetName() string {
	return SubagentTargetPrefixSkill + SubagentTargetSpecSeparator + t.SkillName
}

// TargetDescription 返回说明。
func (t SubagentSkillTarget) TargetDescription() string {
	return "Run an installed skill as a sub-agent (prompt/python/shell/http)"
}

// BuildSkillTargetArgs 构造传给 skill 的参数。
//
// 对应 `params.setdefault("input", task)`。**已存在则不覆盖**：
//
//	调用方显式传了 `input` 说明它想自己控制那个字段（比如把
//	任务描述裁剪过）。覆盖它会让委派丢失调用方的意图。
func BuildSkillTargetArgs(args map[string]any, task string) map[string]any {
	out := make(map[string]any, len(args)+1)
	for key, value := range args {
		out[key] = value
	}
	if _, exists := out["input"]; !exists {
		out["input"] = task
	}
	return out
}

// ---------- payload 还原 ----------

// SubagentPayloadUsage 是 payload 里的用量字段。
type SubagentPayloadUsage struct {
	InputTokens  int
	OutputTokens int
	Steps        int
}

// BuildSubagentResultFromPayload 从 payload 还原一个结果。
//
// 对应 `result_from_payload`。**run_id 的三处回退**：
//
//	`result_ref` → `run_id` → 新生成
//
// `result_ref` 优先：它是跨进程引用（远程目标返回的），
// 而 `run_id` 可能是本地占位值。
//
// 其余字段都有兜底：`usage` 非对象时当空对象，数值缺失当 0。
// **payload 是外部输入**（可能来自远程服务），任何字段都可能
// 缺失或类型错误，但它不该让结果构造失败——那会让一次成功的
// 远程委派变成错误。
func BuildSubagentResultFromPayload(payload map[string]any,
	newRunID func() string) SubagentRunResult {

	usage := SubagentPayloadUsage{}
	if rawUsage, ok := payload["usage"].(map[string]any); ok {
		usage = SubagentPayloadUsage{
			InputTokens:  coerceSuspendIntValue(rawUsage["input_tokens"]),
			OutputTokens: coerceSuspendIntValue(rawUsage["output_tokens"]),
			Steps:        coerceSuspendIntValue(rawUsage["steps"]),
		}
	}

	runID := firstNonEmptyString(
		suspendStringField(payload, "result_ref"),
		suspendStringField(payload, "run_id"),
	)
	if runID == "" && newRunID != nil {
		runID = newRunID()
	}

	status := suspendStringField(payload, "status")
	if status == "" {
		status = SubagentDefaultRunStatus
	}

	return SubagentRunResult{
		RunID:        runID,
		Status:       status,
		Output:       suspendStringField(payload, "output"),
		Summary:      suspendStringField(payload, "summary"),
		InputTokens:  usage.InputTokens,
		OutputTokens: usage.OutputTokens,
		Steps:        usage.Steps,
		Truncated:    suspendBoolField(payload, "truncated"),
		Error:        suspendStringField(payload, "error"),
		Profile:      suspendStringField(payload, "profile"),
	}
}

// suspendStringField 取字符串字段。
func suspendStringField(payload map[string]any, name string) string {
	if value, ok := payload[name].(string); ok {
		return value
	}
	return ""
}

// suspendBoolField 取布尔字段。
func suspendBoolField(payload map[string]any, name string) bool {
	if value, ok := payload[name].(bool); ok {
		return value
	}
	return false
}

// coerceSuspendIntValue 把值转成 int。
func coerceSuspendIntValue(value any) int {
	if parsed, ok := coerceSuspendInt(value); ok {
		return parsed
	}
	if asFloat, ok := coerceSuspendFloat(value); ok {
		return int(asFloat)
	}
	return 0
}

// firstNonEmptyString 返回第一个非空串。
func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// ShouldWrapSubagentOutput 判断是否要包装输出。
//
// 对应 `_wrap_result(...) if output else ""`。**空输出不包装**：
//
//	包装会生成一段带 run_id 的结构化文本，而一段「什么都没有」
//	的结构化文本比空串更糟——它让下游以为真有输出。
func ShouldWrapSubagentOutput(output string) bool {
	return output != ""
}

// DescribeSubagentTargetResolution 返回解析结果的一行描述。
func DescribeSubagentTargetResolution(resolution SubagentTargetResolution) string {
	if resolution.OK() {
		return "subagent target: " + resolution.Target.TargetName()
	}
	return "subagent target: error (" + resolution.Error + ")"
}

// DescribeSubagentTargetRegistry 返回注册表的一行描述。
func DescribeSubagentTargetRegistry(registry *SubagentTargetRegistry) string {
	if registry == nil {
		return "subagent target registry: none"
	}
	return fmt.Sprintf("subagent target registry: %d prefix(es) [%s]",
		len(registry.factories), registry.AllowedSpecs())
}
