package tools

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// LSP 协议的常量。对应 client.py:12-14。
const (
	// LSPMaxContentLength 是单条消息的最大字节数（8MB）。
	//
	// 8MB：LSP 消息里最大的是文档全文与工作区符号表。
	// 超过这个量说明对方发的东西不对，读下去会打爆内存。
	LSPMaxContentLength = 8 * 1024 * 1024
	// LSPContentLengthHeader 是长度头的名字（小写）。
	LSPContentLengthHeader = "content-length"
	// LSPHeaderSeparator 是头与体的分隔符。
	LSPHeaderSeparator = "\r\n\r\n"
)

// 四个协议层的错误类型。
//
// 分开的意义：调用方对不同错误的处理不同——
// 协议错误要断开重连，RPC 错误只是这一次请求失败，
// 超时要考虑加时限。
type (
	// LspProtocolError 表示消息格式不合规。
	LspProtocolError struct{ Message string }
	// LspTransportError 表示传输层失败（管道断了）。
	LspTransportError struct{ Message string }
	// LspTimeoutError 表示请求超时。
	LspTimeoutError struct{ Message string }
)

func (e LspProtocolError) Error() string  { return e.Message }
func (e LspTransportError) Error() string { return e.Message }
func (e LspTimeoutError) Error() string   { return e.Message }

// LspRpcError 是语言服务器返回的 JSON-RPC 错误。
type LspRpcError struct {
	Code      int
	Message   string
	Data      any
	RequestID int
}

// Error 实现 error 接口。
func (e LspRpcError) Error() string {
	return fmt.Sprintf("语言服务器返回错误 [%d] %s", e.Code, e.Message)
}

// EncodeMessage 把一条消息编码成 LSP 帧。
//
// 对应 encode_message。三处：
//   - `Content-Length` 是**字节数**不是字符数
//   - JSON 用紧凑分隔符（无空格），减少传输量
//   - **不转义 HTML 字符**：Go 的默认行为会把 `<` `>` `&`
//     转成 `\u003c` 等，那会让消息体变大且不易调试
func EncodeMessage(message map[string]any) ([]byte, error) {
	body, err := marshalCompact(message)
	if err != nil {
		return nil, LspProtocolError{Message: "消息无法序列化：" + err.Error()}
	}

	header := fmt.Sprintf("Content-Length: %d%s", len(body), LSPHeaderSeparator)
	out := make([]byte, 0, len(header)+len(body))
	out = append(out, header...)
	out = append(out, body...)
	return out, nil
}

// marshalCompact 序列化成紧凑 JSON 且不转义 HTML。
func marshalCompact(value any) ([]byte, error) {
	buffer := &strings.Builder{}
	encoder := json.NewEncoder(buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	// Encode 会加换行
	return []byte(strings.TrimSuffix(buffer.String(), "\n")), nil
}

// ReadHeaders 读取消息头。
//
// 对应 read_headers。三种结束：
//   - 空行 → 返回已读的头
//   - EOF 且没读到任何头 → 返回 nil（对方正常关闭）
//   - EOF 但已有头 → 协议错误（头不完整）
func ReadHeaders(reader *bufio.Reader) (map[string]string, error) {
	headers := map[string]string{}

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				if line == "" && len(headers) == 0 {
					return nil, nil
				}
				if line == "" {
					return nil, LspProtocolError{
						Message: "消息头没有以空行结束就遇到 EOF",
					}
				}
			}
			// 读到部分内容也算错误
			if line == "" {
				return nil, LspProtocolError{Message: "读取消息头失败：" + err.Error()}
			}
		}

		// 空行表示头结束
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			return headers, nil
		}

		index := strings.Index(trimmed, ":")
		if index < 0 {
			display := trimmed
			if len([]rune(display)) > 40 {
				display = string([]rune(display)[:40])
			}
			return nil, LspProtocolError{
				Message: fmt.Sprintf("消息头行缺少冒号：%q", display),
			}
		}

		name := strings.ToLower(strings.TrimSpace(trimmed[:index]))
		headers[name] = strings.TrimSpace(trimmed[index+1:])
	}
}

// ParseContentLength 从头里取出内容长度。
//
// 对应 parse_content_length。四道检查：
//
//  1. 缺头 → 错误
//  2. 非整数 → 错误
//  3. 负数 → 错误
//  4. **超上限 → 错误**（对方可能已损坏，读下去会打爆内存）
func ParseContentLength(headers map[string]string, maxContentLength int) (int, error) {
	if maxContentLength <= 0 {
		maxContentLength = LSPMaxContentLength
	}

	raw, exists := headers[LSPContentLengthHeader]
	if !exists {
		return 0, LspProtocolError{Message: "消息头缺少 Content-Length"}
	}

	length, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, LspProtocolError{
			Message: fmt.Sprintf("Content-Length 不是整数：%q", raw),
		}
	}
	if length < 0 {
		return 0, LspProtocolError{
			Message: fmt.Sprintf("Content-Length 为负数：%d", length),
		}
	}
	if length > maxContentLength {
		return 0, LspProtocolError{
			Message: fmt.Sprintf(
				"Content-Length %d 超过上限 %d 字节，拒绝读取（对端可能已损坏，读下去会打爆内存）",
				length, maxContentLength),
		}
	}
	return length, nil
}

// ReadMessage 读取一条完整的 LSP 消息。
//
// 对应 read_message。返回 nil 表示对端正常关闭。
func ReadMessage(reader *bufio.Reader, maxContentLength int) (map[string]any, error) {
	headers, err := ReadHeaders(reader)
	if err != nil {
		return nil, err
	}
	if headers == nil {
		return nil, nil
	}

	length, err := ParseContentLength(headers, maxContentLength)
	if err != nil {
		return nil, err
	}

	body := make([]byte, length)
	read, err := io.ReadFull(reader, body)
	if err != nil {
		return nil, LspProtocolError{
			Message: fmt.Sprintf("消息体不完整：声明 %d 字节，实际 %d 字节", length, read),
		}
	}

	var message map[string]any
	if err := json.Unmarshal(body, &message); err != nil {
		return nil, LspProtocolError{
			Message: "消息体不是合法 JSON：" + err.Error(),
		}
	}
	if message == nil {
		return nil, LspProtocolError{Message: "JSON-RPC 消息必须是对像"}
	}
	return message, nil
}

// NormalizeRpcError 把各种形态的错误归一成 LspRpcError。
//
// 对应 _normalize_error。三种输入：
//
//  1. 对象 → 取 code / message / data，**缺 code 时用 -32603**
//     （JSON-RPC 的 "internal error"，是唯一安全的猜测）
//  2. 字符串 → code 0（不是标准 JSON-RPC，但对方这么发了）
//  3. 其他 → code -32603 + 描述
//
// 第 1 条里「缺 message」也要给一个可见的说明——空消息会让
// 用户看到「错误 [] 」这种无用输出。
func NormalizeRpcError(raw any, requestID int) LspRpcError {
	switch typed := raw.(type) {
	case map[string]any:
		code := -32603
		if rawCode, ok := typed["code"]; ok {
			if parsed, ok := toIntStrictValue(rawCode); ok {
				code = parsed
			}
		}

		message, _ := typed["message"].(string)
		if message == "" {
			message = fmt.Sprintf("（错误消息缺失，data=%v）", typed["data"])
		}

		return LspRpcError{
			Code:      code,
			Message:   message,
			Data:      typed["data"],
			RequestID: requestID,
		}

	case string:
		return LspRpcError{Code: 0, Message: typed, RequestID: requestID}

	default:
		return LspRpcError{
			Code:      -32603,
			Message:   fmt.Sprintf("无法识别的错误形态：%v", raw),
			RequestID: requestID,
		}
	}
}

// toIntStrictValue 严格取整数（bool 不算）。
func toIntStrictValue(value any) (int, bool) {
	switch typed := value.(type) {
	case bool:
		return 0, false
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, false
		}
		return int(parsed), true
	default:
		return 0, false
	}
}

// DefaultServerResponse 生成对服务器请求的默认响应。
//
// 对应 _default_server_response。三类：
//
//  1. **`workspace/configuration` 要按 items 数量返回等长的 null 数组**——
//     返回单个 null 会让服务器把配置错位
//  2. 四个已知的「通知型请求」返回 `{"result": null}`
//  3. 其余返回 -32601（方法不存在）
//
// 第 3 条是诚实的：客户端不支持的方法就该明确报错，
// 而不是返回 null 让对方以为成功了。
func DefaultServerResponse(method string, params map[string]any) map[string]any {
	if method == "workspace/configuration" {
		count := 0
		if items, ok := params["items"].([]any); ok {
			count = len(items)
		}
		results := make([]any, count)
		return map[string]any{"result": results}
	}

	switch method {
	case "client/registerCapability",
		"client/unregisterCapability",
		"window/workDoneProgress/create",
		"window/showMessageRequest",
		"workspace/workspaceFolders":
		return map[string]any{"result": nil}
	}

	return map[string]any{
		"error": map[string]any{
			"code":    -32601,
			"message": fmt.Sprintf("客户端不支持服务器请求：%s", method),
		},
	}
}

// InternalErrorResponse 返回内部错误的响应体。
//
// 对应 _handle_server_request 里 except 分支的 error 对象。
func InternalErrorResponse() map[string]any {
	return map[string]any{
		"error": map[string]any{
			"code":    -32603,
			"message": "客户端内部错误",
		},
	}
}

// BuildRpcRequest 构造一条 JSON-RPC 请求消息。
func BuildRpcRequest(id int, method string, params map[string]any) map[string]any {
	message := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		message["params"] = params
	}
	return message
}

// BuildRpcNotification 构造一条 JSON-RPC 通知（无 id）。
func BuildRpcNotification(method string, params map[string]any) map[string]any {
	message := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	}
	if params != nil {
		message["params"] = params
	}
	return message
}

// BuildRpcResult 构造一条成功响应。
func BuildRpcResult(id any, result any) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	}
}

// BuildRpcError 构造一条错误响应。
func BuildRpcError(id any, code int, message string) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	}
}

// ClassifyMessage 判断一条消息的类型。
//
// 对应 _dispatch 里的分支。三种：
//   - 有 method 且有 id → 服务器请求（要应答）
//   - 有 method 无 id → 服务器通知（不需应答）
//   - 无 method 有 id → 对客户端请求的响应
const (
	// RpcKindServerRequest 是服务器发起的请求。
	RpcKindServerRequest = "server_request"
	// RpcKindServerNotification 是服务器发起的通知。
	RpcKindServerNotification = "server_notification"
	// RpcKindResponse 是对客户端请求的响应。
	RpcKindResponse = "response"
	// RpcKindUnknown 是无法识别的消息。
	RpcKindUnknown = "unknown"
)

// ClassifyMessage 返回消息类型。
func ClassifyMessage(message map[string]any) string {
	_, hasMethod := message["method"]
	_, hasID := message["id"]

	switch {
	case hasMethod && hasID:
		return RpcKindServerRequest
	case hasMethod:
		return RpcKindServerNotification
	case hasID:
		return RpcKindResponse
	default:
		return RpcKindUnknown
	}
}

// MethodOf 取消息的方法名。
func MethodOf(message map[string]any) string {
	method, _ := message["method"].(string)
	return method
}

// IDOf 取消息的 ID（可能是数字或字符串）。
func IDOf(message map[string]any) any {
	return message["id"]
}
