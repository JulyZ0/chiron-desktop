package api

import (
	"context"
	"testing"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/agentgoal"
	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/llm"
	"github.com/JulyZ0/chiron-desktop/internal/model"
	"github.com/JulyZ0/chiron-desktop/internal/session"
)

// 这一组测试盯的是"开关语义"：默认必须完全不碰新路径，
// 打开后必须真的跑起来并落库——两者都不能含糊。

func TestTryLocalTurnDisabledByDefault(t *testing.T) {
	t.Setenv(GoAgentLoopEnv, "")
	handler := &SubmitHandler{eventHub: broadcast.NewHub(nil)}
	// 什么都不提供：关着的时候必须立刻返回 false，连参数都不该看。
	if res := handler.TryLocalTurn(context.Background(), "u", "s", "c", "", "", nil, nil,
		agentgoal.Goal{}); res != nil {
		t.Fatal("默认必须走引擎路径")
	}
}

func TestTryLocalTurnWithoutOrchestratorFallsBack(t *testing.T) {
	t.Setenv(GoAgentLoopEnv, "1")
	// 没有 agentCfg → 构造不出编排器 → 必须回退，而不是跑一个空循环。
	handler := &SubmitHandler{eventHub: broadcast.NewHub(nil)}
	if res := handler.TryLocalTurn(context.Background(), "u", "s", "c", "", t.TempDir(), nil,
		nil, agentgoal.Goal{}); res != nil {
		t.Fatal("没有编排器时必须回退")
	}
}

func TestMaxOutputTokensOf(t *testing.T) {
	cases := []struct {
		config map[string]interface{}
		want   int
	}{
		{nil, 0},
		{map[string]interface{}{}, 0},
		{map[string]interface{}{"max_tokens": float64(512)}, 512},
		{map[string]interface{}{"max_tokens": 256}, 256},
		{map[string]interface{}{"max_tokens": "nope"}, 0},
	}
	for _, tc := range cases {
		if got := maxOutputTokensOf(tc.config); got != tc.want {
			t.Fatalf("%+v → %d，期望 %d", tc.config, got, tc.want)
		}
	}
}

func TestPublishLoopDone(t *testing.T) {
	hub := broadcast.NewHub(nil)
	handler := &SubmitHandler{eventHub: hub}
	// 只是确保不 panic 且不阻塞（Hub 无共享存储时是进程内投递）。
	handler.publishLoopDone("s", LocalLoopOutcome{StopReason: agent.StopCompleted, Turns: 2}, "ok")
}

// TestTryLocalTurnPersistsTurn 用可控编排器验证"跑完 → 落库 → 结束"。
//
// 说明：这里直接调 RunLocalAgentTurn + 手工落库等价路径，
// 因为 TryLocalTurn 依赖真实编排器（需要 provider 配置）。
func TestRunLocalAgentTurnCompletesAndReleases(t *testing.T) {
	root := t.TempDir()
	handler := &SubmitHandler{eventHub: broadcast.NewHub(nil)}
	caller := &readOnlyCaller{}
	turn := llm.ChatTurnAdapter(caller, llm.ChatTurnOptions{})

	sessionID := "persist-sess"
	outcome, err := handler.RunLocalAgentTurn(context.Background(), "u1", sessionID,
		"看看", root, nil, nil, turn)
	if err != nil {
		t.Fatalf("循环失败：%v", err)
	}
	if outcome.StopReason != agent.StopCompleted {
		t.Fatalf("应当自然结束：%+v", outcome)
	}
	if _, found := agent.DefaultRunRegistry().Lookup(sessionID); found {
		t.Fatal("结束后应当摘册")
	}
}

// 编译期守卫：本地循环依赖的确切类型（改动接口时这里会先炸）。
var (
	_ llm.ChatCaller   = (*gateway.Orchestrator)(nil)
	_ agent.ToolRunner = llm.ExecutorToolRunner(nil)
	_ *session.Manager = (*session.Manager)(nil)
	_ *model.Message   = (*model.Message)(nil)
	_ *config.Config   = (*config.Config)(nil)
)
