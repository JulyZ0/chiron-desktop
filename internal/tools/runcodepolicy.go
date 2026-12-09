package tools

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// run_code 的常量。对应 tools/run_code.py:33-34 / 542 / 558。
const (
	// RunCodeDefaultTimeoutSeconds 是默认超时。
	RunCodeDefaultTimeoutSeconds = 60
	// RunCodeMaxLogChars 是日志的字符上限。
	RunCodeMaxLogChars = 20_000
	// RunCodeMinTimeoutSeconds 是超时的下界。
	//
	// **1 秒**：0 或负数会让子进程立刻被杀，程序一行都跑不到。
	RunCodeMinTimeoutSeconds = 1
	// RunCodeMaxTimeoutSeconds 是超时的上界。
	//
	// **300 秒**（5 分钟）：再长的话调用方早就超时了，
	// 子进程只会变成孤儿。
	RunCodeMaxTimeoutSeconds = 300
	// RunCodeAuditReasonMaxChars 是审计原因的长度上限。
	RunCodeAuditReasonMaxChars = 200
	// RunCodeToolCallErrorPrefix 是嵌套调用错误的格式前缀。
	RunCodeToolCallErrorPrefix = "ToolCallError"
	// RunCodeSandboxUnavailableMessage 是沙箱不可用时的拒绝消息。
	//
	// **句子里的「refusing to run in host process」是核心**：
	// 沙箱失败时宁可不跑，也不退回宿主进程——那会让隔离
	// 完全失效，而用户以为程序还在沙箱里。
	RunCodeSandboxUnavailableMessage = "run_code sandbox subprocess unavailable; " +
		"refusing to run in host process"
	// RunCodeSandboxUnavailableReason 是审计里记录的原因。
	RunCodeSandboxUnavailableReason = "sandbox subprocess unavailable"
	// RunCodeCodeRequiredMessage 是代码为空时的错误。
	RunCodeCodeRequiredMessage = "code is required"
	// RunCodeUnserializablePlaceholder 是结果无法序列化时的占位。
	//
	// **不用 fmt.Sprint 兜底**：那个函数对循环引用的 map/slice
	// 不做环检测，会一路递归到栈溢出——而栈溢出
	// 是进程级崩溃，比丢一个结果严重得多。
	RunCodeUnserializablePlaceholder = "[result is not JSON-serializable]"
	// RunCodeReaderExitSleepSeconds 是进程退出后补读尾巴前的等待。
	RunCodeReaderExitSleepSeconds = 0.05
	// RunCodeReaderPollSleepSeconds 是未退出时的轮询间隔。
	RunCodeReaderPollSleepSeconds = 0.01
)

// 执行审计的结果码。
const (
	// RunCodeOutcomeOK 表示成功。
	RunCodeOutcomeOK = "ok"
	// RunCodeOutcomeError 表示失败。
	RunCodeOutcomeError = "error"
)

// ---------- 嵌套调用错误 ----------

// ToolCallError 是程序内一次嵌套工具调用的失败。
//
// 对应 `ToolCallError`。**把工具名单独带出来**：程序里能
// `except ToolCallError as e` 然后看 `e.tool_name` 决定
// 要不要换一个工具重试。
type ToolCallError struct {
	ToolName string
	Message  string
}

// Error 实现 error。
func (e ToolCallError) Error() string {
	return RunCodeToolCallErrorPrefix + "(" + e.ToolName + "): " + e.Message
}

// ---------- SDK 参数归一 ----------

// NormalizeSDKToolArgs 归一一次嵌套调用的参数。
//
// 对应 `_make_tool` 里的参数选择：
//
//	if len(args) == 1 and isinstance(args[0], dict) and not kwargs:
//	    params = args[0]
//	else:
//	    params = kwargs
//
// **只有一个 dict 位置参数且没有关键字参数时才用那个 dict**。
// 其余情况一律用关键字参数——多个位置参数或与 kwargs 混用
// 时那些位置参数会被丢弃，因为它们没有名字可以对上。
func NormalizeSDKToolArgs(args []any, kwargs map[string]any) map[string]any {
	if len(args) == 1 && len(kwargs) == 0 {
		if dict, ok := args[0].(map[string]any); ok {
			return dict
		}
	}
	if kwargs == nil {
		return map[string]any{}
	}
	return kwargs
}

// ---------- SDK 说明文本 ----------

// BuildSDKUsageText 构造 SDK 的使用说明。
//
// 对应 `sdk_usage_text`。**工具名排序**：说明文本会被模型读到，
// 顺序不稳定会让同一份提示在不同进程里字节不同，从而打掉
// 提示缓存的命中。
func BuildSDKUsageText(toolNames []string) string {
	sorted := make([]string, len(toolNames))
	copy(sorted, toolNames)
	sort.Strings(sorted)

	return "In the run_code program, a `tools` namespace is available: " +
		"each scoped tool is an async callable, e.g. " +
		"`result = await tools.read_file(path='src/main.py')` or " +
		"`result = await tools.grep_files(pattern='import', path='src')`. " +
		"Tool failures raise ToolCallError(name, message). " +
		"Return a JSON-serializable value from the program; captured stdout " +
		"appears in logs. Only explicitly scoped capabilities are injected — " +
		"calls to anything else are refused (and audited). Available tools: " +
		strings.Join(sorted, ", ")
}

// ---------- 结果渲染 ----------

// RenderRunCodeResult 把一个程序返回值渲染成可序列化的形式。
//
// 对应 `_render_result`。**四类直通**：nil / string / number / bool。
// 其余走一次 JSON 往返：
//
//	json.dumps(value, ensure_ascii=False, default=str,
//	           check_circular=True, indent=None)
//	json.loads(...)
//
// 目的有三：
//
//  1. **验证可序列化** —— 不可序列化的返回值会让整个工具的
//     回传失败，而模型看不到任何结果
//  2. `default=str` 把未知类型转成字符串（而不是报错）
//  3. **`check_circular=True` 检测循环引用**，否则会无限递归
//
// 往返失败才退回 `str(value)`——那也是「总比什么都没有好」。
func RenderRunCodeResult(value any) any {
	switch typed := value.(type) {
	case nil:
		return nil
	case string:
		return typed
	case bool:
		return typed
	case int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64:
		return typed
	}

	encoded, err := json.Marshal(value)
	if err != nil {
		return RunCodeUnserializablePlaceholder
	}
	var decoded any
	if decodeErr := json.Unmarshal(encoded, &decoded); decodeErr != nil {
		return RunCodeUnserializablePlaceholder
	}
	return decoded
}

// ---------- 流读取 ----------

// RunCodeStreamLine 是一次流读取的结果。
type RunCodeStreamLine struct {
	// Line 是取到的内容（可能不含换行，表示是尾巴）。
	Line string
	// Done 表示流已结束。
	Done bool
	// NeedSleep 表示本次没取到东西，调用方应睡一会再试。
	NeedSleep bool
	// SleepSeconds 是建议的等待时长。
	SleepSeconds float64
}

// ReadRunCodeStreamLine 从缓冲区里切出一行。
//
// 对应 `_RestrictedStdout.readline` 与 `_RestrictedStderr.__iter__`
// 的共同逻辑。**三段**：
//
//  1. 缓冲区里有 `\n` → 切出到换行为止
//  2. 没有 → 调 `take` 追加；取到就继续找
//  3. **进程已退出** → 先睡 0.05 秒再取一次尾巴
//
// 第 3 步的补读是关键：进程刚退出时管道里可能还有未读数据。
// 不补读的话，程序崩溃前最后几行日志会丢——而那几行恰恰是
// 最需要看的。
//
// 补读之后仍有剩余缓冲 → 把剩余当成最后一行返回（**没有换行**，
// 所以调用方要能处理不完整行）。
func ReadRunCodeStreamLine(buffer string, take func() string,
	exited bool) (newBuffer string, result RunCodeStreamLine) {

	// 1. 缓冲区里有换行
	if index := strings.Index(buffer, "\n"); index >= 0 {
		return buffer[index+1:], RunCodeStreamLine{Line: buffer[:index+1]}
	}

	// 2. 追加
	if take != nil {
		if chunk := take(); chunk != "" {
			return buffer + chunk, RunCodeStreamLine{NeedSleep: false}
		}
	}

	// 3. **进程未退出 → 睡一会再试**
	if !exited {
		return buffer, RunCodeStreamLine{
			NeedSleep: true, SleepSeconds: RunCodeReaderPollSleepSeconds,
		}
	}

	// **已退出 → 先补读一次**
	if take != nil {
		if tail := take(); tail != "" {
			return buffer + tail, RunCodeStreamLine{}
		}
	}

	// 剩余缓冲当最后一行
	if buffer != "" {
		return "", RunCodeStreamLine{Line: buffer, Done: true}
	}
	return "", RunCodeStreamLine{Done: true}
}

// ---------- 超时 ----------

// ClampRunCodeTimeout 把超时钳制到合法范围。
//
// 对应 `max(1, min(timeout, 300))`。**下界 1 上界 300**：
//
//   - 0 或负数会让子进程立刻被杀，程序一行都跑不到
//   - 超过 300 秒的话调用方早就超时了，子进程只会变成孤儿
//
// **浮点输入先按 int 语义处理**：Python 里 `timeout` 标注为 int，
// 但 `min(0.5, 300)` 得 0.5、`max(1, 0.5)` 得 1，所以 0.5 → 1。
func ClampRunCodeTimeout(timeout int) int {
	if timeout < RunCodeMinTimeoutSeconds {
		return RunCodeMinTimeoutSeconds
	}
	if timeout > RunCodeMaxTimeoutSeconds {
		return RunCodeMaxTimeoutSeconds
	}
	return timeout
}

// ---------- 执行审计 ----------

// RunCodeAuditEntry 是一次 run_code 的审计记录。
type RunCodeAuditEntry struct {
	Tool       string
	Command    string
	Outcome    string
	Reason     string
	DurationMS int
}

// ClassifyRunCodeOutcome 判定一次执行的审计结果。
//
// 对应 `run_code` 里的三支判定。**三支，顺序固定**：
//
//  1. `result == nil` → 错误，原因 `sandbox subprocess unavailable`
//  2. `result.isError` → 错误，原因取 `message[:200]`
//  3. 否则 → 成功，无原因
//
// 第 2 支里的 `[:200] or None`：截断后为空则用**空串**表示
// 「无原因」，而不是把空串塞进审计——空串与「没有原因」
// 在审计报表里应该长得一样。
func ClassifyRunCodeOutcome(result *RunCodeSubprocessResult) RunCodeAuditEntry {
	if result == nil {
		return RunCodeAuditEntry{
			Tool:    "run_code",
			Outcome: RunCodeOutcomeError,
			Reason:  RunCodeSandboxUnavailableReason,
		}
	}
	if result.IsError {
		return RunCodeAuditEntry{
			Tool:    "run_code",
			Outcome: RunCodeOutcomeError,
			Reason:  truncateRunCodeReason(result.Message),
		}
	}
	return RunCodeAuditEntry{Tool: "run_code", Outcome: RunCodeOutcomeOK}
}

// truncateRunCodeReason 截断审计原因并按字符计数。
func truncateRunCodeReason(message string) string {
	runes := []rune(message)
	if len(runes) <= RunCodeAuditReasonMaxChars {
		return message
	}
	return string(runes[:RunCodeAuditReasonMaxChars])
}

// RunCodeSubprocessResult 是子进程的执行结果。
type RunCodeSubprocessResult struct {
	IsError bool
	Message string
	Logs    string
	// 附加字段：程序返回值（已渲染）。
	Result any
}

// UnavailableRunCodeResult 返回沙箱不可用时的结果。
//
// 对应 `run_code` 末尾的兜底返回。**`isError: true` 且
// 消息里写明「拒绝在宿主进程运行」**：这不是「暂时不可用，
// 稍后重试」，而是「这个环境跑不了，别指望它降级」。
func UnavailableRunCodeResult() RunCodeSubprocessResult {
	return RunCodeSubprocessResult{
		IsError: true,
		Message: RunCodeSandboxUnavailableMessage,
		Logs:    "",
	}
}

// FinalizeRunCodeResult 返回该交给调用方的结果。
//
// 对应 `if result is not None: return result; return {...}`。
// **永不返回 nil**：nil 会让工具回传层拿到空值。
func FinalizeRunCodeResult(result *RunCodeSubprocessResult) RunCodeSubprocessResult {
	if result != nil {
		return *result
	}
	return UnavailableRunCodeResult()
}

// ValidateRunCodeInput 校验 run_code 的输入。
//
// 对应开头的 `if not code.strip(): return {"error": ...}`。
// **空白也算空**：一串空格或换行跑不出任何东西，
// 让它进沙箱只会白起一个进程。
func ValidateRunCodeInput(code string) error {
	if strings.TrimSpace(code) == "" {
		return BrowserArgError(RunCodeCodeRequiredMessage)
	}
	return nil
}

// ---------- 日志截断 ----------

// TruncateRunCodeLogs 截断日志到上限。
//
// **保留头部**：日志的开头是程序的启动信息与第一个输出，
// 那通常比结尾更能说明发生了什么。结尾的堆栈还有
// `message` 字段单独承载。
func TruncateRunCodeLogs(logs string) string {
	runes := []rune(logs)
	if len(runes) <= RunCodeMaxLogChars {
		return logs
	}
	return string(runes[:RunCodeMaxLogChars]) + fmt.Sprintf(
		"\n[... log truncated at %d chars, original %d]", RunCodeMaxLogChars, len(runes))
}

// ---------- 描述 ----------

// DescribeRunCodeAudit 返回审计记录的一行描述。
func DescribeRunCodeAudit(entry RunCodeAuditEntry) string {
	reason := entry.Reason
	if reason == "" {
		reason = "-"
	}
	return fmt.Sprintf("run_code: outcome=%s duration=%dms reason=%s",
		entry.Outcome, entry.DurationMS, reason)
}

// DescribeRunCodeTimeout 返回超时配置的一行描述。
func DescribeRunCodeTimeout(requested, applied int) string {
	note := ""
	if requested != applied {
		note = " (clamped)"
	}
	return fmt.Sprintf("run_code timeout: requested=%ds applied=%ds%s",
		requested, applied, note)
}
