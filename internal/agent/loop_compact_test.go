package agent

import (
	"context"
	"testing"
)

// stubCompactor 记录调用次数并返回固定结果。
type stubCompactor struct {
	calls int
	apply func(messages []map[string]any) HistoryCompact
}

func (s *stubCompactor) Compact(ctx context.Context, messages []map[string]any) HistoryCompact {
	s.calls++
	if s.apply != nil {
		return s.apply(messages)
	}
	return HistoryCompact{}
}

func TestRunLoopCallsCompactorBeforeEachTurn(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{{ID: "tc-1", Name: "ls", Arguments: `{}`}}},
		{Content: "done"},
	}}
	runner := &fakeRunner{}
	compactor := &stubCompactor{}

	result := RunLoop(context.Background(), chat.fn, runner, LoopOptions{Compactor: compactor})
	if result.StopReason != StopCompleted {
		t.Fatalf("应当自然结束：%+v", result)
	}
	// 两轮 → 每次调模型前都问一次压缩。
	if compactor.calls != 2 {
		t.Fatalf("每轮都该调用压缩器：%d", compactor.calls)
	}
}

func TestRunLoopAppliesCompaction(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{{Content: "done"}}}
	compactor := &stubCompactor{apply: func(messages []map[string]any) HistoryCompact {
		return HistoryCompact{
			Changed:  true,
			Detail:   "condense: 12 -> 2",
			Messages: []map[string]any{{"role": "system", "content": "摘要"}},
		}
	}}
	var details []string

	result := RunLoop(context.Background(), chat.fn, &fakeRunner{}, LoopOptions{
		Messages:  []map[string]any{{"role": "user", "content": "hi"}},
		Compactor: compactor,
		OnCompact: func(detail string) { details = append(details, detail) },
	})
	if result.Compactions != 1 {
		t.Fatalf("应当记录一次压缩：%d", result.Compactions)
	}
	if len(details) != 1 || details[0] != "condense: 12 -> 2" {
		t.Fatalf("OnCompact 应当收到描述：%v", details)
	}
	// 压缩后的消息应当被采用（摘要 + assistant 收尾）。
	if len(result.Messages) != 2 {
		t.Fatalf("消息应当被替换：%+v", result.Messages)
	}
	if result.Messages[0]["role"] != "system" {
		t.Fatalf("第一条应当是摘要：%+v", result.Messages[0])
	}
}

func TestRunLoopCompactorNoChangeKeepsMessages(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{{Content: "done"}}}
	compactor := &stubCompactor{} // Changed=false
	result := RunLoop(context.Background(), chat.fn, &fakeRunner{}, LoopOptions{
		Messages:  []map[string]any{{"role": "user", "content": "hi"}},
		Compactor: compactor,
	})
	if result.Compactions != 0 {
		t.Fatalf("没变化时不该计数：%d", result.Compactions)
	}
	if len(result.Messages) != 2 {
		t.Fatalf("原始消息应当保留：%+v", result.Messages)
	}
}

func TestHistoryCompactZeroValue(t *testing.T) {
	var zero HistoryCompact
	if zero.Changed {
		t.Fatal("零值应当是\"没变化\"")
	}
	if zero.Messages != nil {
		t.Fatal("零值不该带消息")
	}
}
