package llm

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// scriptedCaller 按脚本返回编排器的响应。
type scriptedCaller struct {
	responses []gateway.ChatResponse
	calls     int
	requests  []gateway.ChatRequest
}

func (c *scriptedCaller) Chat(ctx context.Context, req gateway.ChatRequest) gateway.ChatResponse {
	c.requests = append(c.requests, req)
	if c.calls >= len(c.responses) {
		return gateway.ChatResponse{Content: "done", FinishReason: "stop"}
	}
	response := c.responses[c.calls]
	c.calls++
	return response
}

func TestChatTurnAdapterConvertsToolCalls(t *testing.T) {
	caller := &scriptedCaller{responses: []gateway.ChatResponse{{
		Content:      "我来写文件",
		FinishReason: "tool_calls",
		ToolCalls: []gateway.ToolCall{
			{ID: "tc-1", Name: "write_file", Arguments: `{"path":"a.txt"}`},
		},
	}}}

	turn, err := ChatTurnAdapter(caller, ChatTurnOptions{Model: "m1", TenantID: 7})(
		context.Background(), []map[string]any{{"role": "user", "content": "hi"}})
	if err != nil {
		t.Fatalf("不该失败：%v", err)
	}
	if turn.Content != "我来写文件" {
		t.Fatalf("内容不对：%q", turn.Content)
	}
	if len(turn.ToolCalls) != 1 || turn.ToolCalls[0].Name != "write_file" {
		t.Fatalf("工具调用没转过来：%+v", turn.ToolCalls)
	}
	if turn.ToolCalls[0].ID != "tc-1" || turn.ToolCalls[0].Arguments != `{"path":"a.txt"}` {
		t.Fatalf("id/参数丢了：%+v", turn.ToolCalls[0])
	}
	// 请求参数透传。
	request := caller.requests[0]
	if request.Model != "m1" || request.TenantID != 7 {
		t.Fatalf("请求参数没透传：%+v", request)
	}
	if len(request.Messages) != 1 {
		t.Fatalf("消息数不对：%d", len(request.Messages))
	}
}

func TestChatTurnAdapterTurnsErrorCodeIntoError(t *testing.T) {
	caller := &scriptedCaller{responses: []gateway.ChatResponse{{
		ErrorCode: "rate_limited",
		Message:   "slow down",
	}}}
	_, err := ChatTurnAdapter(caller, ChatTurnOptions{})(context.Background(), nil)
	if err == nil {
		t.Fatal("ErrorCode 非空时必须转成 error，否则循环会带着空 assistant 轮继续跑")
	}
	if !strings.Contains(err.Error(), "rate_limited") || !strings.Contains(err.Error(), "slow down") {
		t.Fatalf("错误信息应当带码与详情：%v", err)
	}
}

func TestChatTurnAdapterCopiesMessages(t *testing.T) {
	caller := &scriptedCaller{}
	original := []map[string]any{{"role": "user", "content": "hi"}}
	_, _ = ChatTurnAdapter(caller, ChatTurnOptions{})(context.Background(), original)
	// 编排器拿到的消息必须是副本：改它不能影响调用方历史。
	requested := caller.requests[0].Messages[0].(map[string]any)
	requested["content"] = "mutated"
	if original[0]["content"] != "hi" {
		t.Fatal("适配层必须复制消息，避免把编排器的副作用带进历史")
	}
}

func TestChatTurnAdapterNilCaller(t *testing.T) {
	if _, err := ChatTurnAdapter(nil, ChatTurnOptions{})(context.Background(), nil); err == nil {
		t.Fatal("nil caller 应当报错")
	}
}

func TestExecutorToolRunnerWritesFile(t *testing.T) {
	root := t.TempDir()
	executor, err := tools.NewExecutor(root)
	if err != nil {
		t.Fatal(err)
	}
	runner := ExecutorToolRunner(executor)

	result, runErr := runner.Run(context.Background(), "write_file", map[string]any{
		"path":    "out.txt",
		"content": "hello",
	})
	if runErr != nil {
		t.Fatalf("执行失败：%v", runErr)
	}
	if result["error"] != nil {
		if text, ok := result["error"].(string); ok && text != "" {
			t.Fatalf("工具报错：%s", text)
		}
	}
	body, readErr := os.ReadFile(filepath.Join(root, "out.txt"))
	if readErr != nil {
		t.Fatalf("文件没写出来：%v", readErr)
	}
	if string(body) != "hello" {
		t.Fatalf("内容不对：%q", body)
	}
}

func TestExecutorToolRunnerRejectsCancelledContext(t *testing.T) {
	root := t.TempDir()
	executor, err := tools.NewExecutor(root)
	if err != nil {
		t.Fatal(err)
	}
	runner := ExecutorToolRunner(executor)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, runErr := runner.Run(ctx, "write_file", map[string]any{
		"path": "x.txt", "content": "y",
	}); runErr == nil {
		t.Fatal("已取消的上下文不该继续执行工具")
	}
	if _, statErr := os.Stat(filepath.Join(root, "x.txt")); !os.IsNotExist(statErr) {
		t.Fatal("取消后不该写出文件")
	}
}

func TestExecutorToolRunnerNilExecutor(t *testing.T) {
	runner := ExecutorToolRunner(nil)
	if _, err := runner.Run(context.Background(), "ls", map[string]any{}); err == nil {
		t.Fatal("nil executor 应当报错")
	}
}

// TestLoopWithAdaptersEndToEnd 是这一轮的关键集成测试：
// 真 `tools.Executor` + 假编排器 → 循环真的写文件、读文件、然后结束。
func TestLoopWithAdaptersEndToEnd(t *testing.T) {
	root := t.TempDir()
	executor, err := tools.NewExecutor(root)
	if err != nil {
		t.Fatal(err)
	}

	caller := &scriptedCaller{responses: []gateway.ChatResponse{
		{
			Content: "写一个文件",
			ToolCalls: []gateway.ToolCall{
				{ID: "tc-1", Name: "write_file", Arguments: `{"path":"note.md","content":"# hi"}`},
			},
		},
		{
			Content: "读回来确认",
			ToolCalls: []gateway.ToolCall{
				{ID: "tc-2", Name: "read_file", Arguments: `{"path":"note.md"}`},
			},
		},
		{Content: "搞定"},
	}}

	result := agent.RunLoop(
		context.Background(),
		ChatTurnAdapter(caller, ChatTurnOptions{Model: "fake"}),
		ExecutorToolRunner(executor),
		agent.LoopOptions{Messages: []map[string]any{{"role": "user", "content": "建个文件"}}},
	)
	if result.StopReason != agent.StopCompleted {
		t.Fatalf("应当自然结束：%+v", result)
	}
	if result.ToolCalls != 2 {
		t.Fatalf("应当执行 2 个工具：%d", result.ToolCalls)
	}
	if result.Content != "搞定" {
		t.Fatalf("最终内容不对：%q", result.Content)
	}
	// 文件真的在盘上。
	body, readErr := os.ReadFile(filepath.Join(root, "note.md"))
	if readErr != nil || string(body) != "# hi" {
		t.Fatalf("端到端没写成功：%v %q", readErr, body)
	}
	// 第二次工具结果里应当有第一次写的内容（证明回灌链路通）。
	found := false
	for _, message := range result.Messages {
		if text, ok := message["content"].(string); ok && strings.Contains(text, "# hi") {
			found = true
		}
	}
	if !found {
		t.Fatal("读取结果应当回灌进对话")
	}
	// 三轮模型调用。
	if len(caller.requests) != 3 {
		t.Fatalf("应当调用模型 3 次：%d", len(caller.requests))
	}
}
