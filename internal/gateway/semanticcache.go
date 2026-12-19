package gateway

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// CacheRedis 是语义缓存所需的 Redis 方法。
//
// db.AtomicRedis 天然满足。
type CacheRedis interface {
	Get(ctx context.Context, key string) *redis.StringCmd
	Set(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.StatusCmd
	Del(ctx context.Context, keys ...string) *redis.IntCmd
}

// EmbedFn 把文本向量化。对应 cache.py 的 embed_fn。
type EmbedFn func(text string) ([]float64, error)

// Cache 键前缀。对应 cache.py 里的 rkey("llm:cache:") 与 rkey("llm:semantic:")。
const (
	CacheKeyPrefix        = "llm:cache:"
	SemanticKeyPrefix     = "llm:semantic:"
	DefaultL1Capacity     = 2048
	DefaultL2TTLSeconds   = 3600
	DefaultSemanticThresh = 0.95
	DefaultSemanticDims   = 64
	// MinSemanticTextLen 是语义缓存的最低文本长度。对应 cache.py:196 的 len(text) < 10。
	//
	// 太短的文本（"你好"、"继续"）向量差异极小，语义键几乎必然碰撞，
	// 会把完全不相干的回答串起来。
	MinSemanticTextLen = 10
)

// CacheDomain 是缓存域：一组决定「这次请求能否用缓存」的维度。
//
// 对应 cache.py:80 的 _make_domain。任何一项不同都是不同的缓存条目——
// 少算一项就会串味（比如漏了 temperature，0.2 的严谨回答会被 0.9 的请求复用）。
type CacheDomain struct {
	Version        int     `json:"version"`
	Tenant         string  `json:"tenant"`
	User           string  `json:"user"`
	Private        bool    `json:"private"`
	ContextDigest  string  `json:"context_digest"`
	Tools          string  `json:"tools"`
	PolicyDigest   string  `json:"policy_digest"`
	ModelLineage   string  `json:"model_lineage"`
	Model          string  `json:"model"`
	Temperature    float64 `json:"temperature"`
	ResponseFormat string  `json:"response_format"`
}

// CacheOptions 是缓存操作的可选维度。
type CacheOptions struct {
	UserID         string
	Private        bool
	PolicyDigest   string
	ModelLineage   any // string 或 map[string]any
	ResponseFormat map[string]any
}

// Enabled 判断这个域是否允许缓存。
//
// 对应 _domain_enabled。**六项全部满足**才允许：
//   - Private 必须是 false（显式声明「可共享」）
//   - tenant 非空且不是 "0"
//   - user 非空
//   - policy_digest 非空
//   - model_lineage 非空
//   - model 非空
//
// 默认 Private=true 时一律不缓存。这是刻意的保守默认：缓存跨用户共享回答，
// 一旦串了就是数据泄漏。要让缓存生效必须逐项显式提供，缺一项就退回不缓存。
func (d CacheDomain) Enabled() bool {
	return !d.Private &&
		d.Tenant != "" && d.Tenant != "0" &&
		d.User != "" &&
		d.PolicyDigest != "" &&
		d.ModelLineage != "" &&
		d.Model != ""
}

// canonical 生成稳定的 JSON 表示。
//
// 对应 _canonical。Go 的 json.Marshal 对 map 键自动排序，
// 与 Python 的 sort_keys=True 等价——这点很重要：键顺序不同但内容相同的
// 请求必须命中同一条缓存。
func canonical(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// identity 归一化身份字段。对应 _identity。
func identity(value string) string {
	return strings.TrimSpace(value)
}

// lineage 归一化模型血缘。对应 _lineage。
func lineage(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(typed)
	case map[string]any:
		if len(typed) == 0 {
			return ""
		}
		return canonical(typed)
	default:
		return canonical(value)
	}
}

// MakeDomain 构造缓存域。
//
// 对应 _make_domain。
func MakeDomain(tenantID, model string, messages []ChatMessage, tools []map[string]any, temperature float64, opts CacheOptions) CacheDomain {
	context := make([]map[string]any, len(messages))
	for i, message := range messages {
		context[i] = message.ToDict()
	}
	digest := sha256.Sum256([]byte(canonical(context)))

	return CacheDomain{
		Version:        2,
		Tenant:         identity(tenantID),
		User:           identity(opts.UserID),
		Private:        opts.Private,
		ContextDigest:  hex.EncodeToString(digest[:]),
		Tools:          canonical(tools),
		PolicyDigest:   strings.TrimSpace(opts.PolicyDigest),
		ModelLineage:   lineage(opts.ModelLineage),
		Model:          strings.TrimSpace(model),
		Temperature:    temperature,
		ResponseFormat: canonical(opts.ResponseFormat),
	}
}

// DomainDigest 返回域的完整哈希。对应 _domain_digest。
func DomainDigest(domain CacheDomain) string {
	sum := sha256.Sum256([]byte(canonical(domain)))
	return hex.EncodeToString(sum[:])
}

// ExactCacheKey 返回精确匹配的缓存键前缀（32 位）。对应 _exact_key_from_domain。
func ExactCacheKey(domain CacheDomain) string {
	return DomainDigest(domain)[:32]
}

// SemanticCacheKey 返回语义匹配的键（16 位），无法计算时返回空串。
//
// 对应 _semantic_key_from_domain。三处会放弃：
//  1. 有非文本内容（多模态无法可靠向量化）
//  2. 文本太短（低于 MinSemanticTextLen，向量几乎必然碰撞）
//  3. embedding 失败或为空
func SemanticCacheKey(messages []ChatMessage, domain CacheDomain, embed EmbedFn, prefixDims int) string {
	text, ok := semanticText(messages)
	if !ok {
		return ""
	}
	vector := embedText(embed, text)
	if len(vector) == 0 {
		return ""
	}
	return semanticKeyFromVector(vector, domain, prefixDims)
}

// semanticText 把消息拼成用于向量化的文本。
//
// ok=false 表示这条请求不该进语义层：含多模态内容，或文本太短。
func semanticText(messages []ChatMessage) (string, bool) {
	for _, message := range messages {
		if message.Text() == "" && message.Content != nil {
			// 有多模态内容，跳过语义缓存。
			return "", false
		}
	}

	var parts []string
	for _, message := range messages {
		if text := message.Text(); text != "" {
			parts = append(parts, message.Role+":"+text)
		}
	}
	text := strings.Join(parts, "\n")
	if len(text) < MinSemanticTextLen {
		return "", false
	}
	return text, true
}

// embedText 调 embedding 函数；失败或为空返回 nil。
func embedText(embed EmbedFn, text string) []float64 {
	if embed == nil {
		return nil
	}
	vector, err := embed(text)
	if err != nil || len(vector) == 0 {
		return nil
	}
	return vector
}

// semanticKeyFromVector 把向量量化后与域一起哈希，取 16 位作为语义键。
func semanticKeyFromVector(embedding []float64, domain CacheDomain, prefixDims int) string {
	if len(embedding) == 0 {
		return ""
	}

	dims := prefixDims
	if dims <= 0 {
		dims = DefaultSemanticDims
	}
	if dims > len(embedding) {
		dims = len(embedding)
	}

	// 量化到 0..255 字节：(v+1)*127.5 把 [-1,1] 映射到 [0,255]。
	// 截断而不是报错：embedding 偶尔会略超出 [-1,1]，夹住即可。
	quantized := make([]byte, dims)
	for i := 0; i < dims; i++ {
		scaled := int((embedding[i] + 1) * 127.5)
		if scaled < 0 {
			scaled = 0
		}
		if scaled > 255 {
			scaled = 255
		}
		quantized[i] = byte(scaled)
	}

	material := append(quantized, []byte(canonical(domain))...)
	sum := sha256.Sum256(material)
	return hex.EncodeToString(sum[:])[:16]
}

// l1Entry 是 L1 缓存的一条记录。
type l1Entry struct {
	key       string
	expiresAt time.Time
	data      map[string]any
	// size 是该条目载荷的近似字节数（JSON 序列化长度），面板的"占用"用它。
	size int64
}

// SemanticCache 是三层语义缓存。
//
// 对应 cache.py:19 的 SemanticCache。三层职责：
//   - L1：进程内 LRU，最快但每副本各有一份
//   - L2：Redis 精确键，跨副本共享
//   - L3：Redis 语义键，跨模型复用（相近的问题命中同一答案）
type SemanticCache struct {
	L1Capacity   int
	L2TTL        time.Duration
	L3TTL        time.Duration
	SemanticDims int
	Keys         KeyPrefixer
	Now          func() time.Time
	// SemanticThreshold 是语义近邻命中的余弦阈值。<=0 用 DefaultSemanticThresh。
	SemanticThreshold float64
	// ConfigSource 在每次缓存操作时读取**当前**配置；为 nil 时用上面这些字段。
	//
	// 为什么要一个函数而不是几个 setter：配置存在 Postgres 里，管理员保存后
	// 下一轮请求就得按新值走（不能等进程重启）。注入函数让"读哪里"与
	// "缓存怎么用"解耦，也让单测可以塞一个会变的闭包。
	ConfigSource func() CacheConfig

	embed EmbedFn
	rdb   CacheRedis

	mu    sync.Mutex
	order *list.List
	items map[string]*list.Element
	// semanticIndex 是按缓存域分组的向量索引，用于"余弦 >= 阈值"的近邻命中。
	semanticIndex map[string][]semanticVector

	hitsL1      int64
	hitsL2      int64
	hitsL3      int64
	hitsSimilar int64
	misses      int64
	stores      int64
	evictions   int64
	expirations int64
}

// semanticIndexPerDomain 是单个缓存域保留的向量条数上限。
//
// 有上限而不是无限增长：阈值匹配是 O(n) 扫描，域内的历史向量越多，
// 单次请求的 CPU 越贵。256 条足够覆盖"同一段对话里反复问的几种问法"。
const semanticIndexPerDomain = 256

// semanticVector 是一条已写入语义缓存的向量记录。
type semanticVector struct {
	// key 是语义键（写入 Redis 时用的 16 位串），命中后按它取载荷。
	key string
	// vec 是完整向量（未量化），用于余弦比较。
	vec []float64
}

// NewSemanticCache 返回三层缓存。
//
// l2TTL <= 0 或 l3TTL <= 0 时用默认值（源实现直接抛错，这里选择纠正——
// 缓存过期时间配成 0 多半是笔误，让程序起不来不如用合理的默认）。
func NewSemanticCache(rdb CacheRedis, embed EmbedFn, keys KeyPrefixer, l2TTL, l3TTL time.Duration) *SemanticCache {
	if keys == nil {
		keys = DefaultKeyPrefix
	}
	if l2TTL <= 0 {
		l2TTL = DefaultL2TTLSeconds * time.Second
	}
	if l3TTL <= 0 {
		l3TTL = l2TTL
	}
	return &SemanticCache{
		L1Capacity:    DefaultL1Capacity,
		L2TTL:         l2TTL,
		L3TTL:         l3TTL,
		SemanticDims:  DefaultSemanticDims,
		Keys:          keys,
		embed:         embed,
		rdb:           rdb,
		order:         list.New(),
		items:         map[string]*list.Element{},
		semanticIndex: map[string][]semanticVector{},
	}
}

// effectiveConfig 返回本次操作该用的配置。
//
// 有 ConfigSource 就现读（这就是"改配置立刻生效"的实现），没有就用结构体字段
// ——单测与嵌入用法直接设字段，行为与历史实现一致。
func (c *SemanticCache) effectiveConfig() CacheConfig {
	if c.ConfigSource != nil {
		return c.ConfigSource().WithDefaults()
	}
	return CacheConfig{
		L1Capacity:        c.L1Capacity,
		L2TTL:             c.L2TTL,
		L3TTL:             c.L3TTL,
		SemanticThreshold: c.SemanticThreshold,
	}.WithDefaults()
}

// configSourceLabel 说明配置来源（面板展示用）。
func (c *SemanticCache) configSourceLabel() string {
	if c.ConfigSource != nil {
		return "settings"
	}
	return "defaults"
}

func (c *SemanticCache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Stats 返回命中统计。
//
// 保留 map 形态是因为 gateway 的 RouterStats 直接内嵌它；面向面板的结构化
// 统计用 Snapshot。
func (c *SemanticCache) Stats() map[string]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return map[string]int64{
		"l1": int64(c.hitsL1), "l2": int64(c.hitsL2), "l3": int64(c.hitsL3),
		"l3_similar": int64(c.hitsSimilar), "misses": int64(c.misses),
		"stores": int64(c.stores), "evictions": int64(c.evictions),
		"expirations": int64(c.expirations), "entries": int64(len(c.items)),
	}
}

// Snapshot 返回缓存层的真实统计快照（后台「缓存」面板的数据源）。
//
// 所有数字都当场数出来，不从任何外部组件拉——桌面版没有 Python 引擎，
// 面板上一格"从引擎取"的字段必然是空的。
func (c *SemanticCache) Snapshot() CacheSnapshot {
	cfg := c.effectiveConfig()

	c.mu.Lock()
	defer c.mu.Unlock()

	snap := CacheSnapshot{
		Enabled:              !cfg.Disabled,
		Config:               cfg,
		ConfigSource:         c.configSourceLabel(),
		SemanticActive:       c.embed != nil,
		L1Entries:            len(c.items),
		L1Hits:               c.hitsL1,
		L2Hits:               c.hitsL2,
		L3Hits:               c.hitsL3,
		SimilarHits:          c.hitsSimilar,
		Misses:               c.misses,
		Stores:               c.stores,
		Evictions:            c.evictions,
		Expirations:          c.expirations,
		SemanticIndexEntries: 0,
	}
	for _, element := range c.items {
		if entry, ok := element.Value.(*l1Entry); ok {
			snap.L1Bytes += entry.size
		}
	}
	for _, vectors := range c.semanticIndex {
		snap.SemanticIndexEntries += len(vectors)
	}
	return snap
}

// l1Get 读 L1，过期即删。
func (c *SemanticCache) l1Get(key string) map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()

	element, ok := c.items[key]
	if !ok {
		return nil
	}
	entry := element.Value.(*l1Entry)
	if !c.now().Before(entry.expiresAt) {
		c.order.Remove(element)
		delete(c.items, key)
		c.expirations++
		return nil
	}
	c.order.MoveToFront(element)
	return entry.data
}

// l1Set 写 L1，超出容量时淘汰最久未用的。
//
// 容量与 TTL 来自**本次操作**的配置：管理员把 l1Capacity 调小后，下一次写入
// 就会立刻按新上限收敛（不需要重启，也不需要清空已有条目）。
func (c *SemanticCache) l1Set(cfg CacheConfig, key string, data map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()

	cachedAt := c.now()
	if raw, ok := data["cached_at"]; ok {
		if parsed, ok := raw.(float64); ok {
			cachedAt = time.Unix(int64(parsed), int64((parsed-float64(int64(parsed)))*1e9))
		}
	}
	expiresAt := cachedAt.Add(cfg.L2TTL)
	if !c.now().Before(expiresAt) {
		return
	}
	size := int64(len(canonical(data)))

	if element, ok := c.items[key]; ok {
		entry := element.Value.(*l1Entry)
		entry.data = data
		entry.expiresAt = expiresAt
		entry.size = size
		c.order.MoveToFront(element)
	} else {
		entry := &l1Entry{key: key, expiresAt: expiresAt, data: data, size: size}
		c.items[key] = c.order.PushFront(entry)
	}

	capacity := cfg.L1Capacity
	for c.order.Len() > capacity {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		c.order.Remove(oldest)
		delete(c.items, oldest.Value.(*l1Entry).key)
		c.evictions++
	}
}

func (c *SemanticCache) l1Delete(key string) int {
	c.mu.Lock()
	defer c.mu.Unlock()

	element, ok := c.items[key]
	if !ok {
		return 0
	}
	c.order.Remove(element)
	delete(c.items, key)
	return 1
}

// cacheLayer 标识命中的是哪一层（面板要分层展示）。
type cacheLayer int

const (
	cacheLayerL1 cacheLayer = iota
	cacheLayerL2
	cacheLayerL3
	cacheLayerSimilar
)

// countHit 累加一次命中计数。
func (c *SemanticCache) countHit(layer cacheLayer) {
	c.mu.Lock()
	switch layer {
	case cacheLayerL1:
		c.hitsL1++
	case cacheLayerL2:
		c.hitsL2++
	case cacheLayerL3:
		c.hitsL3++
	case cacheLayerSimilar:
		c.hitsSimilar++
	}
	c.mu.Unlock()
}

// encode 把响应序列化成缓存载荷。
//
// 对应 _encode。带上 cached_at 让 L1 能判断过期。
func (c *SemanticCache) encode(response ChatResponse, semanticKey string) map[string]any {
	data := map[string]any{
		"content":            response.Content,
		"reasoning_content":  response.ReasoningContent,
		"finish_reason":      response.FinishReason,
		"input_tokens":       response.InputTokens,
		"output_tokens":      response.OutputTokens,
		"cached_tokens":      response.CachedTokens,
		"cache_write_tokens": response.CacheWriteTokens,
		"cached_at":          float64(c.now().Unix()),
	}
	if len(response.ToolCalls) > 0 {
		data["tool_calls"] = canonical(response.ToolCalls)
	}
	if semanticKey != "" {
		data["semantic_key"] = semanticKey
	}
	return data
}

// decode 把缓存载荷还原成响应。
func (c *SemanticCache) decode(data map[string]any, model string) ChatResponse {
	response := ChatResponse{Model: model}
	if text, ok := data["content"].(string); ok {
		response.Content = text
	}
	if text, ok := data["reasoning_content"].(string); ok {
		response.ReasoningContent = text
	}
	if text, ok := data["finish_reason"].(string); ok {
		response.FinishReason = text
	}
	if value, ok := data["input_tokens"].(float64); ok {
		response.InputTokens = int(value)
	}
	if value, ok := data["output_tokens"].(float64); ok {
		response.OutputTokens = int(value)
	}
	if value, ok := data["cached_tokens"].(float64); ok {
		response.CachedTokens = int(value)
	}
	return response
}

// redisGet 读一条 Redis 载荷；不存在/解析失败返回 nil。
func (c *SemanticCache) redisGet(key string) map[string]any {
	if c.rdb == nil {
		return nil
	}
	raw, err := c.rdb.Get(ctxBackground(), key).Result()
	if err != nil || raw == "" {
		return nil
	}
	return jsonObject(raw)
}

// Lookup 依次查 L1 → L2 → L3。
//
// 对应 lookup。四个提前退出：
//   - 缓存总开关关着（配置 Disabled=true）
//   - 域不可用（未显式允许共享）
//   - 带 tools（工具定义会变化，缓存命中的风险太大）
//   - 域允许但语义向量算不出来（不影响精确命中）
//
// 语义层有两条路：哈希键（向量完全一致）与近邻（余弦 >= semanticThreshold）。
// 后者让「相似度阈值」这个配置真的有可观测效果——阈值调高，近邻命中减少。
func (c *SemanticCache) Lookup(tenantID, model string, messages []ChatMessage, tools []map[string]any, temperature float64, opts CacheOptions) *ChatResponse {
	cfg := c.effectiveConfig()
	domain := MakeDomain(tenantID, model, messages, tools, temperature, opts)
	if cfg.Disabled || !domain.Enabled() || len(tools) > 0 {
		return nil
	}

	exact := ExactCacheKey(domain)
	if data := c.l1Get(exact); data != nil {
		c.countHit(cacheLayerL1)
		response := c.decode(data, model)
		return &response
	}

	if data := c.redisGet(c.Keys(CacheKeyPrefix + exact)); data != nil {
		c.l1Set(cfg, exact, data)
		c.countHit(cacheLayerL2)
		response := c.decode(data, model)
		return &response
	}

	// 语义层：一次 embedding 同时拿哈希键与向量，别为了两条路算两遍。
	// 没有 Redis 时载荷无从取，直接跳过（否则会白算 embedding、还会误删索引）。
	if c.rdb != nil {
		semantic, vector := c.semanticProbe(messages, domain)
		if semantic != "" {
			if data := c.redisGet(c.Keys(SemanticKeyPrefix + semantic)); data != nil {
				c.l1Set(cfg, exact, data)
				c.countHit(cacheLayerL3)
				response := c.decode(data, model)
				return &response
			}
		}
		if similar := c.similarSemanticKey(cfg, domain, vector); similar != "" {
			if data := c.redisGet(c.Keys(SemanticKeyPrefix + similar)); data != nil {
				c.l1Set(cfg, exact, data)
				c.countHit(cacheLayerSimilar)
				response := c.decode(data, model)
				return &response
			}
			// 载荷已过期/被清掉：把索引里的死条目摘掉，下次别再白扫一遍。
			c.forgetSemantic(domain, similar)
		}
	}

	c.mu.Lock()
	c.misses++
	c.mu.Unlock()
	return nil
}

// Store 写入三层缓存。
//
// 对应 store。三处跳过：缓存总开关关着、带 tools 的请求、返回里有工具调用的响应。
// 后者会让下次请求直接拿到一个「我要调工具」的缓存结果，而工具其实从没被调过。
func (c *SemanticCache) Store(tenantID, model string, messages []ChatMessage, tools []map[string]any, temperature float64, response ChatResponse, opts CacheOptions) {
	cfg := c.effectiveConfig()
	domain := MakeDomain(tenantID, model, messages, tools, temperature, opts)
	if cfg.Disabled || !domain.Enabled() || len(tools) > 0 ||
		response.HasToolCalls() || response.FinishReason == "tool_calls" {
		return
	}

	exact := ExactCacheKey(domain)
	semantic, vector := c.semanticProbe(messages, domain)
	data := c.encode(response, semantic)

	c.l1Set(cfg, exact, data)
	c.mu.Lock()
	c.stores++
	c.mu.Unlock()

	if c.rdb == nil {
		return
	}
	payload, err := json.Marshal(data)
	if err != nil {
		slog.Warn("semantic cache: encode failed", "err", err)
		return
	}
	if err := c.rdb.Set(ctxBackground(), c.Keys(CacheKeyPrefix+exact), string(payload), cfg.L2TTL).Err(); err != nil {
		slog.Warn("semantic cache: L2 set failed", "err", err)
	}
	if semantic != "" {
		if err := c.rdb.Set(ctxBackground(), c.Keys(SemanticKeyPrefix+semantic), string(payload), cfg.L3TTL).Err(); err != nil {
			slog.Warn("semantic cache: L3 set failed", "err", err)
		}
		c.rememberSemantic(domain, semantic, vector)
	}
}

// Delete 删除三层缓存，返回删除条数。
//
// 对应 delete。语义键算不出来时，从 L2 的载荷里取回存着的 semantic_key——
// 否则删了精确条目、语义条目还在，下次会通过 L3 命中同一份旧答案。
func (c *SemanticCache) Delete(tenantID, model string, messages []ChatMessage, tools []map[string]any, temperature float64, opts CacheOptions) int {
	if c.effectiveConfig().Disabled {
		return 0
	}
	domain := MakeDomain(tenantID, model, messages, tools, temperature, opts)
	if !domain.Enabled() {
		return 0
	}

	exact := ExactCacheKey(domain)
	exactKey := c.Keys(CacheKeyPrefix + exact)
	semantic, _ := c.semanticProbe(messages, domain)

	removed := c.l1Delete(exact)

	if c.rdb != nil {
		if semantic == "" {
			if data := c.redisGet(exactKey); data != nil {
				if candidate, ok := data["semantic_key"].(string); ok {
					semantic = candidate
				}
			}
		}
		if count, err := c.rdb.Del(ctxBackground(), exactKey).Result(); err == nil {
			removed += int(count)
		}
		if semantic != "" {
			if count, err := c.rdb.Del(ctxBackground(), c.Keys(SemanticKeyPrefix+semantic)).Result(); err == nil {
				removed += int(count)
			}
			c.forgetSemantic(domain, semantic)
		}
	}
	return removed
}

// semanticProbe 一次 embedding 同时算出语义哈希键与原始向量。
//
// 返回的键可能为空（文本太短/多模态/embedding 失败），此时向量也为 nil。
func (c *SemanticCache) semanticProbe(messages []ChatMessage, domain CacheDomain) (string, []float64) {
	text, ok := semanticText(messages)
	if !ok {
		return "", nil
	}
	vector := embedText(c.embed, text)
	if len(vector) == 0 {
		return "", nil
	}
	key := semanticKeyFromVector(vector, domain, c.SemanticDims)
	return key, vector
}

// semanticBucketDigest 是近邻检索的桶标识：缓存域里**去掉上下文摘要**的部分。
//
// 为什么要去掉 context_digest：它是整段消息的哈希，差一个字就不同，而语义层
// 要解决的恰恰是"话不同但意思相近"。留着它，同一个桶里永远只有一条记录，
// 阈值再调也不会命中——那正是"相似度阈值没效果"的根因之一。
//
// 其余维度（租户/用户/model/温度/工具/血缘/响应格式）全部保留：跨这些维度
// 复用回答是串味，不是优化。
func semanticBucketDigest(domain CacheDomain) string {
	scoped := domain
	scoped.ContextDigest = ""
	return DomainDigest(scoped)
}

// rememberSemantic 把向量记进进程内索引（按近邻桶分组）。
func (c *SemanticCache) rememberSemantic(domain CacheDomain, key string, vector []float64) {
	if key == "" || len(vector) == 0 {
		return
	}
	digest := semanticBucketDigest(domain)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.semanticIndex == nil {
		c.semanticIndex = map[string][]semanticVector{}
	}
	vectors := c.semanticIndex[digest]
	for i := range vectors {
		if vectors[i].key == key {
			vectors[i].vec = vector
			c.semanticIndex[digest] = vectors
			return
		}
	}
	vectors = append(vectors, semanticVector{key: key, vec: vector})
	if len(vectors) > semanticIndexPerDomain {
		vectors = vectors[len(vectors)-semanticIndexPerDomain:]
	}
	c.semanticIndex[digest] = vectors
}

// forgetSemantic 从索引里摘掉一条（载荷已失效）。
func (c *SemanticCache) forgetSemantic(domain CacheDomain, key string) {
	digest := semanticBucketDigest(domain)

	c.mu.Lock()
	defer c.mu.Unlock()
	vectors := c.semanticIndex[digest]
	kept := vectors[:0]
	for _, entry := range vectors {
		if entry.key != key {
			kept = append(kept, entry)
		}
	}
	if len(kept) == 0 {
		delete(c.semanticIndex, digest)
		return
	}
	c.semanticIndex[digest] = kept
}

// similarSemanticKey 在同一近邻桶的向量里找余弦最相似、且不低于阈值的条目。
//
// 返回空串表示没有近邻命中。阈值来自当前配置，所以它是真正的"相似度阈值"：
// 调到 1.0 就只剩完全一致的向量（等于退回哈希键），调低就更容易复用相近问法。
func (c *SemanticCache) similarSemanticKey(cfg CacheConfig, domain CacheDomain, vector []float64) string {
	if len(vector) == 0 || cfg.SemanticThreshold <= 0 {
		return ""
	}
	digest := semanticBucketDigest(domain)

	c.mu.Lock()
	vectors := c.semanticIndex[digest]
	candidates := make([]semanticVector, len(vectors))
	copy(candidates, vectors)
	c.mu.Unlock()

	best := 0.0
	bestKey := ""
	for _, candidate := range candidates {
		score := cosineSimilarity(vector, candidate.vec)
		if score >= cfg.SemanticThreshold && score > best {
			best = score
			bestKey = candidate.key
		}
	}
	return bestKey
}

// cosineSimilarity 计算两个向量的余弦相似度；任一为空或长度不一致时返回 0。
func cosineSimilarity(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		dot += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

// jsonObject 把 JSON 文本解析成对象；失败返回 nil。
func jsonObject(raw string) map[string]any {
	var data map[string]any
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return nil
	}
	return data
}

// DescribeCacheDomain 生成人类可读的域摘要，用于诊断「为什么没命中」。
func DescribeCacheDomain(domain CacheDomain) string {
	var missing []string
	if domain.Private {
		missing = append(missing, "private=true（必须显式设为 false 才允许共享）")
	}
	if domain.Tenant == "" || domain.Tenant == "0" {
		missing = append(missing, "tenant 为空")
	}
	if domain.User == "" {
		missing = append(missing, "user 为空")
	}
	if domain.PolicyDigest == "" {
		missing = append(missing, "policy_digest 为空")
	}
	if domain.ModelLineage == "" {
		missing = append(missing, "model_lineage 为空")
	}
	if domain.Model == "" {
		missing = append(missing, "model 为空")
	}
	if len(missing) == 0 {
		return "缓存域已启用"
	}
	return fmt.Sprintf("缓存域未启用：%s", strings.Join(missing, "；"))
}
