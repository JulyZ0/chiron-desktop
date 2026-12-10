package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
)

// 每条控制接口都必须"本地没运行时回报 not handled"，让调用方继续转发引擎。
// 这是混合路由的关键：本地没接管 submit 之前，绝不能把请求吃掉。

func TestHandleApprovalNotHandledWithoutRun(t *testing.T) {
	result := HandleApprovalLocally("no-such-session", "tc-1", "u1", "", "approve", nil, "")
	if result.Handled {
		t.Fatalf("没有本地运行不该处理：%+v", result)
	}
}

func TestHandleAnswerNotHandledWithoutRun(t *testing.T) {
	if result := HandleAnswerLocally("no-such", "tc", "u", "", "a"); result.Handled {
		t.Fatalf("没有本地运行不该处理：%+v", result)
	}
}

func TestHandleInterruptNotHandledWithoutRun(t *testing.T) {
	if result := HandleInterruptLocally("no-such", "u", ""); result.Handled {
		t.Fatalf("没有本地运行不该处理：%+v", result)
	}
}

func TestHandleSteerNotHandledWithoutRun(t *testing.T) {
	queue := agent.NewSteerQueue()
	if result := HandleSteerLocally(queue, "no-such", "插一句", "user"); result.Handled {
		t.Fatalf("没有本地运行不该受理插话：%+v", result)
	}
	// 文本非法时即使没有运行也要报错（400），因为这是调用方的错。
	illegal := HandleSteerLocally(queue, "no-such", "  ", "user")
	if !illegal.Handled || illegal.Status != http.StatusBadRequest {
		t.Fatalf("空文本应当 400：%+v", illegal)
	}
}

func TestHandleInterruptLocallyEndsRun(t *testing.T) {
	registry := agent.DefaultRunRegistry()
	handle, err := registry.Register(context.Background(), "ctl-s1", "u1")
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Release("ctl-s1")

	result := HandleInterruptLocally("ctl-s1", "u1", handle.RunToken)
	if !result.Handled || result.Payload["ok"] != true {
		t.Fatalf("应当本地中止：%+v", result)
	}
	if !handle.Interrupted() {
		t.Fatal("句柄应当被标记中止")
	}
	// 中止后立刻摘册：该会话可以开始新运行。
	if _, found := registry.Lookup("ctl-s1"); found {
		t.Fatal("中止后不该还在册")
	}
}

func TestHandleInterruptLocallyRejectsForeignCaller(t *testing.T) {
	registry := agent.DefaultRunRegistry()
	handle, err := registry.Register(context.Background(), "ctl-s2", "owner")
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Release("ctl-s2")

	result := HandleInterruptLocally("ctl-s2", "intruder", "")
	if !result.Handled {
		t.Fatal("应当本地处理（拒绝）")
	}
	if result.Payload["ok"] != false {
		t.Fatalf("非本人应当被拒：%+v", result.Payload)
	}
	if handle.Interrupted() {
		t.Fatal("被拒的请求不该真的中止运行")
	}
}

func TestHandleApprovalLocallyResolvesAndReports(t *testing.T) {
	registry := agent.DefaultRunRegistry()
	handle, err := registry.Register(context.Background(), "ctl-s3", "u1")
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Release("ctl-s3")

	// 没有等待者时投递失败，但不能报成功。
	noWaiter := HandleApprovalLocally("ctl-s3", "tc-none", "u1", handle.RunToken, "approve", nil, "")
	if !noWaiter.Handled || noWaiter.Payload["ok"] != false {
		t.Fatalf("没有等待者不该报成功：%+v", noWaiter)
	}

	// 有等待者时应当投递成功。
	done := make(chan agent.ApprovalDecision, 1)
	go func() {
		decision, awaitErr := handle.AwaitApproval(context.Background(), "tc-1")
		if awaitErr == nil {
			done <- decision
		}
	}()
	waitForHandlePending(handle, "tc-1")

	result := HandleApprovalLocally("ctl-s3", "tc-1", "u1", handle.RunToken, "approve", nil, "ok")
	if !result.Handled || result.Payload["ok"] != true {
		t.Fatalf("应当投递成功：%+v", result)
	}
	select {
	case decision := <-done:
		if decision.Decision != "approve" {
			t.Fatalf("决定不对：%+v", decision)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待方没拿到决定")
	}
}

func TestHandleApprovalLocallyValidatesDecision(t *testing.T) {
	registry := agent.DefaultRunRegistry()
	handle, err := registry.Register(context.Background(), "ctl-s4", "u1")
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Release("ctl-s4")

	result := HandleApprovalLocally("ctl-s4", "tc", "u1", handle.RunToken, "maybe", nil, "")
	if !result.Handled || result.Payload["ok"] != false {
		t.Fatalf("非法决定应当被拒：%+v", result)
	}
	if _, ok := result.Payload["error"]; !ok {
		t.Fatalf("应当带错误说明：%+v", result.Payload)
	}
}

func TestParseApprovalArguments(t *testing.T) {
	if got := parseApprovalArguments(`{"path":"a"}`); got["path"] != "a" {
		t.Fatalf("解析失败：%+v", got)
	}
	if got := parseApprovalArguments("   "); got != nil {
		t.Fatalf("空串应当 nil：%+v", got)
	}
	// 坏 JSON 返回 nil：不能把"想改参数"变成"用空参数执行"。
	if got := parseApprovalArguments("{broken"); got != nil {
		t.Fatalf("坏 JSON 应当 nil：%+v", got)
	}
}

func TestLocalControlClaimsNoContext(t *testing.T) {
	if claims := localControlClaims(context.Background()); claims != nil {
		t.Fatalf("没有认证上下文应当 nil：%+v", claims)
	}
}

// waitForHandlePending 等审批登记上。
func waitForHandlePending(handle *agent.RunHandle, toolCallID string) {
	for i := 0; i < 400; i++ {
		if handle.HasPending(toolCallID) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	panic("等待审批登记超时：" + toolCallID)
}
