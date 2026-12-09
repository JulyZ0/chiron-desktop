package providers

import (
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

func TestToolArgumentsToInput(t *testing.T) {
	// 正常 JSON 字符串
	got := ToolArgumentsToInput(`{"q":"hello"}`, "call-1")
	if got["q"] != "hello" {
		t.Fatalf("应解析出对象：%v", got)
	}

	// 已是对象
	got = ToolArgumentsToInput(map[string]any{"x": 1}, "call-2")
	if got["x"] != 1 {
		t.Fatalf("对象应原样返回：%v", got)
	}

	// nil 与空串
	if got := ToolArgumentsToInput(nil, "call-3"); len(got) != 0 {
		t.Fatalf("nil 应返回空对象：%v", got)
	}
	if got := ToolArgumentsToInput("   ", "call-4"); len(got) != 0 {
		t.Fatalf("空白应返回空对象：%v", got)
	}
}

// 半截 JSON 要回放成占位符而不是让请求失败：
// 让整个请求失败等于用户永远无法继续这段对话。
func TestToolArgumentsTruncatedBecomesPlaceholder(t *testing.T) {
	ResetTruncatedWarnings()
	got := ToolArgumentsToInput(`{"q":"hel`, "call-trunc")

	if _, ok := got["_raw"]; !ok {
		t.Fatalf("应有 _raw 占位：%v", got)
	}
	if _, ok := got["_note"]; !ok {
		t.Fatalf("应有 _note 说明：%v", got)
	}
	note := got["_note"].(string)
	if !strings.Contains(note, "not executed") {
		t.Fatalf("说明应指出该调用未执行：%q", note)
	}
}

// 占位符里的原始内容要截断，避免超长垃圾撑爆请求。
func TestToolArgumentsPlaceholderTruncates(t *testing.T) {
	ResetTruncatedWarnings()
	long := strings.Repeat("x", truncatedInputPreview*2)
	got := ToolArgumentsToInput(long, "call-long")
	raw := got["_raw"].(string)
	if len(raw) > truncatedInputPreview {
		t.Fatalf("预览应截断到 %d，实际 %d", truncatedInputPreview, len(raw))
	}
}

// 非对象的 JSON（如数组）走 _raw 占位。
func TestToolArgumentsNonObjectJSON(t *testing.T) {
	ResetTruncatedWarnings()
	got := ToolArgumentsToInput(`[1,2,3]`, "call-arr")
	if _, ok := got["_raw"]; !ok {
		t.Fatalf("非对象应有 _raw：%v", got)
	}
}

func TestWarnOnce(t *testing.T) {
	ResetTruncatedWarnings()
	if !warnOnceFor("id-1") {
		t.Fatal("首次应警告")
	}
	if warnOnceFor("id-1") {
		t.Fatal("第二次不该警告")
	}
	if !warnOnceFor("id-2") {
		t.Fatal("不同 ID 应警告")
	}
	// 空 ID 从不警告
	if warnOnceFor("") {
		t.Fatal("空 ID 不该警告")
	}
}

// ---------- schema ----------

func TestSchemaToInputSchema(t *testing.T) {
	// 对象原样
	schema := map[string]any{"type": "object", "properties": map[string]any{"a": "b"}}
	if got := SchemaToInputSchema(schema, "tool"); got["type"] != "object" {
		t.Fatalf("应原样返回：%v", got)
	}

	// JSON 字符串解析
	got := SchemaToInputSchema(`{"type":"object","properties":{}}`, "tool")
	if got["type"] != "object" {
		t.Fatalf("应解析字符串：%v", got)
	}

	// nil 返回宽松 schema
	got = SchemaToInputSchema(nil, "tool")
	if got["type"] != "object" {
		t.Fatalf("nil 应返回宽松 schema：%v", got)
	}

	// 坏 JSON 也返回宽松 schema 而不是报错
	got = SchemaToInputSchema(`{bad json`, "tool")
	if got["type"] != "object" {
		t.Fatalf("坏 JSON 应回落：%v", got)
	}
	if _, ok := got["properties"]; !ok {
		t.Fatalf("宽松 schema 应含 properties：%v", got)
	}
}

// ---------- content ----------

func TestAnthropicContentText(t *testing.T) {
	if got := AnthropicContent("hello"); got != "hello" {
		t.Fatalf("字符串应原样返回：%v", got)
	}
}

func TestAnthropicContentImageConversion(t *testing.T) {
	content := []map[string]any{
		{"type": "text", "text": "look at this"},
		{"type": "image_url", "image_url": map[string]any{
			"url": "data:image/png;base64,AAAABBBB",
		}},
	}

	got := AnthropicContent(content)
	blocks, ok := got.([]map[string]any)
	if !ok || len(blocks) != 2 {
		t.Fatalf("应有 2 个块：%v", got)
	}

	image := blocks[1]
	if image["type"] != "image" {
		t.Fatalf("块类型不对：%v", image)
	}
	source, ok := image["source"].(map[string]any)
	if !ok {
		t.Fatalf("应有 source：%v", image)
	}
	if source["type"] != "base64" {
		t.Fatalf("source 类型不对：%v", source)
	}
	if source["media_type"] != "image/png" {
		t.Fatalf("media_type 不对：%v", source)
	}
	if source["data"] != "AAAABBBB" {
		t.Fatalf("data 不对：%v", source)
	}
}

// 不支持的图片类型丢掉而不是报错。
func TestAnthropicContentDropsUnsupportedImage(t *testing.T) {
	content := []map[string]any{
		{"type": "image_url", "image_url": map[string]any{
			"url": "data:image/bmp;base64,AAA",
		}},
	}
	got := AnthropicContent(content)
	if got != "" {
		t.Fatalf("不支持的类型应被丢弃，实际 %v", got)
	}

	// 非 data URL 也丢弃
	content = []map[string]any{
		{"type": "image_url", "image_url": map[string]any{"url": "https://example.com/x.png"}},
	}
	if got := AnthropicContent(content); got != "" {
		t.Fatalf("非 data URL 应被丢弃，实际 %v", got)
	}
}

func TestSystemText(t *testing.T) {
	if got := SystemText("plain"); got != "plain" {
		t.Fatalf("字符串应原样：%q", got)
	}

	// 多条文本块用换行连接
	content := []map[string]any{
		{"type": "text", "text": "line1"},
		{"type": "image", "source": map[string]any{}},
		{"type": "text", "text": "line2"},
	}
	if got := SystemText(content); got != "line1\nline2" {
		t.Fatalf("应只拼文本块：%q", got)
	}
}

// ---------- 消息转换 ----------

func TestConvertAnthropicMessagesSystem(t *testing.T) {
	messages := []gateway.ChatMessage{
		{Role: "system", Content: "you are helpful"},
		{Role: "system", Content: "be brief"},
		{Role: "user", Content: "hi"},
	}

	system, result := ConvertAnthropicMessages(messages)

	// 多条 system 合并成一个字符串
	if text, ok := system.(string); !ok || text != "you are helpful\n\nbe brief" {
		t.Fatalf("system 合并不对：%v", system)
	}
	// system 不该出现在 messages 里
	if len(result) != 1 {
		t.Fatalf("messages 应只剩 1 条，实际 %d：%v", len(result), result)
	}
	if result[0]["role"] != "user" {
		t.Fatalf("role 不对：%v", result[0])
	}
}

// 有 cache_breakpoint 时 system 转成块数组并附 cache_control。
func TestConvertAnthropicMessagesCacheBreakpoint(t *testing.T) {
	messages := []gateway.ChatMessage{
		{Role: "system", Content: "cached part", CacheBreakpoint: true},
		{Role: "system", Content: "normal part"},
		{Role: "user", Content: "hi"},
	}

	system, _ := ConvertAnthropicMessages(messages)
	blocks, ok := system.([]map[string]any)
	if !ok || len(blocks) != 2 {
		t.Fatalf("应为 2 个块：%v", system)
	}
	if _, hasCache := blocks[0]["cache_control"]; !hasCache {
		t.Fatalf("第一块应有 cache_control：%v", blocks[0])
	}
	if _, hasCache := blocks[1]["cache_control"]; hasCache {
		t.Fatalf("第二块不该有 cache_control：%v", blocks[1])
	}
}

// tool 结果要包成 user + tool_result 块（Anthropic 没有 tool 角色）。
func TestConvertAnthropicMessagesToolResult(t *testing.T) {
	messages := []gateway.ChatMessage{
		{Role: "user", Content: "search for x"},
		{Role: "assistant", ToolCalls: []gateway.ToolCall{
			{ID: "call-1", Name: "search", Arguments: `{"q":"x"}`},
		}},
		{Role: "tool", ToolCallID: "call-1", Content: "found it"},
	}

	_, result := ConvertAnthropicMessages(messages)
	if len(result) != 3 {
		t.Fatalf("应有 3 条：%v", result)
	}

	// assistant 的工具调用转成 tool_use 块
	assistant := result[1]
	if assistant["role"] != "assistant" {
		t.Fatalf("role 不对：%v", assistant)
	}
	content := assistant["content"].([]map[string]any)
	if len(content) != 1 || content[0]["type"] != "tool_use" {
		t.Fatalf("应有 tool_use 块：%v", content)
	}
	if content[0]["id"] != "call-1" || content[0]["name"] != "search" {
		t.Fatalf("tool_use 字段不对：%v", content[0])
	}
	input := content[0]["input"].(map[string]any)
	if input["q"] != "x" {
		t.Fatalf("input 应已解析成对象：%v", input)
	}

	// tool 结果转成 user + tool_result
	toolMsg := result[2]
	if toolMsg["role"] != "user" {
		t.Fatalf("tool 应转成 user，实际 %v", toolMsg["role"])
	}
	toolContent := toolMsg["content"].([]map[string]any)
	if toolContent[0]["type"] != "tool_result" {
		t.Fatalf("应为 tool_result：%v", toolContent)
	}
	if toolContent[0]["tool_use_id"] != "call-1" {
		t.Fatalf("tool_use_id 不对：%v", toolContent[0])
	}
}

// assistant 既有文本又有工具调用时，文本作为独立块在前。
func TestConvertAnthropicMessagesAssistantTextAndTools(t *testing.T) {
	messages := []gateway.ChatMessage{
		{Role: "assistant", Content: "let me search", ToolCalls: []gateway.ToolCall{
			{ID: "c1", Name: "search", Arguments: "{}"},
		}},
	}
	_, result := ConvertAnthropicMessages(messages)
	content := result[0]["content"].([]map[string]any)
	if len(content) != 2 {
		t.Fatalf("应有 2 个块：%v", content)
	}
	if content[0]["type"] != "text" {
		t.Fatalf("文本块应在前面：%v", content)
	}
	if content[1]["type"] != "tool_use" {
		t.Fatalf("工具块应在后面：%v", content)
	}
}

func TestConvertAnthropicMessagesEmptySystem(t *testing.T) {
	messages := []gateway.ChatMessage{
		{Role: "system", Content: ""},
		{Role: "user", Content: "hi"},
	}
	system, result := ConvertAnthropicMessages(messages)
	if system != "" {
		t.Fatalf("空 system 应返回空串：%v", system)
	}
	if len(result) != 1 {
		t.Fatalf("应只有 1 条：%v", result)
	}
}

// ---------- 工具转换 ----------

func TestConvertAnthropicTools(t *testing.T) {
	// 裸定义
	tools := []map[string]any{{
		"name":        "search",
		"description": "web search",
		"parameters":  map[string]any{"type": "object"},
	}}
	got := ConvertAnthropicTools(tools)
	if len(got) != 1 {
		t.Fatalf("应有 1 个：%v", got)
	}
	if got[0]["name"] != "search" || got[0]["description"] != "web search" {
		t.Fatalf("字段不对：%v", got[0])
	}
	if _, ok := got[0]["input_schema"]; !ok {
		t.Fatalf("应有 input_schema：%v", got[0])
	}

	// 带 function 包装
	tools = []map[string]any{{
		"type": "function",
		"function": map[string]any{
			"name": "calc", "description": "math",
		},
	}}
	got = ConvertAnthropicTools(tools)
	if got[0]["name"] != "calc" {
		t.Fatalf("应解包 function：%v", got[0])
	}
}

// ---------- usage ----------

// Anthropic 把输入拆成三段，**三者都要计入总输入**。
// 只算 input_tokens 会让开了 prompt cache 的请求看起来几乎没消耗。
func TestAnthropicUsageSumsAllThree(t *testing.T) {
	total, cached := AnthropicUsage(map[string]any{
		"input_tokens":                100,
		"cache_creation_input_tokens": 200,
		"cache_read_input_tokens":     300,
	})
	if total != 600 {
		t.Fatalf("总输入应为 600，实际 %d", total)
	}
	if cached != 300 {
		t.Fatalf("缓存命中应为 300，实际 %d", cached)
	}
}

func TestAnthropicUsagePlain(t *testing.T) {
	total, cached := AnthropicUsage(map[string]any{"input_tokens": 50})
	if total != 50 || cached != 0 {
		t.Fatalf("无缓存时应为 (50,0)，实际 (%d,%d)", total, cached)
	}
}

func TestAnthropicUsageNil(t *testing.T) {
	total, cached := AnthropicUsage(nil)
	if total != 0 || cached != 0 {
		t.Fatalf("nil 应返回 (0,0)，实际 (%d,%d)", total, cached)
	}
}

// 兼容 OpenAI 风格的嵌套字段。
func TestAnthropicUsageFallsBackToOpenAIStyle(t *testing.T) {
	_, cached := AnthropicUsage(map[string]any{
		"input_tokens": 10,
		"prompt_tokens_details": map[string]any{
			"cached_tokens": float64(40),
		},
	})
	if cached != 40 {
		t.Fatalf("应回落到 OpenAI 风格字段，实际 %d", cached)
	}
}

func TestAnthropicCacheWrite(t *testing.T) {
	if got := AnthropicCacheWrite(map[string]any{"cache_creation_input_tokens": 150}); got != 150 {
		t.Fatalf("应为 150，实际 %d", got)
	}
	if got := AnthropicCacheWrite(map[string]any{}); got != 0 {
		t.Fatalf("缺字段应为 0，实际 %d", got)
	}
	if got := AnthropicCacheWrite(nil); got != 0 {
		t.Fatalf("nil 应为 0，实际 %d", got)
	}
}

// ---------- max_tokens ----------

// Anthropic 的 max_tokens 必填，未指定时要给默认值。
func TestApplyAnthropicMaxTokens(t *testing.T) {
	body := map[string]any{}
	ApplyAnthropicMaxTokens(body, 0)
	if body["max_tokens"] != AnthropicMaxOutputTokens {
		t.Fatalf("应为默认值 %d，实际 %v", AnthropicMaxOutputTokens, body["max_tokens"])
	}

	body = map[string]any{}
	ApplyAnthropicMaxTokens(body, 1024)
	if body["max_tokens"] != 1024 {
		t.Fatalf("应使用指定值，实际 %v", body["max_tokens"])
	}
}
