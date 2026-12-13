package agent

import (
	"context"
	"testing"
)

type blockedRunner struct{}

func (blockedRunner) Run(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
	return map[string]any{"blocked": true, "reason": "缺少 API 密钥"}, nil
}

func TestRunLoopStopsOnReportBlocked(t *testing.T) {
	calls := 0
	chat := func(ctx context.Context, messages []map[string]any) (ChatTurn, error) {
		calls++
		return ChatTurn{ToolCalls: []ToolCallRequest{{
			ID: "tc-1", Name: "report_blocked", Arguments: `{"reason":"缺少 API 密钥"}`,
		}}}, nil
	}

	result := RunLoop(context.Background(), chat, blockedRunner{}, LoopOptions{})
	if result.StopReason != StopBlocked {
		t.Fatalf("应当以 blocked 结束：%+v", result)
	}
	if result.Content != "缺少 API 密钥" {
		t.Fatalf("Content 应当带上阻塞原因：%q", result.Content)
	}
	if calls != 1 {
		t.Fatalf("阻塞后不应再请求模型：calls=%d", calls)
	}
	if len(result.Messages) == 0 {
		t.Fatal("阻塞结果应当回灌进消息")
	}
}
