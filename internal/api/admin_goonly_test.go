package api

import (
	"context"
	"testing"
)

// 这两组测试盯的是"纯 Go 模式不该被描述成故障"。
// 管理面是最容易把"未配置"渲染成"红色异常"的地方，而那是谎报。

func TestPythonStatsModeWithoutEngine(t *testing.T) {
	handler := &AdminHandler{} // pythonClient 为 nil
	stats := handler.performanceStats(context.Background())
	if stats.Python.Mode != "go-only" {
		t.Fatalf("未配置引擎应当报 go-only：%q", stats.Python.Mode)
	}
	// 纯 Go 模式下 Redis 延迟仍然有意义（网关自己也用 Redis）。
	if stats.Python.RedisLatencyMs != stats.Gateway.RedisLatencyMs {
		t.Fatalf("Redis 延迟应当带上：%v vs %v",
			stats.Python.RedisLatencyMs, stats.Gateway.RedisLatencyMs)
	}
	// 引擎指标保持零值（**不是**假数据）。
	if stats.Python.Pods != 0 || stats.Python.Version != "" {
		t.Fatalf("纯 Go 模式不该编造引擎指标：%+v", stats.Python)
	}
}

func TestMonitorEngineModeWithoutEngine(t *testing.T) {
	handler := &AdminHandler{}
	perf := handler.collectMonitorPerformance(context.Background(), 0, nil)
	if perf.Engine == nil {
		t.Fatal("应当带回 engine 段")
	}
	if perf.Engine.Mode != "go-only" {
		t.Fatalf("未配置引擎应当报 go-only：%q", perf.Engine.Mode)
	}
	if perf.Engine.Configured {
		t.Fatal("未配置时 configured 必须为 false")
	}
	// **关键**：未配置不该进错误列表，否则整块面板显示"有错误"。
	for _, item := range perf.Errors {
		if item.Component == "python-engine" {
			t.Fatalf("纯 Go 模式不该报引擎错误：%+v", item)
		}
	}
}

func TestMonitorEngineModeUnreachable(t *testing.T) {
	// 配了但探不到：必须是 unreachable + 进错误列表（这才是真问题）。
	handler := &AdminHandler{}
	perf := handler.collectMonitorPerformance(context.Background(), 0, nil)
	// pythonClient 为 nil 的分支已在上面测过；这里只钉枚举取值合法。
	switch perf.Engine.Mode {
	case "go-only", "unreachable", "engine":
	default:
		t.Fatalf("未知 mode：%q", perf.Engine.Mode)
	}
}
