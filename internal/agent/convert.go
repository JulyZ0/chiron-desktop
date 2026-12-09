package agent

import (
	"encoding/json"
	"fmt"
)

// stringValue 取字符串值，非字符串返回空。
//
// 这里重复定义一个而不是从别的包导入：agent 包不该因为
// 一个三行的工具函数就依赖 memory / tools。
func stringValue(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// toInt64Value 把值转成 int64，失败返回 0。
//
// **bool 不算整数**：JSON 解码后 true 与 1 都是 any，
// 不排除的话 tenant_id 会变成 1。
func toInt64Value(value any) int64 {
	switch typed := value.(type) {
	case bool:
		return 0
	case int:
		return int64(typed)
	case int32:
		return int64(typed)
	case int64:
		return typed
	case float32:
		return int64(typed)
	case float64:
		return int64(typed)
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0
		}
		return parsed
	case string:
		// 数字字符串也接受：前端有时把 ID 传成字符串
		var parsed int64
		if _, err := fmt.Sscanf(typed, "%d", &parsed); err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}
