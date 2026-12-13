package agent

import (
	"context"
	"strings"
	"testing"
)

func TestRunLoopDrainsSteeringBeforeModelCall(t *testing.T) {
	queue := NewSteerQueue()
	if ok, reason := queue.Enqueue("s1", "改用方案 B", "user"); !ok {
		t.Fatalf("Enqueue: %s", reason)
	}

	var seen []map[string]any
	chat := func(ctx context.Context, messages []map[string]any) (ChatTurn, error) {
		seen = append([]map[string]any{}, messages...)
		return ChatTurn{Content: "done"}, nil
	}
	result := RunLoop(context.Background(), chat, &fakeRunner{}, LoopOptions{
		Steer:     queue,
		SessionID: "s1",
	})
	if result.StopReason != StopCompleted {
		t.Fatalf("StopReason = %s", result.StopReason)
	}

	found := false
	for _, message := range seen {
		content, _ := message["content"].(string)
		if message["role"] == "user" && strings.Contains(content, "改用方案 B") {
			found = true
		}
	}
	if !found {
		t.Fatalf("模型调用前应当看到插话：%+v", seen)
	}
	if left := queue.DrainLocal("s1"); len(left) != 0 {
		t.Fatalf("插话应当被消费：%+v", left)
	}
}

func TestRunLoopSteeringFromParentIsTagged(t *testing.T) {
	queue := NewSteerQueue()
	_, _ = queue.Enqueue("s1", "先看日志", "parent_agent")

	var seen []map[string]any
	chat := func(ctx context.Context, messages []map[string]any) (ChatTurn, error) {
		seen = append([]map[string]any{}, messages...)
		return ChatTurn{Content: "done"}, nil
	}
	_ = RunLoop(context.Background(), chat, &fakeRunner{}, LoopOptions{
		Steer:     queue,
		SessionID: "s1",
	})

	found := false
	for _, message := range seen {
		content, _ := message["content"].(string)
		if strings.Contains(content, "[parent_agent] 先看日志") {
			found = true
		}
	}
	if !found {
		t.Fatalf("父代理插话应带来源标记：%+v", seen)
	}
}
