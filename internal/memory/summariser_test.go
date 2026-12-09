package memory

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSummariserConstants(t *testing.T) {
	// 与 summariser.py:12-13 一致
	if DefaultMaxTokens != 700 {
		t.Fatalf("输出上限应为 700，实际 %d", DefaultMaxTokens)
	}
	if DefaultMaxInputChars != 12000 {
		t.Fatalf("输入上限应为 12000，实际 %d", DefaultMaxInputChars)
	}
}

// 提示词要覆盖四类保留项与四类丢弃项。
func TestSummarySystemPrompt(t *testing.T) {
	prompt := SummarySystemPrompt

	keep := []string{"decisions", "facts", "verbatim", "unresolved"}
	for _, word := range keep {
		if !strings.Contains(prompt, word) {
			t.Errorf("应说明保留 %q", word)
		}
	}

	drop := []string{"greetings", "small talk", "play-by-play"}
	for _, word := range drop {
		if !strings.Contains(prompt, word) {
			t.Errorf("应说明丢弃 %q", word)
		}
	}

	// 必须包含 NONE 约定
	if !strings.Contains(prompt, "NONE") {
		t.Fatal("应约定无内容时回复 NONE")
	}
	// 必须禁止 markdown
	if !strings.Contains(prompt, "markdown") {
		t.Fatal("应禁止 markdown")
	}
}

// ---------- 空回答判断 ----------

// 模型不一定恰好回 NONE——不认变体的话它们会被当成有效摘要存进去。
func TestIsEmptyAnswer(t *testing.T) {
	empties := []string{
		"NONE", "none", "None",
		"N/A", "n/a",
		"no content", "No Content",
		"(no content)",
		// 尾部标点（中英文都要去）
		"NONE.", "NONE。", "  none  ",
	}
	for _, text := range empties {
		if !IsEmptyAnswer(text) {
			t.Errorf("%q 应判定为空", text)
		}
	}

	nonEmpties := []string{
		"用户偏好深色主题",
		"NONE of the above", // 不是恰好 NONE
		"这里没有内容",            // 中文表述不在名单里
		"",
	}
	for _, text := range nonEmpties {
		if IsEmptyAnswer(text) {
			t.Errorf("%q 不该判定为空", text)
		}
	}
}

// ---------- 转录渲染 ----------

func TestRenderConversation(t *testing.T) {
	messages := []map[string]any{
		{"role": "system", "content": "系统提示"},
		{"role": "user", "content": "你好"},
		{"role": "assistant", "content": "您好"},
		{"role": "tool", "content": "工具结果"},
	}

	text := RenderConversation(messages, 1000)

	// 只取 user 与 assistant
	if strings.Contains(text, "系统提示") {
		t.Fatal("不该包含 system")
	}
	if strings.Contains(text, "工具结果") {
		t.Fatal("不该包含 tool")
	}
	if !strings.Contains(text, "[user] 你好") {
		t.Fatalf("应含用户消息：%q", text)
	}
	if !strings.Contains(text, "[assistant] 您好") {
		t.Fatalf("应含助手消息：%q", text)
	}
}

// 空内容要跳过。
func TestRenderConversationSkipsEmpty(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": ""},
		{"role": "user", "content": "   "},
		{"role": "user", "content": "有内容"},
		{"role": "user"}, // 缺 content
	}
	text := RenderConversation(messages, 1000)

	if strings.Contains(text, "[]") {
		t.Fatalf("不该出现空消息：%q", text)
	}
	if !strings.Contains(text, "有内容") {
		t.Fatalf("应保留有内容的：%q", text)
	}
	// 只有一行
	if strings.Count(text, "\n") != 0 {
		t.Fatalf("应只有一行：%q", text)
	}
}

// **按 rune 截断**：源实现切的是字符，Go 的切片切字节，中文会被切碎。
func TestRenderConversationTruncatesByRune(t *testing.T) {
	long := strings.Repeat("中", 500)
	messages := []map[string]any{{"role": "user", "content": long}}

	text := RenderConversation(messages, 100)

	// 结果必须是合法 UTF-8
	if !utf8.ValidString(text) {
		t.Fatal("截断后必须是合法 UTF-8")
	}
	// 总长度应该是 100 个 rune（含 "[user] " 前缀）
	runes := []rune(text)
	if len(runes) != 100 {
		t.Fatalf("应为 100 个字符，实际 %d", len(runes))
	}
}

func TestRenderConversationEmpty(t *testing.T) {
	if got := RenderConversation(nil, 1000); got != "" {
		t.Fatalf("空列表应返回空串：%q", got)
	}
	if got := RenderConversation([]map[string]any{}, 1000); got != "" {
		t.Fatalf("空切片应返回空串：%q", got)
	}
}

// ---------- 摘要生成 ----------

// 所有失败路径都返回空串，只有「无内容」返回特定错误。
func TestSummariseMessagesNilChat(t *testing.T) {
	got, err := SummariseMessages(context.Background(),
		[]map[string]any{{"role": "user", "content": "x"}},
		SummariseOptions{Chat: nil})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got != "" {
		t.Fatalf("应返回空串：%q", got)
	}
}

func TestSummariseMessagesEmptyTranscript(t *testing.T) {
	called := false
	chat := func(context.Context, ChatRequest) (ChatResponse, error) {
		called = true
		return ChatResponse{Content: "x"}, nil
	}

	got, err := SummariseMessages(context.Background(),
		[]map[string]any{{"role": "system", "content": "只有系统提示"}},
		SummariseOptions{Chat: chat})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got != "" {
		t.Fatalf("应返回空串：%q", got)
	}
	// 转录为空时不该调用模型
	if called {
		t.Fatal("转录为空时不该调用模型")
	}
}

func TestSummariseMessagesSuccess(t *testing.T) {
	var captured ChatRequest
	chat := func(_ context.Context, request ChatRequest) (ChatResponse, error) {
		captured = request
		return ChatResponse{Content: "用户决定用 PostgreSQL"}, nil
	}

	got, err := SummariseMessages(context.Background(),
		[]map[string]any{{"role": "user", "content": "我们用 PG 吧"}},
		SummariseOptions{Chat: chat, Model: "gpt-4o", TenantID: 42})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got != "用户决定用 PostgreSQL" {
		t.Fatalf("内容不对：%q", got)
	}
	// 请求参数要正确
	if captured.Model != "gpt-4o" || captured.TenantID != 42 {
		t.Fatalf("请求参数不对：%+v", captured)
	}
	// **温度 0.1**：摘要要稳定可复现
	if captured.Temperature != 0.1 {
		t.Fatalf("温度应为 0.1，实际 %v", captured.Temperature)
	}
	// 两条消息：system + user
	if len(captured.Messages) != 2 {
		t.Fatalf("应有 2 条消息，实际 %d", len(captured.Messages))
	}
	if captured.Messages[0]["role"] != "system" {
		t.Fatalf("第一条应是 system：%v", captured.Messages[0])
	}
}

// 模型判定无内容时返回特定错误——这是**正常结果**而不是故障。
func TestSummariseMessagesNothingWorth(t *testing.T) {
	chat := func(context.Context, ChatRequest) (ChatResponse, error) {
		return ChatResponse{Content: "NONE"}, nil
	}

	_, err := SummariseMessages(context.Background(),
		[]map[string]any{{"role": "user", "content": "闲聊"}},
		SummariseOptions{Chat: chat})

	if !errors.Is(err, ErrNothingWorthRemembering) {
		t.Fatalf("应返回 NothingWorthRemembering：%v", err)
	}
}

// 调用失败返回空串而不是错误：调用方应继续用抽取式摘要。
func TestSummariseMessagesCallFailure(t *testing.T) {
	chat := func(context.Context, ChatRequest) (ChatResponse, error) {
		return ChatResponse{}, errors.New("网络超时")
	}

	got, err := SummariseMessages(context.Background(),
		[]map[string]any{{"role": "user", "content": "x"}},
		SummariseOptions{Chat: chat})

	if err != nil {
		t.Fatalf("调用失败不该报错：%v", err)
	}
	if got != "" {
		t.Fatalf("应返回空串：%q", got)
	}
}

func TestSummariseMessagesErrorFinishReason(t *testing.T) {
	chat := func(context.Context, ChatRequest) (ChatResponse, error) {
		return ChatResponse{FinishReason: "error", Message: "quota exceeded"}, nil
	}

	got, err := SummariseMessages(context.Background(),
		[]map[string]any{{"role": "user", "content": "x"}},
		SummariseOptions{Chat: chat})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got != "" {
		t.Fatalf("应返回空串：%q", got)
	}
}

func TestSummariseMessagesEmptyContent(t *testing.T) {
	chat := func(context.Context, ChatRequest) (ChatResponse, error) {
		return ChatResponse{Content: "   "}, nil
	}

	got, err := SummariseMessages(context.Background(),
		[]map[string]any{{"role": "user", "content": "x"}},
		SummariseOptions{Chat: chat})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got != "" {
		t.Fatalf("应返回空串：%q", got)
	}
}

// ---------- 摘要器装配 ----------

func TestBuildSummariserDisabled(t *testing.T) {
	called := false
	summariser := BuildSummariser(SummariserConfig{
		Enabled: false,
		Chat: func(context.Context, ChatRequest) (ChatResponse, error) {
			called = true
			return ChatResponse{Content: "x"}, nil
		},
	})

	got, err := summariser(context.Background(),
		[]map[string]any{{"role": "user", "content": "x"}}, 0)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got != "" {
		t.Fatalf("禁用时应返回空：%q", got)
	}
	if called {
		t.Fatal("禁用时不该调用模型")
	}
}

// 模型优先级：显式传入 > 兜底。
func TestBuildSummariserModelPriority(t *testing.T) {
	var capturedModel string
	chat := func(_ context.Context, request ChatRequest) (ChatResponse, error) {
		capturedModel = request.Model
		return ChatResponse{Content: "摘要"}, nil
	}

	// 显式传入优先
	summariser := BuildSummariser(SummariserConfig{
		Enabled: true, Chat: chat, Model: "explicit", FallbackModel: "fallback",
	})
	_, _ = summariser(context.Background(), []map[string]any{{"role": "user", "content": "x"}}, 0)
	if capturedModel != "explicit" {
		t.Fatalf("应用显式的模型，实际 %q", capturedModel)
	}

	// 没传时用兜底
	summariser = BuildSummariser(SummariserConfig{
		Enabled: true, Chat: chat, FallbackModel: "fallback",
	})
	_, _ = summariser(context.Background(), []map[string]any{{"role": "user", "content": "x"}}, 0)
	if capturedModel != "fallback" {
		t.Fatalf("应用兜底模型，实际 %q", capturedModel)
	}
}

// 租户 ID：调用时传入的优先，为 0 时用配置的。
func TestBuildSummariserTenantPriority(t *testing.T) {
	var capturedTenant int64
	chat := func(_ context.Context, request ChatRequest) (ChatResponse, error) {
		capturedTenant = request.TenantID
		return ChatResponse{Content: "摘要"}, nil
	}

	summariser := BuildSummariser(SummariserConfig{
		Enabled: true, Chat: chat, TenantID: 100,
	})

	// 调用时传了非零值
	_, _ = summariser(context.Background(), []map[string]any{{"role": "user", "content": "x"}}, 42)
	if capturedTenant != 42 {
		t.Fatalf("应用调用时的租户，实际 %d", capturedTenant)
	}

	// 调用时传 0 用配置的
	_, _ = summariser(context.Background(), []map[string]any{{"role": "user", "content": "x"}}, 0)
	if capturedTenant != 100 {
		t.Fatalf("应用配置的租户，实际 %d", capturedTenant)
	}
}

// 限制参数要生效。
func TestBuildSummariserLimits(t *testing.T) {
	var capturedRequest ChatRequest
	chat := func(_ context.Context, request ChatRequest) (ChatResponse, error) {
		capturedRequest = request
		return ChatResponse{Content: "摘要"}, nil
	}

	summariser := BuildSummariser(SummariserConfig{
		Enabled: true, Chat: chat, MaxTokens: 123,
	})
	long := strings.Repeat("x", 20000)
	_, _ = summariser(context.Background(), []map[string]any{{"role": "user", "content": long}}, 0)

	if capturedRequest.MaxTokens != 123 {
		t.Fatalf("token 上限应生效，实际 %d", capturedRequest.MaxTokens)
	}
	// 输入应被截断到默认上限（12000）
	input := capturedRequest.Messages[1]["content"]
	if len([]rune(input)) > DefaultMaxInputChars {
		t.Fatalf("输入应被截断，实际 %d 字符", len([]rune(input)))
	}
}
