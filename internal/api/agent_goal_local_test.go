package api

import (
	"context"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/agentgoal"
	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	"github.com/JulyZ0/chiron-desktop/internal/llm"
)

// 目标续跑的关键：本地循环必须交回一个 `turnResult`，
// 且其中的 Report 能被既有 goal 机制理解（Complete/Pending 有正确语义）。

func TestLocalTurnProducesGoalReport(t *testing.T) {
	goal := agentgoal.NewGoal("g-1", "s-1", "把迁移做完", 0)
	handler := &SubmitHandler{
		eventHub:  broadcast.NewHub(nil),
		localChat: &readOnlyCaller{},
		agentCfg:  nil,
	}
	t.Setenv(GoAgentLoopEnv, "1")
	root := t.TempDir()

	result := handler.TryLocalTurn(context.Background(), "u1", "goal-sess", "看看目录",
		"turn-1", root, nil, nil, goal)
	if result == nil {
		t.Fatal("开关打开且条件齐备时应当接管")
	}
	if result.Report == nil {
		t.Fatal("必须带回 Report，否则目标续跑不会推进")
	}
	// 有最终答复 → 判定为有产出。
	if result.Report.Outcome == agentgoal.None {
		t.Fatalf("应当给出非 None 的判定：%+v", result.Report)
	}
}

func TestLocalTurnNoItemsFallsBackToGoalItems(t *testing.T) {
	goal := agentgoal.NewGoal("g-2", "s-2", "目标", 0)
	goal = goal.SetItems([]agentgoal.SubGoalItem{{Content: "第一步", Status: "pending"}})

	handler := &SubmitHandler{eventHub: broadcast.NewHub(nil), localChat: &readOnlyCaller{}}
	t.Setenv(GoAgentLoopEnv, "1")

	result := handler.TryLocalTurn(context.Background(), "u1", "fallback-sess", "x",
		"turn-2", t.TempDir(), nil, nil, goal)
	if result == nil {
		t.Fatal("应当接管")
	}
	// 本轮没有 todo_write → 沿用目标里已有的清单。
	if len(result.Items) != len(goal.Items) {
		t.Fatalf("应当沿用 goal 的清单：%+v", result.Items)
	}
}

func TestLocalTurnFallsBackWithoutOrchestrator(t *testing.T) {
	handler := &SubmitHandler{eventHub: broadcast.NewHub(nil)}
	t.Setenv(GoAgentLoopEnv, "1")
	if result := handler.TryLocalTurn(context.Background(), "u", "s", "c", "", t.TempDir(),
		nil, nil, agentgoal.NewGoal("g", "s", "o", 0)); result != nil {
		t.Fatal("没有编排器时必须回退（返回 nil）")
	}
}

func TestLocalTurnDisabled(t *testing.T) {
	// 默认已开启，要验证"关闭时回退"必须显式关。
	t.Setenv(GoAgentLoopEnv, "0")
	handler := &SubmitHandler{eventHub: broadcast.NewHub(nil), localChat: &readOnlyCaller{}}
	if result := handler.TryLocalTurn(context.Background(), "u", "s", "c", "", t.TempDir(),
		nil, nil, agentgoal.NewGoal("g", "s", "o", 0)); result != nil {
		t.Fatal("开关关闭时必须回退")
	}
}

func TestRunLocalAgentTurnDetailedCollectsEvidence(t *testing.T) {
	handler := &SubmitHandler{eventHub: broadcast.NewHub(nil)}
	turn := llm.ChatTurnAdapter(&readOnlyCaller{}, llm.ChatTurnOptions{})
	outcome, err := handler.RunLocalAgentTurn(context.Background(), "u", "ev-detail",
		"看看", t.TempDir(), nil, nil, turn)
	if err != nil {
		t.Fatalf("循环失败：%v", err)
	}
	// 没有 todo_write → Items 为空，但不应 panic。
	if len(outcome.Items) != 0 {
		t.Fatalf("没有 todo_write 时不该有 items：%+v", outcome.Items)
	}
}
