package agent

import (
	"context"
	"testing"
	"time"
)

func TestAwaitAnswerRoundTrip(t *testing.T) {
	registry := NewRunRegistry()
	handle, err := registry.Register(context.Background(), "s1", "u1")
	if err != nil {
		t.Fatal(err)
	}

	answers := make(chan string, 1)
	go func() {
		answer, awaitErr := handle.AwaitAnswer(context.Background(), "tc-9")
		if awaitErr == nil {
			answers <- answer
		}
	}()
	waitForPending(t, handle, "tc-9")

	if !handle.ResolveAnswer("tc-9", "42") {
		t.Fatal("投递回答应当成功")
	}
	select {
	case answer := <-answers:
		if answer != "42" {
			t.Fatalf("回答不对：%q", answer)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待超时")
	}
}

func TestAwaitAnswerInterrupted(t *testing.T) {
	registry := NewRunRegistry()
	handle, _ := registry.Register(context.Background(), "s2", "u1")

	failed := make(chan struct{})
	go func() {
		if _, err := handle.AwaitAnswer(context.Background(), "tc-x"); err != nil {
			close(failed)
		}
	}()
	waitForPending(t, handle, "tc-x")
	handle.Interrupt()

	select {
	case <-failed:
	case <-time.After(2 * time.Second):
		t.Fatal("中止后追问等待者也必须被放行")
	}
}

func TestAwaitApprovalContextCancel(t *testing.T) {
	handle := &RunHandle{RunToken: "t", pending: map[string]*pendingInteraction{},
		ctx: context.Background()}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := handle.AwaitApproval(ctx, "tc-c"); err == nil {
		t.Fatal("context 到期应当返回错误")
	}
	// 到期后不该留下等待者。
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if len(pendingIDs(handle)) == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("context 到期后不该留下等待者")
}
