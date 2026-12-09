package api

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOpenAIConstants(t *testing.T) {
	if OpenAIMaxTotalChars != 2_000_000 {
		t.Fatalf("字符上限不对：%d", OpenAIMaxTotalChars)
	}
	if OpenAIMaxOutputTokens != 8192 {
		t.Fatalf("输出上限不对：%d", OpenAIMaxOutputTokens)
	}
	if OpenAICompletionIDPrefix != "chatcmpl-" {
		t.Fatalf("ID 前缀不对：%q", OpenAICompletionIDPrefix)
	}
	if OpenAISessionPrefix != "compat-" {
		t.Fatalf("会话前缀不对：%q", OpenAISessionPrefix)
	}
	// **四个合法 finish_reason**
	if len(OpenAIAllowedFinishReasons) != 4 {
		t.Fatalf("应有 4 个：%d", len(OpenAIAllowedFinishReasons))
	}
}

// ---------- ID ----------

// **`chatcmpl-` + 32 位十六进制**。
func TestNewOpenAICompletionID(t *testing.T) {
	id, err := NewOpenAICompletionID()
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// **前缀**
	if !strings.HasPrefix(id, OpenAICompletionIDPrefix) {
		t.Fatalf("前缀不对：%q", id)
	}
	// **总长度 41**（9 + 32）
	if len(id) != 41 {
		t.Fatalf("长度不对：%d (%q)", len(id), id)
	}
	// **后 32 位全是十六进制**
	digest := id[len(OpenAICompletionIDPrefix):]
	for _, char := range digest {
		if (char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') {
			continue
		}
		t.Fatalf("非十六进制字符：%c", char)
	}

	// **两次不同**
	second, _ := NewOpenAICompletionID()
	if id == second {
		t.Fatal("两次应不同")
	}
}

// ---------- finish_reason 归一 ----------

// **未知值一律 stop**。
func TestNormalizeOpenAIFinishReason(t *testing.T) {
	// 四个合法值原样
	for _, reason := range []string{"stop", "length", "content_filter", "tool_calls"} {
		if got := NormalizeOpenAIFinishReason(reason); got != reason {
			t.Errorf("%q 应原样：%q", reason, got)
		}
	}

	// **空串 → stop**
	for _, reason := range []string{"", "  ", "\t\n"} {
		if got := NormalizeOpenAIFinishReason(reason); got != "stop" {
			t.Errorf("%q 应是 stop：%q", reason, got)
		}
	}

	// **未知值 → stop**
	for _, reason := range []string{"weird", "STOP", "eos", "max_tokens"} {
		if got := NormalizeOpenAIFinishReason(reason); got != "stop" {
			t.Errorf("%q 应是 stop：%q", reason, got)
		}
	}
}

// **不因为未知值报错**。
func TestNormalizeOpenAIFinishReasonNoError(t *testing.T) {
	// 函数没有 error 返回——未知值必然被归一成 stop
	got := NormalizeOpenAIFinishReason("something_unknown")

	if got != "stop" {
		t.Fatalf("应归一：%q", got)
	}
}

// ---------- 用量块 ----------

// **total 不含 cached**。
func TestBuildOpenAIUsageBlock(t *testing.T) {
	usage := BuildOpenAIUsageBlock(100, 50, 30)

	// **四个字段**
	if len(usage) != 4 {
		t.Fatalf("应有 4 个字段：%d", len(usage))
	}
	if usage["prompt_tokens"] != 100 {
		t.Fatalf("prompt_tokens 不对：%v", usage["prompt_tokens"])
	}
	if usage["completion_tokens"] != 50 {
		t.Fatalf("completion_tokens 不对：%v", usage["completion_tokens"])
	}
	// **total = 100 + 50 = 150（不含 cached 的 30）**
	if usage["total_tokens"] != 150 {
		t.Fatalf("total 应是 150：%v", usage["total_tokens"])
	}

	// **cached 在嵌套字段里**
	details, ok := usage["prompt_tokens_details"].(map[string]any)
	if !ok {
		t.Fatalf("应有 details：%v", usage["prompt_tokens_details"])
	}
	if details["cached_tokens"] != 30 {
		t.Fatalf("cached 不对：%v", details["cached_tokens"])
	}
}

// 零用量。
func TestBuildOpenAIUsageBlockZero(t *testing.T) {
	usage := BuildOpenAIUsageBlock(0, 0, 0)

	if usage["total_tokens"] != 0 {
		t.Fatalf("应是 0：%v", usage["total_tokens"])
	}
	// **四个字段仍然都在**
	if len(usage) != 4 {
		t.Fatalf("应有 4 个字段：%d", len(usage))
	}
}

// ---------- 消息转换 ----------

// **content 的 nil 变空串**。
func TestBuildOpenAIMessages(t *testing.T) {
	messages := []OpenAIChatMessageIn{
		{Role: "system", Content: "be helpful"},
		{Role: "user", Content: "hello"},
		{Role: "assistant", Content: ""}, // 对应 nil content
	}

	out := BuildOpenAIMessages(messages)

	if len(out) != 3 {
		t.Fatalf("应有 3 条：%d", len(out))
	}
	if out[0]["role"] != "system" {
		t.Fatalf("role 不对：%v", out[0]["role"])
	}
	// **空 content 保留为空串**
	if out[2]["content"] != "" {
		t.Fatalf("应是空串：%v", out[2]["content"])
	}

	// 空输入
	if got := BuildOpenAIMessages(nil); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// **按字符统计**。
func TestCountOpenAITotalChars(t *testing.T) {
	// 中文
	messages := []OpenAIChatMessageIn{
		{Role: "user", Content: "你好世界"}, // 4 字符
		{Role: "user", Content: "ab"},   // 2 字符
	}

	if got := CountOpenAITotalChars(messages); got != 6 {
		t.Fatalf("应是 6 字符：%d", got)
	}

	// 空
	if got := CountOpenAITotalChars(nil); got != 0 {
		t.Fatalf("应是 0：%d", got)
	}
}

// 超限判定。
func TestExceedsOpenAITotalChars(t *testing.T) {
	// 未超
	small := []OpenAIChatMessageIn{{Content: "short"}}
	if ExceedsOpenAITotalChars(small) {
		t.Fatal("不该超限")
	}

	// **恰好到上限 → 不超**
	exact := []OpenAIChatMessageIn{{Content: strings.Repeat("x", OpenAIMaxTotalChars)}}
	if ExceedsOpenAITotalChars(exact) {
		t.Fatal("恰好不该超限")
	}

	// 超 1 字符
	over := []OpenAIChatMessageIn{{Content: strings.Repeat("x", OpenAIMaxTotalChars+1)}}
	if !ExceedsOpenAITotalChars(over) {
		t.Fatal("应超限")
	}
}

// ---------- 会话派生 ----------

// **模型 + 首条用户消息**。
func TestDeriveOpenAISessionID(t *testing.T) {
	messages := []OpenAIChatMessageIn{
		{Role: "system", Content: "system prompt"},
		{Role: "user", Content: "first question"},
		{Role: "assistant", Content: "answer"},
	}

	id := DeriveOpenAISessionID(messages, "gpt-4")

	// **前缀**
	if !strings.HasPrefix(id, OpenAISessionPrefix) {
		t.Fatalf("前缀不对：%q", id)
	}
	// **长度：7 + 16 = 23**
	if len(id) != len(OpenAISessionPrefix)+OpenAISessionDigestChars {
		t.Fatalf("长度不对：%d (%q)", len(id), id)
	}

	// **确定性**
	if id != DeriveOpenAISessionID(messages, "gpt-4") {
		t.Fatal("应确定性")
	}
}

// **只用首条 user 消息**。
func TestDeriveOpenAISessionIDFirstUserOnly(t *testing.T) {
	base := []OpenAIChatMessageIn{
		{Role: "user", Content: "first question"},
	}
	extended := []OpenAIChatMessageIn{
		{Role: "user", Content: "first question"},
		{Role: "assistant", Content: "answer"},
		{Role: "user", Content: "follow up"},
	}

	// **后续消息不影响**
	if DeriveOpenAISessionID(base, "m") != DeriveOpenAISessionID(extended, "m") {
		t.Fatal("后续消息不该影响会话 ID")
	}
}

// **模型影响结果**。
func TestDeriveOpenAISessionIDSameMessagesDifferentModel(t *testing.T) {
	messages := []OpenAIChatMessageIn{{Role: "user", Content: "question"}}

	if DeriveOpenAISessionID(messages, "gpt-4") == DeriveOpenAISessionID(messages, "claude") {
		t.Fatal("不同模型应得不同会话")
	}
}

// **无 user 消息 → 空串**。
func TestDeriveOpenAISessionIDNoUser(t *testing.T) {
	// 只有 system
	messages := []OpenAIChatMessageIn{{Role: "system", Content: "prompt"}}
	if got := DeriveOpenAISessionID(messages, "m"); got != "" {
		t.Fatalf("应是空：%q", got)
	}

	// 空列表
	if got := DeriveOpenAISessionID(nil, "m"); got != "" {
		t.Fatalf("应是空：%q", got)
	}

	// **user 消息 content 为空**
	messages = []OpenAIChatMessageIn{{Role: "user", Content: ""}}
	if got := DeriveOpenAISessionID(messages, "m"); got != "" {
		t.Fatalf("空内容应是空：%q", got)
	}
}

// **2000 字符截断**。
func TestDeriveOpenAISessionIDTruncation(t *testing.T) {
	// 两条消息前 2000 字符相同，之后不同
	prefix := strings.Repeat("x", OpenAISessionFirstUserChars)

	first := []OpenAIChatMessageIn{{Role: "user", Content: prefix + "AAAAAAAAAA"}}
	second := []OpenAIChatMessageIn{{Role: "user", Content: prefix + "BBBBBBBBBB"}}

	// **尾部差异不影响 → 同一会话**
	if DeriveOpenAISessionID(first, "m") != DeriveOpenAISessionID(second, "m") {
		t.Fatal("2000 字符之后的差异不该分裂会话")
	}

	// **前 2000 字符内的差异有影响**
	third := []OpenAIChatMessageIn{{Role: "user", Content: "different" + prefix}}
	if DeriveOpenAISessionID(first, "m") == DeriveOpenAISessionID(third, "m") {
		t.Fatal("前缀内的差异应影响会话")
	}
}

// 中文消息的截断。
func TestDeriveOpenAISessionIDRunes(t *testing.T) {
	// 2000 个中文字符 + 不同的尾部
	prefix := strings.Repeat("中", OpenAISessionFirstUserChars)

	first := []OpenAIChatMessageIn{{Role: "user", Content: prefix + "甲"}}
	second := []OpenAIChatMessageIn{{Role: "user", Content: prefix + "乙"}}

	if DeriveOpenAISessionID(first, "m") != DeriveOpenAISessionID(second, "m") {
		t.Fatal("应按字符截断")
	}
}

// ---------- SSE 编码 ----------

// **`data: ` + JSON + `\n\n`**。
func TestEncodeOpenAISSE(t *testing.T) {
	payload := map[string]any{"id": "x", "value": 1}

	encoded, err := EncodeOpenAISSE(payload)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	text := string(encoded)

	// **前缀**
	if !strings.HasPrefix(text, "data: ") {
		t.Fatalf("应有前缀：%q", text[:20])
	}
	// **双换行结尾**
	if !strings.HasSuffix(text, "\n\n") {
		t.Fatalf("应有双换行：%q", text[len(text)-10:])
	}
	// **是合法 JSON**
	body := strings.TrimSuffix(strings.TrimPrefix(text, "data: "), "\n\n")
	var decoded map[string]any
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		t.Fatalf("JSON 不合法：%v", err)
	}
	if decoded["id"] != "x" {
		t.Fatalf("内容不对：%v", decoded)
	}
}

// **中文不转义**。
func TestEncodeOpenAISSENonASCII(t *testing.T) {
	encoded, err := EncodeOpenAISSE(map[string]any{"content": "你好"})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	text := string(encoded)

	// **中文原样**
	if !strings.Contains(text, "你好") {
		t.Fatalf("应保留中文：%q", text)
	}
	// **不该有 unicode 转义**
	if strings.Contains(text, "\\u") {
		t.Fatalf("不该转义：%q", text)
	}
}

// 结束标记。
func TestEncodeOpenAISSEDone(t *testing.T) {
	done := string(EncodeOpenAISSEDone())

	// **字面量 `[DONE]`**
	if done != "data: [DONE]\n\n" {
		t.Fatalf("结束标记不对：%q", done)
	}
	// **不是 JSON**
	if strings.HasPrefix(done, "data: {") {
		t.Fatal("不该是 JSON")
	}
}

// ---------- 流式帧 ----------

// **usage 帧的 choices 为空**。
func TestBuildOpenAIStreamFrameUsage(t *testing.T) {
	payload := BuildOpenAIStreamFrame(OpenAIDeltaInput{
		CompletionID: "chatcmpl-x", Created: 1000, Model: "m",
		Delta: map[string]any{"content": "hi"},
		Usage: BuildOpenAIUsageBlock(10, 5, 0),
	})

	// **choices 是空数组**
	choices, ok := payload["choices"].([]any)
	if !ok {
		t.Fatalf("choices 应是数组：%v", payload["choices"])
	}
	if len(choices) != 0 {
		t.Fatalf("usage 帧的 choices 应是空：%d", len(choices))
	}
	// **usage 在**
	if _, exists := payload["usage"]; !exists {
		t.Fatal("应有 usage")
	}
}

// **普通帧有一个 delta**。
func TestBuildOpenAIStreamFrameDelta(t *testing.T) {
	payload := BuildOpenAIStreamFrame(OpenAIDeltaInput{
		CompletionID: "chatcmpl-x", Created: 1000, Model: "m",
		Delta: map[string]any{"content": "hi"},
	})

	choices, ok := payload["choices"].([]any)
	if !ok || len(choices) != 1 {
		t.Fatalf("应有一个 choice：%v", payload["choices"])
	}

	entry, ok := choices[0].(map[string]any)
	if !ok {
		t.Fatalf("choice 应是对象：%v", choices[0])
	}
	if entry["index"] != 0 {
		t.Fatalf("index 应是 0：%v", entry["index"])
	}
	// **finish_reason 为 nil（流未结束）**
	if entry["finish_reason"] != nil {
		t.Fatalf("finish_reason 应是 nil：%v", entry["finish_reason"])
	}
	// **logprobs 显式为 nil**
	if _, exists := entry["logprobs"]; !exists {
		t.Fatal("应有 logprobs 字段")
	}
	// **无 usage**
	if _, exists := payload["usage"]; exists {
		t.Fatal("不该有 usage")
	}
}

// **结束帧带 finish_reason**。
func TestBuildOpenAIStreamFrameFinish(t *testing.T) {
	payload := BuildOpenAIStreamFrame(OpenAIDeltaInput{
		CompletionID: "chatcmpl-x", Created: 1000, Model: "m",
		Delta:        map[string]any{},
		FinishReason: "length",
	})

	choices, _ := payload["choices"].([]any)
	entry, _ := choices[0].(map[string]any)

	if entry["finish_reason"] != "length" {
		t.Fatalf("finish_reason 不对：%v", entry["finish_reason"])
	}
}

// **未知 finish_reason 被归一**。
func TestBuildOpenAIStreamFrameUnknownFinish(t *testing.T) {
	payload := BuildOpenAIStreamFrame(OpenAIDeltaInput{
		CompletionID: "chatcmpl-x", Created: 1, Model: "m",
		Delta:        map[string]any{},
		FinishReason: "weird",
	})

	choices, _ := payload["choices"].([]any)
	entry, _ := choices[0].(map[string]any)

	if entry["finish_reason"] != "stop" {
		t.Fatalf("应归一成 stop：%v", entry["finish_reason"])
	}
}

// **object 字段**。
func TestBuildOpenAIStreamFrameObject(t *testing.T) {
	payload := BuildOpenAIStreamFrame(OpenAIDeltaInput{
		CompletionID: "x", Created: 1, Model: "m", Delta: map[string]any{},
	})

	if payload["object"] != "chat.completion.chunk" {
		t.Fatalf("object 不对：%v", payload["object"])
	}
}

// ---------- 完整响应 ----------

// **五个顶层字段**。
func TestBuildOpenAICompletionBody(t *testing.T) {
	usage := BuildOpenAIUsageBlock(10, 5, 0)
	body := BuildOpenAICompletionBody("chatcmpl-x", 1000, "m",
		"Hello!", "stop", usage)

	if len(body) != 6 { // 5 + usage
		t.Fatalf("应有 6 个字段：%d (%v)", len(body), body)
	}
	if body["object"] != "chat.completion" {
		t.Fatalf("object 不对：%v", body["object"])
	}

	choices, _ := body["choices"].([]any)
	entry, _ := choices[0].(map[string]any)
	message, _ := entry["message"].(map[string]any)

	if message["role"] != "assistant" {
		t.Fatalf("role 不对：%v", message["role"])
	}
	if message["content"] != "Hello!" {
		t.Fatalf("content 不对：%v", message["content"])
	}
}

// **无 usage 时只有五字段**。
func TestBuildOpenAICompletionBodyNoUsage(t *testing.T) {
	body := BuildOpenAICompletionBody("x", 1, "m", "hi", "stop", nil)

	if len(body) != 5 {
		t.Fatalf("应有 5 个字段：%d", len(body))
	}
	if _, exists := body["usage"]; exists {
		t.Fatal("不该有 usage")
	}
}

// ---------- 错误体 ----------

// **三维错误**。
func TestBuildOpenAIErrorBody(t *testing.T) {
	body := BuildOpenAIErrorBody("bad request", "invalid_request_error", "bad_code")

	errObj, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("应有 error：%v", body)
	}
	if errObj["message"] != "bad request" {
		t.Fatalf("message 不对：%v", errObj["message"])
	}
	if errObj["type"] != "invalid_request_error" {
		t.Fatalf("type 不对：%v", errObj["type"])
	}
	if errObj["code"] != "bad_code" {
		t.Fatalf("code 不对：%v", errObj["code"])
	}
}

// ---------- 描述 ----------

// **不含消息内容**。
func TestDescribeOpenAIMessages(t *testing.T) {
	// 空
	if got := DescribeOpenAIMessages(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说无：%q", got)
	}

	messages := []OpenAIChatMessageIn{
		{Role: "system", Content: "secret system prompt"},
		{Role: "user", Content: "secret user message"},
	}

	desc := DescribeOpenAIMessages(messages)

	// **含角色**
	if !strings.Contains(desc, "system") || !strings.Contains(desc, "user") {
		t.Fatalf("应含角色：%q", desc)
	}
	// **不含内容**
	if strings.Contains(desc, "secret") {
		t.Fatalf("不该含内容：%q", desc)
	}
}

func TestDescribeOpenAIStreamFrame(t *testing.T) {
	payload := BuildOpenAIStreamFrame(OpenAIDeltaInput{
		CompletionID: "x", Created: 1, Model: "m", Delta: map[string]any{},
	})

	desc := DescribeOpenAIStreamFrame(payload)

	if !strings.Contains(desc, "chat.completion.chunk") {
		t.Fatalf("应含 object：%q", desc)
	}
	if !strings.Contains(desc, "1 choice") {
		t.Fatalf("应含 choice 数：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次非流式请求的完整链。
func TestOpenAICompletionEndToEnd(t *testing.T) {
	// 1. **消息转换**
	messages := []OpenAIChatMessageIn{
		{Role: "system", Content: "be helpful"},
		{Role: "user", Content: "What is 2+2?"},
	}
	converted := BuildOpenAIMessages(messages)
	if len(converted) != 2 {
		t.Fatalf("应有 2 条：%d", len(converted))
	}

	// 2. **字符统计**
	if got := CountOpenAITotalChars(messages); got == 0 {
		t.Fatal("应统计出字符")
	}

	// 3. **会话派生**
	sessionID := DeriveOpenAISessionID(messages, "gpt-4")
	if sessionID == "" {
		t.Fatal("应生成会话 ID")
	}

	// 4. **补全 ID**
	completionID, err := NewOpenAICompletionID()
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// 5. **响应体**
	usage := BuildOpenAIUsageBlock(15, 8, 0)
	body := BuildOpenAICompletionBody(completionID, OpenAICreatedNow(),
		"gpt-4", "4", "stop", usage)

	if body["id"] != completionID {
		t.Fatal("ID 不一致")
	}

	// 6. **描述**
	desc := DescribeOpenAIMessages(messages)
	if !strings.Contains(desc, "2 total") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// 一次流式请求的完整链。
func TestOpenAIStreamEndToEnd(t *testing.T) {
	completionID, _ := NewOpenAICompletionID()
	created := OpenAICreatedNow()
	model := "gpt-4"

	// 1. **首帧：空 delta**
	frame := BuildOpenAIStreamFrame(OpenAIDeltaInput{
		CompletionID: completionID, Created: created, Model: model,
		Delta: map[string]any{"role": "assistant"},
	})
	encoded, err := EncodeOpenAISSE(frame)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **双换行结尾**
	if !strings.HasSuffix(string(encoded), "\n\n") {
		t.Fatal("帧应以双换行结尾")
	}

	// 2. **内容帧**
	frame = BuildOpenAIStreamFrame(OpenAIDeltaInput{
		CompletionID: completionID, Created: created, Model: model,
		Delta: map[string]any{"content": "Hello"},
	})
	choices, _ := frame["choices"].([]any)
	entry, _ := choices[0].(map[string]any)
	if entry["finish_reason"] != nil {
		t.Fatal("内容帧的 finish_reason 应是 nil")
	}

	// 3. **结束帧**
	frame = BuildOpenAIStreamFrame(OpenAIDeltaInput{
		CompletionID: completionID, Created: created, Model: model,
		Delta: map[string]any{}, FinishReason: "stop",
	})
	choices, _ = frame["choices"].([]any)
	entry, _ = choices[0].(map[string]any)
	if entry["finish_reason"] != "stop" {
		t.Fatal("结束帧应有 finish_reason")
	}

	// 4. **usage 帧（choices 空）**
	frame = BuildOpenAIStreamFrame(OpenAIDeltaInput{
		CompletionID: completionID, Created: created, Model: model,
		Usage: BuildOpenAIUsageBlock(10, 5, 0),
	})
	choices, _ = frame["choices"].([]any)
	if len(choices) != 0 {
		t.Fatal("usage 帧的 choices 应空")
	}

	// 5. **结束标记**
	done := EncodeOpenAISSEDone()
	if string(done) != "data: [DONE]\n\n" {
		t.Fatalf("结束标记不对：%q", done)
	}
}
