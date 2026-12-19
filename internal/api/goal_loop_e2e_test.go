package api

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/session"
)

// emptyAnswerCaller 每轮都返回"成功但没有任何文本"的响应。
//
// 这是本轮要修的故障原形：本地循环正常跑完、没有报错、也没有答复。
// host 证据判定把 `answered` 判成 owed → 续跑 → 再跑一轮 → 又没答复……
// 每轮都会给 UI 发一条「本轮未完成」，用户看到的就是无限刷屏。
type emptyAnswerCaller struct {
	calls int32
}

func (c *emptyAnswerCaller) Chat(context.Context, gateway.ChatRequest) gateway.ChatResponse {
	atomic.AddInt32(&c.calls, 1)
	return gateway.ChatResponse{Content: "", FinishReason: "stop"}
}

func (c *emptyAnswerCaller) Calls() int { return int(atomic.LoadInt32(&c.calls)) }

// e2e：走真实 HandleSubmit → submitOnce → 本地循环 → 判定 → 续跑。
//
// 断言的是用户真正想要的结果：模型空返回时**只跑一次**、**不再续跑**、
// **不再出现「本轮未完成」**，而是给一条能照做的解释。
func TestGoalLoopStopsAfterSingleEmptyCompletion(t *testing.T) {
	t.Setenv(GoAgentLoopEnv, "1")
	caller := &emptyAnswerCaller{}
	hub := broadcast.NewHub(nil)
	handler := &SubmitHandler{
		eventHub:   hub,
		sessionMgr: session.NewManager(nil, nil),
		localChat:  caller,
		agentCfg:   &config.Config{StorageRoot: t.TempDir()},
	}
	events := hub.Subscribe("sess-e2e")
	defer hub.Unsubscribe("sess-e2e")

	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.HandleSubmit(context.Background(), "u1", "sess-e2e", "你好",
			map[string]any{}, nil, nil)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatalf("本轮没有结束（已调用模型 %d 次）", caller.Calls())
	}

	if calls := caller.Calls(); calls != 1 {
		t.Fatalf("空答复重试不可能改变结果：模型被调用 %d 次，期望 1 次", calls)
	}

	texts, completions, continuations := 0, 0, 0
	var explanation string
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		select {
		case event := <-events:
			switch event.Type {
			case "text":
				texts++
				if payload, ok := event.Data.(engine.Event); ok {
					explanation += payload.Content
				}
			case "completion":
				completions++
			case "goal_continuation":
				continuations++
			}
			deadline = time.Now().Add(500 * time.Millisecond)
			continue
		default:
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	if continuations != 0 {
		t.Fatalf("空答复不该触发续跑，实际 %d 次", continuations)
	}
	if completions != 0 {
		t.Fatalf("不该再发「本轮未完成」判定，实际 %d 条", completions)
	}
	if texts != 1 {
		t.Fatalf("应恰好一条解释消息，实际 %d 条：%s", texts, explanation)
	}
	for _, want := range []string{"没有返回任何内容", "API Key", "tokens"} {
		if !strings.Contains(explanation, want) {
			t.Fatalf("解释里缺少 %q，用户无从下手：%s", want, explanation)
		}
	}
}

// answerCaller 正常给出答复，用于确认修复没有把正常路径也一起掐掉。
type answerCaller struct {
	calls int32
}

func (c *answerCaller) Chat(context.Context, gateway.ChatRequest) gateway.ChatResponse {
	atomic.AddInt32(&c.calls, 1)
	return gateway.ChatResponse{Content: "这是答复", FinishReason: "stop"}
}

func (c *answerCaller) Calls() int { return int(atomic.LoadInt32(&c.calls)) }

// e2e 反向保护：有答复时必须一轮结束，不能多跑也不能刷续跑告警。
func TestGoalLoopStopsImmediatelyWhenAnswerIsProduced(t *testing.T) {
	t.Setenv(GoAgentLoopEnv, "1")
	caller := &answerCaller{}
	hub := broadcast.NewHub(nil)
	handler := &SubmitHandler{
		eventHub:   hub,
		sessionMgr: session.NewManager(nil, nil),
		localChat:  caller,
		agentCfg:   &config.Config{StorageRoot: t.TempDir()},
	}
	events := hub.Subscribe("sess-ok")
	defer hub.Unsubscribe("sess-ok")

	handler.HandleSubmit(context.Background(), "u1", "sess-ok", "你好",
		map[string]any{}, nil, nil)

	if calls := caller.Calls(); calls != 1 {
		t.Fatalf("有答复时只该跑一轮，模型被调用 %d 次", calls)
	}

	deadline := time.Now().Add(500 * time.Millisecond)
	completions, continuations := 0, 0
	var lastOutcome string
	for {
		select {
		case event := <-events:
			switch event.Type {
			case "completion":
				completions++
				var payload struct {
					Outcome string `json:"outcome"`
				}
				_ = json.Unmarshal([]byte(event.Data.(engine.Event).Content), &payload)
				lastOutcome = payload.Outcome
			case "goal_continuation":
				continuations++
			}
			deadline = time.Now().Add(500 * time.Millisecond)
			continue
		default:
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if continuations != 0 {
		t.Fatalf("有答复时不该续跑，实际 %d 次", continuations)
	}
	if completions != 1 {
		t.Fatalf("应恰好 1 帧 completion，实际 %d", completions)
	}
	if lastOutcome != "completed" && lastOutcome != "none" {
		t.Fatalf("判定应为 completed/none，实际 %q", lastOutcome)
	}
}
