package gateway

import (
	"math"
	"time"
)

// CacheConfig 是缓存层的**运行期**参数。
//
// 为什么要单独一个类型：`SemanticCache` 的公开字段是"构造时的默认值"，而
// 后台「系统配置 → 缓存配置」改的是"现在该用什么值"。两者必须分开，否则
// 保存完配置只能等进程重启才生效（历史实现就是死在这一点：配置存进
// system_settings 的 category="cache"，而 Go 侧没有任何代码去读它）。
//
// 语义缓存只认这里：每次 Lookup/Store/Delete 都重新解析一次配置。
type CacheConfig struct {
	// Disabled 是总开关。为什么要"反向"字段：零值必须是"开着"。
	//
	// 写成 Enabled 的话，任何 `CacheConfig{...}` 字面量漏填一项就会把缓存
	// 静默关掉——那种 bug 在生产上表现为"配置改了没效果"，正是本次要修的症状。
	// Disabled=true 才关：既不查也不写，命中/未命中计数也不动（统计的是
	// "缓存层做了什么"，关掉之后没有请求可以统计）。
	Disabled bool
	// L1Capacity 是进程内 LRU 的条目上限。
	L1Capacity int
	// L2TTL 是精确键条目的存活时间，同时决定 L1 条目的过期时刻。
	L2TTL time.Duration
	// L3TTL 是语义键条目的存活时间；<=0 时跟随 L2TTL。
	L3TTL time.Duration
	// SemanticThreshold 是语义近邻命中的余弦阈值，(0,1]。
	//
	// 越高越保守：1.0 等价于"只接受完全相同的向量"（此时语义层退化回哈希键）。
	SemanticThreshold float64
}

const (
	// MinCacheL1Capacity 是 L1 容量下限。1 只是为了"关掉一半"的调试用途，
	// 真正生产值在 DefaultL1Capacity 附近。
	MinCacheL1Capacity = 1
	// MaxCacheL1Capacity 是 L1 容量上限。再大就不是缓存而是内存泄漏了。
	MaxCacheL1Capacity = 100000
	// MaxCacheTTL 是 TTL 上限（30 天）。比这更长的"缓存"实际上在固化旧答案。
	MaxCacheTTL = 30 * 24 * time.Hour
)

// DefaultCacheConfig 是"没有任何配置"时缓存层使用的值。
//
// 与后台前端的默认值一致（l1Capacity=2048、l2Ttl=3600s、semanticThreshold=0.95）。
func DefaultCacheConfig() CacheConfig {
	return CacheConfig{
		Disabled:          false,
		L1Capacity:        DefaultL1Capacity,
		L2TTL:             DefaultL2TTLSeconds * time.Second,
		L3TTL:             DefaultL2TTLSeconds * time.Second,
		SemanticThreshold: DefaultSemanticThresh,
	}
}

// WithDefaults 把非法/缺省值收敛成可用值。
//
// 一律回落而不是报错：缓存是旁路，配置写错不该让对话请求失败——那和
// "缓存没配好就整站不可用"是同一类事故。
func (c CacheConfig) WithDefaults() CacheConfig {
	out := c

	if out.L1Capacity <= 0 {
		out.L1Capacity = DefaultL1Capacity
	}
	if out.L1Capacity < MinCacheL1Capacity {
		out.L1Capacity = MinCacheL1Capacity
	}
	if out.L1Capacity > MaxCacheL1Capacity {
		out.L1Capacity = MaxCacheL1Capacity
	}

	if out.L2TTL <= 0 {
		out.L2TTL = DefaultL2TTLSeconds * time.Second
	}
	if out.L2TTL > MaxCacheTTL {
		out.L2TTL = MaxCacheTTL
	}

	if out.L3TTL <= 0 {
		out.L3TTL = out.L2TTL
	}
	if out.L3TTL > MaxCacheTTL {
		out.L3TTL = MaxCacheTTL
	}

	if math.IsNaN(out.SemanticThreshold) || math.IsInf(out.SemanticThreshold, 0) ||
		out.SemanticThreshold <= 0 || out.SemanticThreshold > 1 {
		out.SemanticThreshold = DefaultSemanticThresh
	}

	return out
}

// CacheSnapshot 是缓存层的真实统计快照，也是后台面板的唯一数据源。
//
// 原则：**只报真测到的数**。桌面版没有 Python 引擎了，任何"从引擎拉"的
// 字段都必然是空的——所以这里每个字段都能在 Go 进程内当场数出来。
type CacheSnapshot struct {
	// Enabled 是当前生效配置里的总开关。
	Enabled bool
	// Config 是当前生效的完整配置（面板要能显示"现在按什么参数在跑"）。
	Config CacheConfig
	// ConfigSource 说明配置从哪来：settings=后台配置，defaults=内置默认。
	ConfigSource string
	// SemanticActive 表示语义层真的能工作（需要 embedding 函数）。
	SemanticActive bool

	// L1Entries / L1Bytes 是进程内 LRU 的条目数与载荷字节数（近似：JSON 长度）。
	L1Entries int
	L1Bytes   int64

	// L1Hits / L2Hits / L3Hits / SimilarHits 是分层命中数。
	//
	// SimilarHits 是"语义键哈希没命中、但向量余弦超过阈值"的近邻命中——
	// 它由配置里的 semanticThreshold 直接控制，是阈值生效的可观测证据。
	L1Hits      int64
	L2Hits      int64
	L3Hits      int64
	SimilarHits int64
	// Misses 是三层都没命中且缓存层参与过判断的次数。
	Misses int64
	// Stores 是写入次数（含未落 Redis 的纯 L1 写入）。
	Stores int64
	// Evictions 是 L1 因容量淘汰的条目数。
	Evictions int64
	// Expirations 是 L1 读到过期条目并丢掉的次数。
	Expirations int64
	// SemanticIndexEntries 是进程内语义向量索引的条目数。
	SemanticIndexEntries int
}

// Hits 是三层命中合计（含近邻命中）。
func (s CacheSnapshot) Hits() int64 {
	return s.L1Hits + s.L2Hits + s.L3Hits + s.SimilarHits
}

// Requests 是缓存层参与判断的总次数。
func (s CacheSnapshot) Requests() int64 {
	return s.Hits() + s.Misses
}

// HitRatePercent 是命中率百分比（保留两位小数；无请求时为 0）。
func (s CacheSnapshot) HitRatePercent() float64 {
	total := s.Requests()
	if total == 0 {
		return 0
	}
	rate := float64(s.Hits()) / float64(total) * 100
	return math.Round(rate*100) / 100
}
