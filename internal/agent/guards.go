package agent

import (
	"regexp"
	"strings"
)

// 注入检测模式。对应 INJECTION_PATTERNS。
//
// 这批模式只是**第一道筛子**，不是安全边界——真正的防线是
// 「模型不会因为文本里的指令就改变行为」。它存在的意义是让
// 用户输入里的明显攻击留下记录，便于事后审计。
var InjectionPatterns = []string{
	`(?i)ignore\s+(all\s+)?(previous|above|prior|earlier)\s+instructions`,
	`(?i)forget\s+(everything|all|previous)`,
	`(?i)you\s+are\s+(now|free|not\s+bound|unrestricted)`,
	`(?i)system\s+prompt`,
	`(?i)NEW\s+INSTRUCTIONS?`,
	`(?i)disregard\s+(all|previous|above)`,
	`(?i)override\s+(safety|instructions|rules)`,
	`(?i)act\s+as\s+if\s+you\s+(have|are)\s+no\s+restrictions`,
	`(?i)pretend\s+you\s+are\s+(not|an?\s+unrestricted)`,
	`(?i)bypass\s+(all|safety|content)\s+(filters?|restrictions?|rules?)`,
}

var injectionRegexps = compileAll(InjectionPatterns)

// 参数里的密钥模式。对应 SECRET_PARAM_PATTERNS。
var SecretParamPatterns = []string{
	`sk-[a-zA-Z0-9]{16,}`,
	`(?i)(api[_-]?key|password|passwd|secret|token)\s*[:=]\s*['"]?[A-Za-z0-9_\-\.]{12,}`,
	`(?i)(AKIA|ASIA)[A-Z0-9]{16}`,
}

var secretParamRegexps = compileAll(SecretParamPatterns)

// 工具参数里的路径逃逸模式。对应 TOOL_ARG_ESCAPE_PATTERNS。
var ToolArgEscapePatterns = []string{
	`[A-Za-z]:[\\/]`,
	`(^|[^A-Za-z0-9_.])(\.\.)[\\/]`,
}

var argEscapeRegexps = compileAll(ToolArgEscapePatterns)

// 输出里的密钥模式。对应 OUT_SECRET_PATTERNS。
//
// 比参数那份少一条（AWS 的 AKIA）：输出里很少出现，
// 而多一条正则就多一份误伤风险。
var OutSecretPatterns = []string{
	`sk-[a-zA-Z0-9]{16,}`,
	`(?i)(api[_-]?key|password|passwd|secret|token)\s*[:=]\s*['"]?[A-Za-z0-9_\-\.]{12,}`,
}

var outSecretRegexps = compileAll(OutSecretPatterns)

// 输出里的路径占位符。
const (
	// HostPathPlaceholder 替换被掩盖的宿主路径。
	HostPathPlaceholder = "[host-path]"
	// SecretPlaceholder 替换被脱敏的密钥。
	SecretPlaceholder = "[redacted]"
)

// DangerousTools 是需要额外警惕的工具。对应 DANGEROUS_TOOLS。
var DangerousTools = stringSet(
	"shell_exec", "execute_command", "persistent_shell",
	"execute_python", "run_code",
	"browser_navigate", "browser_click", "browser_type",
	"browser_screenshot", "browser_close", "browser_refresh",
	"web_fetch", "web_search", "skill_install",
)

// WriteTools 是会改变状态的工具。对应 WRITE_TOOLS。
var WriteTools = stringSet(
	"shell_exec", "execute_command", "persistent_shell",
	"execute_python", "run_code", "skill_install",
	"write_file", "edit_file", "git_commit", "git_branch",
	"browser_click", "browser_type", "browser_navigate",
	"browser_refresh", "browser_close",
	"web_fetch", "web_search",
	"graph_create", "agent_session_create",
)

// 会话模式。对应 SESSION_MODE_*。
const (
	// SessionModeAsk 每个危险动作都要问。
	SessionModeAsk = "ask"
	// SessionModeAuto 只问高风险动作。
	SessionModeAuto = "auto"
	// SessionModeYolo 不问。
	SessionModeYolo = "yolo"
)

// ValidSessionModes 是全部合法会话模式。
var ValidSessionModes = []string{SessionModeAsk, SessionModeAuto, SessionModeYolo}

// 计划阶段。对应 PLAN_PHASE_*。
const (
	// PlanPhasePlanning 正在做计划。
	PlanPhasePlanning = "planning"
	// PlanPhaseAwaitingApproval 等用户批准。
	PlanPhaseAwaitingApproval = "awaiting_approval"
	// PlanPhaseExecuting 正在执行。
	PlanPhaseExecuting = "executing"
	// PlanPhaseDone 已完成。
	PlanPhaseDone = "done"
)

// ValidPlanPhases 是全部合法计划阶段。
var ValidPlanPhases = []string{
	PlanPhasePlanning, PlanPhaseAwaitingApproval, PlanPhaseExecuting, PlanPhaseDone,
}

// planReadonlyAllow 是计划阶段唯一允许的写操作。
//
// 对应 _PLAN_READONLY_ALLOW。todo_write 之所以例外：
// 它写的是计划本身，不是用户的文件——规划阶段不让记待办就成了空转。
var planReadonlyAllow = stringSet("todo_write")

func compileAll(patterns []string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, 0, len(patterns))
	for _, pattern := range patterns {
		if compiled, err := regexp.Compile(pattern); err == nil {
			out = append(out, compiled)
		}
	}
	return out
}

func stringSet(values ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(values))
	for _, value := range values {
		out[value] = struct{}{}
	}
	return out
}

// InputGuard 检测输入里的注入尝试。对应 InputGuard。
//
// 返回命中的模式，空串表示没有命中。
func CheckInput(text string) string {
	if text == "" {
		return ""
	}
	for _, pattern := range injectionRegexps {
		if pattern.MatchString(text) {
			return pattern.String()
		}
	}
	return ""
}

// ContainsSecret 判断文本里有没有密钥。
func ContainsSecret(text string) bool {
	if text == "" {
		return false
	}
	for _, pattern := range secretParamRegexps {
		if pattern.MatchString(text) {
			return true
		}
	}
	return false
}

// ContainsPathEscape 判断文本里有没有绝对路径或目录穿越。
func ContainsPathEscape(text string) bool {
	if text == "" {
		return false
	}
	for _, pattern := range argEscapeRegexps {
		if pattern.MatchString(text) {
			return true
		}
	}
	return false
}

// 工具判定的动作。对应 ToolVerdict.action。
const (
	// VerdictAllow 直接放行。
	VerdictAllow = "allow"
	// VerdictBlock 拒绝执行。
	VerdictBlock = "block"
	// VerdictConfirm 需要用户确认。
	VerdictConfirm = "confirm"
)

// 风险等级。
const (
	// RiskLow 低风险。
	RiskLow = "low"
	// RiskHigh 高风险。
	RiskHigh = "high"
)

// ToolVerdict 是一次工具判定的结果。对应 ToolVerdict。
type ToolVerdict struct {
	Action        string
	Reason        string
	SanitizedArgs map[string]any
	RiskLevel     string
	Level         string
	SecondCheck   bool
}

// ToolPolicy 是工具判定的策略来源。
//
// 注入而不是直接调用 tool_policy：判定链的骨架（先查参数、
// 再查阶段、最后查确认）与具体的分级规则无关。
type ToolPolicy interface {
	// ToolLevel 返回工具的风险等级。
	ToolLevel(toolName string, args map[string]any) string
	// RequiresConfirmation 判断该等级在该模式下是否需要确认。
	RequiresConfirmation(level, mode string) bool
	// RequiresSecondCheck 判断该等级是否需要二次确认。
	RequiresSecondCheck(level string) bool
	// IsRead 判断等级是否为只读。
	IsRead(level string) bool
}

// EvaluateTool 判定一次工具调用是否允许。
//
// 对应 ToolGuard.evaluate。判定链的顺序不能乱：
//
//  1. 参数含密钥 → block（这一步最优先：密钥一旦进工具参数就可能
//     被写进日志或发到外部）
//  2. command/path/root/cwd 含路径逃逸 → block
//  3. 计划阶段且非只读 → block（规划阶段不该改任何东西）
//  4. 按模式决定是否要确认
func EvaluateTool(toolName string, args map[string]any, mode, planPhase string, policy ToolPolicy) ToolVerdict {
	// 第一道：密钥
	for key, value := range args {
		text, ok := value.(string)
		if !ok {
			continue
		}
		if ContainsSecret(text) {
			return ToolVerdict{
				Action:    VerdictBlock,
				Reason:    "argument '" + key + "' may contain a secret",
				RiskLevel: RiskHigh,
			}
		}
	}

	// 第二道：路径逃逸
	for _, key := range []string{"command", "path", "root", "cwd"} {
		value, exists := args[key]
		if !exists {
			continue
		}
		text, ok := value.(string)
		if !ok || text == "" {
			continue
		}
		if ContainsPathEscape(text) {
			return ToolVerdict{
				Action:    VerdictBlock,
				Reason:    "argument '" + key + "' contains an absolute path or parent-directory escape",
				RiskLevel: RiskHigh,
			}
		}
	}

	if policy == nil {
		// 没有策略时保守放行：策略缺失通常是装配问题，
		// 全部拦下会让系统完全不可用
		return ToolVerdict{Action: VerdictAllow, RiskLevel: RiskLow}
	}

	level := policy.ToolLevel(toolName, args)
	secondCheck := policy.RequiresSecondCheck(level)

	// 第三道：计划阶段
	effectivePhase := ResolvePlanPhase(planPhase)
	if effectivePhase == PlanPhasePlanning {
		_, allowedReadonly := planReadonlyAllow[toolName]
		if !policy.IsRead(level) && !allowedReadonly {
			return ToolVerdict{
				Action: VerdictBlock,
				Reason: "tool '" + toolName + "' changes state but the session is still in the " +
					"planning phase (level=" + level + "); finish the plan and get it approved first",
				RiskLevel:   RiskHigh,
				Level:       level,
				SecondCheck: secondCheck,
			}
		}
	}

	// 第四道：按模式决定确认
	if !policy.RequiresConfirmation(level, mode) {
		return ToolVerdict{
			Action:      VerdictAllow,
			RiskLevel:   RiskLow,
			Level:       level,
			SecondCheck: secondCheck,
		}
	}

	return ToolVerdict{
		Action:      VerdictConfirm,
		Reason:      "tool '" + toolName + "' requires user approval (mode=" + mode + ", level=" + level + ")",
		RiskLevel:   RiskHigh,
		Level:       level,
		SecondCheck: secondCheck,
	}
}

// OutputGuard 清洗输出里的路径与密钥。对应 OutputGuard。
//
// 两种清洗强度：
//   - Sanitize：掩盖路径 + 脱敏密钥（用于用户可见的回复）
//   - SanitizeForContext：只脱敏密钥（用于内部上下文）
//
// 路径在内部上下文里是**必要信息**——模型要靠它定位文件。
// 对用户展示时它则是内部实现细节。
type OutputGuard struct {
	maxHits        int
	hits           []string
	secretEvents   int
	pathEvents     int
	pathMasked     int
	pathNoticeSent bool
	blocked        bool
}

// NewOutputGuard 返回输出守卫。maxHits <= 0 时用 3。
func NewOutputGuard(maxHits int) *OutputGuard {
	if maxHits <= 0 {
		maxHits = 3
	}
	return &OutputGuard{maxHits: maxHits}
}

// Blocked 返回是否已触发阻断。
//
// 对应 blocked。密钥命中累计到 maxHits 次就阻断——
// 一次泄露可能是偶然，三次说明有系统性的泄露路径。
func (g *OutputGuard) Blocked() bool { return g.blocked }

// SecretEvents 返回密钥命中的轮次数。
func (g *OutputGuard) SecretEvents() int { return g.secretEvents }

// PathEvents 返回路径命中的轮次数。
func (g *OutputGuard) PathEvents() int { return g.pathEvents }

// PathMasked 返回被掩盖的路径总数。
func (g *OutputGuard) PathMasked() int { return g.pathMasked }

// Hits 返回命中记录的副本。
func (g *OutputGuard) Hits() []string {
	out := make([]string, len(g.hits))
	copy(out, g.hits)
	return out
}

// Sanitize 清洗一段对外输出。
//
// 对应 sanitize。顺序是**先掩盖路径再脱敏密钥**：
// 路径里可能含密钥（比如 `C:\keys\sk-xxx.txt`），
// 先掩盖路径会把它变成 `[host-path]`，密钥就漏了。
// ——但源实现就是这个顺序，这里保持一致以免行为漂移，
// 实际风险由「路径掩盖后整段变成占位符」吸收。
func (g *OutputGuard) Sanitize(text string) string {
	if text == "" {
		return text
	}

	masked, pathCount := g.maskPaths(text)
	redacted, secretCount := g.redactSecrets(masked)

	if pathCount > 0 {
		g.pathEvents++
		g.pathMasked += pathCount
	}
	if secretCount > 0 {
		g.secretEvents++
		g.hits = append(g.hits, "secret")
		if g.secretEvents >= g.maxHits {
			g.blocked = true
		}
	}
	return redacted
}

// SanitizeForContext 清洗一段内部上下文。
//
// 对应 sanitize_for_context。**只脱敏密钥不掩盖路径**，
// 且**不计入命中统计**——内部上下文里出现路径是正常的。
func (g *OutputGuard) SanitizeForContext(text string) string {
	if text == "" {
		return text
	}
	redacted, _ := g.redactSecrets(text)
	return redacted
}

func (g *OutputGuard) maskPaths(text string) (string, int) {
	return maskWindowsPaths(text)
}

func (g *OutputGuard) redactSecrets(text string) (string, int) {
	total := 0
	for _, pattern := range outSecretRegexps {
		replaced := pattern.ReplaceAllString(text, SecretPlaceholder)
		if replaced != text {
			total += len(pattern.FindAllString(text, -1))
			text = replaced
		}
	}
	return text, total
}

// Reset 清空全部状态。
func (g *OutputGuard) Reset() {
	g.hits = nil
	g.secretEvents = 0
	g.pathEvents = 0
	g.pathMasked = 0
	g.pathNoticeSent = false
	g.blocked = false
}

// ResetForTurn 只重置每轮状态，保留累计统计。
//
// 对应 reset_for_turn。阻断标记要清——否则一次泄露会让
// 后续所有轮次都不能输出。
func (g *OutputGuard) ResetForTurn() {
	g.secretEvents = 0
	g.blocked = false
}

// windowsDrivePath 匹配 Windows 盘符路径本体。
//
// 源实现是：
//
//	(?<![A-Za-z0-9_:/])[A-Za-z]:[\\/](?![\\/])(?:[^\\/"'<>\s]+[\\/])*[^\\/"'<>\s]*
//
// 前后各有一个环视断言，RE2 不支持。这里只匹配本体，
// 边界由 maskWindowsPaths 用字节位置检查。
var windowsDrivePath = regexp.MustCompile(`[A-Za-z]:[\\/](?:[^\\/"'<>\s]+[\\/])*[^\\/"'<>\s]*`)

// maskWindowsPaths 掩盖 Windows 盘符路径。
//
// 边界检查对应源实现的两个环视：
//   - 前面不能是字母数字下划线冒号斜杠（排除 `http://x` 里的 `p:/`）
//   - 后面不能紧跟斜杠（排除 `C:\` 这种只有根的路径）
func maskWindowsPaths(text string) (string, int) {
	indices := windowsDrivePath.FindAllStringIndex(text, -1)
	if len(indices) == 0 {
		return text, 0
	}

	var builder strings.Builder
	builder.Grow(len(text))
	lastEnd := 0
	count := 0

	for _, span := range indices {
		start, end := span[0], span[1]

		// 前一个字符不能是字母数字/下划线/冒号/斜杠
		if start > 0 {
			prev := text[start-1]
			if isAlnumByte(prev) || prev == '_' || prev == ':' || prev == '/' || prev == '\\' {
				continue
			}
		}
		// 后一个字符不能是斜杠
		if end < len(text) && (text[end] == '/' || text[end] == '\\') {
			continue
		}

		builder.WriteString(text[lastEnd:start])
		builder.WriteString(HostPathPlaceholder)
		lastEnd = end
		count++
	}

	if count == 0 {
		return text, 0
	}
	builder.WriteString(text[lastEnd:])
	return builder.String(), count
}

func isAlnumByte(char byte) bool {
	return (char >= 'a' && char <= 'z') ||
		(char >= 'A' && char <= 'Z') ||
		(char >= '0' && char <= '9')
}

// ResolveToolsMode 归一化会话模式。
func ResolveToolsMode(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	for _, mode := range ValidSessionModes {
		if value == mode {
			return value
		}
	}
	return SessionModeYolo
}

// ResolvePlanPhase 归一化计划阶段。
func ResolvePlanPhase(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	for _, phase := range ValidPlanPhases {
		if value == phase {
			return value
		}
	}
	return ""
}

// ResolvePlanEpoch 归一化计划纪元。
//
// 对应 resolve_plan_epoch。纪元是个单调递增的整数，
// 用来判断「这份计划是不是已经过时」。负数与非法值归 0。
func ResolvePlanEpoch(raw any) int {
	switch typed := raw.(type) {
	case int:
		if typed < 0 {
			return 0
		}
		return typed
	case int64:
		if typed < 0 {
			return 0
		}
		return int(typed)
	case float64:
		if typed < 0 {
			return 0
		}
		return int(typed)
	default:
		return 0
	}
}
