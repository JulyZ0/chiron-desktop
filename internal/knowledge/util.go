package knowledge

import "fmt"

// toString 把可能是 nil 或非字符串的值转成字符串。
//
// nil 返回空串而不是 "<nil>"：这个值会被拼进用户可见的文本里，
// "<nil>" 比空串更没有帮助。
func toString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case nil:
		return ""
	case []byte:
		return string(typed)
	default:
		return fmt.Sprint(value)
	}
}
