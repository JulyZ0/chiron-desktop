package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// fakeChat 按脚本依次返回预设的模型回复。
type fakeChat struct {
	turns []ChatTurn
	calls int
	err   error
}

func (f *fakeChat) fn(ctx context.Context, messages []map[string]any) (ChatTurn, error) {
	if f.err != nil {
		return ChatTurn{}, f.err
	}
	if f.calls >= len(f.turns) {
		// 脚本用完后重复最后一条（避免测试因为轮数多而失败）。
		if len(f.turns) == 0 {
			return ChatTurn{Content: "done"}, nil
		}
		return f.turns[len(f.turns)-1], nil
	}
	turn := f.turns[f.calls]
	f.calls++
	return turn, nil
}

// fakeRunner 记录工具调用并返回固定结果。
type fakeRunner struct {
	calls   []string
	results map[string]map[string]any
	err     error
}

func (f *fakeRunner) Run(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
	f.calls = append(f.calls, name)
	if f.err != nil {
		return nil, f.err
	}
	if result, ok := f.results[name]; ok {
		return result, nil
	}
	return map[string]any{"ok": true}, nil
}

func TestRunLoopStopsWhenNoToolCalls(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{{Content: "你好"}}}
	runner := &fakeRunner{}

	result := RunLoop(context.Background(), chat.fn, runner, LoopOptions{})
	if result.StopReason != StopCompleted {
		t.Fatalf("应当自然结束：%+v", result)
	}
	if result.Content != "你好" {
		t.Fatalf("内容不对：%q", result.Content)
	}
	if result.Turns != 1 || result.ToolCalls != 0 {
		t.Fatalf("轮数/工具数不对：%d %d", result.Turns, result.ToolCalls)
	}
	// 起始消息为空，模型一轮就结束 → 历史里只有一条 assistant。
	// 调用方负责把 user 轮放进 `Messages`（循环不替它编造用户输入）。
	if len(result.Messages) != 1 {
		t.Fatalf("消息数不对：%d", len(result.Messages))
	}
	if result.Messages[0]["role"] != "assistant" {
		t.Fatalf("应当是 assistant：%v", result.Messages[0])
	}
}

func TestRunLoopExecutesToolThenFinishes(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{Content: "我先看看", ToolCalls: []ToolCallRequest{
			{ID: "tc-1", Name: "read_file", Arguments: `{"path":"a.txt"}`},
		}},
		{Content: "看完了"},
	}}
	runner := &fakeRunner{results: map[string]map[string]any{
		"read_file": {"content": "hello"},
	}}

	result := RunLoop(context.Background(), chat.fn, runner, LoopOptions{})
	if result.StopReason != StopCompleted {
		t.Fatalf("应当自然结束：%+v", result)
	}
	if result.ToolCalls != 1 || len(runner.calls) != 1 || runner.calls[0] != "read_file" {
		t.Fatalf("工具调用不对：%v", runner.calls)
	}
	if result.Turns != 2 {
		t.Fatalf("应当两轮：%d", result.Turns)
	}
	// 消息序列：user? + assistant + tool + assistant。起始为空所以是 3 条。
	roles := make([]string, 0, len(result.Messages))
	for _, message := range result.Messages {
		roles = append(roles, message["role"].(string))
	}
	expected := []string{"assistant", "tool", "assistant"}
	if strings.Join(roles, ",") != strings.Join(expected, ",") {
		t.Fatalf("消息角色序列不对：%v", roles)
	}
	// 工具结果必须回灌成 JSON 文本。
	toolMessage := result.Messages[1]
	if !strings.Contains(toolMessage["content"].(string), `"hello"`) {
		t.Fatalf("工具结果没回灌：%q", toolMessage["content"])
	}
	if toolMessage["tool_call_id"] != "tc-1" {
		t.Fatalf("tool_call_id 不对：%v", toolMessage["tool_call_id"])
	}
}

func TestRunLoopFeedsBackToolError(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{{ID: "tc-1", Name: "boom", Arguments: `{}`}}},
		{Content: "好的我换个方式"},
	}}
	runner := &fakeRunner{err: errors.New("disk full")}

	result := RunLoop(context.Background(), chat.fn, runner, LoopOptions{})
	// **工具失败不该中止整轮**：模型看到错误才有机会改。
	if result.StopReason != StopCompleted {
		t.Fatalf("工具失败不该终止循环：%+v", result)
	}
	found := false
	for _, message := range result.Messages {
		if text, ok := message["content"].(string); ok && strings.Contains(text, "disk full") {
			found = true
		}
	}
	if !found {
		t.Fatal("错误信息必须回灌给模型")
	}
}

func TestRunLoopFeedsBackInvalidArguments(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{{ID: "tc-1", Name: "x", Arguments: `{broken`}}},
		{Content: "重试"}},
	}
	runner := &fakeRunner{}

	result := RunLoop(context.Background(), chat.fn, runner, LoopOptions{})
	if len(runner.calls) != 0 {
		t.Fatalf("参数非法时不该执行工具：%v", runner.calls)
	}
	found := false
	for _, message := range result.Messages {
		if text, ok := message["content"].(string); ok && strings.Contains(text, "x") {
			found = true
		}
	}
	if !found {
		t.Fatal("应当把参数错误回灌")
	}
}

func TestRunLoopApprovalRejected(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{{ID: "tc-1", Name: "rm_rf", Arguments: `{"path":"/"}`}}},
	}}
	runner := &fakeRunner{}

	result := RunLoop(context.Background(), chat.fn, runner, LoopOptions{
		ApprovalGate: func(name string, args map[string]any) bool { return true },
		Approvals:    rejectedHandle(t, "tc-1"),
	})
	if result.StopReason != StopApprovalRejected {
		t.Fatalf("拒绝应当停止：%+v", result)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("被拒的工具绝不能执行：%v", runner.calls)
	}
}

func TestRunLoopApprovalApprovedRunsTool(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{{ID: "tc-1", Name: "rm_rf", Arguments: `{"path":"/tmp/x"}`}}},
		{Content: "完成"},
	}}
	runner := &fakeRunner{}

	result := RunLoop(context.Background(), chat.fn, runner, LoopOptions{
		ApprovalGate: func(name string, args map[string]any) bool { return true },
		Approvals:    approvedHandle(t, "tc-1"),
	})
	if result.StopReason != StopCompleted {
		t.Fatalf("批准后应当继续：%+v", result)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("批准后应当执行：%v", runner.calls)
	}
}

func TestRunLoopMaxTurns(t *testing.T) {
	// 模型每轮都要调工具 → 撞上限。
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{{ID: "tc-1", Name: "a", Arguments: `{}`}}},
		{ToolCalls: []ToolCallRequest{{ID: "tc-2", Name: "b", Arguments: `{}`}}},
		{ToolCalls: []ToolCallRequest{{ID: "tc-3", Name: "c", Arguments: `{}`}}},
	}}
	runner := &fakeRunner{}

	result := RunLoop(context.Background(), chat.fn, runner, LoopOptions{MaxTurns: 2})
	if result.StopReason != StopMaxTurns {
		t.Fatalf("应当撞上限：%+v", result)
	}
	if result.Turns != 2 {
		t.Fatalf("轮数不对：%d", result.Turns)
	}
}

func TestRunLoopDetectsRepeat(t *testing.T) {
	// 完全相同的调用反复出现 → 循环检测命中。
	repeat := ChatTurn{ToolCalls: []ToolCallRequest{
		{ID: "tc-x", Name: "same", Arguments: `{"v":1}`},
	}}
	chat := &fakeChat{turns: []ChatTurn{repeat, repeat, repeat, repeat, repeat, repeat, repeat, repeat}}
	runner := &fakeRunner{}

	result := RunLoop(context.Background(), chat.fn, runner, LoopOptions{MaxTurns: 8})
	if result.StopReason != StopLoopDetected {
		t.Fatalf("应当检测到循环：%+v", result)
	}
	if result.Turns >= 8 {
		t.Fatalf("应当在撞上限前停下：%d", result.Turns)
	}
}

func TestRunLoopCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	chat := &fakeChat{turns: []ChatTurn{{Content: "x"}}}
	result := RunLoop(ctx, chat.fn, &fakeRunner{}, LoopOptions{})
	if result.StopReason != StopCancelled {
		t.Fatalf("已取消的上下文应当立刻返回取消：%+v", result)
	}
}

func TestRunLoopChatError(t *testing.T) {
	chat := &fakeChat{err: errors.New("provider down")}
	result := RunLoop(context.Background(), chat.fn, &fakeRunner{}, LoopOptions{})
	if result.StopReason != StopToolError || result.Err == nil {
		t.Fatalf("模型失败应当带错误返回：%+v", result)
	}
}

func TestRunLoopRequiresCollaborators(t *testing.T) {
	if result := RunLoop(context.Background(), nil, &fakeRunner{}, LoopOptions{}); result.Err == nil {
		t.Fatal("缺 chat 应当报错")
	}
	if result := RunLoop(context.Background(), (&fakeChat{}).fn, nil, LoopOptions{}); result.Err == nil {
		t.Fatal("缺 runner 应当报错")
	}
}

func TestRunLoopOnTurnHook(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{{Content: "hi"}}}
	seen := 0
	RunLoop(context.Background(), chat.fn, &fakeRunner{}, LoopOptions{
		OnTurn: func(turn int, reply ChatTurn) { seen++ },
	})
	if seen != 1 {
		t.Fatalf("OnTurn 应当每轮触发一次：%d", seen)
	}
}

func TestDescribeLoopVerdict(t *testing.T) {
	if got := DescribeLoopVerdict(LoopVerdict{}); got != "" {
		t.Fatalf("未命中应当空串：%q", got)
	}
	got := DescribeLoopVerdict(LoopVerdict{Kind: "repeat", Detail: "same call x3"})
	if !strings.Contains(got, "repeat") || !strings.Contains(got, "same call x3") {
		t.Fatalf("说明应当带类型与细节：%q", got)
	}
}

// approvedHandle 建一个会自动批准 tc 的句柄。
func approvedHandle(t *testing.T, toolCallID string) *RunHandle {
	t.Helper()
	registry := NewRunRegistry()
	handle, err := registry.Register(context.Background(), "s-"+toolCallID, "u")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for i := 0; i < 50; i++ {
			if handle.ResolveApproval(toolCallID, ApprovalDecision{Decision: "approve"}) {
				return
			}
			waitTiny()
		}
	}()
	return handle
}

// rejectedHandle 建一个会自动拒绝 tc 的句柄。
func rejectedHandle(t *testing.T, toolCallID string) *RunHandle {
	t.Helper()
	registry := NewRunRegistry()
	handle, err := registry.Register(context.Background(), "r-"+toolCallID, "u")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for i := 0; i < 50; i++ {
			if handle.ResolveApproval(toolCallID, ApprovalDecision{Decision: "reject"}) {
				return
			}
			waitTiny()
		}
	}()
	return handle
}

func TestRunLoopToolGuardBlocksAndContinues(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{
			{ID: "tc-1", Name: "execute_command", Arguments: `{"command":"rm -rf /"}`},
		}},
		{Content: "我换个安全做法"},
	}}
	runner := &fakeRunner{}
	var blockedPayload string

	result := RunLoop(context.Background(), chat.fn, runner, LoopOptions{
		ToolGuard: func(name string, args map[string]any) ToolVerdict {
			return ToolVerdict{Action: VerdictBlock, Reason: "escape pattern blocked"}
		},
		OnToolResult: func(call ToolCallRequest, payload string, failed bool) {
			if failed {
				blockedPayload = payload
			}
		},
	})
	if result.StopReason != StopCompleted {
		t.Fatalf("block 不应当终止整轮：%+v", result)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("被 block 的工具绝不能执行：%v", runner.calls)
	}
	if !strings.Contains(blockedPayload, "tool blocked") {
		t.Fatalf("block 原因应当回灌：%q", blockedPayload)
	}
	found := false
	for _, message := range result.Messages {
		if content, ok := message["content"].(string); ok && strings.Contains(content, "tool blocked") {
			found = true
		}
	}
	if !found {
		t.Fatalf("block 原因应当进消息：%v", result.Messages)
	}
}

func TestRunLoopToolGuardConfirmUsesApproval(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{
			{ID: "tc-1", Name: "write_file", Arguments: `{"path":"a"}`},
		}},
		{Content: "完成"},
	}}
	runner := &fakeRunner{}
	result := RunLoop(context.Background(), chat.fn, runner, LoopOptions{
		ToolGuard: func(name string, args map[string]any) ToolVerdict {
			return ToolVerdict{Action: VerdictConfirm, Reason: "needs approval"}
		},
		Approvals: rejectedHandle(t, "tc-1"),
	})
	if result.StopReason != StopApprovalRejected {
		t.Fatalf("应当走审批并被拒：%+v", result)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("被拒的工具绝不能执行：%v", runner.calls)
	}
}
