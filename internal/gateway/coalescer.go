package gateway

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// CoalesceResult 是一次被合并的调用的结果。
type CoalesceResult struct {
	Value any
	Err   error
}

// coalesceCall 是一次进行中的调用，其他同 key 的请求等它的 done 通道。
type coalesceCall struct {
	done   chan struct{}
	result CoalesceResult
}

// CoalescerStats 是合并器的统计。
type CoalescerStats struct {
	TotalRequests     int64
	CoalescedRequests int64
	SavedCalls        int64
	PendingCount      int
	CoalescedRate     float64
}

// RequestCoalescer 把「窗口期内相同的请求」合并成一次真实调用。
//
// 对应 coalescer.py:15 的 RequestCoalescer。
//
// 用途：多个用户同时问同一个问题时，只调一次上游 LLM，其余等结果。
// 这既省钱也减少限流压力，但**只对完全相同的 key 生效**——key 由 prompt 与
// 关键参数算出，任何差异（包括 temperature 的小数位）都会分成两次调用。
type RequestCoalescer struct {
	// WindowMS 是合并窗口。窗口内到达的相同请求会被合并。
	WindowMS int
	// MaxPending 是在飞调用上限。到达上限后新请求**不合并、直接执行**——
	// 宁可多调一次，也不让调用方排队等一个遥遥无期的窗口。
	MaxPending int

	mu           sync.Mutex
	pending      map[string]*coalesceCall
	pendingCount int
	total        int64
	coalesced    int64
	saved        int64
}

// NewRequestCoalescer 返回合并器。零值参数用源实现的默认（10ms / 1000）。
func NewRequestCoalescer(windowMS, maxPending int) *RequestCoalescer {
	if windowMS <= 0 {
		windowMS = 10
	}
	if maxPending <= 0 {
		maxPending = 1000
	}
	return &RequestCoalescer{
		WindowMS:   windowMS,
		MaxPending: maxPending,
		pending:    map[string]*coalesceCall{},
	}
}

// Coalesce 执行（或加入）一次调用。
//
// 对应 coalesce 方法。三种情形：
//  1. 已有同 key 在飞 → 等它的结果，计入 coalesced 与 saved
//  2. 在飞数已达上限 → 不合并，直接执行（并记日志）
//  3. 否则 → 自己成为领跑者：等一个窗口期让后续请求加入，再真正执行
//
// 领跑者等待 window 是必须的：如果不等，后来的请求永远赶不上同一次调用。
func (c *RequestCoalescer) Coalesce(
	ctx context.Context,
	prompt string,
	kwargs map[string]any,
	fn func(context.Context) (any, error),
) (any, error) {
	key := computeCoalesceKey(prompt, kwargs)

	c.mu.Lock()
	c.total++
	if existing, ok := c.pending[key]; ok {
		c.coalesced++
		c.saved++
		c.mu.Unlock()

		select {
		case <-existing.done:
			return existing.result.Value, existing.result.Err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	if c.pendingCount >= c.MaxPending {
		c.mu.Unlock()
		// 不合并，直接跑：排队等窗口比多调一次更糟。
		return fn(ctx)
	}

	call := &coalesceCall{done: make(chan struct{})}
	c.pending[key] = call
	c.pendingCount++
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.pending, key)
		c.pendingCount--
		c.mu.Unlock()
		close(call.done)
	}()

	// 窗口期：让同一时刻的后续请求能挂到这个 call 上。
	if c.WindowMS > 0 {
		timer := time.NewTimer(time.Duration(c.WindowMS) * time.Millisecond)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			call.result = CoalesceResult{Err: ctx.Err()}
			return nil, ctx.Err()
		}
	}

	value, err := fn(ctx)
	call.result = CoalesceResult{Value: value, Err: err}
	return value, err
}

// Stats 返回统计快照。
//
// 对应 get_stats。CoalescedRate 是「被合并的比例」，0 到 1。
func (c *RequestCoalescer) Stats() CoalescerStats {
	c.mu.Lock()
	defer c.mu.Unlock()

	stats := CoalescerStats{
		TotalRequests:     c.total,
		CoalescedRequests: c.coalesced,
		SavedCalls:        c.saved,
		PendingCount:      c.pendingCount,
	}
	if c.total > 0 {
		stats.CoalescedRate = float64(c.coalesced) / float64(c.total)
	}
	return stats
}

// computeCoalesceKey 算出合并键。
//
// 对应 _compute_key。用 md5 而不是 sha256：这只是去重键，不承担安全职责，
// 短一点省内存。kwargs 排序后序列化——键顺序不同不该算成不同请求。
func computeCoalesceKey(prompt string, kwargs map[string]any) string {
	encoded := "{}"
	if len(kwargs) > 0 {
		// Go 的 json.Marshal 对 map 键自动排序，与 Python 的 sort_keys=True 等价。
		if raw, err := json.Marshal(kwargs); err == nil {
			encoded = string(raw)
		}
	}
	sum := md5.Sum([]byte(prompt + "|" + encoded))
	return hex.EncodeToString(sum[:])
}

// PromptHasher 生成 prompt 的短哈希，用于缓存键。
//
// 对应 coalescer.py:113 的 PromptHasher。
type PromptHasher struct{}

// Hash 把 prompt 归一化后与关键参数一起哈希，取前 16 位。
//
// 对应 hash。只取三个参数：model/temperature/max_tokens。其余参数（如 user、
// metadata）不影响生成结果，纳入反而会降低缓存命中率。
func (PromptHasher) Hash(prompt string, kwargs map[string]any) string {
	normalized := strings.ToLower(strings.TrimSpace(prompt))

	parts := []string{normalized}
	keys := make([]string, 0, 3)
	for _, key := range []string{"model", "temperature", "max_tokens"} {
		if _, ok := kwargs[key]; ok {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%v=%v", key, kwargs[key]))
	}

	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:])[:16]
}

// SemanticHash 对 embedding 的前 prefixDims 维做量化后哈希。
//
// 对应 semantic_hash。量化到三位小数（×1000 取整）是为了容忍浮点误差：
// 同一段文本两次 embedding 会有细微差别，不量化则缓存永远不命中。
func (PromptHasher) SemanticHash(embedding []float64, prefixDims int) string {
	if prefixDims <= 0 {
		prefixDims = 64
	}
	if len(embedding) < prefixDims {
		prefixDims = len(embedding)
	}

	quantized := make([]string, prefixDims)
	for i := 0; i < prefixDims; i++ {
		quantized[i] = fmt.Sprintf("%d", int(embedding[i]*1000))
	}

	sum := sha256.Sum256([]byte(strings.Join(quantized, ",")))
	return hex.EncodeToString(sum[:])[:16]
}
