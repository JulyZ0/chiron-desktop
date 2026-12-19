package gateway

import (
	"testing"
	"time"
)

// 这组测试盯的是「后台保存的缓存配置真的被缓存层用上了」。
//
// 注入方式就是生产用的那一套：`SemanticCache.ConfigSource` 是一个每次操作都
// 被调用的函数。测试里塞一个会变的闭包，等价于"管理员改了库里的配置"。

// configSource 是可变配置的注入器。
type configSource struct {
	cfg CacheConfig
}

func (s *configSource) get() CacheConfig { return s.cfg }

func TestCacheConfigWithDefaults(t *testing.T) {
	got := CacheConfig{}.WithDefaults()
	want := DefaultCacheConfig()
	if got.Disabled != want.Disabled || got.L1Capacity != want.L1Capacity ||
		got.L2TTL != want.L2TTL || got.L3TTL != want.L3TTL ||
		got.SemanticThreshold != want.SemanticThreshold {
		t.Fatalf("空配置应收敛到默认值：%+v want %+v", got, want)
	}
	if got.Disabled {
		t.Fatal("零值必须等价于「开启」：否则漏填字段就会把缓存静默关掉")
	}

	// 非法值：容量越界、TTL 负数、阈值越界，都应回落而不是报错。
	odd := CacheConfig{
		L1Capacity:        -5,
		L2TTL:             -time.Minute,
		L3TTL:             0,
		SemanticThreshold: 1.7,
	}.WithDefaults()
	if odd.L1Capacity != DefaultL1Capacity {
		t.Fatalf("负数容量应回落默认，实际 %d", odd.L1Capacity)
	}
	if odd.L2TTL != DefaultL2TTLSeconds*time.Second {
		t.Fatalf("负数 TTL 应回落默认，实际 %v", odd.L2TTL)
	}
	if odd.L3TTL != odd.L2TTL {
		t.Fatalf("L3 缺省应跟随 L2，实际 %v", odd.L3TTL)
	}
	if odd.SemanticThreshold != DefaultSemanticThresh {
		t.Fatalf("越界阈值应回落默认，实际 %v", odd.SemanticThreshold)
	}

	// 上限收敛。
	huge := CacheConfig{L1Capacity: MaxCacheL1Capacity + 1000, L2TTL: 400 * 24 * time.Hour}.WithDefaults()
	if huge.L1Capacity != MaxCacheL1Capacity {
		t.Fatalf("容量应截到上限，实际 %d", huge.L1Capacity)
	}
	if huge.L2TTL != MaxCacheTTL {
		t.Fatalf("TTL 应截到上限，实际 %v", huge.L2TTL)
	}
}

// 改容量：下一次写入立刻按新上限收敛（不用重建缓存、不用重启）。
func TestCacheCapacityFollowsConfigChanges(t *testing.T) {
	source := &configSource{cfg: CacheConfig{L1Capacity: 8, L2TTL: time.Hour}}
	cache := NewSemanticCache(nil, nil, nil, 0, 0)
	cache.ConfigSource = source.get

	for i := 0; i < 5; i++ {
		messages := cacheTestMessages("capacity question " + string(rune('a'+i)))
		cache.Store("7", "m", messages, nil, 0.7, ChatResponse{Content: "x"}, sharedOpts())
	}
	if got := cache.Snapshot().L1Entries; got != 5 {
		t.Fatalf("容量 8 时应存下 5 条，实际 %d", got)
	}

	// 管理员把 l1Capacity 调成 2：下一次写入之后立刻收敛到 2 条。
	source.cfg.L1Capacity = 2
	messages := cacheTestMessages("capacity question after shrink")
	cache.Store("7", "m", messages, nil, 0.7, ChatResponse{Content: "y"}, sharedOpts())

	snap := cache.Snapshot()
	if snap.L1Entries != 2 {
		t.Fatalf("容量改成 2 后应只剩 2 条，实际 %d", snap.L1Entries)
	}
	if snap.Evictions == 0 {
		t.Fatal("收缩后应记录淘汰次数")
	}
	if snap.Config.L1Capacity != 2 {
		t.Fatalf("快照应回报生效配置，实际 %d", snap.Config.L1Capacity)
	}
}

// 改 TTL：Redis 上的过期时间跟着变（下一次写入就用新值）。
func TestCacheTTLFollowsConfigChanges(t *testing.T) {
	rdb := newMemRedis()
	source := &configSource{cfg: CacheConfig{L1Capacity: 16, L2TTL: time.Hour}}
	cache := NewSemanticCache(rdb, nil, nil, 0, 0)
	cache.ConfigSource = source.get

	first := cacheTestMessages("ttl question one")
	cache.Store("7", "m", first, nil, 0.7, ChatResponse{Content: "a"}, sharedOpts())

	rdb.mu.Lock()
	firstTTL := time.Duration(-1)
	for key, ttl := range rdb.ttl {
		if len(key) > 0 {
			firstTTL = ttl
			break
		}
	}
	rdb.mu.Unlock()
	if firstTTL != time.Hour {
		t.Fatalf("首次写入 TTL 应为 1h，实际 %v", firstTTL)
	}

	source.cfg.L2TTL = 5 * time.Minute
	second := cacheTestMessages("ttl question two")
	cache.Store("7", "m", second, nil, 0.7, ChatResponse{Content: "b"}, sharedOpts())

	shortest := time.Duration(24 * time.Hour)
	rdb.mu.Lock()
	for _, ttl := range rdb.ttl {
		if ttl < shortest {
			shortest = ttl
		}
	}
	rdb.mu.Unlock()
	if shortest != 5*time.Minute {
		t.Fatalf("改后写入的 TTL 应为 5m，实际 %v", shortest)
	}
}

// 关掉总开关：既不查也不写，且不污染命中/未命中统计。
func TestCacheDisabledSkipsLookupAndStore(t *testing.T) {
	source := &configSource{cfg: CacheConfig{L1Capacity: 8, L2TTL: time.Hour}}
	cache := NewSemanticCache(newMemRedis(), nil, nil, 0, 0)
	cache.ConfigSource = source.get

	messages := cacheTestMessages("a question worth caching")
	cache.Store("7", "m", messages, nil, 0.7, ChatResponse{Content: "answer"}, sharedOpts())
	if got := cache.Snapshot().L1Entries; got != 1 {
		t.Fatalf("开启时应写入 1 条，实际 %d", got)
	}

	source.cfg.Disabled = true
	// 已存的那条也不再被读到。
	if got := cache.Lookup("7", "m", messages, nil, 0.7, sharedOpts()); got != nil {
		t.Fatalf("关闭后不该命中：%+v", got)
	}
	before := cache.Snapshot()
	cache.Store("7", "m", cacheTestMessages("another question here"), nil, 0.7,
		ChatResponse{Content: "x"}, sharedOpts())
	after := cache.Snapshot()

	if after.L1Entries != before.L1Entries || after.Stores != before.Stores {
		t.Fatalf("关闭后不该写入：before=%+v after=%+v", before, after)
	}
	if after.Misses != before.Misses {
		t.Fatalf("关闭后不该记未命中：%d -> %d", before.Misses, after.Misses)
	}
	if after.Enabled {
		t.Fatal("快照应反映 Enable=false")
	}
}

// 阈值是真正的相似度阈值：调低→近似问题命中，调高→只接受完全一致的向量。
func TestCacheSemanticThresholdGatesSimilarity(t *testing.T) {
	// 两段问法不同的文本，向量余弦 ≈ 0.995。
	vectors := map[string][]float64{
		"system:you are helpful\nuser:what is the capital of france today": {1, 0, 0},
		"system:you are helpful\nuser:what is the capital of france now":   {0.99, 0.1, 0},
	}
	embed := func(text string) ([]float64, error) {
		if vec, ok := vectors[text]; ok {
			return vec, nil
		}
		return nil, nil
	}

	store := func(cache *SemanticCache) {
		cache.Store("7", "m", cacheTestMessages("what is the capital of france today"),
			nil, 0.7, ChatResponse{Content: "Paris"}, sharedOpts())
	}
	ask := func(cache *SemanticCache) *ChatResponse {
		return cache.Lookup("7", "m", cacheTestMessages("what is the capital of france now"),
			nil, 0.7, sharedOpts())
	}

	// 阈值 0.9：余弦 0.995 >= 0.9，近邻命中。
	rdb := newMemRedis()
	loose := NewSemanticCache(rdb, embed, nil, time.Hour, time.Hour)
	loose.SemanticThreshold = 0.9
	store(loose)
	if got := ask(loose); got == nil || got.Content != "Paris" {
		t.Fatalf("阈值 0.9 时应近邻命中：%+v", got)
	}
	if stats := loose.Stats(); stats["l3_similar"] != 1 {
		t.Fatalf("应记一次近邻命中，实际 %v", loose.Stats())
	}

	// 同一份 Redis 数据，阈值抬到 0.999：余弦不够 → 不命中。
	strict := NewSemanticCache(rdb, embed, nil, time.Hour, time.Hour)
	strict.SemanticThreshold = 0.999
	store(strict)
	if got := ask(strict); got != nil {
		t.Fatalf("阈值 0.999 时不该近邻命中：%+v", got)
	}
	if stats := strict.Stats(); stats["l3_similar"] != 0 {
		t.Fatalf("不该有近邻命中，实际 %v", strict.Stats())
	}

	// 阈值 1.0 = 只接受完全相同的向量（等价于退回哈希键）。
	same := NewSemanticCache(newMemRedis(), embed, nil, time.Hour, time.Hour)
	same.SemanticThreshold = 1.0
	store(same)
	// 换成与存量向量完全一致的问法：哈希键直接命中。
	if got := same.Lookup("7", "m", cacheTestMessages("what is the capital of france today"),
		nil, 0.7, sharedOpts()); got == nil {
		t.Fatal("完全相同向量应命中")
	}
}

// 面板快照：无缓存/有缓存两种状态都要给出结构正确的数（不是"假 0"）。
func TestCacheSnapshotEmptyAndFilled(t *testing.T) {
	cache := NewSemanticCache(newMemRedis(), nil, nil, time.Hour, time.Hour)

	empty := cache.Snapshot()
	if !empty.Enabled {
		t.Fatal("默认应开启")
	}
	if empty.ConfigSource != "defaults" {
		t.Fatalf("无配置源时来源应为 defaults，实际 %q", empty.ConfigSource)
	}
	if empty.L1Entries != 0 || empty.L1Bytes != 0 || empty.Hits() != 0 || empty.Requests() != 0 {
		t.Fatalf("空缓存应全 0：%+v", empty)
	}
	if empty.HitRatePercent() != 0 {
		t.Fatalf("无请求时命中率应为 0，实际 %v", empty.HitRatePercent())
	}

	messages := cacheTestMessages("panel snapshot question")
	cache.Store("7", "m", messages, nil, 0.7, ChatResponse{Content: "answer"}, sharedOpts())
	_ = cache.Lookup("7", "m", messages, nil, 0.7, sharedOpts())
	_ = cache.Lookup("7", "m", cacheTestMessages("another panel question"), nil, 0.7, sharedOpts())

	filled := cache.Snapshot()
	if filled.L1Entries != 1 {
		t.Fatalf("应报 1 条 L1 条目，实际 %d", filled.L1Entries)
	}
	if filled.L1Bytes <= 0 {
		t.Fatalf("应报出条目字节数，实际 %d", filled.L1Bytes)
	}
	if filled.L1Hits != 1 {
		t.Fatalf("应记 1 次 L1 命中，实际 %d", filled.L1Hits)
	}
	if filled.Misses != 1 {
		t.Fatalf("应记 1 次未命中，实际 %d", filled.Misses)
	}
	if filled.Stores != 1 {
		t.Fatalf("应记 1 次写入，实际 %d", filled.Stores)
	}
	if filled.HitRatePercent() != 50 {
		t.Fatalf("1 命中 1 未命中的命中率应为 50，实际 %v", filled.HitRatePercent())
	}
	if filled.SemanticActive {
		t.Fatal("没有 embedding 函数时语义层不该报 active")
	}
}
