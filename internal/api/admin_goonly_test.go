package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// 这组测试盯的是"桌面版没有 python-engine，就别再上报它"。
// 桌面版已经把 Python 引擎整体移除（见 internal/shell/stack/packaging_contract_test.go
// 的禁止目录清单），组件/资源载荷里再留 engine 条目，只会在面板上渲染成红色异常。

func TestPerformanceStatsHasNoEngineComponent(t *testing.T) {
	handler := &AdminHandler{} // upstreamClient 为 nil：桌面版形态
	stats := handler.performanceStats(context.Background())

	recorder := httptest.NewRecorder()
	OK(recorder, stats)

	body := recorder.Body.String()
	if strings.Contains(body, "python_engine") {
		t.Fatalf("/performance 不该再有 python_engine 字段：%s", body)
	}

	var payload struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("响应不是预期 JSON：%v（%s）", err, body)
	}
	if _, ok := payload.Data["gateway"]; !ok {
		t.Fatalf("网关统计必须保留：%s", body)
	}
	if len(payload.Data) != 1 {
		t.Fatalf("性能载荷只应剩 gateway 一项：%s", body)
	}
}

func TestComponentsHealthHasNoEngineComponent(t *testing.T) {
	// 未配置上游 + 无 DB/Redis：正是桌面进程的形态。
	handler := NewSystemHandler()
	recorder := httptest.NewRecorder()
	handler.ComponentsHealth(recorder, httptest.NewRequest("GET", "/v1/system/components", nil))

	var payload struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("响应不是 JSON：%v（%s）", err, recorder.Body.String())
	}

	if _, ok := payload.Data["engine"]; ok {
		t.Fatalf("组件健康不该再上报 engine：%s", recorder.Body.String())
	}
	// 网关自身不是外部依赖：健康面只报 postgres / redis（+ 分组内存），
	// 原先把 gateway 当组件上报会让人以为它是需要单独健康检查的外部服务。
	if _, ok := payload.Data["gateway"]; ok {
		t.Fatalf("组件健康不该再上报 gateway：%s", recorder.Body.String())
	}
	for _, key := range []string{"postgres", "redis", "memory"} {
		if _, ok := payload.Data[key]; !ok {
			t.Fatalf("缺少真实存在的组件 %q：%s", key, recorder.Body.String())
		}
	}

	var memory map[string]json.RawMessage
	if err := json.Unmarshal(payload.Data["memory"], &memory); err != nil {
		t.Fatalf("memory 不是对象：%v", err)
	}
	if _, ok := memory["engine"]; ok {
		t.Fatalf("内存分组不该再有 engine：%s", recorder.Body.String())
	}
}
