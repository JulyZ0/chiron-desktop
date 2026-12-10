package agent

import (
	"context"
	"errors"
	"testing"
	"time"
)

// recordingHook 记录被调用的工具名。
type recordingHook struct {
	calls []string
	err   error
	panic bool
}

func (h *recordingHook) BeforeMutation(ctx context.Context, toolName string,
	args map[string]any) error {
	h.calls = append(h.calls, toolName)
	if h.panic {
		panic("boom")
	}
	return h.err
}

func TestIsMutatingTool(t *testing.T) {
	for _, name := range []string{"write_file", "edit_file", "delete_file", "execute_command"} {
		if !IsMutatingTool(name) {
			t.Fatalf("%s 应当算破坏性", name)
		}
	}
	for _, name := range []string{"read_file", "ls", "glob_files", "grep_files", "web_fetch"} {
		if IsMutatingTool(name) {
			t.Fatalf("%s 不该算破坏性", name)
		}
	}
}

func TestRunLoopCheckpointsOnlyMutatingTools(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{
			{ID: "tc-1", Name: "ls", Arguments: `{}`},
			{ID: "tc-2", Name: "write_file", Arguments: `{"path":"a","content":"b"}`},
		}},
		{Content: "done"},
	}}
	hook := &recordingHook{}
	result := RunLoop(context.Background(), chat.fn, &fakeRunner{}, LoopOptions{
		Checkpoints: hook,
		// write_file 需要审批 → 自动批准，否则会阻塞。
		ApprovalGate: func(name string, args map[string]any) bool { return name == "write_file" },
		Approvals:    autoApproveHandle(t),
	})
	if result.StopReason != StopCompleted {
		t.Fatalf("应当自然结束：%+v", result)
	}
	// 只有 write_file 触发钩子，ls 不触发。
	if len(hook.calls) != 1 || hook.calls[0] != "write_file" {
		t.Fatalf("只该为破坏性工具拍快照：%v", hook.calls)
	}
	if result.Checkpoints != 1 {
		t.Fatalf("应当记一次快照：%d", result.Checkpoints)
	}
}

func TestRunLoopCheckpointFailureDoesNotBlock(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{{ID: "tc-1", Name: "write_file", Arguments: `{"path":"a"}`}}},
		{Content: "done"},
	}}
	hook := &recordingHook{err: errors.New("disk full")}
	var reported error
	result := RunLoop(context.Background(), chat.fn, &fakeRunner{}, LoopOptions{
		Checkpoints:  hook,
		OnCheckpoint: func(toolName string, err error) { reported = err },
		ApprovalGate: func(name string, args map[string]any) bool { return true },
		Approvals:    autoApproveHandle(t),
	})
	// **快照失败不阻断执行**：工具照跑，轮次照结束。
	if result.StopReason != StopCompleted {
		t.Fatalf("快照失败不该终止循环：%+v", result)
	}
	if result.Checkpoints != 0 {
		t.Fatalf("失败不该计数：%d", result.Checkpoints)
	}
	if reported == nil {
		t.Fatal("失败必须通过 OnCheckpoint 暴露")
	}
}

func TestRunLoopCheckpointPanicIsContained(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{{ID: "tc-1", Name: "write_file", Arguments: `{"path":"a"}`}}},
		{Content: "done"},
	}}
	hook := &recordingHook{panic: true}
	var reported error
	result := RunLoop(context.Background(), chat.fn, &fakeRunner{}, LoopOptions{
		Checkpoints:  hook,
		OnCheckpoint: func(toolName string, err error) { reported = err },
		ApprovalGate: func(name string, args map[string]any) bool { return true },
		Approvals:    autoApproveHandle(t),
	})
	if result.StopReason != StopCompleted {
		t.Fatalf("钩子 panic 不该带走整轮：%+v", result)
	}
	if reported == nil {
		t.Fatal("panic 也要报告出去")
	}
}

func TestRunLoopWithoutHookSkips(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{{ID: "tc-1", Name: "write_file", Arguments: `{"path":"a"}`}}},
		{Content: "done"},
	}}
	result := RunLoop(context.Background(), chat.fn, &fakeRunner{}, LoopOptions{
		ApprovalGate: func(name string, args map[string]any) bool { return true },
		Approvals:    autoApproveHandle(t),
	})
	if result.Checkpoints != 0 {
		t.Fatalf("没有钩子时不该计数：%d", result.Checkpoints)
	}
}

// autoApproveHandle 建一个自动批准任意 tool call 的句柄。
//
// 轮询所有可能的 id 不现实，所以这里按需注册：循环每次登记等待者后，
// 后台用一个短周期扫描待处理项并全部批准。
func autoApproveHandle(t *testing.T) *RunHandle {
	t.Helper()
	registry := NewRunRegistry()
	handle, err := registry.Register(context.Background(), "ckpt-"+t.Name(), "u")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			handle.mu.Lock()
			ids := make([]string, 0, len(handle.pending))
			for id := range handle.pending {
				ids = append(ids, id)
			}
			handle.mu.Unlock()
			for _, id := range ids {
				handle.ResolveApproval(id, ApprovalDecision{Decision: "approve"})
			}
			waitTiny()
		}
	}()
	return handle
}
