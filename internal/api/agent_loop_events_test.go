package api

import (
	"context"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	"github.com/JulyZ0/chiron-desktop/internal/llm"
)

func TestLocalLoopPublishesToolEvents(t *testing.T) {
	hub := broadcast.NewHub(nil)
	const subscriber = "test-subscriber"
	events := hub.Subscribe(subscriber)
	defer hub.Unsubscribe(subscriber)

	handler := &SubmitHandler{eventHub: hub}
	caller := &readOnlyCaller{}
	turn := llm.ChatTurnAdapter(caller, llm.ChatTurnOptions{Model: "fake"})

	if _, err := handler.RunLocalAgentTurn(context.Background(), "u1", "ev-sess",
		"看看目录", t.TempDir(), nil, nil, turn); err != nil {
		t.Fatalf("循环失败：%v", err)
	}

	types := drainEventTypes(events, 2*time.Second)
	for _, want := range []string{"tool_call", "tool_result"} {
		if !containsString(types, want) {
			t.Fatalf("应当发出 %s：%v", want, types)
		}
	}
}

func TestEventPayloadMatchesFrontendContract(t *testing.T) {
	// 前端 `useChatSse` 读的字段：tool_call 用 id/name/arguments，
	// tool_result 用 tool_call_id/content/error。字段名错了 UI 就是空白。
	hub := broadcast.NewHub(nil)
	const subscriber = "contract-subscriber"
	events := hub.Subscribe(subscriber)
	defer hub.Unsubscribe(subscriber)

	handler := &SubmitHandler{eventHub: hub}
	turn := llm.ChatTurnAdapter(&readOnlyCaller{}, llm.ChatTurnOptions{})
	if _, err := handler.RunLocalAgentTurn(context.Background(), "u1", "contract-sess",
		"x", t.TempDir(), nil, nil, turn); err != nil {
		t.Fatalf("循环失败：%v", err)
	}

	var callPayload, resultPayload map[string]any
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && (callPayload == nil || resultPayload == nil) {
		select {
		case event := <-events:
			if event.Type == "tool_call" {
				if data, ok := event.Data.(map[string]any); ok {
					callPayload = data
				}
			}
			if event.Type == "tool_result" {
				if data, ok := event.Data.(map[string]any); ok {
					resultPayload = data
				}
			}
		case <-time.After(50 * time.Millisecond):
		}
	}
	if callPayload == nil || resultPayload == nil {
		t.Fatalf("没抓到工具事件：call=%v result=%v", callPayload, resultPayload)
	}
	for _, key := range []string{"id", "name", "arguments"} {
		if _, ok := callPayload[key]; !ok {
			t.Fatalf("tool_call 缺字段 %s：%+v", key, callPayload)
		}
	}
	for _, key := range []string{"tool_call_id", "content"} {
		if _, ok := resultPayload[key]; !ok {
			t.Fatalf("tool_result 缺字段 %s：%+v", key, resultPayload)
		}
	}
}

func TestDrainEventTypesAndContainsString(t *testing.T) {
	channel := make(chan broadcast.Event, 2)
	channel <- broadcast.Event{Type: "tool_call"}
	channel <- broadcast.Event{Type: "done"}
	types := drainEventTypes(channel, 100*time.Millisecond)
	if len(types) != 2 {
		t.Fatalf("应当取到两条：%v", types)
	}
	if !containsString(types, "done") {
		t.Fatal("应当包含 done")
	}
	if containsString(types, "nope") {
		t.Fatal("不该包含 nope")
	}
}

// drainEventTypes 取走通道里已有的事件类型（带超时，避免空等）。
func drainEventTypes(ch chan broadcast.Event, timeout time.Duration) []string {
	out := make([]string, 0, 8)
	deadline := time.After(timeout)
	for {
		select {
		case event := <-ch:
			out = append(out, event.Type)
		case <-deadline:
			return out
		case <-time.After(30 * time.Millisecond):
			if len(out) > 0 {
				return out
			}
		}
	}
}
