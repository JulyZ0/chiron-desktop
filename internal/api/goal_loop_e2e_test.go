package api

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/agentgoal"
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

// e2e：走真实 HandleSubmit → submitOnce → 本地循环 → host 判定 → 续跑，
// 断言"没有进展"时循环必须在极少数几轮内停下。
func TestGoalLoopTerminatesWhenAnswerKeepsMissing(t *testing.T) {
	t.Setenv(GoAgentLoopEnv, "1")
	caller := &emptyAnswerCaller{}
	handler := &SubmitHandler{
		eventHub:   broadcast.NewHub(nil),
		sessionMgr: session.NewManager(nil, nil),
		localChat:  caller,
		agentCfg:   &config.Config{StorageRoot: t.TempDir()},
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.HandleSubmit(context.Background(), "u1", "sess-e2e", "你好",
			map[string]any{}, nil, nil)
	}()

	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatalf("续跑循环没有结束（已调用模型 %d 次）——这就是无限触发", caller.Calls())
	}

	if calls := caller.Calls(); calls > agentgoal.MaxRepeatRounds {
		t.Fatalf("没有进展时不该反复重试：模型被调用 %d 次（上限 %d 轮）",
			calls, agentgoal.MaxRepeatRounds)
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

// e2e：同一故障不能把「重复告警」灌满事件流。
func TestGoalLoopDoesNotFloodCompletionNotices(t *testing.T) {
	t.Setenv(GoAgentLoopEnv, "1")
	caller := &emptyAnswerCaller{}
	hub := broadcast.NewHub(nil)
	handler := &SubmitHandler{
		eventHub:   hub,
		sessionMgr: session.NewManager(nil, nil),
		localChat:  caller,
		agentCfg:   &config.Config{StorageRoot: t.TempDir()},
	}

	// 订阅会话事件，统计 completion 帧数量。
	events := hub.Subscribe("sess-flood")
	defer hub.Unsubscribe("sess-flood")

	handler.HandleSubmit(context.Background(), "u1", "sess-flood", "你好",
		map[string]any{}, nil, nil)

	// Publish 是异步投递，等一小会儿让事件排空后再统计。
	deadline := time.Now().Add(300 * time.Millisecond)
	completions, continuations := 0, 0
	for {
		select {
		case event := <-events:
			switch event.Type {
			case "completion":
				completions++
			case "goal_continuation":
				continuations++
			}
			deadline = time.Now().Add(300 * time.Millisecond)
			continue
		default:
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if continuations > agentgoal.MaxRepeatRounds-1 {
		t.Fatalf("续跑次数过多：%d 次（无进展时至多 %d 次）",
			continuations, agentgoal.MaxRepeatRounds-1)
	}
	if completions > agentgoal.MaxRepeatRounds {
		t.Fatalf("completion 帧过多：%d 条（至多 %d 条），会把 UI 刷满",
			completions, agentgoal.MaxRepeatRounds)
	}
	if completions == 0 {
		t.Fatal("至少要发出一帧 completion，否则前端拿不到判定结果")
	}
}
