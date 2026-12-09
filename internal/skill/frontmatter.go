package skill

import (
	"fmt"
	"strconv"
	"strings"
)

// SKILL.md 的常量。对应 skill/skillmd.py:14-22。
const (
	// SkillMdMaxDescriptionChars 是描述的长度上限。
	SkillMdMaxDescriptionChars = 1024
	// SkillMdMaxCompatibilityChars 是兼容性声明的长度上限。
	SkillMdMaxCompatibilityChars = 500
	// SkillMdMaxFileBytes 是单个附件的大小上限。
	//
	// **10 MiB**：附件是脚本与示例数据，十兆足够。更大的文件
	// 该由市场分发而不是塞进技能包。
	SkillMdMaxFileBytes = 10 * 1024 * 1024
	// SkillMdFrontmatterDelim 是 frontmatter 的分隔行。
	SkillMdFrontmatterDelim = "---"
	// SkillMdBuiltinEnv 是内置技能根目录的环境变量名。
	SkillMdBuiltinEnv = "CHIRON_BUILTIN_SKILLS_PATH"
)

// SkillMdError 是 SKILL.md 解析失败的原因。
type SkillMdError struct {
	Message string
}

// Error 实现 error。
func (e SkillMdError) Error() string { return e.Message }

// newSkillMdError 构造一个解析错误。
func newSkillMdError(format string, args ...any) SkillMdError {
	return SkillMdError{Message: fmt.Sprintf(format, args...)}
}

// ---------- 顶层解析 ----------

// ParseFrontmatter 把一份 SKILL.md 拆成 frontmatter 与正文。
//
// 对应 `parse_frontmatter`。**三步**：
//
//  1. **统一换行**：`\r\n` 与 `\r` 都变 `\n`
//  2. 首行 strip 后必须是 `---`
//  3. 找第二处 `---`；找不到就报错
//
// 换行统一放在最前面：Windows 上编辑过的文件会混着两种换行，
// 而不统一的话「按 `\n` 切分」会把 `\r` 留在行尾——于是
// `lines[0].strip() != "---"` 的判断会通过，但 key 里带着 `\r`。
//
// 正文的 `lstrip("\n")` 去掉**开头**的空行（首行标题与分隔符之间
// 常有一个空行），但保留正文内部的换行结构。
func ParseFrontmatter(text string) (map[string]any, string, error) {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	lines := strings.Split(normalized, "\n")

	// **首行必须是分隔符**
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != SkillMdFrontmatterDelim {
		return nil, "", newSkillMdError(
			"frontmatter must start with '---' on the first line")
	}

	// **找闭合分隔符**
	end := -1
	for index := 1; index < len(lines); index++ {
		if strings.TrimSpace(lines[index]) == SkillMdFrontmatterDelim {
			end = index
			break
		}
	}
	if end < 0 {
		return nil, "", newSkillMdError(
			"frontmatter is not closed by a second '---'")
	}

	mapping, err := ParseSkillBlock(lines[1:end])
	if err != nil {
		return nil, "", err
	}

	body := strings.Join(lines[end+1:], "\n")
	body = strings.TrimLeft(body, "\n")
	return mapping, body, nil
}

// ---------- 块解析 ----------

// ParseSkillBlock 解析一段 frontmatter 的键值对。
//
// 对应 `_parse_block`。**五支**：
//
//	空行 或 `#` 注释     → 跳过
//	**没有 `:`**         → 报错
//	**key 为空**         → 报错
//	value 非空           → 块标量 或 归一后的标量
//	value 空             → 解析嵌套结构
//
// 缩进用**原始行**算（`len(raw) - len(raw.lstrip(" "))`），但 key
// 从 strip 后的行取。这样「缩进的 key」也能被正确识别层级。
func ParseSkillBlock(lines []string) (map[string]any, error) {
	result := make(map[string]any, len(lines))

	index := 0
	for index < len(lines) {
		raw := lines[index]
		stripped := strings.TrimSpace(raw)

		// **空行与注释**
		if stripped == "" || strings.HasPrefix(stripped, "#") {
			index++
			continue
		}

		// **必须有冒号**
		colon := strings.Index(stripped, ":")
		if colon < 0 {
			return nil, newSkillMdError(
				"invalid frontmatter line (expected 'key: value'): %q", raw)
		}

		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		key := strings.TrimSpace(stripped[:colon])
		if key == "" {
			return nil, newSkillMdError("invalid frontmatter key: %q", raw)
		}
		value := strings.TrimSpace(stripped[colon+1:])

		// **value 非空**
		if value != "" {
			// **块标量 `|` 或 `>`**
			if style, isBlock := blockScalarIndicator(value); isBlock {
				next := index + 1
				block := make([]string, 0, 4)
				for next < len(lines) {
					candidate := lines[next]
					// **空行不终止块**（`candidate.strip()` 为假）
					if strings.TrimSpace(candidate) != "" &&
						blockIndentOf(candidate) <= indent {
						break
					}
					block = append(block, candidate)
					next++
				}
				result[key] = RenderBlockScalar(block, style)
				index = next
				continue
			}
			result[key] = CoerceSkillValue(StripSkillQuotes(value))
			index++
			continue
		}

		// **value 空 → 嵌套**
		next := index + 1
		nested := make([]string, 0, 4)
		for next < len(lines) {
			candidate := lines[next]
			// **空行继续收集**
			if strings.TrimSpace(candidate) == "" {
				nested = append(nested, candidate)
				next++
				continue
			}
			if blockIndentOf(candidate) <= indent {
				break
			}
			nested = append(nested, candidate)
			next++
		}
		result[key] = parseSkillNested(nested)
		index = next
	}
	return result, nil
}

// blockIndentOf 返回一行的缩进宽度。
func blockIndentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

// blockScalarIndicator 判断是否是块标量指示符。
//
// 对应 `_BLOCK_SCALAR_RE = re.compile(r"^([|>])([+-]?)$")`。
// **只接受 `|` 或 `>`，后面可跟一个 `+` 或 `-`**。
//
// `+` 与 `-`（保留/去除尾部换行）在这里被接受但**不参与渲染**——
// 源实现的 `_render_block_scalar` 只区分 `|` 与 `>`，两种修饰符
// 都被忽略。保持这个行为。
func blockScalarIndicator(value string) (string, bool) {
	if value == "" {
		return "", false
	}
	if value[0] != '|' && value[0] != '>' {
		return "", false
	}
	rest := value[1:]
	if rest == "" {
		return value[:1], true
	}
	if len(rest) == 1 && (rest[0] == '+' || rest[0] == '-') {
		return value[:1], true
	}
	return "", false
}

// ---------- 嵌套解析 ----------

// parseSkillNested 解析一段嵌套内容。
//
// 对应 `_parse_nested`。**三支**：
//
//	无条目              → nil
//	**首条以 `-` 开头** → 列表（**混用映射则报错**）
//	否则                → 去掉最小缩进后递归解析
//
// 「去掉最小缩进」让嵌套块能被当作顶层块解析：缩进是层级信息，
// 在递归到下一层时它已经完成使命。
func parseSkillNested(block []string) any {
	entries := make([]string, 0, len(block))
	for _, line := range block {
		if strings.TrimSpace(line) != "" {
			entries = append(entries, line)
		}
	}
	if len(entries) == 0 {
		return nil
	}

	// **列表**
	if strings.HasPrefix(strings.TrimSpace(entries[0]), "-") {
		items := make([]any, 0, len(entries))
		for _, line := range entries {
			trimmed := strings.TrimSpace(line)
			if !strings.HasPrefix(trimmed, "-") {
				// **混用列表与映射**
				return skillMdErrorValue(newSkillMdError(
					"mixed list/mapping in frontmatter block: %q", line))
			}
			items = append(items, CoerceSkillValue(
				StripSkillQuotes(strings.TrimSpace(trimmed[1:]))))
		}
		return items
	}

	// **映射：去掉最小缩进**
	minIndent := blockIndentOf(entries[0])
	for _, line := range entries[1:] {
		if indent := blockIndentOf(line); indent < minIndent {
			minIndent = indent
		}
	}
	dedented := make([]string, 0, len(block))
	for _, line := range block {
		if len(line) > minIndent {
			dedented = append(dedented, line[minIndent:])
		} else {
			dedented = append(dedented, "")
		}
	}
	mapping, err := ParseSkillBlock(dedented)
	if err != nil {
		return skillMdErrorValue(err)
	}
	return mapping
}

// skillMdErrorValue 把错误包成一个可识别的值。
//
// Python 里嵌套解析失败会抛出异常，调用方（`load_skill_dir`）
// 捕获后转成 `SkillMdError`。Go 版把它作为值返回，让调用方
// 能区分「解析出 nil」与「解析失败」。
func skillMdErrorValue(err error) any {
	return map[string]any{"__error": err.Error()}
}

// ---------- 块标量渲染 ----------

// RenderBlockScalar 渲染一个块标量。
//
// 对应 `_render_block_scalar`。**两种风格**：
//
//	`|` → 保留换行（原文块）
//	`>` → **折叠**成一行，空行变一个换行
//
// 折叠的规则（源实现）：
//
//	空行                  → 追加一个换行
//	非空且上一段不以换行结尾 → 追加「空格 + 本行」
//	否则                  → 追加本行
//
// 所以 `["a","b","","c"]` 折叠成 `"a b\nc"`——连续的普通行用空格
// 连接（像句子里换行被折成空格），而空行保留为段落分隔。
//
// 两种风格最后都 `strip("\n")`：首尾的空行不属于内容。
func RenderBlockScalar(block []string, style string) string {
	entries := make([]string, 0, len(block))
	for _, line := range block {
		if strings.TrimSpace(line) != "" {
			entries = append(entries, line)
		}
	}
	if len(entries) == 0 {
		return ""
	}

	// **统一的去缩进**
	minIndent := blockIndentOf(entries[0])
	for _, line := range entries[1:] {
		if indent := blockIndentOf(line); indent < minIndent {
			minIndent = indent
		}
	}
	rendered := make([]string, 0, len(block))
	for _, line := range block {
		trimmed := ""
		if len(line) > minIndent {
			trimmed = line[minIndent:]
		}
		rendered = append(rendered, strings.TrimRight(trimmed, " \t"))
	}

	// **`|`：原样保留换行**
	if style == "|" {
		joined := strings.Join(rendered, "\n")
		return strings.Trim(joined, "\n")
	}

	// **`>`：折叠**
	parts := make([]string, 0, len(rendered)*2)
	for _, line := range rendered {
		if strings.TrimSpace(line) == "" {
			parts = append(parts, "\n")
			continue
		}
		if len(parts) > 0 && !strings.HasSuffix(parts[len(parts)-1], "\n") {
			parts = append(parts, " ")
			parts = append(parts, line)
			continue
		}
		parts = append(parts, line)
	}
	return strings.Trim(strings.Join(parts, ""), "\n")
}

// ---------- 标量归一 ----------

// StripSkillQuotes 去掉成对的引号。
//
// 对应 `_strip_quotes`。**首尾必须是同一个引号字符**：
// `"a'` 不去引号，因为那不是一对。
//
// 也不处理转义——这个 YAML 子集够简单，引号里不允许转义。
func StripSkillQuotes(value string) string {
	if len(value) < 2 {
		return value
	}
	first := value[0]
	last := value[len(value)-1]
	if first != last {
		return value
	}
	if first != '"' && first != '\'' {
		return value
	}
	return value[1 : len(value)-1]
}

// CoerceSkillValue 把字符串归一成标量值。
//
// 对应 `_coerce`。**六步，大小写不敏感**：
//
//	true / yes   → true
//	false / no   → false
//	null / none / ~ → nil
//	整数
//	浮点
//	原字符串
//
// **顺序不能反**：`yes` 与 `no` 必须在数字之前判（它们不是数字，
// 但 `none` 里的 `n` 会让某些解析器困惑）；`~` 是 YAML 的 null。
//
// **空白不在这里 strip**：调用方已经 strip 过。
func CoerceSkillValue(value string) any {
	switch strings.ToLower(value) {
	case "true", "yes":
		return true
	case "false", "no":
		return false
	case "null", "none", "~":
		return nil
	}

	if number, ok := parseSkillInt(value); ok {
		return number
	}
	if number, err := strconv.ParseFloat(value, 64); err == nil {
		// **Inf / NaN 不作为数字**：YAML 里它们是字符串
		if !isSpecialFloat(number) {
			return number
		}
	}
	return value
}

// parseSkillInt 解析整数，支持 Python 的下划线分隔写法。
//
// Python 的 `int("1_000")` 是 1000，而 `strconv.Atoi` 不认下划线。
// 下划线只能在数字之间（`int("_1")` 与 `int("1_")` 都报错），
// 所以先校验位置再去掉。
func parseSkillInt(value string) (int64, bool) {
	cleaned := value
	if strings.Contains(value, "_") {
		var builder strings.Builder
		builder.Grow(len(value))
		previous := byte(0)
		for index := 0; index < len(value); index++ {
			char := value[index]
			if char == '_' {
				// **下划线必须在两个数字之间**
				if previous < '0' || previous > '9' {
					return 0, false
				}
				next := byte(0)
				if index+1 < len(value) {
					next = value[index+1]
				}
				if next < '0' || next > '9' {
					return 0, false
				}
				previous = char
				continue
			}
			builder.WriteByte(char)
			previous = char
		}
		cleaned = builder.String()
	}

	parsed, err := strconv.ParseInt(cleaned, 10, 64)
	if err != nil {
		return 0, false
	}
	return parsed, true
}

// isSpecialFloat 判断浮点是否是 Inf 或 NaN。
func isSpecialFloat(value float64) bool {
	// **`value - value` 对 Inf 与 NaN 是 NaN**
	difference := value - value
	return difference != difference
}

// ---------- 工具列表归一 ----------

// NormalizeAllowedTools 归一允许的工具列表。
//
// 对应 `_normalize_allowed_tools`。**四支**：
//
//	nil        → 空
//	字符串     → **按逗号切**并去空白
//	列表       → 字符串化并过滤空白项
//	其他       → 单元素列表
//
// 字符串按逗号切是因为 SKILL.md 里常写成
// `allowed-tools: Read, Write, Bash`——那是作者的自然写法。
func NormalizeAllowedTools(value any) []string {
	switch typed := value.(type) {
	case nil:
		return []string{}
	case string:
		out := make([]string, 0, 4)
		for _, part := range strings.Split(typed, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			out = append(out, trimmed)
		}
		return out
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			text := skillText(item)
			if strings.TrimSpace(text) == "" {
				continue
			}
			out = append(out, text)
		}
		return out
	case []string:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if strings.TrimSpace(item) == "" {
				continue
			}
			out = append(out, item)
		}
		return out
	default:
		return []string{skillText(value)}
	}
}

// ---------- 描述 ----------

// DescribeFrontmatter 返回 frontmatter 的一行描述。
//
// **只报键名与数量，不报值**：值可能是技能正文的片段。
func DescribeFrontmatter(mapping map[string]any) string {
	keys := make([]string, 0, len(mapping))
	for key := range mapping {
		keys = append(keys, key)
	}
	return fmt.Sprintf("skill frontmatter: %d key(s)", len(keys))
}

// DescribeCoercedValue 返回归一结果的一行描述。
//
// **不报原始文本**，只报推断出的类型。
func DescribeCoercedValue(value any) string {
	switch value.(type) {
	case nil:
		return "skill scalar: null"
	case bool:
		return "skill scalar: bool"
	case int64:
		return "skill scalar: int"
	case float64:
		return "skill scalar: float"
	case string:
		return "skill scalar: string"
	case []any:
		return "skill scalar: list"
	case map[string]any:
		return "skill scalar: mapping"
	default:
		return "skill scalar: unknown"
	}
}
