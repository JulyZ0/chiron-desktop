// Package toml 解析 Chiron 配置文件所需的 TOML 子集。
//
// 为什么不用现成库：本仓库的构建环境必须能离线完成（go.mod 要求 go >= 1.26.12，
// 而本地工具链更低，引入任何新依赖都要联网校验 sum.golang.org）。为此这里实现一个
// **明确受限**的子集，覆盖配置文件所需的全部语法，并把不支持的写法变成可读错误。
//
// 支持：
//   - 注释 `# ...`（引号内的 # 不算注释）
//   - `[table]` / `[table.sub]`
//   - `key = value`
//   - 值：基本字符串 "..."（支持 \" \\ \n \t \r）、字面字符串 '...'、
//     整数、浮点、布尔、数组
//
// 不支持（遇到即报错，不会静默忽略）：
//   - 多行字符串 """..."""、日期时间、内联表 { }、数组表 [[ ]]
//
// 重复键按"后者覆盖"处理：配置文件常被叠加（默认值 + 现场覆盖），
// 这是有意的宽松，与 toml 规范不同，已在测试里固定下来。
package toml

import (
	"fmt"
	"strconv"
	"strings"
)

// Parse 把 TOML 子集解析成嵌套 map：表是 map[string]any，其余是标量或 []any。
func Parse(data []byte) (map[string]any, error) {
	root := map[string]any{}
	current := root

	text := strings.TrimPrefix(string(data), "\uFEFF")
	for index, rawLine := range strings.Split(text, "\n") {
		lineNumber := index + 1
		line := stripComment(rawLine)
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		if strings.HasPrefix(line, "[[") {
			return nil, fmt.Errorf("第 %d 行：不支持数组表 [[...]]", lineNumber)
		}
		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") {
				return nil, fmt.Errorf("第 %d 行：表声明缺少右括号：%s", lineNumber, line)
			}
			name := strings.TrimSpace(line[1 : len(line)-1])
			if name == "" {
				return nil, fmt.Errorf("第 %d 行：表名为空", lineNumber)
			}
			table, err := descend(root, name)
			if err != nil {
				return nil, fmt.Errorf("第 %d 行：%w", lineNumber, err)
			}
			current = table
			continue
		}

		key, valueText, found := strings.Cut(line, "=")
		if !found {
			return nil, fmt.Errorf("第 %d 行：缺少 = 号：%s", lineNumber, line)
		}
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, fmt.Errorf("第 %d 行：键名为空", lineNumber)
		}
		value, err := parseValue(strings.TrimSpace(valueText))
		if err != nil {
			return nil, fmt.Errorf("第 %d 行（%s）：%w", lineNumber, key, err)
		}
		current[key] = value
	}
	return root, nil
}

// stripComment 去掉行内注释，但保留引号内的 #。
func stripComment(line string) string {
	inDouble, inSingle := false, false
	escaped := false
	for index, char := range line {
		switch {
		case escaped:
			escaped = false
		case char == '\\' && inDouble:
			escaped = true
		case char == '"' && !inSingle:
			inDouble = !inDouble
		case char == '\'' && !inDouble:
			inSingle = !inSingle
		case char == '#' && !inDouble && !inSingle:
			return line[:index]
		}
	}
	return line
}

// descend 沿点分表名逐级下钻，中间层按需创建。
func descend(root map[string]any, name string) (map[string]any, error) {
	node := root
	for _, part := range strings.Split(name, ".") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("表名含空段：%s", name)
		}
		existing, ok := node[part]
		if !ok {
			child := map[string]any{}
			node[part] = child
			node = child
			continue
		}
		child, ok := existing.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("表名与已有值冲突：%s", part)
		}
		node = child
	}
	return node, nil
}

func parseValue(text string) (any, error) {
	if text == "" {
		return nil, fmt.Errorf("值为空")
	}
	switch text[0] {
	case '"':
		return parseBasicString(text)
	case '\'':
		return parseLiteralString(text)
	case '[':
		return parseArray(text)
	case '{':
		return nil, fmt.Errorf("不支持内联表 { }")
	}
	switch text {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	if value, err := strconv.ParseInt(text, 10, 64); err == nil {
		return value, nil
	}
	if value, err := strconv.ParseFloat(text, 64); err == nil {
		return value, nil
	}
	return nil, fmt.Errorf("无法识别的值：%s", text)
}

func parseBasicString(text string) (string, error) {
	if strings.HasPrefix(text, `"""`) {
		return "", fmt.Errorf("不支持多行字符串")
	}
	if len(text) < 2 || !strings.HasSuffix(text, `"`) {
		return "", fmt.Errorf("字符串缺少结束引号：%s", text)
	}
	body := text[1 : len(text)-1]
	var builder strings.Builder
	escaped := false
	for _, char := range body {
		if escaped {
			switch char {
			case 'n':
				builder.WriteByte('\n')
			case 't':
				builder.WriteByte('\t')
			case 'r':
				builder.WriteByte('\r')
			case '"', '\\':
				builder.WriteRune(char)
			default:
				return "", fmt.Errorf("不支持的转义 \\%c", char)
			}
			escaped = false
			continue
		}
		if char == '\\' {
			escaped = true
			continue
		}
		builder.WriteRune(char)
	}
	if escaped {
		return "", fmt.Errorf("字符串以孤立反斜杠结尾")
	}
	return builder.String(), nil
}

func parseLiteralString(text string) (string, error) {
	if strings.HasPrefix(text, `'''`) {
		return "", fmt.Errorf("不支持多行字面字符串")
	}
	if len(text) < 2 || !strings.HasSuffix(text, `'`) {
		return "", fmt.Errorf("字面字符串缺少结束引号：%s", text)
	}
	return text[1 : len(text)-1], nil
}

func parseArray(text string) ([]any, error) {
	if !strings.HasSuffix(text, "]") {
		return nil, fmt.Errorf("数组缺少右括号：%s", text)
	}
	body := strings.TrimSpace(text[1 : len(text)-1])
	if body == "" {
		return []any{}, nil
	}
	items := splitTopLevel(body)
	values := make([]any, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		value, err := parseValue(item)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, nil
}

// splitTopLevel 按逗号切分数组元素，忽略引号内与嵌套数组内的逗号。
func splitTopLevel(body string) []string {
	var parts []string
	depth := 0
	inDouble, inSingle, escaped := false, false, false
	start := 0
	for index, char := range body {
		switch {
		case escaped:
			escaped = false
		case char == '\\' && inDouble:
			escaped = true
		case char == '"' && !inSingle:
			inDouble = !inDouble
		case char == '\'' && !inDouble:
			inSingle = !inSingle
		case (char == '[') && !inDouble && !inSingle:
			depth++
		case (char == ']') && !inDouble && !inSingle:
			depth--
		case char == ',' && depth == 0 && !inDouble && !inSingle:
			parts = append(parts, body[start:index])
			start = index + 1
		}
	}
	parts = append(parts, body[start:])
	return parts
}
