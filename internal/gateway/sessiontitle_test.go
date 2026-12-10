package gateway

import (
	"context"
	"strings"
	"testing"
)

func TestCleanTitle(t *testing.T) {
	cases := map[string]string{
		"  迁移 python-engine 到 Go  ": "迁移 python-engine 到 Go",
		"```markdown\n标题内容\n```":    "标题内容",
		"```\n纯围栏\n```":             "纯围栏",
		"标题：修复登录问题。":                "修复登录问题",
		"Title: Fix login":          "Fix login",
		`"带引号的标题"`:                  "带引号的标题",
		"“中文引号标题”":                  "中文引号标题",
		// 注意：Python 是**先压空白再取第一行**，换行早被压成空格，
		// 所以 splitlines()[0] 拿到的仍是整串。这里照抄，不做"更合理"的改动。
		"第一行\n第二行":    "第一行 第二行",
		"结尾有句号。":      "结尾有句号",
		"问句吗？":        "问句吗",
		"多个   空格\t制表": "多个 空格 制表",
		"":            "",
		"   ":         "",
		"```":         "",
		"标题：":         "",
		"******":      "******",
	}
	for input, want := range cases {
		if got := CleanTitle(input); got != want {
			t.Fatalf("CleanTitle(%q) = %q，期望 %q", input, got, want)
		}
	}
}

func TestCleanTitleTruncates(t *testing.T) {
	long := strings.Repeat("长", SessionTitleMaxRunes+20)
	got := CleanTitle(long)
	if len([]rune(got)) != SessionTitleMaxRunes {
		t.Fatalf("应当截断到 %d 字符，实际 %d", SessionTitleMaxRunes, len([]rune(got)))
	}
}

func TestBuildTitleMessages(t *testing.T) {
	messages := BuildTitleMessages("用户说的话", "助手回答")
	if len(messages) != 2 {
		t.Fatalf("应当两条消息：%d", len(messages))
	}
	if messages[0]["role"] != "system" || messages[0]["content"] != SessionTitleSystemPrompt {
		t.Fatalf("system 消息不对：%+v", messages[0])
	}
	if !strings.Contains(messages[1]["content"], "用户说的话") ||
		!strings.Contains(messages[1]["content"], "助手回答") {
		t.Fatalf("user 消息应当包含两段内容：%q", messages[1]["content"])
	}
	if !strings.HasPrefix(messages[1]["content"], "User:\n") {
		t.Fatalf("user 消息格式不对：%q", messages[1]["content"])
	}

	// 超长输入要被截断。
	long := strings.Repeat("x", SessionTitleMaxInput+100)
	truncated := BuildTitleMessages(long, "")
	if strings.Count(truncated[1]["content"], "x") != SessionTitleMaxInput {
		t.Fatalf("输入应当被截断到 %d 字符", SessionTitleMaxInput)
	}
}

func stubChat(response ChatResponse, captured *ChatRequest) TitleChatFunc {
	return func(_ context.Context, req ChatRequest) ChatResponse {
		if captured != nil {
			*captured = req
		}
		return response
	}
}

func TestGenerateSessionTitleSuccess(t *testing.T) {
	var captured ChatRequest
	chat := stubChat(ChatResponse{Content: "标题：修复登录问题。", Model: "gpt-x", FinishReason: "stop"}, &captured)

	result, err := GenerateSessionTitle(context.Background(), chat, "default-model", TitleRequest{
		UserMessage: "登录坏了", AssistantMessage: "我来看看",
	})
	if err != nil {
		t.Fatalf("不该失败：%v", err)
	}
	if result.Title != "修复登录问题" {
		t.Fatalf("标题清洗不对：%q", result.Title)
	}
	if result.Model != "gpt-x" {
		t.Fatalf("模型不对：%q", result.Model)
	}
	if captured.Model != "default-model" {
		t.Fatalf("请求应当用默认模型：%q", captured.Model)
	}
	if captured.MaxTokens != SessionTitleMaxTokens || captured.Temperature != SessionTitleTemperature {
		t.Fatalf("调用参数不对：%+v", captured)
	}
	if len(captured.Messages) != 2 {
		t.Fatalf("消息数不对：%d", len(captured.Messages))
	}
}

func TestGenerateSessionTitleModelOverride(t *testing.T) {
	var captured ChatRequest
	chat := stubChat(ChatResponse{Content: "t", FinishReason: "stop"}, &captured)
	if _, err := GenerateSessionTitle(context.Background(), chat, "default", TitleRequest{
		UserMessage: "u", Model: "  custom-model  ",
	}); err != nil {
		t.Fatalf("不该失败：%v", err)
	}
	if captured.Model != "custom-model" {
		t.Fatalf("显式模型应当优先：%q", captured.Model)
	}
}

func TestGenerateSessionTitleErrors(t *testing.T) {
	if _, err := GenerateSessionTitle(context.Background(), nil, "m", TitleRequest{UserMessage: "u"}); err == nil ||
		!strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("没有调用函数应当报 unavailable：%v", err)
	}

	chat := stubChat(ChatResponse{Content: "x", FinishReason: "stop"}, nil)
	if _, err := GenerateSessionTitle(context.Background(), chat, "", TitleRequest{UserMessage: "u"}); err == nil ||
		!strings.Contains(err.Error(), "no default model") {
		t.Fatalf("没有模型应当报 no default model：%v", err)
	}

	failing := stubChat(ChatResponse{FinishReason: "error", Message: "boom"}, nil)
	_, err := GenerateSessionTitle(context.Background(), failing, "m", TitleRequest{UserMessage: "u"})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("失败原因应当透出：%v", err)
	}

	blank := stubChat(ChatResponse{Content: "标题：", FinishReason: "stop"}, nil)
	if _, err := GenerateSessionTitle(context.Background(), blank, "m", TitleRequest{UserMessage: "u"}); err == nil ||
		!strings.Contains(err.Error(), "returned empty") {
		t.Fatalf("空标题应当报 empty：%v", err)
	}
}
