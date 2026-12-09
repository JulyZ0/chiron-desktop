package memory

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// ---------- 候选项 ----------

// **即使提示词说了「不要代码围栏」也要处理**：模型的服从性不稳定。
func TestParseCandidatesWithFences(t *testing.T) {
	raw := "```json\n" + `[{"slot":"preference","key":"theme","value":"dark","confidence":80}]` + "\n```"

	candidates := ParseCandidates(raw, 3)
	if len(candidates) != 1 {
		t.Fatalf("应解析出 1 条：%v", candidates)
	}
	if candidates[0].Key != "theme" || candidates[0].Value != "dark" {
		t.Fatalf("字段不对：%+v", candidates[0])
	}
}

// 模型常在前言后语里夹着解释，只取 `[` 到 `]` 之间。
func TestParseCandidatesWithPreamble(t *testing.T) {
	raw := `Here are the facts: [{"slot":"fact","key":"k","value":"v"}] Hope this helps.`

	candidates := ParseCandidates(raw, 3)
	if len(candidates) != 1 {
		t.Fatalf("应能提取：%v", candidates)
	}
}

// JSON 解析失败返回空列表而不是报错：模型输出不可靠是常态。
func TestParseCandidatesInvalidJSON(t *testing.T) {
	for _, raw := range []string{
		"",
		"no json here",
		`[{"broken": }]`,
		`not an array {"a":1}`,
	} {
		if got := ParseCandidates(raw, 3); len(got) != 0 {
			t.Errorf("%q 应返回空：%v", raw, got)
		}
	}
}

// slot 必须合法、key 与 value 非空。
func TestParseCandidatesValidation(t *testing.T) {
	raw := `[
		{"slot":"preference","key":"valid","value":"v"},
		{"slot":"bogus_slot","key":"k","value":"v"},
		{"slot":"fact","key":"","value":"v"},
		{"slot":"fact","key":"k","value":""},
		{"slot":"fact","key":"good","value":"good"}
	]`

	candidates := ParseCandidates(raw, 10)
	if len(candidates) != 2 {
		t.Fatalf("应只剩 2 条合法项：%v", candidates)
	}
	if candidates[0].Key != "valid" || candidates[1].Key != "good" {
		t.Fatalf("合法项不对：%v", candidates)
	}
}

// **置信度夹到 0-30**：候选只是候选，给它高置信度会让阈值形同虚设。
func TestParseCandidatesConfidenceClamp(t *testing.T) {
	raw := `[
		{"slot":"fact","key":"a","value":"v","confidence":200},
		{"slot":"fact","key":"b","value":"v","confidence":-50},
		{"slot":"fact","key":"c","value":"v","confidence":15}
	]`

	candidates := ParseCandidates(raw, 10)
	if candidates[0].Confidence != MaxCandidateConfidence {
		t.Fatalf("超上限应夹到 %d，实际 %d", MaxCandidateConfidence, candidates[0].Confidence)
	}
	if candidates[1].Confidence != 0 {
		t.Fatalf("负值应夹到 0，实际 %d", candidates[1].Confidence)
	}
	if candidates[2].Confidence != 15 {
		t.Fatalf("正常值应保留，实际 %d", candidates[2].Confidence)
	}
}

// key 与 value 要按 rune 截断。
func TestParseCandidatesTruncation(t *testing.T) {
	longKey := strings.Repeat("k", 300)
	longValue := strings.Repeat("中", 3000)
	raw := `[{"slot":"fact","key":"` + longKey + `","value":"` + longValue + `"}]`

	candidates := ParseCandidates(raw, 1)
	if len(candidates) != 1 {
		t.Fatalf("应解析出 1 条：%v", candidates)
	}
	if len([]rune(candidates[0].Key)) != maxCandidateKeyLength {
		t.Fatalf("key 应截到 %d，实际 %d",
			maxCandidateKeyLength, len([]rune(candidates[0].Key)))
	}
	if len([]rune(candidates[0].Value)) != maxCandidateValueLength {
		t.Fatalf("value 应截到 %d，实际 %d",
			maxCandidateValueLength, len([]rune(candidates[0].Value)))
	}
}

// 取够 maxItems 就停。
func TestParseCandidatesMaxItems(t *testing.T) {
	raw := `[
		{"slot":"fact","key":"a","value":"v"},
		{"slot":"fact","key":"b","value":"v"},
		{"slot":"fact","key":"c","value":"v"},
		{"slot":"fact","key":"d","value":"v"},
		{"slot":"fact","key":"e","value":"v"}
	]`

	candidates := ParseCandidates(raw, 2)
	if len(candidates) != 2 {
		t.Fatalf("应截到 2 条，实际 %d", len(candidates))
	}
}

func TestParseCandidatesEmptyArray(t *testing.T) {
	if got := ParseCandidates("[]", 3); len(got) != 0 {
		t.Fatalf("空数组应返回空：%v", got)
	}
}

// 非对象的项要跳过。
func TestParseCandidatesSkipsNonObjects(t *testing.T) {
	raw := `["string", 42, {"slot":"fact","key":"k","value":"v"}, null]`
	candidates := ParseCandidates(raw, 10)

	if len(candidates) != 1 {
		t.Fatalf("应只剩 1 条：%v", candidates)
	}
}

// ---------- 转录渲染 ----------

// **取尾部而不是头部**：最近的对话才是这轮要提炼的对象。
func TestRenderTranscript(t *testing.T) {
	messages := []map[string]any{
		{"role": "system", "content": "系统提示"},
		{"role": "user", "content": "第一句"},
		{"role": "assistant", "content": "回复"},
		{"role": "tool", "content": "工具结果"},
	}

	text := RenderTranscript(messages, 1000)

	if strings.Contains(text, "系统提示") {
		t.Fatal("不该含 system")
	}
	if strings.Contains(text, "工具结果") {
		t.Fatal("不该含 tool")
	}
	if !strings.Contains(text, "[user] 第一句") {
		t.Fatalf("应含用户消息：%q", text)
	}
}

// 截断取尾部：`text[-max_chars:]`。
func TestRenderTranscriptKeepsTail(t *testing.T) {
	// 构造足够长的文本
	var messages []map[string]any
	for i := 0; i < 20; i++ {
		messages = append(messages, map[string]any{
			"role":    "user",
			"content": strings.Repeat("x", 100) + "内容" + string(rune('A'+i)),
		})
	}

	text := RenderTranscript(messages, 100)
	// 最后一条消息的标记应该在里面
	if !strings.Contains(text, "内容T") {
		t.Fatalf("应保留尾部：%q", text)
	}
	// 开头的内容不该在里面
	if strings.Contains(text, "内容A") {
		t.Fatalf("不该保留头部：%q", text)
	}
}

func TestRenderTranscriptEmpty(t *testing.T) {
	if got := RenderTranscript(nil, 1000); got != "" {
		t.Fatalf("空输入应返回空：%q", got)
	}
}

// ---------- 提炼调用 ----------

func TestDistillCandidatesNilChat(t *testing.T) {
	result := DistillCandidates(context.Background(), "转录", DistillOptions{Chat: nil})

	if len(result.Candidates) != 0 {
		t.Fatalf("无 chat 应返回空：%v", result.Candidates)
	}
	if result.InputTokens != 0 || result.OutputTokens != 0 {
		t.Fatalf("token 应为 0：%+v", result)
	}
}

func TestDistillCandidatesEmptyTranscript(t *testing.T) {
	called := false
	chat := func(context.Context, ChatRequest) (ChatResponse, error) {
		called = true
		return ChatResponse{}, nil
	}

	result := DistillCandidates(context.Background(), "   ", DistillOptions{Chat: chat})
	if len(result.Candidates) != 0 {
		t.Fatalf("应返回空：%v", result.Candidates)
	}
	if called {
		t.Fatal("空转录不该调用模型")
	}
}

func TestDistillCandidatesSuccess(t *testing.T) {
	var captured ChatRequest
	chat := func(_ context.Context, request ChatRequest) (ChatResponse, error) {
		captured = request
		return ChatResponse{
			Content:      `[{"slot":"preference","key":"theme","value":"dark","confidence":25}]`,
			InputTokens:  100,
			OutputTokens: 30,
		}, nil
	}

	result := DistillCandidates(context.Background(), "用户说喜欢深色主题", DistillOptions{
		Chat: chat, Model: "gpt-4o",
	})

	if len(result.Candidates) != 1 {
		t.Fatalf("应解析出 1 条：%v", result.Candidates)
	}
	if result.Candidates[0].Key != "theme" {
		t.Fatalf("字段不对：%+v", result.Candidates[0])
	}
	// token 统计要透传
	if result.InputTokens != 100 || result.OutputTokens != 30 {
		t.Fatalf("token 不对：%+v", result)
	}
	// 请求参数
	if captured.Model != "gpt-4o" {
		t.Fatalf("模型不对：%q", captured.Model)
	}
	if len(captured.Messages) != 2 {
		t.Fatalf("应有 2 条消息：%v", captured.Messages)
	}
	if captured.Messages[0]["role"] != "system" {
		t.Fatalf("第一条应是 system：%v", captured.Messages[0])
	}
}

// **提炼失败不返回错误**：它是「顺便做的事」，失败不该影响主对话。
func TestDistillCandidatesCallFailure(t *testing.T) {
	chat := func(context.Context, ChatRequest) (ChatResponse, error) {
		return ChatResponse{}, errors.New("网络超时")
	}

	result := DistillCandidates(context.Background(), "转录", DistillOptions{Chat: chat})
	if len(result.Candidates) != 0 {
		t.Fatalf("失败应返回空：%v", result.Candidates)
	}
	if result.InputTokens != 0 {
		t.Fatalf("失败时 token 应为 0：%+v", result)
	}
}

// 传给模型的转录要截到 6000 字符。
func TestDistillCandidatesInputTruncation(t *testing.T) {
	var captured ChatRequest
	chat := func(_ context.Context, request ChatRequest) (ChatResponse, error) {
		captured = request
		return ChatResponse{Content: "[]"}, nil
	}

	long := strings.Repeat("x", 10000)
	_ = DistillCandidates(context.Background(), long, DistillOptions{Chat: chat})

	input := captured.Messages[1]["content"]
	if len([]rune(input)) > distillChatTranscriptMaxChars {
		t.Fatalf("输入应被截断，实际 %d 字符", len([]rune(input)))
	}
}

// ---------- 提示词 ----------

func TestDistillSystemPrompt(t *testing.T) {
	prompt := DistillSystemPrompt

	// 必须明确要求只回 JSON 数组
	if !strings.Contains(prompt, "JSON array ONLY") {
		t.Fatal("应要求只回 JSON 数组")
	}
	// 四个字段
	for _, field := range []string{"slot", "key", "value", "confidence"} {
		if !strings.Contains(prompt, field) {
			t.Errorf("应说明字段 %q", field)
		}
	}
	// 四种 slot
	for _, slot := range []string{"identity", "preference", "decision", "fact"} {
		if !strings.Contains(prompt, slot) {
			t.Errorf("应列出 %q", slot)
		}
	}
	// 必须排除密钥凭据
	if !strings.Contains(prompt, "secrets") || !strings.Contains(prompt, "credentials") {
		t.Fatal("应明确排除密钥凭据")
	}
	// 无内容时回 []
	if !strings.Contains(prompt, "[]") {
		t.Fatal("应约定无内容时回 []")
	}
}
