package gateway

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---------- model_degrade ----------

func TestModelDegraderSeriesFirst(t *testing.T) {
	d := NewModelDegrader(nil)
	// gpt-4 有同系列回退 gpt-4o-mini，应优先选它而不是对等替代
	if got := d.Select("gpt-4", "", nil); got != "gpt-4o-mini" {
		t.Fatalf("应优先同系列回退，实际 %q", got)
	}
}

func TestModelDegraderAvoidsFailedProvider(t *testing.T) {
	d := NewModelDegrader(nil)
	// gpt-4 的同系列回退 gpt-4o-mini 也是 openai；provider 挂了就该跳过它
	got := d.Select("gpt-4", "openai", nil)
	if got == "gpt-4o-mini" {
		t.Fatalf("failed provider 的模型应被跳过，实际 %q", got)
	}
	if got == "" {
		t.Fatal("应能找到跨 provider 的替代")
	}
	// 选出来的不能是 openai 的
	if info, ok := ModelTiers[got]; ok && info.Provider == "openai" {
		t.Fatalf("不该再选 openai 的模型，实际 %q", got)
	}
}

func TestModelDegraderHonorsExclude(t *testing.T) {
	d := NewModelDegrader(nil)
	exclude := map[string]struct{}{"gpt-4o-mini": {}}
	got := d.Select("gpt-4", "", exclude)
	if got == "gpt-4o-mini" {
		t.Fatal("exclude 里的模型不该被选中")
	}
	if got == "" {
		t.Fatal("应能选到其他替代")
	}
}

func TestModelDegraderLowerTierLast(t *testing.T) {
	d := NewModelDegrader(nil)
	// gemini-pro 没有系列回退也没有对等替代，只能走低档
	got := d.Select("gemini-pro", "", nil)
	if got == "" {
		t.Fatal("应能选到低档替代")
	}
	if info, ok := ModelTiers[got]; ok {
		if info.Tier >= ModelTiers["gemini-pro"].Tier {
			t.Fatalf("低档回退的 tier 必须低于原模型：%d vs %d", info.Tier, ModelTiers["gemini-pro"].Tier)
		}
	}
}

func TestModelDegraderUnknownModel(t *testing.T) {
	d := NewModelDegrader(nil)
	if got := d.Select("totally-unknown-model", "", nil); got != "" {
		t.Fatalf("未知模型应返回空串，实际 %q", got)
	}
}

// 低档回退必须确定性：map 迭代顺序随机，不排序的话同一输入每次结果不同。
func TestModelDegraderLowerTierDeterministic(t *testing.T) {
	d := NewModelDegrader(nil)
	first := d.Select("gemini-pro", "", nil)
	for i := 0; i < 20; i++ {
		if got := d.Select("gemini-pro", "", nil); got != first {
			t.Fatalf("同一输入应得到同一结果：%q vs %q", got, first)
		}
	}
}

// 互为对等替代时必须能停下，不能无限往下走。
func TestDegradeChainStops(t *testing.T) {
	d := NewModelDegrader(nil)
	chain := d.DegradeChain("gpt-4", "")
	if len(chain) == 0 {
		t.Fatal("应该有降级链")
	}
	if len(chain) > 10 {
		t.Fatalf("降级链不该超过 10 层，实际 %d", len(chain))
	}
	// 链里不能有重复
	seen := map[string]struct{}{}
	for _, name := range chain {
		if _, dup := seen[name]; dup {
			t.Fatalf("降级链出现重复：%v", chain)
		}
		seen[name] = struct{}{}
	}
}

func TestModelDegraderCustomTiers(t *testing.T) {
	d := NewModelDegrader(map[string]ModelTier{
		"custom-model": {6, "custom", "custom"},
	})
	if _, ok := d.tiers["custom-model"]; !ok {
		t.Fatal("自定义档位应被合并进来")
	}
	// 内置的也还在
	if _, ok := d.tiers["gpt-4"]; !ok {
		t.Fatal("内置档位不该丢")
	}
}

// ---------- coalescer ----------

func TestCoalesceMergesConcurrentRequests(t *testing.T) {
	c := NewRequestCoalescer(50, 100)

	var calls int32
	fn := func(context.Context) (any, error) {
		atomic.AddInt32(&calls, 1)
		time.Sleep(20 * time.Millisecond)
		return "result", nil
	}

	var wg sync.WaitGroup
	results := make([]any, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			value, err := c.Coalesce(context.Background(), "same prompt", map[string]any{"model": "m"}, fn)
			if err != nil {
				t.Errorf("第 %d 个请求失败：%v", idx, err)
			}
			results[idx] = value
		}(i)
	}
	wg.Wait()

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("5 个相同请求应只调 1 次，实际 %d 次", got)
	}
	for i, value := range results {
		if value != "result" {
			t.Fatalf("第 %d 个请求结果不对：%v", i, value)
		}
	}

	stats := c.Stats()
	if stats.TotalRequests != 5 {
		t.Fatalf("总数应为 5，实际 %d", stats.TotalRequests)
	}
	if stats.CoalescedRequests != 4 {
		t.Fatalf("应合并 4 个，实际 %d", stats.CoalescedRequests)
	}
	if stats.SavedCalls != 4 {
		t.Fatalf("应节省 4 次调用，实际 %d", stats.SavedCalls)
	}
}

func TestCoalesceDifferentKeysNotMerged(t *testing.T) {
	c := NewRequestCoalescer(10, 100)
	var calls int32
	fn := func(context.Context) (any, error) {
		atomic.AddInt32(&calls, 1)
		return "x", nil
	}

	_, _ = c.Coalesce(context.Background(), "prompt A", nil, fn)
	_, _ = c.Coalesce(context.Background(), "prompt B", nil, fn)
	_, _ = c.Coalesce(context.Background(), "prompt A", map[string]any{"model": "different"}, fn)

	if got := atomic.LoadInt32(&calls); got != 3 {
		t.Fatalf("不同 key 应各跑一次，实际 %d 次", got)
	}
}

// 被合并的请求要拿到同一个错误，而不是自己重跑一次。
func TestCoalescePropagatesError(t *testing.T) {
	c := NewRequestCoalescer(50, 100)
	sentinel := errors.New("upstream failed")

	var calls int32
	fn := func(context.Context) (any, error) {
		atomic.AddInt32(&calls, 1)
		time.Sleep(20 * time.Millisecond)
		return nil, sentinel
	}

	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, err := c.Coalesce(context.Background(), "p", nil, fn)
			errs[idx] = err
		}(i)
	}
	wg.Wait()

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("错误也该只调 1 次，实际 %d", got)
	}
	for i, err := range errs {
		if !errors.Is(err, sentinel) {
			t.Fatalf("第 %d 个请求应收到同一错误，实际 %v", i, err)
		}
	}
}

// 达到在飞上限时，新请求不合并而是直接执行——排队等窗口更糟。
func TestCoalesceMaxPendingBypasses(t *testing.T) {
	c := NewRequestCoalescer(200, 1)

	var calls int32
	fn := func(context.Context) (any, error) {
		atomic.AddInt32(&calls, 1)
		time.Sleep(300 * time.Millisecond)
		return "x", nil
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = c.Coalesce(context.Background(), "first", nil, fn)
	}()

	time.Sleep(50 * time.Millisecond) // 让第一个进入窗口期

	// 此时 pendingCount = 1 = maxPending，第二个请求应直接跑
	_, err := c.Coalesce(context.Background(), "second", nil, fn)
	if err != nil {
		t.Fatalf("绕过路径不该报错：%v", err)
	}
	<-done

	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("应执行 2 次（一次正常、一次绕过），实际 %d", got)
	}
}

func TestCoalesceRespectsContextCancel(t *testing.T) {
	c := NewRequestCoalescer(200, 100)
	ctx, cancel := context.WithCancel(context.Background())

	fn := func(context.Context) (any, error) {
		time.Sleep(300 * time.Millisecond)
		return "x", nil
	}

	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()

	_, err := c.Coalesce(ctx, "p", nil, fn)
	if err == nil {
		t.Fatal("取消后应返回错误")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("应为 context.Canceled，实际 %v", err)
	}
}

func TestCoalescerStatsRate(t *testing.T) {
	c := NewRequestCoalescer(1, 100)
	// 空统计：rate 为 0 而不是 NaN
	if stats := c.Stats(); stats.CoalescedRate != 0 {
		t.Fatalf("无请求时 rate 应为 0，实际 %v", stats.CoalescedRate)
	}
}

func TestPromptHasherHash(t *testing.T) {
	h := PromptHasher{}
	// 归一化：大小写与首尾空白不该影响哈希
	a := h.Hash("  Hello World  ", map[string]any{"model": "gpt-4"})
	b := h.Hash("hello world", map[string]any{"model": "gpt-4"})
	if a != b {
		t.Fatalf("归一化后应相同：%q vs %q", a, b)
	}
	// 16 位
	if len(a) != 16 {
		t.Fatalf("哈希应为 16 字符，实际 %d", len(a))
	}
	// 关键参数变化要影响哈希
	different := h.Hash("hello world", map[string]any{"model": "gpt-4o"})
	if a == different {
		t.Fatal("模型不同应产生不同哈希")
	}
	// 非关键参数不该影响
	same := h.Hash("  Hello World  ", map[string]any{"model": "gpt-4", "user": "u1"})
	if a != same {
		t.Fatal("非关键参数不该影响哈希")
	}
}

func TestPromptHasherSemanticHash(t *testing.T) {
	h := PromptHasher{}
	embedding := []float64{0.1234, 0.5678, 0.9}

	a := h.SemanticHash(embedding, 3)
	if len(a) != 16 {
		t.Fatalf("应为 16 字符，实际 %d", len(a))
	}

	// 量化到三位小数：微小浮点误差不该改变哈希
	noisy := []float64{0.1234001, 0.5678, 0.9}
	if b := h.SemanticHash(noisy, 3); a != b {
		t.Fatalf("浮点噪声不该影响哈希：%q vs %q", a, b)
	}

	// 有意义的差异必须改变哈希
	different := []float64{0.1234, 0.9999, 0.9}
	if c := h.SemanticHash(different, 3); a == c {
		t.Fatal("语义差异应改变哈希")
	}
}

// ---------- auxiliary usage ----------

type fakeBudget struct {
	deducted int
	tenantID int64
	err      error
}

func (f *fakeBudget) Deduct(_ context.Context, tenantID int64, tokens int) error {
	if f.err != nil {
		return f.err
	}
	f.deducted += tokens
	f.tenantID = tenantID
	return nil
}

type fakeQuota struct {
	added    int
	tenantID int64
	userID   string
	err      error
}

func (f *fakeQuota) Add(_ context.Context, tenantID int64, userID string, tokens int) error {
	if f.err != nil {
		return f.err
	}
	f.added += tokens
	f.tenantID = tenantID
	f.userID = userID
	return nil
}

func TestObserveAuxiliaryUsageRecordsWithTenant(t *testing.T) {
	budget := &fakeBudget{}
	quota := &fakeQuota{}

	recorded := ObserveAuxiliaryUsage(context.Background(), AuxiliaryUsage{
		Purpose:      PurposeTitleGeneration,
		Model:        "gpt-4o-mini",
		InputTokens:  100,
		OutputTokens: 50,
		TenantID:     7,
		UserID:       "u-1",
	}, budget, quota)

	if recorded != 150 {
		t.Fatalf("应入账 150，实际 %d", recorded)
	}
	if budget.deducted != 150 || budget.tenantID != 7 {
		t.Fatalf("预算扣减不对：%+v", budget)
	}
	if quota.added != 150 || quota.userID != "u-1" {
		t.Fatalf("配额累加不对：%+v", quota)
	}
}

// 没有租户归属时 token 计入扣减但不计入 recorded——谁的账都不该记。
func TestObserveAuxiliaryUsageNoTenantNotRecorded(t *testing.T) {
	budget := &fakeBudget{}
	quota := &fakeQuota{}

	recorded := ObserveAuxiliaryUsage(context.Background(), AuxiliaryUsage{
		Purpose:      PurposeSummarize,
		InputTokens:  100,
		OutputTokens: 50,
		TenantID:     0,
	}, budget, quota)

	if recorded != 0 {
		t.Fatalf("无租户时不该入账，实际 %d", recorded)
	}
	if budget.deducted != 150 {
		t.Fatalf("扣减仍应发生，实际 %d", budget.deducted)
	}
}

func TestObserveAuxiliaryUsageZeroTokens(t *testing.T) {
	budget := &fakeBudget{}
	recorded := ObserveAuxiliaryUsage(context.Background(), AuxiliaryUsage{
		Purpose: PurposeEmbedding,
	}, budget, nil)
	if recorded != 0 || budget.deducted != 0 {
		t.Fatalf("零 token 不该做任何事：recorded=%d deducted=%d", recorded, budget.deducted)
	}
}

// 负数按 0 处理：用量为负会让余额反向增长。
func TestObserveAuxiliaryUsageNegativeTokens(t *testing.T) {
	budget := &fakeBudget{}
	recorded := ObserveAuxiliaryUsage(context.Background(), AuxiliaryUsage{
		Purpose:      PurposeEmbedding,
		InputTokens:  -100,
		OutputTokens: 50,
		TenantID:     3,
	}, budget, nil)
	if recorded != 50 {
		t.Fatalf("负数应归零，实际入账 %d", recorded)
	}
}

// 计量组件失败不能影响旁路调用本身。
func TestObserveAuxiliaryUsageSwallowsComponentErrors(t *testing.T) {
	budget := &fakeBudget{err: errors.New("redis down")}
	quota := &fakeQuota{err: errors.New("quota down")}

	// 不 panic、不阻塞即通过
	recorded := ObserveAuxiliaryUsage(context.Background(), AuxiliaryUsage{
		Purpose:     PurposeIntentClassify,
		InputTokens: 10,
		TenantID:    1,
	}, budget, quota)
	if recorded != 0 {
		t.Fatalf("扣减失败时不该计入 recorded，实际 %d", recorded)
	}
}

func TestObserveAuxiliaryUsageNilComponents(t *testing.T) {
	// 两个组件都为 nil 时也要能调用
	recorded := ObserveAuxiliaryUsage(context.Background(), AuxiliaryUsage{
		Purpose:     PurposeEmbedding,
		InputTokens: 10,
		TenantID:    1,
	}, nil, nil)
	if recorded != 0 {
		t.Fatalf("无组件时 recorded 应为 0，实际 %d", recorded)
	}
}

func TestValidatePurpose(t *testing.T) {
	if err := ValidatePurpose("title_generation"); err != nil {
		t.Fatalf("合法用途名不该报错：%v", err)
	}
	if err := ValidatePurpose(""); err == nil {
		t.Fatal("空用途名必须报错")
	}
	if err := ValidatePurpose("has space"); err == nil {
		t.Fatal("含空白的用途名必须报错")
	}
}
