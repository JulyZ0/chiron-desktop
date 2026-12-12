package api

import (
	"context"
	"testing"
)

// 这两组测试盯的是"纯 Go 模式不该被描述成故障"。
// 管理面是最容易把"未配置"渲染成"红色异常"的地方，而那是谎报。

func TestPythonStatsModeWithoutEngine(t *testing.T) {
	handler := &AdminHandler{} // upstreamClient 为 nil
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
