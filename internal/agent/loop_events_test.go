package agent

import (
	"context"
	"errors"
	"testing"
)

// toolEvent 记录一条工具事件。
type toolEvent struct {
	kind    string // call | result
	name    string
	payload string
	failed  bool
}

// recorder 收集事件。
type recorder struct{ events []toolEvent }

func (r *recorder) onCall(call ToolCallRequest, args map[string]any) {
	r.events = append(r.events, toolEvent{kind: "call", name: call.Name})
}

func (r *recorder) onResult(call ToolCallRequest, payload string, failed bool) {
	r.events = append(r.events, toolEvent{
		kind: "result", name: call.Name, payload: payload, failed: failed,
	})
}

func TestLoopEmitsToolEvents(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{
			{ID: "tc-1", Name: "ls", Arguments: `{"path":"."}`},
		}},
		{Content: "done"},
	}}
	rec := &recorder{}
	result := RunLoop(context.Background(), chat.fn, &fakeRunner{}, LoopOptions{
		OnToolCall:   rec.onCall,
		OnToolResult: rec.onResult,
	})
	if result.StopReason != StopCompleted {
		t.Fatalf("应当自然结束：%+v", result)
	}
	if len(rec.events) != 2 {
		t.Fatalf("应当一 call 一 result：%+v", rec.events)
	}
	if rec.events[0].kind != "call" || rec.events[0].name != "ls" {
		t.Fatalf("第一条应当是 call：%+v", rec.events[0])
	}
	if rec.events[1].kind != "result" || rec.events[1].failed {
		t.Fatalf("第二条应当是成功的 result：%+v", rec.events[1])
	}
	if rec.events[1].payload == "" {
		t.Fatal("result 应当带回灌内容")
	}
}

func TestLoopEmitsEventsForInvalidArguments(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{{ID: "tc-1", Name: "x", Arguments: `{broken`}}},
		{Content: "done"},
	}}
	rec := &recorder{}
	RunLoop(context.Background(), chat.fn, &fakeRunner{}, LoopOptions{
		OnToolCall:   rec.onCall,
		OnToolResult: rec.onResult,
	})
	// UI 上不能缺这条记录（否则用户以为模型没调过）。
	if len(rec.events) != 2 {
		t.Fatalf("参数非法也要发事件：%+v", rec.events)
	}
	if !rec.events[1].failed {
		t.Fatal("参数非法应当标 failed")
	}
}

func TestLoopEmitsEventsForToolError(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{{ID: "tc-1", Name: "boom", Arguments: `{}`}}},
		{Content: "done"},
	}}
	rec := &recorder{}
	RunLoop(context.Background(), chat.fn, &fakeRunner{err: errors.New("disk full")},
		LoopOptions{OnToolCall: rec.onCall, OnToolResult: rec.onResult})
	if len(rec.events) != 2 || !rec.events[1].failed {
		t.Fatalf("工具失败应当标 failed：%+v", rec.events)
	}
}

func TestLoopEmitsEventsForRejectedApproval(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{{ID: "tc-1", Name: "write_file", Arguments: `{"path":"a"}`}}},
	}}
	rec := &recorder{}
	result := RunLoop(context.Background(), chat.fn, &fakeRunner{}, LoopOptions{
		OnToolCall:   rec.onCall,
		OnToolResult: rec.onResult,
		ApprovalGate: func(name string, args map[string]any) bool { return true },
		Approvals:    rejectedOnceHandle(t, "tc-1"),
	})
	if result.StopReason != StopApprovalRejected {
		t.Fatalf("应当被拒后停止：%+v", result)
	}
	if len(rec.events) != 2 || !rec.events[1].failed {
		t.Fatalf("被拒也要发事件且标 failed：%+v", rec.events)
	}
}

func TestLoopEmitsEventsForLoopDetection(t *testing.T) {
	repeat := ChatTurn{ToolCalls: []ToolCallRequest{
		{ID: "tc-x", Name: "same", Arguments: `{"v":1}`},
	}}
	chat := &fakeChat{turns: []ChatTurn{repeat, repeat, repeat, repeat, repeat, repeat, repeat, repeat}}
	rec := &recorder{}
	result := RunLoop(context.Background(), chat.fn, &fakeRunner{}, LoopOptions{
		MaxTurns: 8, OnToolCall: rec.onCall, OnToolResult: rec.onResult,
	})
	if result.StopReason != StopLoopDetected {
		t.Fatalf("应当检测到循环：%+v", result)
	}
	// 最后一个事件对应当前这次"未执行"的调用。
	if len(rec.events) < 2 {
		t.Fatalf("循环检测也要发事件：%+v", rec.events)
	}
	last := rec.events[len(rec.events)-1]
	if last.kind != "result" || !last.failed {
		t.Fatalf("最后一条应当是失败的 result：%+v", last)
	}
}

func TestLoopWithoutEventCallbacks(t *testing.T) {
	// 没挂回调时一切照旧（不 panic）。
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{{ID: "tc-1", Name: "ls", Arguments: `{}`}}},
		{Content: "done"},
	}}
	if result := RunLoop(context.Background(), chat.fn, &fakeRunner{}, LoopOptions{}); result.StopReason != StopCompleted {
		t.Fatalf("应当自然结束：%+v", result)
	}
}

// rejectedOnceHandle 自动拒绝指定 tool call。
func rejectedOnceHandle(t *testing.T, toolCallID string) *RunHandle {
	t.Helper()
	registry := NewRunRegistry()
	handle, err := registry.Register(context.Background(), "rej-"+toolCallID, "u")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for i := 0; i < 400; i++ {
			if handle.ResolveApproval(toolCallID, ApprovalDecision{Decision: "reject"}) {
				return
			}
			waitTiny()
		}
	}()
	return handle
}
