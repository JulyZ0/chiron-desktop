package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

// 这组测试盯的是两个用户可见的症状：
//
//  1. 「引擎 LLM 缓存」面板显示"数据不可用" —— 数据源必须是 Go 侧缓存，且
//     无缓存/有缓存两种状态都要给出结构正确的载荷。
//  2. 「系统配置 → 缓存配置」设置了没效果 —— 配置读取函数被注入后，缓存层
//     的参数与行为必须跟着变（不重启、不重建缓存对象）。

// withCacheSettings 把配置读取换成一个可控的假实现（即"注入的配置读取函数"）。
//
// 传进来的 map 是"库里的值"：测试直接改它，等价于管理员在后台点了保存。
func withCacheSettings(t *testing.T, values map[string]interface{}) {
	t.Helper()
	previous := cacheSettingsReader
	cacheSettingsReader = func(context.Context, string) (map[string]interface{}, error) {
		return values, nil
	}
	t.Cleanup(func() { cacheSettingsReader = previous })
}

// withSharedCache 重置进程内缓存单例，返回一个干净的缓存对象。
func withSharedCache(t *testing.T) *gateway.SemanticCache {
	t.Helper()
	resetSharedSemanticCacheForTest()
	t.Cleanup(resetSharedSemanticCacheForTest)
	cache := sharedSemanticCache("test-secret")
	if cache == nil {
		t.Fatal("sharedSemanticCache 返回 nil")
	}
	return cache
}

func apiCacheMessages(text string) []gateway.ChatMessage {
	return []gateway.ChatMessage{
		{Role: "system", Content: "you are helpful"},
		{Role: "user", Content: text},
	}
}

func apiCacheOpts() gateway.CacheOptions {
	return gateway.CacheOptions{
		UserID:       desktopCacheUser,
		Private:      false,
		PolicyDigest: gateway.DefaultPolicyDigest,
		ModelLineage: "openai:gpt-4o",
	}
}

// 后台表单的键名（camelCase）必须被正确解析成缓存层参数。
func TestCacheConfigFromSettingsValues(t *testing.T) {
	defaults := cacheConfigFromValues(nil)
	if defaults.Disabled || defaults.L1Capacity != gateway.DefaultL1Capacity ||
		defaults.L2TTL != time.Hour || defaults.L3TTL != time.Hour ||
		defaults.SemanticThreshold != gateway.DefaultSemanticThresh {
		t.Fatalf("空配置应等于默认值，实际 %+v", defaults)
	}

	// 前端保存的形态：JSON 数字（float64）。
	saved := cacheConfigFromValues(map[string]interface{}{
		cacheKeyL1Capacity:        float64(512),
		cacheKeyL2TTL:             float64(600),
		cacheKeySemanticThreshold: 0.8,
	})
	if saved.L1Capacity != 512 {
		t.Fatalf("l1Capacity 没解析出来：%d", saved.L1Capacity)
	}
	if saved.L2TTL != 10*time.Minute || saved.L3TTL != 10*time.Minute {
		t.Fatalf("l2Ttl 没解析出来（L3 缺省应跟随）：%+v", saved)
	}
	if saved.SemanticThreshold != 0.8 {
		t.Fatalf("semanticThreshold 没解析出来：%v", saved.SemanticThreshold)
	}

	// 字符串形态（手改库/旧数据）也要认。
	text := cacheConfigFromValues(map[string]interface{}{
		cacheKeyL1Capacity:        "128",
		cacheKeyL2TTL:             "120",
		cacheKeyL3TTL:             "60",
		cacheKeySemanticThreshold: "0.99",
		cacheKeyEnabled:           "false",
	})
	if text.L1Capacity != 128 || text.L2TTL != 2*time.Minute || text.L3TTL != time.Minute {
		t.Fatalf("字符串形态解析失败：%+v", text)
	}
	if text.SemanticThreshold != 0.99 {
		t.Fatalf("字符串阈值解析失败：%v", text.SemanticThreshold)
	}
	if !text.Disabled {
		t.Fatal("enabled=false 应关掉缓存")
	}

	// 非法值回落默认，而不是让请求失败。
	odd := cacheConfigFromValues(map[string]interface{}{
		cacheKeyL1Capacity:        float64(-1),
		cacheKeyL2TTL:             float64(-9),
		cacheKeySemanticThreshold: 2.5,
	})
	if odd.L1Capacity != gateway.DefaultL1Capacity || odd.L2TTL != time.Hour ||
		odd.SemanticThreshold != gateway.DefaultSemanticThresh {
		t.Fatalf("非法值应回落默认：%+v", odd)
	}
}

// 核心验收：改配置 → 下一次缓存操作就按新参数工作（注入配置读取函数）。
func TestCacheLayerFollowsInjectedSettings(t *testing.T) {
	values := map[string]interface{}{
		cacheKeyL1Capacity:        float64(8),
		cacheKeyL2TTL:             float64(3600),
		cacheKeySemanticThreshold: 0.95,
	}
	withCacheSettings(t, values)
	cache := withSharedCache(t)

	if snap := cache.Snapshot(); snap.Config.L1Capacity != 8 {
		t.Fatalf("缓存层应读到 l1Capacity=8，实际 %d", snap.Config.L1Capacity)
	}
	if snap := cache.Snapshot(); snap.ConfigSource != "settings" {
		t.Fatalf("配置来源应标为 settings，实际 %q", snap.ConfigSource)
	}

	for i := 0; i < 5; i++ {
		cache.Store("1", "gpt-4o", apiCacheMessages("question number "+string(rune('a'+i))),
			nil, 0.7, gateway.ChatResponse{Content: "answer", FinishReason: "stop"}, apiCacheOpts())
	}
	if got := cache.Snapshot().L1Entries; got != 5 {
		t.Fatalf("容量 8 时应存 5 条，实际 %d", got)
	}

	// 管理员把容量改成 2：下一次写入立刻收敛。
	values[cacheKeyL1Capacity] = float64(2)
	cache.Store("1", "gpt-4o", apiCacheMessages("question after shrink"),
		nil, 0.7, gateway.ChatResponse{Content: "answer", FinishReason: "stop"}, apiCacheOpts())

	snap := cache.Snapshot()
	if snap.L1Entries != 2 {
		t.Fatalf("容量改成 2 后应只剩 2 条，实际 %d", snap.L1Entries)
	}
	if snap.Config.L1Capacity != 2 {
		t.Fatalf("生效配置应同步为 2，实际 %d", snap.Config.L1Capacity)
	}
	if snap.Evictions == 0 {
		t.Fatal("收缩后应记录淘汰次数")
	}

	// 改 TTL：快照里的 TTLS 跟着变（写入用的是新值）。
	values[cacheKeyL2TTL] = float64(120)
	if got := cache.Snapshot().Config.L2TTL; got != 2*time.Minute {
		t.Fatalf("l2Ttl 改动应生效，实际 %v", got)
	}

	// 关掉总开关：既不查也不写，且不记未命中。
	values[cacheKeyEnabled] = false
	if got := cache.Lookup("1", "gpt-4o", apiCacheMessages("question after shrink"),
		nil, 0.7, apiCacheOpts()); got != nil {
		t.Fatalf("关闭后不该命中：%+v", got)
	}
	before := cache.Snapshot()
	cache.Store("1", "gpt-4o", apiCacheMessages("question while disabled"),
		nil, 0.7, gateway.ChatResponse{Content: "x", FinishReason: "stop"}, apiCacheOpts())
	after := cache.Snapshot()
	if after.Enabled || after.Stores != before.Stores || after.Misses != before.Misses {
		t.Fatalf("关闭后不该写入/记未命中：before=%+v after=%+v", before, after)
	}
}

// 面板：缓存层存在但还没有任何流量时，也要给结构正确的载荷（而不是"数据不可用"）。
func TestMonitorCacheEmptyStateIsReported(t *testing.T) {
	withCacheSettings(t, map[string]interface{}{})
	withSharedCache(t)

	overview := (&AdminHandler{}).collectMonitorCache(context.Background())
	if overview.LLM == nil {
		t.Fatal("缓存层已存在时面板不该报「数据不可用」")
	}
	if !overview.LLM.Available {
		t.Fatal("available 应为 true")
	}
	if overview.LLM.Entries != 0 || overview.LLM.Hits() != 0 {
		t.Fatalf("空缓存应报 0，实际 %+v", overview.LLM)
	}
	if overview.LLM.ConfigSource != "settings" {
		t.Fatalf("配置来源应为 settings，实际 %q", overview.LLM.ConfigSource)
	}
	if !strings.Contains(overview.LLM.Source, "Go") {
		t.Fatalf("数据源应说明来自 Go 侧缓存，实际 %q", overview.LLM.Source)
	}
	if strings.Contains(strings.ToLower(overview.LLM.Source), "engine") {
		t.Fatalf("数据源说明不该再提引擎：%q", overview.LLM.Source)
	}
	// 面板要能看见"当前按什么参数在跑"。
	if overview.LLM.L1Capacity != gateway.DefaultL1Capacity ||
		overview.LLM.L2TTLSeconds != time.Hour.Seconds() ||
		overview.LLM.SemanticThreshold != gateway.DefaultSemanticThresh {
		t.Fatalf("生效配置不完整：%+v", overview.LLM)
	}
}

// 面板：有流量之后命中/条目/占用要真的动起来，并且 JSON 字段齐全。
func TestMonitorCacheFilledState(t *testing.T) {
	withCacheSettings(t, map[string]interface{}{cacheKeyL1Capacity: float64(16)})
	cache := withSharedCache(t)

	messages := apiCacheMessages("a question that gets cached")
	cache.Store("1", "gpt-4o", messages, nil, 0.7,
		gateway.ChatResponse{Content: "answer", FinishReason: "stop"}, apiCacheOpts())
	if got := cache.Lookup("1", "gpt-4o", messages, nil, 0.7, apiCacheOpts()); got == nil {
		t.Fatal("写入后应命中")
	}
	_ = cache.Lookup("1", "gpt-4o", apiCacheMessages("a different question"), nil, 0.7, apiCacheOpts())

	llm := (&AdminHandler{}).collectMonitorCache(context.Background()).LLM
	if llm == nil {
		t.Fatal("LLM 段不应为 nil")
	}
	if llm.Entries != 1 || llm.Stores != 1 || llm.L1Hits != 1 || llm.Misses != 1 {
		t.Fatalf("统计不对：%+v", llm)
	}
	if llm.Bytes <= 0 {
		t.Fatalf("应报出 L1 占用字节数，实际 %d", llm.Bytes)
	}
	if llm.Requests != 2 || llm.HitRatePercent != 50 {
		t.Fatalf("命中率应为 50%%（1 命中 1 未命中）：%+v", llm)
	}

	recorder := httptest.NewRecorder()
	OK(recorder, llm)
	var payload struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("载荷不是 JSON：%v（%s）", err, recorder.Body.String())
	}
	for _, key := range []string{
		"available", "enabled", "l1_hits", "l2_hits", "l3_hits", "l3_similar_hits",
		"misses", "requests", "hit_rate_percent", "entries", "bytes", "evictions",
		"expirations", "stores", "l1_capacity", "l2_ttl_seconds", "l3_ttl_seconds",
		"semantic_threshold", "semantic_active", "config_source", "source",
	} {
		if _, ok := payload.Data[key]; !ok {
			t.Fatalf("面板字段 %q 缺失：%s", key, recorder.Body.String())
		}
	}
}

// `/v1/admin/cache/stats` 必须读 Go 侧统计（引擎已删除）。
func TestGetCacheStatsReadsGoCache(t *testing.T) {
	withCacheSettings(t, map[string]interface{}{cacheKeyL1Capacity: float64(32)})
	cache := withSharedCache(t)

	messages := apiCacheMessages("stats endpoint question")
	cache.Store("1", "gpt-4o", messages, nil, 0.7,
		gateway.ChatResponse{Content: "answer", FinishReason: "stop"}, apiCacheOpts())
	_ = cache.Lookup("1", "gpt-4o", messages, nil, 0.7, apiCacheOpts())

	handler := &AdminHandler{} // upstreamClient 为 nil：桌面版形态
	recorder := httptest.NewRecorder()
	handler.GetCacheStats(recorder, httptest.NewRequest("GET", "/v1/admin/cache/stats", nil))

	body := recorder.Body.String()
	if strings.Contains(strings.ToLower(body), "engine") {
		t.Fatalf("/cache/stats 不该再提引擎：%s", body)
	}

	var payload struct {
		Data CacheStats `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("响应不是预期 JSON：%v（%s）", err, body)
	}
	got := payload.Data
	if !got.Available || !got.Enabled {
		t.Fatalf("应报可用且开启：%+v", got)
	}
	if got.Entries != 1 || got.Stores != 1 || got.L1Hits != 1 {
		t.Fatalf("统计不对：%+v", got)
	}
	if got.TotalHits != 1 || got.TotalRequests != 1 || got.TotalHitRate != 100 {
		t.Fatalf("命中率应为 100%%：%+v", got)
	}
	if got.L1Capacity != 32 || got.SemanticThreshold != gateway.DefaultSemanticThresh {
		t.Fatalf("应回报生效配置：%+v", got)
	}
	if got.Source == "" {
		t.Fatal("应说明数据源")
	}
}

// 缓存身份：桌面单用户可缓存；团队模式不跨用户共享；显式 private 尊重调用方。
func TestLocalCacheIdentity(t *testing.T) {
	previousMode := serviceModeEnabled.Load()
	t.Cleanup(func() { serviceModeEnabled.Store(previousMode) })

	serviceModeEnabled.Store(false)
	if tenant, user, private := localCacheIdentity(0, nil); tenant != desktopCacheTenantID ||
		user != desktopCacheUser || private {
		t.Fatalf("桌面模式应可缓存：tenant=%d user=%q private=%v", tenant, user, private)
	}
	yes := true
	if _, _, private := localCacheIdentity(5, &yes); !private {
		t.Fatal("显式 private=true 必须尊重")
	}
	no := false
	if tenant, user, private := localCacheIdentity(0, &no); tenant != desktopCacheTenantID ||
		user != desktopCacheUser || private {
		t.Fatalf("显式 private=false 应可共享：tenant=%d user=%q private=%v", tenant, user, private)
	}

	serviceModeEnabled.Store(true)
	if _, user, private := localCacheIdentity(5, nil); !private || user != "" {
		t.Fatalf("团队模式没有用户身份时不该跨用户缓存：user=%q private=%v", user, private)
	}
}

// 编排器必须真的挂上缓存与身份（历史实现两者都是 nil，缓存一次都没跑过）。
func TestAttachSemanticCacheWiresOrchestrator(t *testing.T) {
	withCacheSettings(t, map[string]interface{}{})
	withSharedCache(t)

	previousMode := serviceModeEnabled.Load()
	t.Cleanup(func() { serviceModeEnabled.Store(previousMode) })
	serviceModeEnabled.Store(false)

	orchestrator := attachSemanticCache(&gateway.Orchestrator{}, "secret")
	if orchestrator.Cache == nil {
		t.Fatal("编排器没挂上缓存对象：缓存层永远不会被调用")
	}
	if orchestrator.CacheIdentity == nil {
		t.Fatal("编排器没挂上缓存身份：Chat 里的缓存分支进不去")
	}
	tenant, user, private := orchestrator.CacheIdentity(0, nil)
	if private || tenant == 0 || user == "" {
		t.Fatalf("桌面形态应构成可缓存身份：tenant=%d user=%q private=%v", tenant, user, private)
	}

	// 由这份身份 + 默认策略摘要构成的缓存域必须是"启用"的，否则命中永远不会发生。
	domain := gateway.MakeDomain("1", "gpt-4o", apiCacheMessages("can this be cached"), nil, 0.7,
		gateway.CacheOptions{
			UserID:       user,
			Private:      private,
			PolicyDigest: gateway.DefaultPolicyDigest,
			ModelLineage: "openai:gpt-4o",
		})
	if !domain.Enabled() {
		t.Fatalf("桌面请求应构成可缓存域：%s", gateway.DescribeCacheDomain(domain))
	}
}

// 读配置失败时退回内置默认，不能让缓存操作失败。
func TestCurrentCacheConfigFallsBackOnReadError(t *testing.T) {
	previous := cacheSettingsReader
	cacheSettingsReader = func(context.Context, string) (map[string]interface{}, error) {
		return nil, errors.New("db down")
	}
	t.Cleanup(func() { cacheSettingsReader = previous })

	cfg := currentCacheConfig("secret")
	want := gateway.DefaultCacheConfig()
	if cfg != want {
		t.Fatalf("读配置失败应退回默认：%+v want %+v", cfg, want)
	}
}
