package llm

import (
	"context"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

// nestedCaller 是子代理用的假模型：直接给答案，不调工具。
type nestedCaller struct{ calls int }

func (c *nestedCaller) Chat(ctx context.Context, req gateway.ChatRequest) gateway.ChatResponse {
	c.calls++
	return gateway.ChatResponse{Content: "子代理完成", FinishReason: "stop"}
}

// passthroughRunner 记录被调用的工具。
type passthroughRunner struct{ calls []string }

func (r *passthroughRunner) Run(ctx context.Context, name string,
	args map[string]any) (map[string]any, error) {
	r.calls = append(r.calls, name)
	return map[string]any{"ok": true}, nil
}

func TestDelegatingRunnerPassesThroughOtherTools(t *testing.T) {
	base := &passthroughRunner{}
	runner := DelegatingToolRunner(SubagentRunnerOptions{Base: base})
	if _, err := runner.Run(context.Background(), "ls", map[string]any{}); err != nil {
		t.Fatalf("不该失败：%v", err)
	}
	if len(base.calls) != 1 || base.calls[0] != "ls" {
		t.Fatalf("非 task 工具应当透传：%v", base.calls)
	}
}

func TestDelegatingRunnerHandlesTask(t *testing.T) {
	caller := &nestedCaller{}
	runner := DelegatingToolRunner(SubagentRunnerOptions{
		Base: &passthroughRunner{},
		BuildChat: func(ctx context.Context) agent.ChatTurnFunc {
			return ChatTurnAdapter(caller, ChatTurnOptions{})
		},
		MaxTurns: 3,
	})
	result, err := runner.Run(context.Background(), "task", map[string]any{
		"task": "帮我看一下目录",
	})
	if err != nil {
		t.Fatalf("不该失败：%v", err)
	}
	if result["ok"] != true {
		t.Fatalf("应当成功：%+v", result)
	}
	if result["summary"] != "子代理完成" {
		t.Fatalf("摘要不对：%+v", result["summary"])
	}
	if caller.calls != 1 {
		t.Fatalf("子代理应当被调用一次：%d", caller.calls)
	}
}

func TestDelegatingRunnerRejectsBackground(t *testing.T) {
	runner := DelegatingToolRunner(SubagentRunnerOptions{
		Base: &passthroughRunner{},
		BuildChat: func(ctx context.Context) agent.ChatTurnFunc {
			return ChatTurnAdapter(&nestedCaller{}, ChatTurnOptions{})
		},
	})
	result, err := runner.Run(context.Background(), "task", map[string]any{
		"task":              "x",
		"run_in_background": true,
	})
	// **失败回灌成工具结果**，不让循环炸掉。
	if err != nil {
		t.Fatalf("不该返回 error：%v", err)
	}
	if result["ok"] != false {
		t.Fatalf("后台委派应当失败：%+v", result)
	}
	message, _ := result["error"].(string)
	if !strings.Contains(message, "background") {
		t.Fatalf("错误应当说明原因：%q", message)
	}
}

func TestDelegatingRunnerRejectsTarget(t *testing.T) {
	runner := DelegatingToolRunner(SubagentRunnerOptions{
		Base: &passthroughRunner{},
		BuildChat: func(ctx context.Context) agent.ChatTurnFunc {
			return ChatTurnAdapter(&nestedCaller{}, ChatTurnOptions{})
		},
	})
	result, _ := runner.Run(context.Background(), "task", map[string]any{
		"task": "x", "target": "expert:1",
	})
	if result["ok"] != false {
		t.Fatalf("专家 target 应当失败：%+v", result)
	}
}

func TestDelegatingRunnerRequiresTask(t *testing.T) {
	runner := DelegatingToolRunner(SubagentRunnerOptions{
		Base: &passthroughRunner{},
		BuildChat: func(ctx context.Context) agent.ChatTurnFunc {
			return ChatTurnAdapter(&nestedCaller{}, ChatTurnOptions{})
		},
	})
	result, _ := runner.Run(context.Background(), "task", map[string]any{})
	if result["ok"] != false {
		t.Fatalf("空任务应当失败：%+v", result)
	}
}

func TestArgHelpers(t *testing.T) {
	args := map[string]any{"s": "v", "b": true, "i": float64(5), "n": 7}
	if stringArg(args, "s") != "v" || stringArg(args, "missing") != "" {
		t.Fatal("stringArg 不对")
	}
	if !boolArg(args, "b") || boolArg(args, "s") {
		t.Fatal("boolArg 不对")
	}
	if intArg(args, "i") != 5 || intArg(args, "n") != 7 || intArg(args, "s") != 0 {
		t.Fatal("intArg 不对")
	}
}

func TestDepthBumpingRunner(t *testing.T) {
	base := &passthroughRunner{}
	runner := &depthBumpingRunner{base: base, depth: 2}
	if _, err := runner.Run(context.Background(), "read_file", map[string]any{}); err != nil {
		t.Fatalf("不该失败：%v", err)
	}
	if len(base.calls) != 1 {
		t.Fatalf("应当转发：%v", base.calls)
	}
}
