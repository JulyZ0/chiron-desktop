package api

import (
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/monitor"
)

// AttachGatewayMonitor 把 `monitor` 的指标接到 `gateway.Orchestrator` 的回调上。
//
// **为什么需要这个函数**：`gateway` 刻意不依赖 `monitor`——它用回调注入
// （`OnUsage` / `OnError` / `OnSpanStart` / `OnSpanEnd`）把「发生了什么」
// 报给外部，自己不知道指标的存在。这是正确的分层，但也意味着**必须有
// 人在组装层把回调接上**。
//
// 在此之前没有任何地方设置这些回调（第 223 轮的全仓扫描确认），所以
// `monitor.IncLLMCall` / `IncLLMError` / `RecordLLMDuration` 三个函数
// 从未被调用，管理后台看到的 LLM 调用数与错误数**永远是 0**。
//
// 接线后的语义：
//
//	OnUsage 被调用 → IncLLMCall + RecordLLMDuration   （成功一次）
//	OnError 被调用 → IncLLMCall + IncLLMError          （失败一次）
//
// `IncLLMCall` 在**两条路径上都递增**，所以它统计的是「总调用数」而不是
// 「成功调用数」——`LLMErrorsTotal` 才是失败数。两个计数器分开才允许
// 调用方算出成功率。
//
// **一个已知的限制**：`Chat` 在早期 return 的路径（消息归一失败、无可用
// provider、限流、预算不足）**既不调 OnUsage 也不调 OnError**，所以那些
// 不计入 `LLMCallsTotal`。它们不是真正的 LLM 调用，不该算进调用数；但
// 限流那一条本应递增 `IncRateLimitBlocked`，而 `gateway` 没有对应的回调，
// 只能等组装层在更外层捕获 `ErrorCode == "rate_limited"`。
func AttachGatewayMonitor(orchestrator *gateway.Orchestrator) {
	if orchestrator == nil {
		return
	}

	orchestrator.OnUsage = func(
		provider, model string, tenantID int64,
		response gateway.ChatResponse, latency time.Duration,
	) {
		monitor.IncLLMCall()
		monitor.RecordLLMDuration(latency)
	}

	orchestrator.OnError = func(provider, model string, err error) {
		// **失败也算一次调用**：总调用数含失败，失败数单独记
		monitor.IncLLMCall()
		monitor.IncLLMError()
	}
}

// GatewayMonitorCounts 是一次指标快照的读取结果。
//
// 存在的理由：测试要断言「接线后计数器确实动了」，而直接读
// `monitor.Global` 的 `atomic.Int64` 会让断言里混进字段名。
type GatewayMonitorCounts struct {
	LLMCalls  int64
	LLMErrors int64
}

// ReadGatewayMonitorCounts 读取当前的 LLM 计数。
func ReadGatewayMonitorCounts() GatewayMonitorCounts {
	return GatewayMonitorCounts{
		LLMCalls:  monitor.Global.LLMCallsTotal.Load(),
		LLMErrors: monitor.Global.LLMErrorsTotal.Load(),
	}
}

// Delta 返回两次快照之间的增量。
func (c GatewayMonitorCounts) Delta(previous GatewayMonitorCounts) GatewayMonitorCounts {
	return GatewayMonitorCounts{
		LLMCalls:  c.LLMCalls - previous.LLMCalls,
		LLMErrors: c.LLMErrors - previous.LLMErrors,
	}
}
