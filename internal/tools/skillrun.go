package tools

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// 技能的执行类型。对应 skill.py 里 SkillType 的四个取值。
const (
	// SkillExecPrompt 表示把模板渲染后交给 LLM。
	SkillExecPrompt = "prompt"
	// SkillExecPython 表示把模板渲染后当 Python 代码跑。
	SkillExecPython = "python"
	// SkillExecShell 表示把模板渲染后当 shell 命令跑。
	SkillExecShell = "shell"
	// SkillExecHTTP 表示把模板渲染成 URL 后请求。
	SkillExecHTTP = "http"
)

// SkillExecTypes 是四种执行类型。
var SkillExecTypes = []string{SkillExecPrompt, SkillExecPython, SkillExecShell, SkillExecHTTP}

// SkillRunToolName 是执行技能的工具名。
const SkillRunToolName = "skill_run"

// 技能执行的错误消息。
const (
	// SkillNotFountTemplate 是技能不存在的消息模板。
	SkillNotFountTemplate = "Skill not found: %s"
	// SkillDisabledTemplate 是技能被禁用的消息模板。
	SkillDisabledTemplate = "Skill '%s' is disabled"
	// SkillUnsupportedTemplate 是类型不支持的消息模板。
	SkillUnsupportedTemplate = "Unsupported skill type: %s"
	// SkillExecutionFailedPrefix 是执行异常的前缀。
	SkillExecutionFailedPrefix = "skill execution failed: "
)

// SkillNotFoundMessage 构造技能不存在的错误。
func SkillNotFoundMessage(name string) string {
	return fmt.Sprintf(SkillNotFountTemplate, name)
}

// SkillDisabledMessage 构造技能被禁用的错误。
func SkillDisabledMessage(name string) string {
	return fmt.Sprintf(SkillDisabledTemplate, name)
}

// SkillUnsupportedMessage 构造类型不支持的错误。
func SkillUnsupportedMessage(execType string) string {
	return fmt.Sprintf(SkillUnsupportedTemplate, execType)
}

// IsValidSkillExecType 判断执行类型是否合法。
func IsValidSkillExecType(execType string) bool {
	for _, known := range SkillExecTypes {
		if execType == known {
			return true
		}
	}
	return false
}

// ParseSkillParams 解析技能参数。
//
// 对应 skill_run 里的参数解析。**三级回退**：
//
//  1. 字符串 → 尝试 JSON 解析
//  2. **解析失败 → `{"input": 原字符串}`**：让调用方随便传
//     一段文本也能在模板里用 `{input}` 引用
//  3. 解析结果**不是字典 → 也包成 `{"input": ...}}`**
//
// 第 2 条不是错误处理而是接口便利：技能参数最常见的就是
// 「一段文本」，不该强迫调用方包 JSON。
func ParseSkillParams(raw any) map[string]any {
	if raw == nil {
		return map[string]any{}
	}

	if text, isString := raw.(string); isString {
		var parsed map[string]any
		if err := json.Unmarshal([]byte(text), &parsed); err == nil && parsed != nil {
			return parsed
		}
		// **解析失败或解析出非对象 → 包成 input**
		if err := json.Unmarshal([]byte(text), &parsed); err != nil {
			return map[string]any{"input": text}
		}
		if parsed == nil {
			return map[string]any{"input": text}
		}
		return parsed
	}

	if object, isObject := raw.(map[string]any); isObject {
		if object == nil {
			return map[string]any{}
		}
		return object
	}

	return map[string]any{"input": raw}
}

// SkillParameter 是技能声明的参数。
type SkillParameter struct {
	Name    string
	Default any
	// HasDefault 表示声明里存在 `default` 键（即使是 null）。
	//
	// **用「键是否存在」而不是「值是否非 nil」**：Python 的
	// `"default" in p` 会让显式的 `null` 默认值也生效，
	// 转成字符串就是 `"None"`。这是源行为，保真。
	HasDefault bool
}

// RenderSkillTemplate 渲染技能模板。
//
// 对应 _render_template。**三处语义**：
//
//  1. 默认值来自参数声明，**只有 `default` 键存在时才取**
//  2. **调用参数覆盖默认值**（`merged.update(params)`）
//  3. 替换是**顺序的 `{key}` 字面替换**，不是格式化引擎
//
// 第 3 条有一个必须保真的漏洞：**顺序替换意味着后面的
// 值可以再替换前面注入进来的占位符**。如果参数 A 的值里
// 含 `{B}`，而 B 在 A 之后被处理，`{B}` 会被替换。
// 这不是我们想要的严格性，但它是源行为——改成「一遍扫描」
// 会改变可观测语义。
//
// 唯一的缓解是：键名按 map 遍历顺序，Go 需要排序才能确定。
// 源实现的 dict 顺序是插入序（声明顺序在前，调用参数在后），
// 这里按同样的两段顺序处理。
func RenderSkillTemplate(source string, params map[string]any, parameters []SkillParameter) string {
	// 1. 先按声明顺序收集默认值
	keys := make([]string, 0, len(parameters)+len(params))
	merged := make(map[string]any, len(parameters)+len(params))
	seen := make(map[string]struct{}, len(parameters)+len(params))

	for _, parameter := range parameters {
		if !parameter.HasDefault {
			continue
		}
		name := parameter.Name
		merged[name] = parameter.Default
		if _, exists := seen[name]; !exists {
			seen[name] = struct{}{}
			keys = append(keys, name)
		}
	}

	// 2. 调用参数覆盖（保持新增键的插入顺序）
	extra := make([]string, 0, len(params))
	for name := range params {
		if _, exists := seen[name]; !exists {
			extra = append(extra, name)
		}
		merged[name] = params[name]
	}
	// 新增键按名字排序，保证确定性
	sort.Strings(extra)
	keys = append(keys, extra...)

	// 3. 顺序替换
	rendered := source
	for _, name := range keys {
		if name == "" {
			continue
		}
		rendered = strings.ReplaceAll(rendered, "{"+name+"}", fmt.Sprint(merged[name]))
	}
	return rendered
}

// BuildSkillRunResult 构造成功结果。
//
// 对应 `{"output": output, "skill": name, "exec_type": skill.exec_type}`。
func BuildSkillRunResult(output, name, execType string) map[string]any {
	return map[string]any{
		"output":    output,
		"skill":     name,
		"exec_type": execType,
	}
}

// BuildSkillRunError 构造失败结果。
func BuildSkillRunError(message string) map[string]any {
	return map[string]any{"error": message}
}

// FormatSkillRunFailure 把执行异常包成结构化结果。
//
// 对应 `{"error": f"skill execution failed: {e}"}`。
//
// **异常也以结构化结果返回而不是抛出**：让模型能读到原因
// 并自纠，而不是拿到一个中断。
func FormatSkillRunFailure(cause error) string {
	if cause == nil {
		return SkillExecutionFailedPrefix
	}
	return SkillExecutionFailedPrefix + cause.Error()
}

// FormatShellSkillOutput 组装 shell 技能的输出。
//
// 对应 _run_shell_skill 的输出拼装。**三处归一**：
//   - stdout 与 stderr 都去空白
//   - stderr 加 `[stderr]` 前缀，让模型分得清来源
//   - **两者都空 → `(empty output)`**
//
// 空输出必须给占位而不是空串：空串会让上游以为调用没发生。
func FormatShellSkillOutput(stdout, stderr string) string {
	parts := make([]string, 0, 2)

	if trimmed := strings.TrimSpace(stdout); trimmed != "" {
		parts = append(parts, trimmed)
	}
	if trimmed := strings.TrimSpace(stderr); trimmed != "" {
		parts = append(parts, "[stderr] "+trimmed)
	}

	if len(parts) == 0 {
		return "(empty output)"
	}
	return strings.Join(parts, "\n")
}

// PythonSkillResult 是 Python 技能的执行结果。
type PythonSkillResult struct {
	IsError bool
	Message string
	Result  any
	Output  any
	Logs    string
}

// FormatPythonSkillOutput 组装 Python 技能的输出。
//
// 对应 _run_python_skill。**四级优先**：
//
//  1. 出错 → `error: <消息>`
//  2. `result` 非空 → 字符串化
//  3. `output` 非空 → 字符串化
//  4. 两者都空 → 用 `logs`，再空则 `(no output)`
//
// 第 4 条是「脚本只打了日志没返回值」的场景：
// 日志本身就是用户想看的东西。
func FormatPythonSkillOutput(result PythonSkillResult) string {
	if result.IsError {
		message := result.Message
		if message == "" {
			message = "execution failed"
		}
		return "error: " + message
	}

	value := result.Result
	if value == nil || isEmptySkillValue(value) {
		value = result.Output
	}
	if value != nil && !isEmptySkillValue(value) {
		return fmt.Sprint(value)
	}

	if logs := strings.TrimSpace(result.Logs); logs != "" {
		return logs
	}
	return "(no output)"
}

// isEmptySkillValue 判断值是否算「空」。
//
// 对应 `value is None or value == ""`。**只判 nil 与空串**：
// `0` 与 `false` 都是有效输出，不该被日志顶掉。
func isEmptySkillValue(value any) bool {
	if value == nil {
		return true
	}
	if text, ok := value.(string); ok {
		return text == ""
	}
	return false
}

// DescribeSkillRun 返回执行结果的一行描述。
func DescribeSkillRun(name, execType string, output string) string {
	return fmt.Sprintf("skill %q (%s): %d chars", name, execType, len([]rune(output)))
}
