package api

import (
	"errors"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

// **接线后三个计数器都动**。
//
// 这个测试的价值在于它验证的是一条**曾经完全断掉的链**：
// `gateway` 提供回调 → 组装层设置回调 → `monitor` 递增计数器。
// 第 223 轮扫描前，中间那一段不存在，所以后一段永远是 0。
func TestAttachGatewayMonitor(t *testing.T) {
	orchestrator := &gateway.Orchestrator{}

	before := ReadGatewayMonitorCounts()

	AttachGatewayMonitor(orchestrator)

	// **回调必须被设置**
	if orchestrator.OnUsage == nil {
		t.Fatal("OnUsage 应被设置")
	}
	if orchestrator.OnError == nil {
		t.Fatal("OnError 应被设置")
	}

	// **模拟一次成功**
	orchestrator.OnUsage("openai", "gpt-4o", 1,
		gateway.ChatResponse{}, 250*time.Millisecond)

	afterSuccess := ReadGatewayMonitorCounts()
	delta := afterSuccess.Delta(before)

	if delta.LLMCalls != 1 {
		t.Fatalf("成功应记 1 次调用：%d", delta.LLMCalls)
	}
	// **成功不记错误**
	if delta.LLMErrors != 0 {
		t.Fatalf("成功不该记错误：%d", delta.LLMErrors)
	}
}

// **失败也算一次调用，且额外记错误**。
func TestAttachGatewayMonitorError(t *testing.T) {
	orchestrator := &gateway.Orchestrator{}
	AttachGatewayMonitor(orchestrator)

	before := ReadGatewayMonitorCounts()

	// **模拟一次失败**
	orchestrator.OnError("openai", "gpt-4o", errors.New("connection reset"))

	after := ReadGatewayMonitorCounts()
	delta := after.Delta(before)

	// **总调用数含失败**
	if delta.LLMCalls != 1 {
		t.Fatalf("失败也应算一次调用：%d", delta.LLMCalls)
	}
	// **错误数 +1**
	if delta.LLMErrors != 1 {
		t.Fatalf("应记 1 次错误：%d", delta.LLMErrors)
	}
}

// **成功与失败混在一起时的计数关系**。
func TestAttachGatewayMonitorMixed(t *testing.T) {
	orchestrator := &gateway.Orchestrator{}
	AttachGatewayMonitor(orchestrator)

	before := ReadGatewayMonitorCounts()

	// **3 次成功**
	for i := 0; i < 3; i++ {
		orchestrator.OnUsage("p", "m", 1, gateway.ChatResponse{}, time.Millisecond)
	}
	// **2 次失败**
	for i := 0; i < 2; i++ {
		orchestrator.OnError("p", "m", errors.New("boom"))
	}

	delta := ReadGatewayMonitorCounts().Delta(before)

	if delta.LLMCalls != 5 {
		t.Fatalf("总数应是 5：%d", delta.LLMCalls)
	}
	if delta.LLMErrors != 2 {
		t.Fatalf("错误数应是 2：%d", delta.LLMErrors)
	}
	// **成功率可算**
	successRate := float64(delta.LLMCalls-delta.LLMErrors) / float64(delta.LLMCalls)
	if successRate < 0.59 || successRate > 0.61 {
		t.Fatalf("成功率应是 0.6：%v", successRate)
	}
}

// **nil 安全**。
func TestAttachGatewayMonitorNil(t *testing.T) {
	AttachGatewayMonitor(nil) // 不该 panic
}

// **重复接线不叠加**。
func TestAttachGatewayMonitorIdempotent(t *testing.T) {
	orchestrator := &gateway.Orchestrator{}

	AttachGatewayMonitor(orchestrator)
	AttachGatewayMonitor(orchestrator)

	before := ReadGatewayMonitorCounts()

	// **只应记一次**——第二次接线覆盖了第一次的回调，不是叠加
	orchestrator.OnUsage("p", "m", 1, gateway.ChatResponse{}, time.Millisecond)

	delta := ReadGatewayMonitorCounts().Delta(before)
	if delta.LLMCalls != 1 {
		t.Fatalf("重复接线不该叠加：%d", delta.LLMCalls)
	}
}

// **Delta 计算**。
func TestGatewayMonitorCountsDelta(t *testing.T) {
	previous := GatewayMonitorCounts{LLMCalls: 10, LLMErrors: 2}
	current := GatewayMonitorCounts{LLMCalls: 17, LLMErrors: 5}

	delta := current.Delta(previous)

	if delta.LLMCalls != 7 {
		t.Fatalf("调用增量应是 7：%d", delta.LLMCalls)
	}
	if delta.LLMErrors != 3 {
		t.Fatalf("错误增量应是 3：%d", delta.LLMErrors)
	}
}
