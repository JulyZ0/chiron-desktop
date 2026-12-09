package tools

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// MaxReportedErrors 是一次校验最多报几个错误。
//
// 对应 MAX_REPORTED_ERRORS。5 个：模型的注意力有限，
// 一次报 20 个错误它反而会漏掉开头的。
const MaxReportedErrors = 5

// CoerceValue 尝试把字符串值转成 schema 声明的类型。
//
// 对应 _coerce_value。**转换失败返回原值**：宁可让校验器报
// 类型错误，也不要把一个看起来像数字的字符串强行转坏。
//
// 存在的理由：模型经常把 `"5"` 传给 integer 字段、
// 把 `"true"` 传给 boolean 字段。不转换的话每次都要多一轮往返。
func CoerceValue(value any, target string) any {
	text, isString := value.(string)
	if !isString {
		return value
	}

	switch target {
	case "integer":
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return value
		}
		// 允许前导 +/-
		digits := strings.TrimLeft(trimmed, "+-")
		if digits == "" || strings.ContainsFunc(digits, func(char rune) bool {
			return char < '0' || char > '9'
		}) {
			return value
		}
		parsed, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil {
			return value
		}
		return parsed

	case "number":
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return value
		}
		parsed, err := strconv.ParseFloat(trimmed, 64)
		if err != nil {
			return value
		}
		return parsed

	case "boolean":
		switch strings.ToLower(strings.TrimSpace(text)) {
		case "true", "yes", "1":
			return true
		case "false", "no", "0":
			return false
		}
		return value

	case "object":
		trimmed := strings.TrimSpace(text)
		if trimmed == "" || trimmed[0] != '{' {
			return value
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
			return value
		}
		return parsed

	case "array":
		trimmed := strings.TrimSpace(text)
		if trimmed == "" || trimmed[0] != '[' {
			return value
		}
		var parsed []any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
			return value
		}
		return parsed

	default:
		return value
	}
}

// DeclaredType 从 schema 里取声明的类型。
//
// 对应 _declared_type。**列表时跳过 `null`**：
// `["string", "null"]` 的意图是「可选字符串」，不是「联合类型」。
// 取 null 会让强转逻辑把一切都当成不可转。
func DeclaredType(schema any) string {
	object, ok := schema.(map[string]any)
	if !ok {
		return ""
	}

	declared, exists := object["type"]
	if !exists {
		return ""
	}

	if list, ok := declared.([]any); ok {
		for _, item := range list {
			text, ok := item.(string)
			if ok && text != "null" {
				return text
			}
		}
		return ""
	}

	text, ok := declared.(string)
	if !ok {
		return ""
	}
	return text
}

// CoerceParams 按 schema 递归强转参数类型。
//
// 对应 coerce_params。三处递归：
//   - object 类型的值继续按子 schema 强转
//   - array 类型的值逐个元素强转
//   - 不在 properties 里的键按 additionalProperties 强转
func CoerceParams(params map[string]any, schema any) map[string]any {
	schemaObject, ok := schema.(map[string]any)
	if !ok || params == nil {
		return params
	}

	properties, ok := schemaObject["properties"].(map[string]any)
	if !ok || len(properties) == 0 {
		return params
	}

	additionalType := DeclaredType(schemaObject["additionalProperties"])

	coerced := make(map[string]any, len(params))
	for key, value := range params {
		spec, exists := properties[key]
		if !exists {
			coerced[key] = CoerceValue(value, additionalType)
			continue
		}

		expected := DeclaredType(spec)
		value = CoerceValue(value, expected)

		switch expected {
		case "object":
			if nested, ok := value.(map[string]any); ok {
				value = CoerceParams(nested, spec)
			}
		case "array":
			if list, ok := value.([]any); ok {
				items, ok := spec.(map[string]any)["items"]
				if !ok {
					coerced[key] = value
					continue
				}
				itemType := DeclaredType(items)
				converted := make([]any, 0, len(list))
				for _, item := range list {
					if itemType == "object" {
						if itemMap, ok := item.(map[string]any); ok {
							converted = append(converted, CoerceParams(itemMap, items))
							continue
						}
					}
					converted = append(converted, CoerceValue(item, itemType))
				}
				value = converted
			}
		}
		coerced[key] = value
	}
	return coerced
}

// ValidationError 是一条参数校验错误。
type ValidationError struct {
	// Path 是出错的位置（`a.b[0].c` 形式）。
	Path string
	// Message 是说明。
	Message string
	// Kind 是错误类别：required / type / enum / other。
	Kind string
}

// Error 实现 error 接口。
func (e ValidationError) Error() string {
	location := e.Path
	if location == "" {
		location = "<arguments>"
	}
	return location + ": " + e.Message
}

// FormatPointer 把路径段拼成 JSON 指针形式。
//
// 对应 _pointer。**数组下标紧贴前一段**：`a.b[0]` 而不是 `a.b.[0]`。
func FormatPointer(segments []any) string {
	parts := make([]string, 0, len(segments))

	for _, segment := range segments {
		switch typed := segment.(type) {
		case int:
			index := fmt.Sprintf("[%d]", typed)
			if len(parts) == 0 {
				parts = append(parts, index)
			} else {
				parts[len(parts)-1] += index
			}
		case int64:
			index := fmt.Sprintf("[%d]", typed)
			if len(parts) == 0 {
				parts = append(parts, index)
			} else {
				parts[len(parts)-1] += index
			}
		case float64:
			index := fmt.Sprintf("[%d]", int(typed))
			if len(parts) == 0 {
				parts = append(parts, index)
			} else {
				parts[len(parts)-1] += index
			}
		default:
			parts = append(parts, fmt.Sprint(typed))
		}
	}
	return strings.Join(parts, ".")
}

// ValidateParams 按 schema 校验参数。
//
// 对应 validate_params，但**不用 jsonschema 库**：Go 侧只实现
// 最常用的三项检查（required / type / enum）。
//
// 这是有意的取舍：完整的 JSON Schema 实现要几千行，
// 而工具参数的 schema 绝大多数只用这三项。缺的部分
// （oneOf / patternProperties / dependencies）由工具的
// 业务校验兜底。
func ValidateParams(params map[string]any, schema any) []ValidationError {
	schemaObject, ok := schema.(map[string]any)
	if !ok || len(schemaObject) == 0 {
		return nil
	}

	declaredType := DeclaredType(schemaObject)
	if declaredType != "" && declaredType != "object" {
		return nil
	}

	var errors []ValidationError
	collectParamsErrors(params, schemaObject, nil, &errors)

	if len(errors) > MaxReportedErrors {
		return errors[:MaxReportedErrors]
	}
	return errors
}

// collectParamsErrors 递归收集校验错误。
func collectParamsErrors(params map[string]any, schema map[string]any, path []any, errors *[]ValidationError) {
	if len(*errors) >= MaxReportedErrors {
		return
	}

	// required 检查
	if required, ok := schema["required"].([]any); ok {
		missing := make([]string, 0, len(required))
		for _, item := range required {
			name, ok := item.(string)
			if !ok {
				continue
			}
			if _, exists := params[name]; !exists {
				missing = append(missing, name)
			}
		}
		// 缺失字段合并成一条错误：分开报会让错误列表被 required 占满
		if len(missing) > 0 {
			parent := FormatPointer(path)
			messages := make([]string, 0, len(missing))
			for _, name := range missing {
				prefix := ""
				if parent != "" {
					prefix = parent + "."
				}
				messages = append(messages, prefix+name+": required field is missing")
			}
			*errors = append(*errors, ValidationError{
				Path:    "",
				Message: strings.Join(messages, ", "),
				Kind:    "required",
			})
		}
	}

	properties, _ := schema["properties"].(map[string]any)

	for key, value := range params {
		spec, exists := properties[key]
		if !exists {
			continue
		}
		specObject, ok := spec.(map[string]any)
		if !ok {
			continue
		}

		childPath := append(append([]any{}, path...), key)

		// 类型检查
		if expected := DeclaredType(specObject); expected != "" {
			if !matchesType(value, expected) {
				*errors = append(*errors, ValidationError{
					Path:    FormatPointer(childPath),
					Message: fmt.Sprintf("expected %s, got %s", expected, typeName(value)),
					Kind:    "type",
				})
				continue
			}
		}

		// enum 检查
		if options, ok := specObject["enum"].([]any); ok && len(options) > 0 {
			if !containsValue(options, value) {
				*errors = append(*errors, ValidationError{
					Path:    FormatPointer(childPath),
					Message: fmt.Sprintf("must be one of %v", options),
					Kind:    "enum",
				})
			}
		}

		// 递归：对象
		if nested, ok := value.(map[string]any); ok {
			collectParamsErrors(nested, specObject, childPath, errors)
			continue
		}

		// 递归：数组元素
		if list, ok := value.([]any); ok {
			items, ok := specObject["items"].(map[string]any)
			if !ok {
				continue
			}
			for index, item := range list {
				itemPath := append(append([]any{}, childPath...), index)
				if itemMap, ok := item.(map[string]any); ok {
					collectParamsErrors(itemMap, items, itemPath, errors)
					continue
				}
				if expected := DeclaredType(items); expected != "" {
					if !matchesType(item, expected) {
						*errors = append(*errors, ValidationError{
							Path:    FormatPointer(itemPath),
							Message: fmt.Sprintf("expected %s, got %s", expected, typeName(item)),
							Kind:    "type",
						})
					}
				}
			}
		}
	}
}

// matchesType 判断值是否符合 JSON Schema 的类型名。
func matchesType(value any, expected string) bool {
	switch expected {
	case "string":
		_, ok := value.(string)
		return ok
	case "integer":
		switch value.(type) {
		case int, int32, int64, json.Number:
			return true
		case float64:
			// JSON 数字解码后是 float64；整数值得算 integer
			number := value.(float64)
			return number == float64(int64(number))
		default:
			return false
		}
	case "number":
		switch value.(type) {
		case int, int32, int64, float32, float64, json.Number:
			return true
		default:
			return false
		}
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "null":
		return value == nil
	default:
		return true
	}
}

// typeName 返回值的类型名（用于错误消息）。
func typeName(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "boolean"
	case int, int32, int64, float32, float64, json.Number:
		return "number"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	default:
		return fmt.Sprintf("%T", value)
	}
}

// containsValue 判断选项列表里是否含有该值。
func containsValue(options []any, value any) bool {
	for _, option := range options {
		if fmt.Sprint(option) == fmt.Sprint(value) {
			return true
		}
	}
	return false
}

// PrepareParams 强转并校验参数。
//
// 对应 prepare_params。返回 (归一化后的参数, 错误列表)。
//
// **先强转再校验**：模型传 `"5"` 给 integer 字段时，强转能救回来；
// 先校验会直接报类型错误。
func PrepareParams(params map[string]any, schema any) (map[string]any, []ValidationError) {
	if params == nil {
		return map[string]any{}, []ValidationError{
			{Path: "arguments", Message: "expected a JSON object", Kind: "type"},
		}
	}

	normalized := CoerceParams(params, schema)
	return normalized, ValidateParams(normalized, schema)
}

// FormatValidationErrors 生成给模型的错误提示。
//
// 对应 format_errors。**明确要求重试**：不写这句模型有时会
// 卡在原地反复读同一份错误。
func FormatValidationErrors(toolName string, errors []ValidationError) string {
	if len(errors) == 0 {
		return ""
	}

	messages := make([]string, 0, len(errors))
	for _, err := range errors {
		messages = append(messages, err.Error())
	}

	return fmt.Sprintf("Invalid arguments for tool '%s': %s. "+
		"Fix these fields and call the tool again.",
		toolName, strings.Join(messages, "; "))
}
