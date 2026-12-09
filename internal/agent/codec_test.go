package agent

import (
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

// ---------- 消息构造 ----------

func TestMakeMessage(t *testing.T) {
	message, err := MakeMessage("user", "你好", "", nil, nil)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if message.Role != "user" || message.Content != "你好" {
		t.Fatalf("字段不对：%+v", message)
	}
}

func TestMakeMessageInvalidRole(t *testing.T) {
	if _, err := MakeMessage("bogus", "", "", nil, nil); err == nil {
		t.Fatal("非法角色应报错")
	}
}

// tool_call_id 只在 role=tool 时保留。
func TestMakeMessageToolCallIDScope(t *testing.T) {
	// tool 角色保留
	message, _ := MakeMessage("tool", "结果", "call-1", nil, nil)
	if message.ToolCallID != "call-1" {
		t.Fatalf("应保留：%q", message.ToolCallID)
	}

	// 其他角色丢弃
	message, _ = MakeMessage("user", "内容", "call-1", nil, nil)
	if message.ToolCallID != "" {
		t.Fatalf("user 角色不该有 tool_call_id：%q", message.ToolCallID)
	}
}

// **reasoning_content 总是丢弃**：它是思维链，不该进对话历史。
func TestMakeMessageDropsReasoning(t *testing.T) {
	message, _ := MakeMessage("assistant", "内容", "", nil, map[string]any{
		"reasoning_content": "这是思维链",
		"other":             "保留",
	})

	if _, exists := message.Extra["reasoning_content"]; exists {
		t.Fatal("reasoning_content 应被丢弃")
	}
	if message.Extra["other"] != "保留" {
		t.Fatalf("其他字段应保留：%v", message.Extra)
	}
}

// 两种工具调用形态都接受。
func TestMakeMessageToolCallForms(t *testing.T) {
	// 嵌套 function
	message, _ := MakeMessage("assistant", "", "", []map[string]any{{
		"id": "call-1",
		"function": map[string]any{
			"name":      "search",
			"arguments": `{"q":"x"}`,
		},
	}}, nil)

	if len(message.ToolCalls) != 1 {
		t.Fatalf("应有 1 个调用：%v", message.ToolCalls)
	}
	if message.ToolCalls[0].Name != "search" {
		t.Fatalf("名字不对：%q", message.ToolCalls[0].Name)
	}

	// 扁平
	message, _ = MakeMessage("assistant", "", "", []map[string]any{{
		"id":        "call-2",
		"name":      "calc",
		"arguments": `{}`,
	}}, nil)
	if message.ToolCalls[0].Name != "calc" {
		t.Fatalf("名字不对：%q", message.ToolCalls[0].Name)
	}
}

// ---------- 格式检测 ----------

// 有嵌套 function 是最明确的 openai 信号。
func TestDetectFormatOpenAI(t *testing.T) {
	messages := []map[string]any{{
		"role":    "assistant",
		"content": "",
		"tool_calls": []any{map[string]any{
			"id":       "call-1",
			"function": map[string]any{"name": "search"},
		}},
	}}

	if got := DetectFormat(messages); got != FormatOpenAI {
		t.Fatalf("应为 openai，实际 %q", got)
	}
}

// role == "model" 只有 Gemini 用。
func TestDetectFormatGeminiRole(t *testing.T) {
	messages := []map[string]any{{"role": "model", "content": "回复"}}
	if got := DetectFormat(messages); got != FormatGemini {
		t.Fatalf("应为 gemini，实际 %q", got)
	}
}

func TestDetectFormatAnthropic(t *testing.T) {
	messages := []map[string]any{{
		"role": "assistant",
		"content": []any{
			map[string]any{"type": "tool_use", "id": "call-1", "name": "search"},
		},
	}}

	if got := DetectFormat(messages); got != FormatAnthropic {
		t.Fatalf("应为 anthropic，实际 %q", got)
	}

	// tool_result 也是 anthropic 信号
	messages = []map[string]any{{
		"role": "user",
		"content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": "call-1"},
		},
	}}
	if got := DetectFormat(messages); got != FormatAnthropic {
		t.Fatalf("应为 anthropic，实际 %q", got)
	}
}

func TestDetectFormatGeminiParts(t *testing.T) {
	messages := []map[string]any{{
		"role": "user",
		"content": []any{
			map[string]any{"type": "functionCall", "functionCall": map[string]any{}},
		},
	}}

	if got := DetectFormat(messages); got != FormatGemini {
		t.Fatalf("应为 gemini，实际 %q", got)
	}
}

func TestDetectFormatNeutral(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": "你好"},
		{"role": "assistant", "content": "你好"},
	}
	if got := DetectFormat(messages); got != FormatNeutral {
		t.Fatalf("应为 neutral，实际 %q", got)
	}
}

func TestDetectFormatEmpty(t *testing.T) {
	if got := DetectFormat(nil); got != FormatNeutral {
		t.Fatalf("空列表应为 neutral，实际 %q", got)
	}
}

// ---------- OpenAI 转换 ----------

// **有 tool_calls 时 content 是 null**：空串会被当成「说了但说的空」。
func TestToOpenAIContentNull(t *testing.T) {
	messages := []MessageDict{{
		Role:    "assistant",
		Content: "",
		ToolCalls: []ToolCallDict{
			{ID: "call-1", Name: "search", Arguments: "{}"},
		},
	}}

	converted := ToOpenAI(messages)
	if converted[0]["content"] != nil {
		t.Fatalf("content 应为 null，实际 %v", converted[0]["content"])
	}

	// 没有工具调用时是空串
	messages = []MessageDict{{Role: "assistant", Content: ""}}
	converted = ToOpenAI(messages)
	if converted[0]["content"] != "" {
		t.Fatalf("content 应为空串，实际 %v", converted[0]["content"])
	}
}

func TestToOpenAIToolCalls(t *testing.T) {
	messages := []MessageDict{{
		Role: "assistant",
		ToolCalls: []ToolCallDict{
			{ID: "call-1", Name: "search", Arguments: `{"q":"x"}`},
		},
	}}

	converted := ToOpenAI(messages)
	calls, ok := converted[0]["tool_calls"].([]map[string]any)
	if !ok || len(calls) != 1 {
		t.Fatalf("工具调用不对：%v", converted[0]["tool_calls"])
	}
	// 要包成 {id, type, function}
	if calls[0]["type"] != "function" {
		t.Fatalf("应有 type=function：%v", calls[0])
	}
	fn, ok := calls[0]["function"].(map[string]any)
	if !ok || fn["name"] != "search" {
		t.Fatalf("function 结构不对：%v", calls[0])
	}
}

func TestFromOpenAIRoundTrip(t *testing.T) {
	original := []MessageDict{
		{Role: "user", Content: "你好"},
		{Role: "assistant", ToolCalls: []ToolCallDict{
			{ID: "call-1", Name: "search", Arguments: `{"q":"x"}`},
		}},
		{Role: "tool", Content: "结果", ToolCallID: "call-1"},
	}

	converted := ToOpenAI(original)
	restored := FromOpenAI(converted)

	if len(restored) != 3 {
		t.Fatalf("应有 3 条，实际 %d", len(restored))
	}
	if restored[1].ToolCalls[0].Name != "search" {
		t.Fatalf("往返后工具调用丢失：%+v", restored[1])
	}
	if restored[2].ToolCallID != "call-1" {
		t.Fatalf("往返后 tool_call_id 丢失：%+v", restored[2])
	}
}

// ---------- Anthropic 转换 ----------

// **tool_result 会拆成独立的 tool 消息**：这是格式差异的本质。
func TestFromAnthropicToolResultSplit(t *testing.T) {
	messages := []map[string]any{{
		"role": "user",
		"content": []any{
			map[string]any{
				"type":        "tool_result",
				"tool_use_id": "call-1",
				"content":     "工具结果",
			},
		},
	}}

	converted := FromAnthropic(messages)
	if len(converted) != 1 {
		t.Fatalf("应产出 1 条：%v", converted)
	}
	if converted[0].Role != "tool" {
		t.Fatalf("角色应是 tool：%q", converted[0].Role)
	}
	if converted[0].ToolCallID != "call-1" {
		t.Fatalf("tool_call_id 不对：%q", converted[0].ToolCallID)
	}
	if converted[0].Content != "工具结果" {
		t.Fatalf("内容不对：%q", converted[0].Content)
	}
}

// tool_use 的 input 对象要序列化成 JSON 字符串当 arguments。
func TestFromAnthropicToolUse(t *testing.T) {
	messages := []map[string]any{{
		"role": "assistant",
		"content": []any{
			map[string]any{"type": "text", "text": "我要搜索"},
			map[string]any{
				"type":  "tool_use",
				"id":    "call-1",
				"name":  "search",
				"input": map[string]any{"q": "x"},
			},
		},
	}}

	converted := FromAnthropic(messages)
	if len(converted) != 1 {
		t.Fatalf("应产出 1 条：%v", converted)
	}
	// 有工具调用时角色强制 assistant
	if converted[0].Role != "assistant" {
		t.Fatalf("角色应是 assistant：%q", converted[0].Role)
	}
	// 文本部分也保留
	if !strings.Contains(converted[0].Content, "我要搜索") {
		t.Fatalf("文本应保留：%q", converted[0].Content)
	}
	// arguments 是 JSON 字符串
	if !strings.Contains(converted[0].ToolCalls[0].Arguments, `"q":"x"`) {
		t.Fatalf("arguments 应是 JSON：%q", converted[0].ToolCalls[0].Arguments)
	}
}

// 纯文本块拼接。
func TestFromAnthropicTextBlocks(t *testing.T) {
	messages := []map[string]any{{
		"role": "user",
		"content": []any{
			map[string]any{"type": "text", "text": "第一段"},
			map[string]any{"type": "text", "text": "第二段"},
		},
	}}

	converted := FromAnthropic(messages)
	if len(converted) != 1 {
		t.Fatalf("应产出 1 条：%v", converted)
	}
	if converted[0].Content != "第一段\n第二段" {
		t.Fatalf("应用换行拼接：%q", converted[0].Content)
	}
}

// content 不是数组时当作纯文本。
func TestFromAnthropicPlainString(t *testing.T) {
	messages := []map[string]any{{"role": "user", "content": "纯文本"}}

	converted := FromAnthropic(messages)
	if len(converted) != 1 || converted[0].Content != "纯文本" {
		t.Fatalf("应处理纯文本：%v", converted)
	}
}

// ---------- Gemini 转换 ----------

// role=model 要映射成 assistant。
func TestFromGeminiRoleMapping(t *testing.T) {
	messages := []map[string]any{{
		"role":    "model",
		"content": []any{map[string]any{"text": "回复"}},
	}}

	converted := FromGemini(messages)
	if len(converted) != 1 {
		t.Fatalf("应产出 1 条：%v", converted)
	}
	if converted[0].Role != "assistant" {
		t.Fatalf("model 应映射成 assistant：%q", converted[0].Role)
	}
}

// content 是数组时用它，否则用 parts 字段。
func TestFromGeminiPartsField(t *testing.T) {
	messages := []map[string]any{{
		"role":  "user",
		"parts": []any{map[string]any{"text": "来自 parts"}},
	}}

	converted := FromGemini(messages)
	if len(converted) != 1 || converted[0].Content != "来自 parts" {
		t.Fatalf("应读 parts 字段：%v", converted)
	}
}

func TestFromGeminiFunctionCall(t *testing.T) {
	messages := []map[string]any{{
		"role": "model",
		"parts": []any{
			map[string]any{"text": "我要查"},
			map[string]any{
				"functionCall": map[string]any{
					"id":   "call-1",
					"name": "search",
					"args": map[string]any{"q": "x"},
				},
			},
		},
	}}

	converted := FromGemini(messages)
	if len(converted) != 1 {
		t.Fatalf("应产出 1 条：%v", converted)
	}
	if len(converted[0].ToolCalls) != 1 {
		t.Fatalf("应有 1 个调用：%v", converted[0].ToolCalls)
	}
	if !strings.Contains(converted[0].ToolCalls[0].Arguments, `"q":"x"`) {
		t.Fatalf("args 应序列化：%q", converted[0].ToolCalls[0].Arguments)
	}
}

// functionResponse 立即产出 tool 消息。
func TestFromGeminiFunctionResponse(t *testing.T) {
	messages := []map[string]any{{
		"role": "user",
		"parts": []any{
			map[string]any{
				"functionResponse": map[string]any{
					"id":       "call-1",
					"response": map[string]any{"result": "ok"},
				},
			},
		},
	}}

	converted := FromGemini(messages)
	if len(converted) != 1 {
		t.Fatalf("应产出 1 条：%v", converted)
	}
	if converted[0].Role != "tool" {
		t.Fatalf("应是 tool 消息：%q", converted[0].Role)
	}
	if converted[0].ToolCallID != "call-1" {
		t.Fatalf("call_id 不对：%q", converted[0].ToolCallID)
	}
}

// ---------- 自动归一 ----------

func TestAutoNormalize(t *testing.T) {
	cases := []struct {
		name     string
		messages []map[string]any
		wantRole string
	}{
		{
			"openai",
			[]map[string]any{{
				"role": "assistant",
				"tool_calls": []any{map[string]any{
					"id":       "c1",
					"function": map[string]any{"name": "f"},
				}},
			}},
			"assistant",
		},
		{
			"anthropic",
			[]map[string]any{{
				"role":    "user",
				"content": []any{map[string]any{"type": "text", "text": "hi"}},
			}},
			"user",
		},
		{
			"gemini",
			[]map[string]any{{"role": "model", "content": []any{map[string]any{"text": "hi"}}}},
			"assistant",
		},
		{
			"neutral",
			[]map[string]any{{"role": "user", "content": "hi"}},
			"user",
		},
	}

	for _, c := range cases {
		converted := AutoNormalize(c.messages)
		if len(converted) == 0 {
			t.Errorf("%s：不该返回空", c.name)
			continue
		}
		if converted[0].Role != c.wantRole {
			t.Errorf("%s：角色应为 %q，实际 %q", c.name, c.wantRole, converted[0].Role)
		}
	}
}

func TestAutoNormalizeEmpty(t *testing.T) {
	if got := AutoNormalize(nil); len(got) != 0 {
		t.Fatalf("空输入应返回空：%v", got)
	}
}

// ---------- gateway 转换 ----------

func TestToChatMessages(t *testing.T) {
	messages := []MessageDict{
		{Role: "user", Content: "你好"},
		{Role: "assistant", ToolCalls: []ToolCallDict{
			{ID: "call-1", Name: "search", Arguments: `{}`},
		}},
		{Role: "tool", Content: "结果", ToolCallID: "call-1"},
	}

	converted := ToChatMessages(messages)
	if len(converted) != 3 {
		t.Fatalf("应有 3 条，实际 %d", len(converted))
	}
	if converted[0].Role != "user" || converted[0].Content != "你好" {
		t.Fatalf("第一条不对：%+v", converted[0])
	}
	if len(converted[1].ToolCalls) != 1 {
		t.Fatalf("工具调用应保留：%+v", converted[1])
	}
	if converted[2].ToolCallID != "call-1" {
		t.Fatalf("tool_call_id 应保留：%+v", converted[2])
	}
}

func TestChatMessagesToDicts(t *testing.T) {
	messages := []gateway.ChatMessage{
		{Role: "user", Content: "你好"},
		{Role: "tool", Content: "结果", ToolCallID: "call-1"},
	}

	converted := ChatMessagesToDicts(messages)
	if len(converted) != 2 {
		t.Fatalf("应有 2 条：%v", converted)
	}
	if converted[1]["tool_call_id"] != "call-1" {
		t.Fatalf("tool_call_id 应保留：%v", converted[1])
	}
}

// 完整往返：中性 → gateway → 中性。
func TestChatMessagesRoundTrip(t *testing.T) {
	original := []MessageDict{
		{Role: "user", Content: "你好"},
		{Role: "assistant", ToolCalls: []ToolCallDict{
			{ID: "call-1", Name: "search", Arguments: `{"q":"x"}`},
		}},
	}

	asChat := ToChatMessages(original)
	backToDicts := ChatMessagesToDicts(asChat)
	restored := FromOpenAI(backToDicts)

	if len(restored) != 2 {
		t.Fatalf("应有 2 条：%v", restored)
	}
	if restored[1].ToolCalls[0].Name != "search" {
		t.Fatalf("往返后丢失：%+v", restored[1])
	}
	if restored[1].ToolCalls[0].Arguments != `{"q":"x"}` {
		t.Fatalf("参数丢失：%q", restored[1].ToolCalls[0].Arguments)
	}
}
