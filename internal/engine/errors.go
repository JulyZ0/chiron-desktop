package engine

import "fmt"

// UpstreamError 是上游返回的非 2xx 响应。
//
// 引擎已移除，但插件 OAuth 等代码仍按这个类型做状态码判断，
// 保留类型可以让错误处理保持原样。
type UpstreamError struct {
	Method string
	Path   string
	Status int
	Body   string
}

func (e *UpstreamError) Error() string {
	return fmt.Sprintf("upstream %s %s returned %d: %s", e.Method, e.Path, e.Status, e.Body)
}

// StatusCode 返回上游状态码。
func (e *UpstreamError) StatusCode() int { return e.Status }
