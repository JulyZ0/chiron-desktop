package tools

import (
	"fmt"
	"strings"
)

// SystemToolClient 是调用工具执行接口的客户端。
//
// 对应 SystemToolClient。**重试逻辑与状态码映射是它的全部价值**：
// 网络错误要重试，业务错误（402 余额不足、401 未授权）不重试。
type SystemToolClient struct {
	baseURL    string
	token      string
	timeout    int
	maxRetries int
	post       ToolPostFunc
}

// ToolPostFunc 发送一次执行请求。
//
// 返回 (状态码, 响应体, 错误)。错误表示网络层失败（要重试），
// 状态码非 2xx 表示业务层失败（部分要重试，部分不要）。
type ToolPostFunc func(toolName string, params map[string]any, tenantID int64, userID string) (int, map[string]any, error)

// NewSystemToolClient 返回一个客户端。
func NewSystemToolClient(baseURL, token string, timeout, maxRetries int, post ToolPostFunc) *SystemToolClient {
	if timeout <= 0 {
		timeout = 30
	}
	if maxRetries <= 0 {
		maxRetries = 3
	}
	return &SystemToolClient{
		baseURL:    strings.TrimRight(baseURL, "/"),
		token:      token,
		timeout:    timeout,
		maxRetries: maxRetries,
		post:       post,
	}
}

// Execute 执行一个工具。
//
// 对应 execute。状态码映射与重试规则：
//
//	402 → insufficient_balance（**不重试**：余额不足，重试也没用）
//	401 → unauthorized（**不重试**：令牌错了，重试也一样）
//	5xx / 网络错误 → 重试
//	其他非 2xx → 重试
//
// 402 与 401 不重试是整个逻辑的关键：重试它们只会浪费三次
// 往返，而用户看到的错误消息一样。
func (c *SystemToolClient) Execute(toolName string, params map[string]any, tenantID int64, userID string) map[string]any {
	if c.post == nil {
		return map[string]any{
			"error":   "execution_error",
			"message": "no transport configured",
		}
	}

	lastError := ""

	for attempt := 1; attempt <= c.maxRetries; attempt++ {
		status, body, err := c.post(toolName, params, tenantID, userID)

		// 网络层失败 → 重试
		if err != nil {
			lastError = err.Error()
			if attempt == c.maxRetries {
				return map[string]any{
					"error":   "execution_error",
					"message": lastError,
				}
			}
			continue
		}

		// 业务层：不重试的两个
		switch status {
		case 402:
			return map[string]any{
				"error":   "insufficient_balance",
				"message": fmt.Sprint(body["message"]),
			}
		case 401:
			return map[string]any{
				"error":   "unauthorized",
				"message": "Internal token invalid",
			}
		}

		// 成功
		if status >= 200 && status < 300 {
			if body == nil {
				return map[string]any{}
			}
			return body
		}

		// 其他非 2xx → 重试
		lastError = fmt.Sprintf("HTTP %d", status)
		if attempt == c.maxRetries {
			return map[string]any{
				"error":   "http_error",
				"message": lastError,
			}
		}
	}

	// 理论不可达（循环里每个分支都返回了），但保留兜底
	return map[string]any{
		"error":   "max_retries_exceeded",
		"message": fmt.Sprintf("Tool '%s' failed after %d attempts", toolName, c.maxRetries),
	}
}

// ExecuteEndpoint 返回执行接口的路径。
func ExecuteEndpoint() string {
	return "/v1/tools/execute"
}

// ExecutePayload 构造执行请求的载荷。
//
// 对应 execute 里的 json 参数。
func ExecutePayload(toolName string, params map[string]any, tenantID int64, userID string) map[string]any {
	input := params
	if input == nil {
		input = map[string]any{}
	}
	return map[string]any{
		"name":      toolName,
		"input":     input,
		"tenant_id": tenantID,
		"user_id":   userID,
	}
}

// MaxRetriesExceededMessage 返回重试耗尽的提示。
func MaxRetriesExceededMessage(toolName string, maxRetries int) string {
	return fmt.Sprintf("Tool '%s' failed after %d attempts", toolName, maxRetries)
}

// ---------- 设备浏览器后端 ----------

// DeviceBrowserHTTPTimeout 是设备浏览器请求的超时（秒）。
//
// 对应 _HTTP_TIMEOUT。50 秒：设备操作（启动应用、等待渲染）
// 比普通 HTTP 慢得多。
const DeviceBrowserHTTPTimeout = 50.0

// DeviceBrowserTraceLimit 是每个会话保留的 trace 条数。
//
// 对应 `del bucket[:-200]`。200 条：trace 用于调试，
// 保留最近的操作就够了。
const DeviceBrowserTraceLimit = 200

// DeviceBrowserUnavailableError 是设备浏览器不可用的错误。
type DeviceBrowserUnavailableError struct {
	Message string
}

// Error 实现 error 接口。
func (e DeviceBrowserUnavailableError) Error() string {
	return e.Message
}

// DeviceBrowserEndpoint 返回设备浏览器的接口路径。
func DeviceBrowserEndpoint(baseURL, projectID string) string {
	return fmt.Sprintf("%s/v1/device-browser/%s", strings.TrimRight(baseURL, "/"), projectID)
}

// DeviceBrowserPayload 构造操作载荷。
//
// 对应 _call 里的 payload。`session_id` 是所有者标识——
// 设备浏览器按会话隔离状态。
func DeviceBrowserPayload(owner, op string, params map[string]any) map[string]any {
	if params == nil {
		params = map[string]any{}
	}
	return map[string]any{
		"op":         op,
		"params":     params,
		"session_id": owner,
	}
}

// ParseDeviceBrowserResponse 解析设备浏览器的响应。
//
// 对应 _call 里的响应处理。三处：
//   - 非 JSON → unreachable 错误
//   - 非 200 → 带 error_code 的错误
//   - 200 → 返回 data.result 与 events
func ParseDeviceBrowserResponse(statusCode int, body map[string]any) (map[string]any, []map[string]any, error) {
	if body == nil {
		return nil, nil, DeviceBrowserUnavailableError{
			Message: fmt.Sprintf("device browser returned non-JSON (HTTP %d)", statusCode),
		}
	}

	if statusCode != 200 {
		errorCode := stringValue(body["error_code"])
		message := stringValue(body["error"])
		if message == "" {
			message = stringValue(body["message"])
		}
		if errorCode == "" {
			errorCode = "device_browser_failed"
		}
		return nil, nil, DeviceBrowserUnavailableError{
			Message: fmt.Sprintf("%s: %s (HTTP %d)", errorCode, message, statusCode),
		}
	}

	data, _ := body["data"].(map[string]any)
	if data == nil {
		return map[string]any{}, nil, nil
	}

	result, _ := data["result"].(map[string]any)
	if result == nil {
		result = map[string]any{}
	}

	var events []map[string]any
	if rawEvents, ok := data["events"].([]any); ok {
		events = make([]map[string]any, 0, len(rawEvents))
		for _, item := range rawEvents {
			if event, ok := item.(map[string]any); ok {
				events = append(events, event)
			}
		}
	}
	return result, events, nil
}

// stringValue 取字符串值。
func stringValue(value any) string {
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return text
}

// AppendTraces 追加 trace 并保留最近的若干条。
//
// 对应 `bucket.extend(events); del bucket[:-200]`。
// **保留最近的而不是最早的**：调试时关心的是刚才发生了什么。
func AppendTraces(existing, incoming []map[string]any, limit int) []map[string]any {
	if limit <= 0 {
		limit = DeviceBrowserTraceLimit
	}

	combined := make([]map[string]any, 0, len(existing)+len(incoming))
	combined = append(combined, existing...)
	combined = append(combined, incoming...)

	if len(combined) > limit {
		combined = combined[len(combined)-limit:]
	}
	return combined
}

// DeviceBrowserOp 返回操作名（便于日志）。
func DeviceBrowserOp(direction string) string {
	if direction == "" {
		return "unknown"
	}
	return direction
}

// DeviceBrowserErrorMessage 格式化网络层错误。
//
// 对应 `f"device browser unreachable: {exc}"`。
func DeviceBrowserErrorMessage(err error) string {
	if err == nil {
		return "device browser unreachable"
	}
	return "device browser unreachable: " + err.Error()
}
