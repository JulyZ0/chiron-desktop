package api

import (
	"context"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

type pmCaptureChat struct {
	request gateway.ChatRequest
}

func (c *pmCaptureChat) Chat(ctx context.Context, req gateway.ChatRequest) gateway.ChatResponse {
	c.request = req
	return gateway.ChatResponse{Content: "设计文档", FinishReason: "stop"}
}

type pmErrorChat struct{}

func (pmErrorChat) Chat(ctx context.Context, req gateway.ChatRequest) gateway.ChatResponse {
	return gateway.ChatResponse{ErrorCode: "rate_limited", Message: "busy"}
}

func TestPMToolGatewayConvertsMessages(t *testing.T) {
	chat := &pmCaptureChat{}
	provider := pmGatewayProvider(chat, "session-model", "7")
	if provider == nil {
		t.Fatal("provider should not be nil")
	}
	content, finish, err := provider().Chat([]map[string]string{
		{"role": "system", "content": "规则"},
		{"role": "user", "content": "任务"},
	}, "", 4096)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if content != "设计文档" || finish != "stop" {
		t.Fatalf("content=%q finish=%q", content, finish)
	}
	if chat.request.Model != "session-model" {
		t.Fatalf("model 应回退到会话模型：%q", chat.request.Model)
	}
	if chat.request.TenantID != 7 || chat.request.MaxTokens != 4096 {
		t.Fatalf("tenant=%d max=%d", chat.request.TenantID, chat.request.MaxTokens)
	}
	if len(chat.request.Messages) != 2 {
		t.Fatalf("messages = %d", len(chat.request.Messages))
	}
	first, _ := chat.request.Messages[0].(map[string]any)
	if first["role"] != "system" || first["content"] != "规则" {
		t.Fatalf("first = %+v", first)
	}
}

func TestPMToolGatewayPropagatesError(t *testing.T) {
	provider := pmGatewayProvider(pmErrorChat{}, "", "0")
	if provider == nil {
		t.Fatal("provider should not be nil")
	}
	_, finish, err := provider().Chat([]map[string]string{{"role": "user", "content": "x"}}, "m", 100)
	if err == nil || finish != "error" {
		t.Fatalf("finish=%q err=%v", finish, err)
	}
	if !strings.Contains(err.Error(), "rate_limited") {
		t.Fatalf("err = %v", err)
	}
}

func TestPMGatewayProviderNilWithoutChat(t *testing.T) {
	if provider := pmGatewayProvider(nil, "m", "0"); provider != nil {
		t.Fatal("没有 chat 时不应返回 provider")
	}
}
