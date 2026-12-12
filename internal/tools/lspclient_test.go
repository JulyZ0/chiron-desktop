package tools

import (
	"bufio"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestLspClientConstants(t *testing.T) {
	// 与 client.py:12-14 一致
	if LSPMaxContentLength != 8<<20 {
		t.Fatalf("上限应为 8MB，实际 %d", LSPMaxContentLength)
	}
	if LSPContentLengthHeader != "content-length" {
		t.Fatalf("头名不对：%q", LSPContentLengthHeader)
	}
	if LSPHeaderSeparator != "\r\n\r\n" {
		t.Fatalf("分隔符不对：%q", LSPHeaderSeparator)
	}
}

// ---------- 编码 ----------

func TestEncodeMessage(t *testing.T) {
	message := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
	}

	encoded, err := EncodeMessage(message)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	text := string(encoded)
	// 应有头
	if !strings.HasPrefix(text, "Content-Length: ") {
		t.Fatalf("应含长度头：%q", text[:40])
	}
	// 应有分隔符
	if !strings.Contains(text, "\r\n\r\n") {
		t.Fatalf("应含分隔符：%q", text)
	}

	// 长度应是体的字节数
	parts := strings.SplitN(text, "\r\n\r\n", 2)
	if len(parts) != 2 {
		t.Fatalf("应分成头与体：%q", text)
	}
	declared := strings.TrimPrefix(parts[0], "Content-Length: ")
	var length int
	if _, err := fmt.Sscanf(declared, "%d", &length); err != nil {
		t.Fatalf("长度不是数字：%q", declared)
	}
	if length != len(parts[1]) {
		t.Fatalf("声明的长度 %d 与实际 %d 不符", length, len(parts[1]))
	}
}

// **长度是字节数不是字符数**。
func TestEncodeMessageByteLength(t *testing.T) {
	message := map[string]any{"text": "中文内容"}

	encoded, _ := EncodeMessage(message)
	text := string(encoded)
	parts := strings.SplitN(text, "\r\n\r\n", 2)

	var length int
	_, _ = fmt.Sscanf(strings.TrimPrefix(parts[0], "Content-Length: "), "%d", &length)

	// 中文一字三字节，"中文内容" 是 12 字节
	if length != len(parts[1]) {
		t.Fatalf("应按字节计：声明 %d 实际 %d", length, len(parts[1]))
	}
	if length <= len([]rune(parts[1])) {
		t.Fatal("字节数应大于字符数")
	}
}

// **不转义 HTML 字符**：默认行为会把 < > & 转成 \u003c 等。
func TestEncodeMessageNoHTMLEscape(t *testing.T) {
	message := map[string]any{"text": "a < b & c > d"}

	encoded, _ := EncodeMessage(message)
	text := string(encoded)

	if strings.Contains(text, `\u003c`) {
		t.Fatalf("不该转义 <：%q", text)
	}
	if strings.Contains(text, `\u0026`) {
		t.Fatalf("不该转义 &：%q", text)
	}
}

// 紧凑格式：无空格。
func TestEncodeMessageCompact(t *testing.T) {
	message := map[string]any{"a": 1, "b": 2}

	encoded, _ := EncodeMessage(message)
	if strings.Contains(string(encoded), `": `) {
		t.Fatalf("应是紧凑格式：%q", encoded)
	}
}

// ---------- 头解析 ----------

func TestReadHeaders(t *testing.T) {
	input := "Content-Length: 42\r\nContent-Type: application/json\r\n\r\n"

	headers, err := ReadHeaders(bufio.NewReader(strings.NewReader(input)))
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if headers["content-length"] != "42" {
		t.Fatalf("长度不对：%v", headers)
	}
	if headers["content-type"] != "application/json" {
		t.Fatalf("类型不对：%v", headers)
	}
	// 键应小写
	for key := range headers {
		if key != strings.ToLower(key) {
			t.Fatalf("键应小写：%q", key)
		}
	}
}

// EOF 且无头 → nil（正常关闭）。
func TestReadHeadersEOF(t *testing.T) {
	headers, err := ReadHeaders(bufio.NewReader(strings.NewReader("")))
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if headers != nil {
		t.Fatalf("应返回 nil：%v", headers)
	}
}

// EOF 但已有头 → 协议错误。
func TestReadHeadersIncomplete(t *testing.T) {
	input := "Content-Length: 42\r\n" // 没有空行结束

	_, err := ReadHeaders(bufio.NewReader(strings.NewReader(input)))
	if err == nil {
		t.Fatal("应报协议错误")
	}
	if !strings.Contains(err.Error(), "EOF") {
		t.Fatalf("应说明 EOF：%v", err)
	}
}

// 缺冒号 → 协议错误。
func TestReadHeadersNoColon(t *testing.T) {
	input := "BadHeader\r\n\r\n"

	_, err := ReadHeaders(bufio.NewReader(strings.NewReader(input)))
	if err == nil {
		t.Fatal("应报协议错误")
	}
	if !strings.Contains(err.Error(), "冒号") {
		t.Fatalf("应说明缺冒号：%v", err)
	}
}

// 只有换行符（\n 而非 \r\n）也要能处理。
func TestReadHeadersLFOnly(t *testing.T) {
	input := "Content-Length: 10\n\n"

	headers, err := ReadHeaders(bufio.NewReader(strings.NewReader(input)))
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if headers["content-length"] != "10" {
		t.Fatalf("长度不对：%v", headers)
	}
}

// ---------- 长度解析 ----------

func TestParseContentLength(t *testing.T) {
	length, err := ParseContentLength(map[string]string{"content-length": "42"}, 0)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if length != 42 {
		t.Fatalf("长度不对：%d", length)
	}

	// 前后空白
	length, err = ParseContentLength(map[string]string{"content-length": "  42  "}, 0)
	if err != nil || length != 42 {
		t.Fatalf("应容忍空白：%d %v", length, err)
	}
}

func TestParseContentLengthMissing(t *testing.T) {
	_, err := ParseContentLength(map[string]string{}, 0)
	if err == nil {
		t.Fatal("缺头应报错")
	}
	if !strings.Contains(err.Error(), "Content-Length") {
		t.Fatalf("错误应说明：%v", err)
	}
}

func TestParseContentLengthInvalid(t *testing.T) {
	invalid := map[string]string{"content-length": "abc"}
	if _, err := ParseContentLength(invalid, 0); err == nil {
		t.Fatal("非整数应报错")
	}
}

// 负数要拒绝。
func TestParseContentLengthNegative(t *testing.T) {
	_, err := ParseContentLength(map[string]string{"content-length": "-1"}, 0)
	if err == nil {
		t.Fatal("负数应报错")
	}
	if !strings.Contains(err.Error(), "负数") {
		t.Fatalf("错误应说明：%v", err)
	}
}

// **超上限要拒绝**：对方可能已损坏，读下去会打爆内存。
func TestParseContentLengthTooLarge(t *testing.T) {
	_, err := ParseContentLength(map[string]string{"content-length": "1000"}, 100)
	if err == nil {
		t.Fatal("超上限应报错")
	}
	if !strings.Contains(err.Error(), "超过上限") {
		t.Fatalf("错误应说明：%v", err)
	}

	// 恰好等于上限应通过
	length, err := ParseContentLength(map[string]string{"content-length": "100"}, 100)
	if err != nil || length != 100 {
		t.Fatalf("恰好上限应通过：%d %v", length, err)
	}
}

// ---------- 消息读取 ----------

func TestReadMessage(t *testing.T) {
	body := `{"jsonrpc":"2.0","id":1,"result":null}`
	input := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)

	message, err := ReadMessage(bufio.NewReader(strings.NewReader(input)), 0)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if message["id"] != float64(1) {
		t.Fatalf("id 不对：%v", message["id"])
	}
	if message["jsonrpc"] != "2.0" {
		t.Fatalf("jsonrpc 不对：%v", message)
	}
}

// 空输入返回 nil（对端正常关闭）。
func TestReadMessageEOF(t *testing.T) {
	message, err := ReadMessage(bufio.NewReader(strings.NewReader("")), 0)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if message != nil {
		t.Fatalf("应返回 nil：%v", message)
	}
}

// 体不完整要报错。
func TestReadMessageIncomplete(t *testing.T) {
	input := "Content-Length: 100\r\n\r\nshort"

	_, err := ReadMessage(bufio.NewReader(strings.NewReader(input)), 0)
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "不完整") {
		t.Fatalf("错误应说明：%v", err)
	}
}

// 体不是 JSON 要报错。
func TestReadMessageBadJSON(t *testing.T) {
	input := "Content-Length: 5\r\n\r\n{bad}"

	_, err := ReadMessage(bufio.NewReader(strings.NewReader(input)), 0)
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "JSON") {
		t.Fatalf("错误应说明：%v", err)
	}
}

// 体是 JSON 但不是对象。
func TestReadMessageNonObject(t *testing.T) {
	body := `[1,2,3]`
	input := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)

	_, err := ReadMessage(bufio.NewReader(strings.NewReader(input)), 0)
	if err == nil {
		t.Fatal("非对象应报错")
	}
}

// 往返：编码后能读回。
func TestEncodeReadRoundTrip(t *testing.T) {
	original := map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "textDocument/didOpen",
		"params": map[string]any{
			"text": "内容",
		},
	}

	encoded, err := EncodeMessage(original)
	if err != nil {
		t.Fatalf("编码失败：%v", err)
	}

	decoded, err := ReadMessage(bufio.NewReader(strings.NewReader(string(encoded))), 0)
	if err != nil {
		t.Fatalf("解码失败：%v", err)
	}

	if decoded["method"] != "textDocument/didOpen" {
		t.Fatalf("方法丢失：%v", decoded)
	}
	params := decoded["params"].(map[string]any)
	if params["text"] != "内容" {
		t.Fatalf("中文内容应保持：%v", params["text"])
	}
}

// ---------- 错误归一 ----------

func TestNormalizeRpcErrorObject(t *testing.T) {
	error := NormalizeRpcError(map[string]any{
		"code":    -32600,
		"message": "无效请求",
		"data":    map[string]any{"detail": "x"},
	}, 7)

	if error.Code != -32600 {
		t.Fatalf("code 不对：%d", error.Code)
	}
	if error.Message != "无效请求" {
		t.Fatalf("message 不对：%q", error.Message)
	}
	if error.RequestID != 7 {
		t.Fatalf("requestID 不对：%d", error.RequestID)
	}
	if error.Data == nil {
		t.Fatal("data 应保留")
	}
}

// **缺 code 时用 -32603**（JSON-RPC 的 internal error）。
func TestNormalizeRpcErrorMissingCode(t *testing.T) {
	error := NormalizeRpcError(map[string]any{"message": "x"}, 1)
	if error.Code != -32603 {
		t.Fatalf("应用 -32603，实际 %d", error.Code)
	}

	// code 不是整数
	error = NormalizeRpcError(map[string]any{"code": "bad", "message": "x"}, 1)
	if error.Code != -32603 {
		t.Fatalf("应用 -32603，实际 %d", error.Code)
	}
}

// message 缺失要给可见说明——空消息让用户看到「错误 []」。
func TestNormalizeRpcErrorMissingMessage(t *testing.T) {
	error := NormalizeRpcError(map[string]any{"code": -1}, 1)
	if error.Message == "" {
		t.Fatal("不该是空消息")
	}
	if !strings.Contains(error.Message, "缺失") {
		t.Fatalf("应说明缺失：%q", error.Message)
	}
}

// 字符串形态。
func TestNormalizeRpcErrorString(t *testing.T) {
	error := NormalizeRpcError("出错了", 1)
	if error.Code != 0 {
		t.Fatalf("字符串应给 code 0，实际 %d", error.Code)
	}
	if error.Message != "出错了" {
		t.Fatalf("message 不对：%q", error.Message)
	}
}

// 其他形态。
func TestNormalizeRpcErrorOther(t *testing.T) {
	for _, raw := range []any{nil, 42, []any{1, 2}} {
		error := NormalizeRpcError(raw, 1)
		if error.Code != -32603 {
			t.Errorf("%v 应给 -32603，实际 %d", raw, error.Code)
		}
		if error.Message == "" {
			t.Errorf("%v 不该是空消息", raw)
		}
	}
}

// RpcError 的 Error() 格式。
func TestLspRpcErrorFormat(t *testing.T) {
	error := LspRpcError{Code: -32600, Message: "无效请求"}
	text := error.Error()

	if !strings.Contains(text, "-32600") {
		t.Fatalf("应含 code：%q", text)
	}
	if !strings.Contains(text, "无效请求") {
		t.Fatalf("应含 message：%q", text)
	}
}

// ---------- 默认响应 ----------

// **`workspace/configuration` 要按 items 数量返回等长数组**。
func TestDefaultServerResponseConfiguration(t *testing.T) {
	params := map[string]any{
		"items": []any{
			map[string]any{"section": "a"},
			map[string]any{"section": "b"},
			map[string]any{"section": "c"},
		},
	}

	response := DefaultServerResponse("workspace/configuration", params)
	results, ok := response["result"].([]any)
	if !ok {
		t.Fatalf("应有 result 数组：%v", response)
	}
	if len(results) != 3 {
		t.Fatalf("应返回 3 个 null：%d", len(results))
	}
	for _, item := range results {
		if item != nil {
			t.Fatalf("每项应是 null：%v", item)
		}
	}
}

// items 缺失时返回空数组。
func TestDefaultServerResponseConfigurationNoItems(t *testing.T) {
	response := DefaultServerResponse("workspace/configuration", map[string]any{})
	results := response["result"].([]any)
	if len(results) != 0 {
		t.Fatalf("应是空数组：%v", results)
	}

	// params 为 nil
	response = DefaultServerResponse("workspace/configuration", nil)
	results = response["result"].([]any)
	if len(results) != 0 {
		t.Fatalf("应是空数组：%v", results)
	}
}

// 四个已知方法返回 null。
func TestDefaultServerResponseKnown(t *testing.T) {
	known := []string{
		"client/registerCapability",
		"client/unregisterCapability",
		"window/workDoneProgress/create",
		"window/showMessageRequest",
		"workspace/workspaceFolders",
	}

	for _, method := range known {
		response := DefaultServerResponse(method, nil)
		if _, ok := response["result"]; !ok {
			t.Errorf("%q 应有 result：%v", method, response)
		}
		if response["result"] != nil {
			t.Errorf("%q 的 result 应是 nil：%v", method, response["result"])
		}
	}
}

// **未知方法要明确报错**：返回 null 会让对方以为成功了。
func TestDefaultServerResponseUnknown(t *testing.T) {
	response := DefaultServerResponse("unknown/method", nil)

	errorObject, ok := response["error"].(map[string]any)
	if !ok {
		t.Fatalf("应有 error：%v", response)
	}
	if errorObject["code"] != -32601 {
		t.Fatalf("应用 -32601：%v", errorObject["code"])
	}
	if !strings.Contains(errorObject["message"].(string), "unknown/method") {
		t.Fatalf("应含方法名：%v", errorObject["message"])
	}
}

func TestInternalErrorResponse(t *testing.T) {
	response := InternalErrorResponse()
	errorObject := response["error"].(map[string]any)

	if errorObject["code"] != -32603 {
		t.Fatalf("应用 -32603：%v", errorObject["code"])
	}
}

// ---------- 消息构造 ----------

func TestBuildRpcRequest(t *testing.T) {
	message := BuildRpcRequest(1, "initialize", map[string]any{"x": 1})

	if message["jsonrpc"] != "2.0" {
		t.Fatalf("jsonrpc 不对：%v", message)
	}
	if message["id"] != 1 {
		t.Fatalf("id 不对：%v", message)
	}
	if message["method"] != "initialize" {
		t.Fatalf("method 不对：%v", message)
	}

	// nil params 不应出现
	message = BuildRpcRequest(2, "shutdown", nil)
	if _, exists := message["params"]; exists {
		t.Fatalf("nil params 不该出现：%v", message)
	}
}

// 通知没有 id。
func TestBuildRpcNotification(t *testing.T) {
	message := BuildRpcNotification("initialized", map[string]any{})

	if _, exists := message["id"]; exists {
		t.Fatalf("通知不该有 id：%v", message)
	}
	if message["method"] != "initialized" {
		t.Fatalf("method 不对：%v", message)
	}
}

func TestBuildRpcResult(t *testing.T) {
	message := BuildRpcResult(1, map[string]any{"capabilities": map[string]any{}})

	if message["id"] != 1 {
		t.Fatalf("id 不对：%v", message)
	}
	if message["result"] == nil {
		t.Fatalf("应有 result：%v", message)
	}
}

func TestBuildRpcError(t *testing.T) {
	message := BuildRpcError(1, -32600, "无效请求")

	errorObject := message["error"].(map[string]any)
	if errorObject["code"] != -32600 {
		t.Fatalf("code 不对：%v", errorObject)
	}
	if errorObject["message"] != "无效请求" {
		t.Fatalf("message 不对：%v", errorObject)
	}
}

// ---------- 消息分类 ----------

func TestClassifyMessage(t *testing.T) {
	cases := []struct {
		name    string
		message map[string]any
		want    string
	}{
		{"服务器请求", map[string]any{"method": "workspace/configuration", "id": 1}, RpcKindServerRequest},
		{"服务器通知", map[string]any{"method": "window/logMessage"}, RpcKindServerNotification},
		{"响应", map[string]any{"id": 1, "result": nil}, RpcKindResponse},
		{"未知", map[string]any{"foo": "bar"}, RpcKindUnknown},
	}

	for _, c := range cases {
		if got := ClassifyMessage(c.message); got != c.want {
			t.Errorf("%s：应为 %q，实际 %q", c.name, c.want, got)
		}
	}
}

func TestMethodOf(t *testing.T) {
	if got := MethodOf(map[string]any{"method": "initialize"}); got != "initialize" {
		t.Fatalf("应取值：%q", got)
	}
	if got := MethodOf(map[string]any{}); got != "" {
		t.Fatalf("缺失应返回空：%q", got)
	}
	if got := MethodOf(map[string]any{"method": 42}); got != "" {
		t.Fatalf("非字符串应返回空：%q", got)
	}
}

func TestIDOf(t *testing.T) {
	if got := IDOf(map[string]any{"id": 7}); got != 7 {
		t.Fatalf("数字 id 不对：%v", got)
	}
	if got := IDOf(map[string]any{"id": "abc"}); got != "abc" {
		t.Fatalf("字符串 id 不对：%v", got)
	}
	if got := IDOf(map[string]any{}); got != nil {
		t.Fatalf("缺失应返回 nil：%v", got)
	}
}

// ---------- 端到端 ----------

// 完整的消息生命周期：构造 → 编码 → 读回 → 分类。
func TestLspMessageLifecycle(t *testing.T) {
	// 服务器发来一个请求
	serverRequest := BuildRpcRequest(3, "workspace/configuration", map[string]any{
		"items": []any{map[string]any{"section": "python"}},
	})

	encoded, err := EncodeMessage(serverRequest)
	if err != nil {
		t.Fatalf("编码失败：%v", err)
	}

	decoded, err := ReadMessage(bufio.NewReader(strings.NewReader(string(encoded))), 0)
	if err != nil {
		t.Fatalf("解码失败：%v", err)
	}

	// 分类
	if kind := ClassifyMessage(decoded); kind != RpcKindServerRequest {
		t.Fatalf("应是服务器请求：%q", kind)
	}

	// 生成响应
	method := MethodOf(decoded)
	params, _ := decoded["params"].(map[string]any)
	response := DefaultServerResponse(method, params)

	// 响应应有 1 个 null
	results := response["result"].([]any)
	if len(results) != 1 {
		t.Fatalf("应返回 1 个 null：%v", results)
	}

	// 构造最终响应并编码
	final := BuildRpcResult(IDOf(decoded), response["result"])
	if _, err := EncodeMessage(final); err != nil {
		t.Fatalf("响应编码失败：%v", err)
	}
}

// JSON 数字解码后是 float64。
func TestLspIDFloat64(t *testing.T) {
	body := `{"id":42}`
	input := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)

	message, err := ReadMessage(bufio.NewReader(strings.NewReader(input)), 0)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// Go 的 json 解码数字为 float64
	if _, ok := message["id"].(float64); !ok {
		t.Fatalf("id 应是 float64：%T", message["id"])
	}
}

// 确保 json 包被使用（编译期检查）。
var _ = json.Marshal
