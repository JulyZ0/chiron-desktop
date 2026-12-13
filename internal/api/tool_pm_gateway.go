package api

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/llm"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// pmToolGateway 把 llm.ChatCaller 适配成 tools.PMGateway。
//
// tools.PMGateway 是同步接口（产品工具不接 ctx），这里用 Background
// 发起调用；模型名留空时回退到当前会话模型。
type pmToolGateway struct {
	chat     llm.ChatCaller
	model    string
	tenantID int64
}

func (g pmToolGateway) Chat(messages []map[string]string, model string, maxTokens int) (string, string, error) {
	if g.chat == nil {
		return "", "error", errors.New("chat backend is not configured")
	}
	converted := make([]any, 0, len(messages))
	for _, message := range messages {
		converted = append(converted, map[string]any{
			"role":    message["role"],
			"content": message["content"],
		})
	}
	if strings.TrimSpace(model) == "" {
		model = g.model
	}
	response := g.chat.Chat(context.Background(), gateway.ChatRequest{
		Messages:  converted,
		Model:     model,
		MaxTokens: maxTokens,
		TenantID:  g.tenantID,
	})
	if response.ErrorCode != "" {
		return "", "error", errors.New(response.ErrorCode + ": " + response.Message)
	}
	finishReason := response.FinishReason
	if finishReason == "" {
		finishReason = "stop"
	}
	return response.Content, finishReason, nil
}

// pmGatewayProvider 构造一个稳定的 provider（tools 只要求函数形状）。
func pmGatewayProvider(chat llm.ChatCaller, model, tenant string) tools.PMGatewayProvider {
	if chat == nil {
		return nil
	}
	tenantID, _ := strconv.ParseInt(strings.TrimSpace(tenant), 10, 64)
	adapter := pmToolGateway{chat: chat, model: model, tenantID: tenantID}
	return func() tools.PMGateway { return adapter }
}
