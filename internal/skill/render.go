package skill

import (
	"fmt"
	"sort"
	"strings"
)

// 技能的类型。对应 skill/manager.py:33-39。
const (
	// SkillTypePrompt 是提示模板类型。
	SkillTypePrompt = "prompt"
	// SkillTypePython 是 Python 脚本类型。
	SkillTypePython = "python"
	// SkillTypeShell 是 shell 命令类型。
	SkillTypeShell = "shell"
	// SkillTypeHTTP 是 HTTP 请求类型。
	SkillTypeHTTP = "http"
	// SkillTypeMCP 是 MCP 工具类型。
	SkillTypeMCP = "mcp"
)

// 技能的状态。对应 skill/manager.py:42-46。
const (
	// SkillStatusActive 表示技能可用。
	SkillStatusActive = "active"
	// SkillStatusInactive 表示技能被停用。
	SkillStatusInactive = "inactive"
	// SkillStatusError 表示技能处于错误状态。
	SkillStatusError = "error"
)

// SkillDefaultMetaVersion 是技能元数据的缺省版本。
//
// **注意与 `SkillDefaultVersion` 的区别**：后者是 `0.1.0`（市场
// 定义用的），这个是 `1.0.0`（管理器内部用的）。两处不一致是
// 源实现的历史遗留，保持。
const SkillDefaultMetaVersion = "1.0.0"

// SkillDefaultShellTimeoutSeconds 是 shell 技能的缺省超时。
const SkillDefaultShellTimeoutSeconds = 120

// shellMetaChars 是 shell 命令参数里禁止出现的字符。
//
// 对应 `_SHELL_META_CHARS = r"[|&;`$()<>#\n]"`。**九个**：
//
//	|  &  ;  `  $  (  )  <  >  #  \n
//
// 参数值会被 `format()` 插进命令模板再交给 shell。任何一个
// 都足以改变命令结构：
//
//	| & ;   命令分隔与管道
//	` $     命令替换与变量展开
//	( )     子 shell
//	< >     重定向
//	#       注释（能吞掉模板的后半段）
//	\n      换行（多一条命令）
var shellMetaChars = []rune{'|', '&', ';', '`', '$', '(', ')', '<', '>', '#', '\n'}

// ---------- shell 参数校验 ----------

// SkillShellParamError 是一次 shell 参数校验的失败原因。
type SkillShellParamError struct {
	// Param 是出错的参数名。
	Param string
	// Reason 是说明。
	Reason string
}

// Error 实现 error。
func (e SkillShellParamError) Error() string {
	if e.Param == "" {
		return e.Reason
	}
	return fmt.Sprintf("%s: %s", e.Param, e.Reason)
}

// ValidateSkillShellParams 校验 shell 技能的参数。
//
// 对应 `_execute_shell_command` 里遍历 `params` 的那一段。
// **两步，顺序固定**：
//
//  1. 值**先字符串化**（非字符串用 `str()`）
//  2. 字符串化的结果**再查元字符**
//
// 顺序不能反：一个整数 `42` 字符串化后是 `"42"`，没有元字符；
// 而一个列表 `["a;b"]` 字符串化后是 `["a;b"]`（含引号与方括号）
// ——**方括号与引号不在禁止集合里**，但里面的 `;` 在。所以
// 先转换再检查能捕获「藏在容器里的元字符」。
//
// 返回归一后的字符串参数表。
func ValidateSkillShellParams(params map[string]any) (map[string]string, error) {
	safe := make(map[string]string, len(params))

	// **按键排序遍历**，让多参数出错时的报错顺序稳定
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	for _, key := range keys {
		value := skillText(params[key])
		if char, found := findShellMetaChar(value); found {
			return nil, SkillShellParamError{
				Param: key,
				Reason: fmt.Sprintf(
					"shell meta characters not allowed in parameter '%s' (found %q)",
					key, char),
			}
		}
		safe[key] = value
	}
	return safe, nil
}

// findShellMetaChar 找出字符串里的第一个 shell 元字符。
func findShellMetaChar(value string) (rune, bool) {
	for _, char := range value {
		for _, meta := range shellMetaChars {
			if char == meta {
				return char, true
			}
		}
	}
	return 0, false
}

// HasSkillShellMetaChars 判断一个值是否含 shell 元字符。
func HasSkillShellMetaChars(value string) bool {
	_, found := findShellMetaChar(value)
	return found
}

// ---------- shell 命令渲染 ----------

// RenderSkillShellCommand 渲染一条 shell 命令。
//
// 对应 `command_template.format(**safe_params)`。**与提示模板
// 的渲染有本质区别**：
//
//	prompt  → 缺失变量**保持原样**，不报错
//	command → 缺失变量**报错**
//
// 这个区别是刻意的：提示模板是给人/模型看的，留个占位符只是
// 不完美；而命令是要**执行**的，一个未替换的 `{param}` 会被
// shell 当成字面量参数传下去——那是最难排查的一类故障。
//
// `{{` 与 `}}` 分别转义成 `{` 与 `}`（Python `format` 的行为）。
func RenderSkillShellCommand(template string, params map[string]string) (string, error) {
	var builder strings.Builder
	builder.Grow(len(template) + 32)

	runes := []rune(template)
	index := 0
	for index < len(runes) {
		char := runes[index]

		// **`{{` 转义**
		if char == '{' && index+1 < len(runes) && runes[index+1] == '{' {
			builder.WriteRune('{')
			index += 2
			continue
		}
		// **`}}` 转义**
		if char == '}' && index+1 < len(runes) && runes[index+1] == '}' {
			builder.WriteRune('}')
			index += 2
			continue
		}

		if char != '{' {
			builder.WriteRune(char)
			index++
			continue
		}

		// **找闭合的 `}`**
		close := index + 1
		for close < len(runes) && runes[close] != '}' {
			close++
		}
		if close >= len(runes) {
			// **未闭合的花括号**：Python 的 format 会报错
			return "", fmt.Errorf("command template render failed: " +
				"single '{' encountered in format string")
		}

		name := string(runes[index+1 : close])
		value, exists := params[name]
		if !exists {
			return "", fmt.Errorf(
				"missing parameter in command template: '%s'", name)
		}
		builder.WriteString(value)
		index = close + 1
	}
	return builder.String(), nil
}

// ---------- 提示模板渲染 ----------

// RenderSkillPromptTemplate 渲染一个提示模板。
//
// 对应 `_render_prompt_template`。**两套变量语法，都在缺失时
// 保持原样**：
//
//	$name 或 ${name}   （Python string.Template 语法）
//	{name}             （花括号语法）
//
// 先做 `$` 替换，再做花括号替换。**顺序影响嵌套情形**：
// 一个参数值里含 `{other}` 时，第二步会把**它**也替换掉。
// 这是源实现的行为。
//
// `$$` 转义成 `$`——这是 `string.Template` 的规则，也是唯一
// 一处会「丢失字符」的地方。
func RenderSkillPromptTemplate(prompt string, params map[string]any) string {
	// **第一步：`$` 语法**
	text := renderDollarTemplate(prompt, params)

	// **第二步：`{name}` 语法**
	var builder strings.Builder
	builder.Grow(len(text) + 32)

	runes := []rune(text)
	index := 0
	for index < len(runes) {
		if runes[index] != '{' {
			builder.WriteRune(runes[index])
			index++
			continue
		}

		// **找闭合的 `}`**
		close := index + 1
		for close < len(runes) && runes[close] != '}' {
			close++
		}
		if close >= len(runes) {
			builder.WriteRune(runes[index])
			index++
			continue
		}

		name := string(runes[index+1 : close])
		// **变量名必须是标识符**
		if !isSkillVarName(name) {
			// **不是变量 → 原样保留整个 `{...}`**
			builder.WriteString(string(runes[index : close+1]))
			index = close + 1
			continue
		}
		value, exists := params[name]
		if !exists {
			// **缺失保持原样**
			builder.WriteString(string(runes[index : close+1]))
			index = close + 1
			continue
		}
		builder.WriteString(skillText(value))
		index = close + 1
	}
	return builder.String()
}

// renderDollarTemplate 处理 `$name` 与 `${name}` 语法。
//
// 对应 `string.Template.safe_substitute`。**四条规则**：
//
//	$$        → `$`
//	${name}   → 参数值（缺失保持 `${name}`）
//	$name     → 参数值（缺失保持 `$name`）
//	$ 其他    → 保持 `$` 与那个字符
func renderDollarTemplate(text string, params map[string]any) string {
	var builder strings.Builder
	builder.Grow(len(text) + 32)

	runes := []rune(text)
	index := 0
	for index < len(runes) {
		if runes[index] != '$' {
			builder.WriteRune(runes[index])
			index++
			continue
		}

		// **末尾的 `$`**
		if index+1 >= len(runes) {
			builder.WriteRune('$')
			index++
			continue
		}

		next := runes[index+1]

		// **`$$` 转义**
		if next == '$' {
			builder.WriteRune('$')
			index += 2
			continue
		}

		// **`${name}`**
		if next == '{' {
			close := index + 2
			for close < len(runes) && runes[close] != '}' {
				close++
			}
			if close >= len(runes) {
				builder.WriteRune('$')
				index++
				continue
			}
			name := string(runes[index+2 : close])
			if value, exists := params[name]; exists {
				builder.WriteString(skillText(value))
			} else {
				builder.WriteString(string(runes[index : close+1]))
			}
			index = close + 1
			continue
		}

		// **`$name`**：标识符必须紧跟
		if !isSkillVarStart(next) {
			builder.WriteRune('$')
			index++
			continue
		}
		end := index + 1
		for end < len(runes) && isSkillVarPart(runes[end]) {
			end++
		}
		name := string(runes[index+1 : end])
		if value, exists := params[name]; exists {
			builder.WriteString(skillText(value))
		} else {
			builder.WriteString(string(runes[index:end]))
		}
		index = end
	}
	return builder.String()
}

// isSkillVarStart 判断字符能否作为变量名的首字符。
func isSkillVarStart(char rune) bool {
	if char == '_' {
		return true
	}
	return (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z')
}

// isSkillVarPart 判断字符能否出现在变量名里。
func isSkillVarPart(char rune) bool {
	if isSkillVarStart(char) {
		return true
	}
	return char >= '0' && char <= '9'
}

// isSkillVarName 判断整个字符串是否是合法变量名。
//
// 对应 `_PROMPT_VAR_RE = r"\{([A-Za-z_][A-Za-z0-9_]*)\}"`。
// **非标识符的花括号块原样保留**，所以 `{a-b}`、`{1}`、`{}`
// 都不会被替换。
func isSkillVarName(name string) bool {
	if name == "" {
		return false
	}
	runes := []rune(name)
	if !isSkillVarStart(runes[0]) {
		return false
	}
	for _, char := range runes[1:] {
		if !isSkillVarPart(char) {
			return false
		}
	}
	return true
}

// ---------- 元数据 ----------

// SkillMetadata 是一条技能的管理元数据。
type SkillMetadata struct {
	SkillID      string
	Name         string
	Description  string
	Type         string
	Version      string
	Author       string
	Tags         []string
	InputSchema  map[string]any
	OutputSchema map[string]any
	Config       map[string]any
	Status       string
	CreatedAt    float64
	// **UpdatedAt 为零表示「从未更新」**，不是「1970 年」。
	UpdatedAt float64
	TenantID  int64
}

// NewSkillMetadata 构造一条技能元数据。
//
// 对应 `SkillMetadata` 的字段缺省值。**两处缺省值得注意**：
//
//	version    → 1.0.0
//	status     → active
//	created_at → 调用方传（源实现是 `time.time()`）
//	updated_at → **0**
//
// `updated_at = 0` 表示「从未更新」。设成创建时间会让「是否被
// 修改过」这个判断失效。
func NewSkillMetadata(skillID, name, description, skillType string,
	createdAt float64) SkillMetadata {
	return SkillMetadata{
		SkillID:      skillID,
		Name:         name,
		Description:  description,
		Type:         skillType,
		Version:      SkillDefaultMetaVersion,
		Tags:         []string{},
		InputSchema:  map[string]any{},
		OutputSchema: map[string]any{},
		Config:       map[string]any{},
		Status:       SkillStatusActive,
		CreatedAt:    createdAt,
		UpdatedAt:    0,
	}
}

// Dict 转成对外字典。
func (m SkillMetadata) Dict() map[string]any {
	tags := make([]any, 0, len(m.Tags))
	for _, tag := range m.Tags {
		tags = append(tags, tag)
	}
	return map[string]any{
		"skill_id":      m.SkillID,
		"name":          m.Name,
		"description":   m.Description,
		"type":          m.Type,
		"version":       m.Version,
		"author":        m.Author,
		"tags":          tags,
		"input_schema":  m.InputSchema,
		"output_schema": m.OutputSchema,
		"config":        m.Config,
		"status":        m.Status,
		"created_at":    m.CreatedAt,
		"updated_at":    m.UpdatedAt,
		"tenant_id":     m.TenantID,
	}
}

// IsKnownSkillType 判断类型是否合法。
func IsKnownSkillType(skillType string) bool {
	switch skillType {
	case SkillTypePrompt, SkillTypePython, SkillTypeShell,
		SkillTypeHTTP, SkillTypeMCP:
		return true
	default:
		return false
	}
}

// IsKnownSkillStatus 判断状态是否合法。
func IsKnownSkillStatus(status string) bool {
	switch status {
	case SkillStatusActive, SkillStatusInactive, SkillStatusError:
		return true
	default:
		return false
	}
}

// ---------- 执行结果 ----------

// SkillExecutionResult 是一次技能执行的结果。
type SkillExecutionResult struct {
	SkillID    string
	SkillName  string
	Success    bool
	Output     string
	Error      string
	DurationMS int
	Metadata   map[string]any
	TraceID    string
	TenantID   int64
}

// Dict 转成对外字典。
func (r SkillExecutionResult) Dict() map[string]any {
	metadata := r.Metadata
	if metadata == nil {
		metadata = map[string]any{}
	}
	return map[string]any{
		"skill_id":    r.SkillID,
		"skill_name":  r.SkillName,
		"success":     r.Success,
		"output":      r.Output,
		"error":       r.Error,
		"duration_ms": r.DurationMS,
		"metadata":    metadata,
		"trace_id":    r.TraceID,
		"tenant_id":   r.TenantID,
	}
}

// ResolveSkillShellSuccess 判断一次 shell 执行是否算成功。
//
// 对应：
//
//	if "error" in result: success = False
//	else:                  success = result.get("exit_code", -1) == 0
//
// **两种判据**：
//
//	结果里有 `error` 键  → 失败（不论 exit_code）
//	否则                 → `exit_code == 0`
//
// 缺 `exit_code` 时按 **-1** 处理（失败）——「不知道退出码」
// 不该被当成成功。
func ResolveSkillShellSuccess(hasErrorKey bool, exitCode *int) bool {
	if hasErrorKey {
		return false
	}
	if exitCode == nil {
		return false
	}
	return *exitCode == 0
}

// ResolveSkillShellTimeout 从配置里取超时。
//
// 对应 `int(skill_meta.config.get("timeout", 120))`。
// **缺省 120 秒**；非正数也回落到缺省——一个 0 秒超时会立刻
// 失败，那显然不是调用方想要的。
func ResolveSkillShellTimeout(config map[string]any) int {
	if config == nil {
		return SkillDefaultShellTimeoutSeconds
	}
	raw, exists := config["timeout"]
	if !exists || raw == nil {
		return SkillDefaultShellTimeoutSeconds
	}
	value := skillIntFromAny(raw)
	if value <= 0 {
		return SkillDefaultShellTimeoutSeconds
	}
	return value
}

// skillIntFromAny 把值转成整数，失败返回 0。
func skillIntFromAny(value any) int {
	switch typed := value.(type) {
	case bool:
		// **布尔不是整数**
		return 0
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case string:
		parsed, ok := parseSkillInt(strings.TrimSpace(typed))
		if !ok {
			return 0
		}
		return int(parsed)
	default:
		return 0
	}
}

// ---------- 描述 ----------

// DescribeSkillShellRender 返回 shell 渲染结果的一行描述。
//
// **不含命令内容**：那可能含用户参数。
func DescribeSkillShellRender(ok bool, errorMessage string) string {
	if !ok {
		return "skill shell: render failed (" + errorMessage + ")"
	}
	return "skill shell: rendered"
}

// DescribeSkillMetadata 返回元数据的一行描述。
func DescribeSkillMetadata(metadata SkillMetadata) string {
	return fmt.Sprintf("skill: %s type=%s status=%s v%s",
		metadata.SkillID, metadata.Type, metadata.Status, metadata.Version)
}
