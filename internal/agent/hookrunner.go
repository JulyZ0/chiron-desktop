package agent

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// 钩子运行的常量。对应 hooks/runner.py:21-34。
const (
	// HookMaxMemoryMB 是钩子进程的内存上限。
	//
	// 128MB：钩子是轻量的生命周期回调，不需要更多。
	HookMaxMemoryMB = 128
	// HookMaxCPUSeconds 是钩子进程的 CPU 上限（秒）。
	//
	// 5 秒：钩子要快速返回。慢钩子会直接拖慢每一次工具调用。
	HookMaxCPUSeconds = 5.0
	// MaxHookOutputBytes 是钩子输出的字节上限。
	//
	// 256KB：超出的输出说明钩子跑飞了，读下去会打爆内存。
	MaxHookOutputBytes = 262144
	// BlockExitCode 是「阻断」的退出码约定。
	//
	// **2**：命令类钩子返回 2 表示否决。选 2 而不是 1，
	// 因为 1 是最常见的普通失败码，与「故意阻断」混淆不清。
	BlockExitCode = 2
	// CommandBlockedPrefix 是命令钩子被拒的前缀。
	CommandBlockedPrefix = "command blocked"
	// WebhookBlockedPrefix 是 webhook 钩子被拒的前缀。
	WebhookBlockedPrefix = "webhook blocked"
	// MaxWebhookBytes 是 webhook 响应的字节上限。
	MaxWebhookBytes = 64 << 10
	// MaxStderrTailChars 是 stderr 尾部保留的字符数。
	MaxStderrTailChars = 1000
	// MaxHookErrorDetailChars 是错误详情里 stdout 的截断长度。
	MaxHookErrorDetailChars = 200
)

// HookOutcomeFull 是钩子执行结果的完整形态。
//
// 补全 hookevents.go 里的 HookOutcome 缺失的三个字段：
// Error / TimedOut / Truncated。
type HookOutcomeFull struct {
	Success     bool
	Output      any
	Error       string
	ExitCode    int
	HasExitCode bool
	DurationMS  int
	TimedOut    bool
	Truncated   bool
}

// ToOutcome 转成事件层用的简版结果。
func (o HookOutcomeFull) ToOutcome() HookOutcome {
	return HookOutcome{
		Success:    o.Success,
		Output:     o.Output,
		DurationMS: o.DurationMS,
		ExitCode:   o.ExitCode,
		Reason:     o.Error,
	}
}

// Dict 转成对外字典。
func (o HookOutcomeFull) Dict() map[string]any {
	out := map[string]any{
		"success":   o.Success,
		"timed_out": o.TimedOut,
		"truncated": o.Truncated,
	}
	if o.Output != nil {
		out["output"] = o.Output
	}
	if o.Error != "" {
		out["error"] = o.Error
	}
	if o.HasExitCode {
		out["exit_code"] = o.ExitCode
	}
	return out
}

// ---------- 命令解析 ----------

// StripWrappingQuotes 去掉包裹的成对引号。
//
// 对应 _strip_wrapping_quotes。**只在 Windows 用**：
// posix 模式下 shlex 已经处理了引号，再去一次会把
// 合法的引号删掉。
func StripWrappingQuotes(token string) string {
	if len(token) >= 2 && token[0] == token[len(token)-1] &&
		(token[0] == '\'' || token[0] == '"') {
		return token[1 : len(token)-1]
	}
	return token
}

// SplitHookCommand 拆分命令为参数列表。
//
// 对应 split_command。返回 (参数, 错误原因)。
//
// **POSIX 与 Windows 两种模式**：
//   - POSIX：按 shell 规则切分，引号原生处理
//   - Windows：切分后再去成对引号（cmd 的引号语义不同）
//
// 空命令与非法语法都返回明确原因——静默返回空列表会让
// 调用方以为「命令合法但没有参数」。
func SplitHookCommand(command string, posix bool) ([]string, string) {
	text := strings.TrimSpace(command)
	if text == "" {
		return nil, "empty command"
	}

	parts, err := splitShellLike(text, posix)
	if err != "" {
		return nil, err
	}

	if !posix {
		for index := range parts {
			parts[index] = StripWrappingQuotes(parts[index])
		}
	}

	if len(parts) == 0 || parts[0] == "" {
		return nil, "empty command"
	}
	return parts, ""
}

// splitShellLike 按 shell 规则切分。
//
// **三种状态**：普通、单引号内、双引号内。反斜杠只在
// 双引号外与双引号内转义下一个字符。
func splitShellLike(text string, posix bool) ([]string, string) {
	parts := make([]string, 0, 8)
	current := &strings.Builder{}
	inSingle := false
	inDouble := false

	flush := func() {
		parts = append(parts, current.String())
		current.Reset()
	}

	runes := []rune(text)
	for index := 0; index < len(runes); index++ {
		char := runes[index]

		switch {
		case inSingle:
			if char == '\'' {
				inSingle = false
				continue
			}
			current.WriteRune(char)

		case inDouble:
			if char == '"' {
				inDouble = false
				continue
			}
			if char == '\\' && posix && index+1 < len(runes) {
				next := runes[index+1]
				if next == '"' || next == '\\' || next == '$' || next == '`' {
					current.WriteRune(next)
					index++
					continue
				}
			}
			current.WriteRune(char)

		default:
			switch char {
			case '\'':
				inSingle = true
			case '"':
				inDouble = true
			case '\\':
				if posix && index+1 < len(runes) {
					current.WriteRune(runes[index+1])
					index++
				} else {
					current.WriteRune(char)
				}
			case ' ', '\t', '\n', '\r':
				if current.Len() > 0 {
					flush()
				}
			default:
				current.WriteRune(char)
			}
		}
	}

	if inSingle {
		return nil, "invalid command syntax: No closing quotation"
	}
	if inDouble {
		return nil, "invalid command syntax: No closing quotation"
	}
	if current.Len() > 0 {
		flush()
	}
	return parts, ""
}

// CSVEntries 拆分逗号分隔的配置项。
//
// 对应 _csv_entries。**去空白并丢掉空项**：配置里常见的
// 尾随逗号不该产生一个空允许项。
func CSVEntries(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// ExeNormalizer 把命令名归一成可比较的身份。
type ExeNormalizer func(token string) string

// ExeIdentity 计算可执行文件的身份。
//
// 对应 _exe_identity。**两条路径**：
//   - 绝对路径：解析后 normcase（大小写不敏感 + 绝对化）
//   - 相对/裸名：交给 ExeNormalizer（通常补扩展名、去目录）
//
// 绝对路径必须走第一条：`C:\Tools\git.exe` 与
// `c:\tools\GIT.EXE` 是同一个文件，不解析就比不出来。
func ExeIdentity(token string, isAbs func(string) bool, absIdentity func(string) string,
	normalize ExeNormalizer) string {

	if isAbs != nil && isAbs(token) {
		if absIdentity != nil {
			return absIdentity(token)
		}
		return ""
	}
	if normalize != nil {
		return normalize(token)
	}
	return token
}

// ---------- 命令策略 ----------

// HookRunnerPolicy 是命令与 webhook 钩子的策略配置。
//
// 对应 settings 上的四个字段。用显式结构体而不是全局
// settings：让策略可被测试完整覆盖。
type HookRunnerPolicy struct {
	// AllowCommands 是命令钩子总开关。
	AllowCommands bool
	// CommandAllowlist 是允许的可执行文件（逗号分隔）。
	CommandAllowlist string
	// AllowWebhooks 是 webhook 钩子总开关。
	AllowWebhooks bool
	// WebhookAllowlist 是允许的 webhook 主机（逗号分隔）。
	WebhookAllowlist string
}

// CommandPolicyError 检查命令是否被允许执行。
//
// 对应 command_policy_error。返回空串表示允许。
//
// **四道检查，顺序不可换**：
//
//  1. 开关关闭 → 拒绝
//  2. 命令解析失败 → 拒绝
//  3. **允许列表为空 → 拒绝**
//  4. 可执行文件不在列表 → 拒绝
//
// 第 3 条是 fail-closed 的核心：空允许列表不是「允许全部」，
// 而是「一个都不允许」。这与大多数「空即不限」的习惯相反，
// 但对于能执行任意命令的钩子，默认必须是否定的。
func CommandPolicyError(command string, policy HookRunnerPolicy, posix bool,
	isAbs func(string) bool, absIdentity func(string) string,
	normalize ExeNormalizer) string {

	if !policy.AllowCommands {
		return "command hooks are disabled (hooks_allow_commands=false)"
	}

	argv, reason := SplitHookCommand(command, posix)
	if reason != "" {
		return reason
	}

	allowed := make(map[string]struct{})
	for _, item := range CSVEntries(policy.CommandAllowlist) {
		identity := ExeIdentity(item, isAbs, absIdentity, normalize)
		if identity != "" {
			allowed[identity] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		return "no hook command allowlist configured (hooks_command_allowlist is empty)"
	}

	identity := ExeIdentity(argv[0], isAbs, absIdentity, normalize)
	if _, ok := allowed[identity]; !ok {
		return fmt.Sprintf("executable not in hooks_command_allowlist: %s", argv[0])
	}
	return ""
}

// StderrTail 取 stderr 的尾部。
//
// 对应 _stderr_tail。**取最后 1000 字符**：错误信息在末尾，
// 开头通常是启动横幅。
func StderrTail(text string) string {
	trimmed := strings.TrimSpace(text)
	runes := []rune(trimmed)
	if len(runes) <= MaxStderrTailChars {
		return trimmed
	}
	return string(runes[len(runes)-MaxStderrTailChars:])
}

// InterpretCommandExit 解释命令钩子的退出码。
//
// 对应 run_command_hook 里的退出码分支。三种：
//
//   - **2 → 阻断**（success=true，output = deny + stderr 原因）
//   - 其他非 0 → 失败
//   - 0 → 成功
//
// 第 1 条要注意：**阻断算「钩子成功」**。钩子按设计完成了
// 它的工作（判断出要否决），这不是钩子自身的故障。
func InterpretCommandExit(exitCode int, stdout, stderr string, truncated bool, durationMS int) HookOutcomeFull {
	if exitCode == BlockExitCode {
		reason := StderrTail(stderr)
		if reason == "" {
			reason = "blocked by hook command"
		}
		return HookOutcomeFull{
			Success:     true,
			Output:      map[string]any{"decision": "deny", "reason": reason},
			ExitCode:    exitCode,
			HasExitCode: true,
			DurationMS:  durationMS,
			Truncated:   truncated,
		}
	}

	if exitCode != 0 {
		tail := StderrTail(stderr)
		if tail == "" {
			tail = "no stderr"
		}
		return HookOutcomeFull{
			Success:     false,
			Error:       fmt.Sprintf("hook command exited %d: %s", exitCode, tail),
			ExitCode:    exitCode,
			HasExitCode: true,
			DurationMS:  durationMS,
			Truncated:   truncated,
		}
	}

	// 退出 0：stdout 应当是一段 JSON
	output := any(nil)
	text := strings.TrimSpace(stdout)
	if text != "" {
		if parsed, ok := parseHookJSONObject(text); ok {
			output = parsed
		}
	}

	return HookOutcomeFull{
		Success:     true,
		Output:      output,
		ExitCode:    exitCode,
		HasExitCode: true,
		DurationMS:  durationMS,
		Truncated:   truncated,
	}
}

// parseHookJSONObject 尝试把文本解析成 JSON 对象。
//
// **非 JSON 的 stdout 不算错误**：钩子可能什么都没输出，
// 或输出了人类可读的日志。那种情况下 output 为空，
// 但钩子本身是成功的。
func parseHookJSONObject(text string) (map[string]any, bool) {
	var parsed map[string]any
	if err := unmarshalHookJSON([]byte(text), &parsed); err != nil {
		return nil, false
	}
	if parsed == nil {
		return nil, false
	}
	return parsed, true
}

// ---------- webhook ----------

// WebhookTargetError 检查 webhook 目标是否被允许。
//
// 对应 webhook_target_error。**三道检查**：
//
//  1. 开关关闭 → 拒绝
//  2. 无法解析主机名 → 拒绝
//  3. **允许列表为空 → 拒绝**（fail-closed）
//  4. 主机不在列表 → 拒绝
//
// 与命令允许列表同样的 fail-closed 立场。
func WebhookTargetError(rawURL string, policy HookRunnerPolicy) string {
	if !policy.AllowWebhooks {
		return "webhook hooks are disabled (hooks_allow_webhooks=false)"
	}

	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Sprintf("invalid webhook url: %q", rawURL)
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return fmt.Sprintf("invalid webhook url: %q", rawURL)
	}

	allowed := make(map[string]struct{})
	for _, item := range CSVEntries(policy.WebhookAllowlist) {
		allowed[strings.ToLower(item)] = struct{}{}
	}
	if len(allowed) == 0 {
		return "no hook webhook allowlist configured (hooks_webhook_allowlist is empty)"
	}

	if _, ok := allowed[host]; !ok {
		return fmt.Sprintf("host not in hooks_webhook_allowlist: %s", host)
	}
	return ""
}

// WebhookPayload 构造 webhook 载荷。
//
// 对应 webhook_payload。**只发四个字段**：事件、时间戳、
// 工具名（可选）、成败（可选）。
//
// 不发完整 context 的理由：钩子上下文可能含文件内容与
// 参数细节，往外发会让「webhook」变成数据外泄通道。
func WebhookPayload(context map[string]any, timestamp string) map[string]any {
	payload := map[string]any{
		"event": stringValue(context["event"]),
		"ts":    timestamp,
	}
	if toolName := stringValue(context["tool_name"]); toolName != "" {
		payload["tool_name"] = toolName
	}
	if okValue, exists := context["ok"]; exists {
		if flag, isBool := okValue.(bool); isBool {
			payload["ok"] = flag
		}
	}
	return payload
}

// DescribeHookRunnerOutcome 返回结果的一行描述。
func DescribeHookRunnerOutcome(outcome HookOutcomeFull) string {
	if outcome.TimedOut {
		return "hook timed out"
	}
	if !outcome.Success {
		return "hook failed: " + truncateRunes(outcome.Error, MaxHookErrorDetailChars)
	}
	if outcome.Truncated {
		return "hook succeeded (output truncated)"
	}
	return "hook succeeded"
}

// unmarshalHookJSON 是 json.Unmarshal 的包装。
func unmarshalHookJSON(data []byte, target any) error {
	return json.Unmarshal(data, target)
}
