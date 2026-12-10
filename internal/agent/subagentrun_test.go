package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRunSubagentCompletes(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{{Content: "做完了"}}}
	outcome, err := RunSubagent(context.Background(), SubagentSpec{
		Task:   "整理目录",
		Chat:   chat.fn,
		Runner: &fakeRunner{},
	})
	if err != nil {
		t.Fatalf("不该失败：%v", err)
	}
	if outcome.Content != "做完了" || outcome.StopReason != StopCompleted {
		t.Fatalf("结果不对：%+v", outcome)
	}
	if outcome.MaxTurns <= 0 || outcome.MaxTurns > SubagentMaxTurnsCap {
		t.Fatalf("轮数应当被收敛到上限内：%d", outcome.MaxTurns)
	}
}

func TestRunSubagentValidatesTask(t *testing.T) {
	_, err := RunSubagent(context.Background(), SubagentSpec{
		Task: "  ", Chat: (&fakeChat{}).fn, Runner: &fakeRunner{},
	})
	if err == nil || !strings.Contains(err.Error(), SubagentTaskRequiredError) {
		t.Fatalf("空任务应当被拒：%v", err)
	}
}

func TestRunSubagentRequiresRuntime(t *testing.T) {
	_, err := RunSubagent(context.Background(), SubagentSpec{Task: "x"})
	if err == nil || !strings.Contains(err.Error(), SubagentNoRuntimeError) {
		t.Fatalf("缺运行时应当被拒：%v", err)
	}
}

func TestRunSubagentDepthLimit(t *testing.T) {
	_, err := RunSubagent(context.Background(), SubagentSpec{
		Task: "x", Depth: SubagentMaxDepth,
		Chat: (&fakeChat{}).fn, Runner: &fakeRunner{},
	})
	if err == nil || !strings.Contains(err.Error(), "depth exceeded") {
		t.Fatalf("超深应当被拒：%v", err)
	}
}

func TestRunSubagentRejectsBackgroundAndTarget(t *testing.T) {
	_, err := RunSubagent(context.Background(), SubagentSpec{
		Task: "x", RunInBackground: true,
		Chat: (&fakeChat{}).fn, Runner: &fakeRunner{},
	})
	if !errors.Is(err, ErrSubagentBackgroundUnsupported) {
		t.Fatalf("后台委派应当明确拒绝：%v", err)
	}

	_, err = RunSubagent(context.Background(), SubagentSpec{
		Task: "x", Target: "expert:1",
		Chat: (&fakeChat{}).fn, Runner: &fakeRunner{},
	})
	if !errors.Is(err, ErrSubagentTargetUnsupported) {
		t.Fatalf("专家 target 应当明确拒绝：%v", err)
	}
}

func TestRunSubagentReportsEarlyStop(t *testing.T) {
	// 子代理自己撞轮数上限 → 返回结果 + 错误（父层据此决定是否重试）。
	repeat := ChatTurn{ToolCalls: []ToolCallRequest{
		{ID: "tc", Name: "same", Arguments: `{"v":1}`},
	}}
	chat := &fakeChat{turns: []ChatTurn{repeat, repeat, repeat, repeat, repeat}}
	outcome, err := RunSubagent(context.Background(), SubagentSpec{
		Task: "x", MaxTurns: 3, Chat: chat.fn, Runner: &fakeRunner{},
	})
	if err == nil {
		t.Fatal("非正常结束应当带错误")
	}
	if outcome.StopReason == StopCompleted {
		t.Fatalf("不该标记为完成：%+v", outcome)
	}
	if outcome.Turns == 0 {
		t.Fatal("应当带回实际轮数")
	}
}

func TestSubagentOutcomeDict(t *testing.T) {
	dict := SubagentOutcome{
		Content: "x", Turns: 2, ToolCalls: 1, StopReason: StopCompleted,
		MaxTurns: 5, Depth: 1,
	}.Dict()
	for _, key := range []string{
		"ok", "summary", "turns", "tool_calls", "stop_reason", "max_turns", "depth",
	} {
		if _, ok := dict[key]; !ok {
			t.Fatalf("缺字段 %s：%+v", key, dict)
		}
	}
	if dict["ok"] != true {
		t.Fatalf("完成时 ok 应当 true：%+v", dict)
	}
}
