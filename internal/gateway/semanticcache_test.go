package gateway

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func cacheTestMessages(text string) []ChatMessage {
	return []ChatMessage{
		{Role: "system", Content: "you are helpful"},
		{Role: "user", Content: text},
	}
}

// 六项都满足的共享域选项。
func sharedOpts() CacheOptions {
	return CacheOptions{
		UserID:       "u-1",
		Private:      false,
		PolicyDigest: "policy-abc",
		ModelLineage: "gpt-4o",
	}
}

func TestCacheDomainEnabled(t *testing.T) {
	messages := cacheTestMessages("hello world this is a question")

	// 全部满足
	domain := MakeDomain("7", "gpt-4o", messages, nil, 0.7, sharedOpts())
	if !domain.Enabled() {
		t.Fatalf("应启用：%s", DescribeCacheDomain(domain))
	}

	// 默认 private=true → 不启用
	opts := sharedOpts()
	opts.Private = true
	if MakeDomain("7", "gpt-4o", messages, nil, 0.7, opts).Enabled() {
		t.Fatal("private=true 不该启用缓存")
	}

	// 逐项缺失
	cases := []struct {
		name   string
		mut    func(*CacheOptions)
		tenant string
		model  string
		want   string
	}{
		{"无 user", func(o *CacheOptions) { o.UserID = "" }, "7", "gpt-4o", "user"},
		{"无 policy", func(o *CacheOptions) { o.PolicyDigest = "" }, "7", "gpt-4o", "policy_digest"},
		{"无 lineage", func(o *CacheOptions) { o.ModelLineage = nil }, "7", "gpt-4o", "model_lineage"},
		{"tenant 为 0", func(o *CacheOptions) {}, "0", "gpt-4o", "tenant"},
		{"tenant 为空", func(o *CacheOptions) {}, "", "gpt-4o", "tenant"},
		{"model 为空", func(o *CacheOptions) {}, "7", "", "model"},
	}
	for _, c := range cases {
		opts := sharedOpts()
		c.mut(&opts)
		domain := MakeDomain(c.tenant, c.model, messages, nil, 0.7, opts)
		if domain.Enabled() {
			t.Errorf("%s：不该启用", c.name)
			continue
		}
		if !strings.Contains(DescribeCacheDomain(domain), c.want) {
			t.Errorf("%s：诊断应提到 %q，实际 %q", c.name, c.want, DescribeCacheDomain(domain))
		}
	}
}

// 温度必须进入缓存域：0.2 的严谨回答不该被 0.9 的请求复用。
func TestCacheDomainIncludesTemperature(t *testing.T) {
	messages := cacheTestMessages("same question here")
	a := MakeDomain("7", "gpt-4o", messages, nil, 0.2, sharedOpts())
	b := MakeDomain("7", "gpt-4o", messages, nil, 0.9, sharedOpts())
	if ExactCacheKey(a) == ExactCacheKey(b) {
		t.Fatal("不同温度应得到不同缓存键")
	}
}

// 上下文不同自然键不同；但同样的消息内容必须产出同样的键。
func TestCacheDomainContextDigestStable(t *testing.T) {
	opts := sharedOpts()
	first := MakeDomain("7", "m", cacheTestMessages("how are you"), nil, 0.7, opts)
	second := MakeDomain("7", "m", cacheTestMessages("how are you"), nil, 0.7, opts)
	if ExactCacheKey(first) != ExactCacheKey(second) {
		t.Fatal("同样的输入应得到同样的键")
	}

	different := MakeDomain("7", "m", cacheTestMessages("how are YOU"), nil, 0.7, opts)
	if ExactCacheKey(first) == ExactCacheKey(different) {
		t.Fatal("内容不同应得到不同的键")
	}
}

func TestExactCacheKeyLength(t *testing.T) {
	domain := MakeDomain("7", "m", cacheTestMessages("hello"), nil, 0.7, sharedOpts())
	if len(ExactCacheKey(domain)) != 32 {
		t.Fatalf("精确键应为 32 字符，实际 %d", len(ExactCacheKey(domain)))
	}
}

// ---------- 语义键 ----------

func TestSemanticKeyRequiresText(t *testing.T) {
	domain := MakeDomain("7", "m", nil, nil, 0.7, sharedOpts())
	embed := func(string) ([]float64, error) { return []float64{0.5, 0.5}, nil }

	// 太短
	short := []ChatMessage{{Role: "user", Content: "hi"}}
	if got := SemanticCacheKey(short, domain, embed, 2); got != "" {
		t.Fatalf("过短文本不该算出语义键，实际 %q", got)
	}

	// 多模态内容
	multi := []ChatMessage{{Role: "user", Content: []map[string]any{{"type": "image"}}}}
	if got := SemanticCacheKey(multi, domain, embed, 2); got != "" {
		t.Fatalf("多模态不该算出语义键，实际 %q", got)
	}
}

func TestSemanticKeyStable(t *testing.T) {
	domain := MakeDomain("7", "m", nil, nil, 0.7, sharedOpts())
	messages := cacheTestMessages("this is a long enough question")
	embed := func(string) ([]float64, error) {
		return []float64{0.1, 0.2, 0.3, 0.4}, nil
	}

	first := SemanticCacheKey(messages, domain, embed, 4)
	if len(first) != 16 {
		t.Fatalf("语义键应为 16 字符，实际 %d", len(first))
	}
	if first != SemanticCacheKey(messages, domain, embed, 4) {
		t.Fatal("同样输入应得到同样的语义键")
	}
}

// 微小浮点差异经量化后应得到同一语义键：否则缓存永不命中。
func TestSemanticKeyTolerantToFloatNoise(t *testing.T) {
	domain := MakeDomain("7", "m", nil, nil, 0.7, sharedOpts())
	messages := cacheTestMessages("this is a long enough question")

	base := func(string) ([]float64, error) { return []float64{0.1234, 0.5678}, nil }
	noisy := func(string) ([]float64, error) { return []float64{0.1234001, 0.5678001}, nil }

	if SemanticCacheKey(messages, domain, base, 2) != SemanticCacheKey(messages, domain, noisy, 2) {
		t.Fatal("浮点噪声不该改变语义键")
	}
}

func TestSemanticKeyEmbedError(t *testing.T) {
	domain := MakeDomain("7", "m", nil, nil, 0.7, sharedOpts())
	messages := cacheTestMessages("a long enough question here")
	embed := func(string) ([]float64, error) { return nil, errors.New("embedding down") }
	if got := SemanticCacheKey(messages, domain, embed, 4); got != "" {
		t.Fatalf("embedding 失败应返回空串，实际 %q", got)
	}
}

// ---------- 三层缓存 ----------

// memRedis 是内存版 Redis。
type memRedis struct {
	mu     sync.Mutex
	values map[string]string
	ttl    map[string]time.Duration
}

func newMemRedis() *memRedis {
	return &memRedis{values: map[string]string{}, ttl: map[string]time.Duration{}}
}

func (m *memRedis) Get(_ context.Context, key string) *redis.StringCmd {
	cmd := redis.NewStringCmd(context.Background())
	m.mu.Lock()
	defer m.mu.Unlock()
	if value, ok := m.values[key]; ok {
		cmd.SetVal(value)
	} else {
		cmd.SetErr(redis.Nil)
	}
	return cmd
}

func (m *memRedis) Set(_ context.Context, key string, value interface{}, expiration time.Duration) *redis.StatusCmd {
	cmd := redis.NewStatusCmd(context.Background())
	m.mu.Lock()
	defer m.mu.Unlock()
	m.values[key] = fmt.Sprint(value)
	m.ttl[key] = expiration
	cmd.SetVal("OK")
	return cmd
}

func (m *memRedis) Del(_ context.Context, keys ...string) *redis.IntCmd {
	cmd := redis.NewIntCmd(context.Background())
	m.mu.Lock()
	defer m.mu.Unlock()
	var count int64
	for _, key := range keys {
		if _, ok := m.values[key]; ok {
			delete(m.values, key)
			delete(m.ttl, key)
			count++
		}
	}
	cmd.SetVal(count)
	return cmd
}

func TestCacheL1Hit(t *testing.T) {
	cache := NewSemanticCache(newMemRedis(), nil, nil, time.Hour, time.Hour)
	messages := cacheTestMessages("what is the capital of France")

	response := ChatResponse{Content: "Paris", FinishReason: "stop"}
	cache.Store("7", "gpt-4o", messages, nil, 0.7, response, sharedOpts())

	got := cache.Lookup("7", "gpt-4o", messages, nil, 0.7, sharedOpts())
	if got == nil {
		t.Fatal("应命中 L1")
	}
	if got.Content != "Paris" {
		t.Fatalf("内容不对：%q", got.Content)
	}
	if stats := cache.Stats(); stats["l1"] != 1 {
		t.Fatalf("应记一次 L1 命中，实际 %d", stats["l1"])
	}
}

// 未启用缓存域时既不存也不查。
func TestCacheSkipsWhenDomainDisabled(t *testing.T) {
	cache := NewSemanticCache(newMemRedis(), nil, nil, time.Hour, time.Hour)
	messages := cacheTestMessages("a question")

	privateOpts := sharedOpts()
	privateOpts.Private = true

	cache.Store("7", "m", messages, nil, 0.7, ChatResponse{Content: "x"}, privateOpts)
	if got := cache.Lookup("7", "m", messages, nil, 0.7, privateOpts); got != nil {
		t.Fatal("private 域不该缓存")
	}
	if stats := cache.Stats(); stats["l1"]+stats["l2"]+stats["l3"]+stats["misses"] != 0 {
		t.Fatalf("不该有任何统计，实际 %v", cache.Stats())
	}
}

// 带 tools 的请求不走缓存：工具定义会变，命中风险太大。
func TestCacheSkipsWithTools(t *testing.T) {
	cache := NewSemanticCache(newMemRedis(), nil, nil, time.Hour, time.Hour)
	messages := cacheTestMessages("a question")
	tools := []map[string]any{{"name": "search"}}

	cache.Store("7", "m", messages, tools, 0.7, ChatResponse{Content: "x"}, sharedOpts())
	if got := cache.Lookup("7", "m", messages, tools, 0.7, sharedOpts()); got != nil {
		t.Fatal("带 tools 的请求不该命中缓存")
	}
}

// 返回里有工具调用的响应不该被缓存。
func TestCacheSkipsToolCallResponse(t *testing.T) {
	cache := NewSemanticCache(newMemRedis(), nil, nil, time.Hour, time.Hour)
	messages := cacheTestMessages("a question")

	response := ChatResponse{
		ToolCalls:    []ToolCall{{ID: "1", Name: "search", Arguments: "{}"}},
		FinishReason: "tool_calls",
	}
	cache.Store("7", "m", messages, nil, 0.7, response, sharedOpts())
	if got := cache.Lookup("7", "m", messages, nil, 0.7, sharedOpts()); got != nil {
		t.Fatal("工具调用响应不该被缓存")
	}
}

// L2 命中后应回填 L1。
func TestCacheL2HitBackfillsL1(t *testing.T) {
	rdb := newMemRedis()
	cache := NewSemanticCache(rdb, nil, nil, time.Hour, time.Hour)
	messages := cacheTestMessages("a question worth caching")

	cache.Store("7", "m", messages, nil, 0.7, ChatResponse{Content: "answer"}, sharedOpts())

	// 换一个实例（模拟另一个副本）：L1 是空的，应命中 L2
	other := NewSemanticCache(rdb, nil, nil, time.Hour, time.Hour)
	got := other.Lookup("7", "m", messages, nil, 0.7, sharedOpts())
	if got == nil || got.Content != "answer" {
		t.Fatalf("应命中 L2：%+v", got)
	}
	if stats := other.Stats(); stats["l2"] != 1 {
		t.Fatalf("应记一次 L2 命中，实际 %d", stats["l2"])
	}
	// 回填后同实例再查应命中 L1
	_ = other.Lookup("7", "m", messages, nil, 0.7, sharedOpts())
	if stats := other.Stats(); stats["l1"] != 1 {
		t.Fatalf("L2 命中后应回填 L1，实际 %d", stats["l1"])
	}
}

// Delete 必须同时清掉语义条目，否则下次会通过 L3 命中旧答案。
func TestCacheDeleteRemovesSemantic(t *testing.T) {
	rdb := newMemRedis()
	embed := func(string) ([]float64, error) { return []float64{0.3, 0.7}, nil }
	cache := NewSemanticCache(rdb, embed, nil, time.Hour, time.Hour)
	messages := cacheTestMessages("a long enough question to embed")

	cache.Store("7", "m", messages, nil, 0.7, ChatResponse{Content: "old answer"}, sharedOpts())

	// 确认语义键已写入
	rdb.mu.Lock()
	semanticCount := 0
	for key := range rdb.values {
		if strings.Contains(key, SemanticKeyPrefix) {
			semanticCount++
		}
	}
	rdb.mu.Unlock()
	if semanticCount == 0 {
		t.Fatal("应写入语义缓存")
	}

	removed := cache.Delete("7", "m", messages, nil, 0.7, sharedOpts())
	if removed == 0 {
		t.Fatal("应删除至少一条")
	}

	// 删完之后不该再命中
	if got := cache.Lookup("7", "m", messages, nil, 0.7, sharedOpts()); got != nil {
		t.Fatal("删除后不该再命中")
	}
	rdb.mu.Lock()
	for key := range rdb.values {
		if strings.Contains(key, SemanticKeyPrefix) {
			rdb.mu.Unlock()
			t.Fatal("语义缓存应被一并删除")
		}
	}
	rdb.mu.Unlock()
}

// L1 超过容量时淘汰最久未用的。
func TestCacheL1Eviction(t *testing.T) {
	cache := NewSemanticCache(nil, nil, nil, time.Hour, time.Hour)
	cache.L1Capacity = 2

	for i := 0; i < 3; i++ {
		messages := cacheTestMessages(fmt.Sprintf("question number %d", i))
		cache.Store("7", "m", messages, nil, 0.7, ChatResponse{Content: "x"}, sharedOpts())
	}

	cache.mu.Lock()
	size := len(cache.items)
	cache.mu.Unlock()
	if size != 2 {
		t.Fatalf("L1 应保持在容量内，实际 %d", size)
	}

	// 最早那条应被淘汰
	first := cacheTestMessages("question number 0")
	if got := cache.Lookup("7", "m", first, nil, 0.7, sharedOpts()); got != nil {
		t.Fatal("最早写入的应被淘汰")
	}
}

// L1 过期后不再命中。
func TestCacheL1Expiry(t *testing.T) {
	clock := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	cache := NewSemanticCache(nil, nil, nil, time.Minute, time.Minute)
	cache.Now = func() time.Time { return clock }

	messages := cacheTestMessages("a question")
	cache.Store("7", "m", messages, nil, 0.7, ChatResponse{Content: "answer"}, sharedOpts())
	if got := cache.Lookup("7", "m", messages, nil, 0.7, sharedOpts()); got == nil {
		t.Fatal("应命中")
	}

	clock = clock.Add(2 * time.Minute)
	if got := cache.Lookup("7", "m", messages, nil, 0.7, sharedOpts()); got != nil {
		t.Fatal("过期后不该命中")
	}
}

func TestCacheStatsMisses(t *testing.T) {
	cache := NewSemanticCache(newMemRedis(), nil, nil, time.Hour, time.Hour)
	messages := cacheTestMessages("never stored")
	_ = cache.Lookup("7", "m", messages, nil, 0.7, sharedOpts())
	if stats := cache.Stats(); stats["misses"] != 1 {
		t.Fatalf("应记一次未命中，实际 %d", stats["misses"])
	}
}
