package gateway

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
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
	if embed == nil {
		return ""
	}
	for _, message := range messages {
		if message.Text() == "" && message.Content != nil {
			// 有多模态内容，跳过语义缓存。
			return ""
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
		return ""
	}

	embedding, err := embed(text)
	if err != nil || len(embedding) == 0 {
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

	embed EmbedFn
	rdb   CacheRedis

	mu    sync.Mutex
	order *list.List
	items map[string]*list.Element

	hitsL1 int64
	hitsL2 int64
	hitsL3 int64
	misses int64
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
		L1Capacity:   DefaultL1Capacity,
		L2TTL:        l2TTL,
		L3TTL:        l3TTL,
		SemanticDims: DefaultSemanticDims,
		Keys:         keys,
		embed:        embed,
		rdb:          rdb,
		order:        list.New(),
		items:        map[string]*list.Element{},
	}
}

func (c *SemanticCache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Stats 返回命中统计。
func (c *SemanticCache) Stats() map[string]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return map[string]int64{
		"l1": int64(c.hitsL1), "l2": int64(c.hitsL2), "l3": int64(c.hitsL3), "misses": int64(c.misses),
	}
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
		return nil
	}
	c.order.MoveToFront(element)
	return entry.data
}

// l1Set 写 L1，超出容量时淘汰最久未用的。
func (c *SemanticCache) l1Set(key string, data map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()

	cachedAt := c.now()
	if raw, ok := data["cached_at"]; ok {
		if parsed, ok := raw.(float64); ok {
			cachedAt = time.Unix(int64(parsed), int64((parsed-float64(int64(parsed)))*1e9))
		}
	}
	expiresAt := cachedAt.Add(c.L2TTL)
	if !c.now().Before(expiresAt) {
		return
	}

	if element, ok := c.items[key]; ok {
		element.Value.(*l1Entry).data = data
		element.Value.(*l1Entry).expiresAt = expiresAt
		c.order.MoveToFront(element)
		return
	}

	entry := &l1Entry{key: key, expiresAt: expiresAt, data: data}
	c.items[key] = c.order.PushFront(entry)

	for c.order.Len() > c.L1Capacity {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		c.order.Remove(oldest)
		delete(c.items, oldest.Value.(*l1Entry).key)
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

// Lookup 依次查 L1 → L2 → L3。
//
// 对应 lookup。三个提前退出：
//   - 域不可用（未显式允许共享）
//   - 带 tools（工具定义会变化，缓存命中的风险太大）
//   - 域允许但语义键算不出来（不影响精确命中）
func (c *SemanticCache) Lookup(tenantID, model string, messages []ChatMessage, tools []map[string]any, temperature float64, opts CacheOptions) *ChatResponse {
	domain := MakeDomain(tenantID, model, messages, tools, temperature, opts)
	if !domain.Enabled() || len(tools) > 0 {
		return nil
	}

	exact := ExactCacheKey(domain)
	if data := c.l1Get(exact); data != nil {
		c.mu.Lock()
		c.hitsL1++
		c.mu.Unlock()
		response := c.decode(data, model)
		return &response
	}

	if c.rdb != nil {
		raw, err := c.rdb.Get(ctxBackground(), c.Keys(CacheKeyPrefix+exact)).Result()
		if err == nil && raw != "" {
			if data := jsonObject(raw); data != nil {
				c.l1Set(exact, data)
				c.mu.Lock()
				c.hitsL2++
				c.mu.Unlock()
				response := c.decode(data, model)
				return &response
			}
		}
	}

	if semantic := SemanticCacheKey(messages, domain, c.embed, c.SemanticDims); semantic != "" && c.rdb != nil {
		raw, err := c.rdb.Get(ctxBackground(), c.Keys(SemanticKeyPrefix+semantic)).Result()
		if err == nil && raw != "" {
			if data := jsonObject(raw); data != nil {
				c.l1Set(exact, data)
				c.mu.Lock()
				c.hitsL3++
				c.mu.Unlock()
				response := c.decode(data, model)
				return &response
			}
		}
	}

	c.mu.Lock()
	c.misses++
	c.mu.Unlock()
	return nil
}

// Store 写入三层缓存。
//
// 对应 store。两处跳过：带 tools 的请求、返回里有工具调用的响应。
// 后者会让下次请求直接拿到一个「我要调工具」的缓存结果，而工具其实从没被调过。
func (c *SemanticCache) Store(tenantID, model string, messages []ChatMessage, tools []map[string]any, temperature float64, response ChatResponse, opts CacheOptions) {
	domain := MakeDomain(tenantID, model, messages, tools, temperature, opts)
	if !domain.Enabled() || len(tools) > 0 || response.HasToolCalls() || response.FinishReason == "tool_calls" {
		return
	}

	exact := ExactCacheKey(domain)
	semantic := SemanticCacheKey(messages, domain, c.embed, c.SemanticDims)
	data := c.encode(response, semantic)

	c.l1Set(exact, data)

	if c.rdb == nil {
		return
	}
	payload, err := json.Marshal(data)
	if err != nil {
		slog.Warn("semantic cache: encode failed", "err", err)
		return
	}
	if err := c.rdb.Set(ctxBackground(), c.Keys(CacheKeyPrefix+exact), string(payload), c.L2TTL).Err(); err != nil {
		slog.Warn("semantic cache: L2 set failed", "err", err)
	}
	if semantic != "" {
		if err := c.rdb.Set(ctxBackground(), c.Keys(SemanticKeyPrefix+semantic), string(payload), c.L3TTL).Err(); err != nil {
			slog.Warn("semantic cache: L3 set failed", "err", err)
		}
	}
}

// Delete 删除三层缓存，返回删除条数。
//
// 对应 delete。语义键算不出来时，从 L2 的载荷里取回存着的 semantic_key——
// 否则删了精确条目、语义条目还在，下次会通过 L3 命中同一份旧答案。
func (c *SemanticCache) Delete(tenantID, model string, messages []ChatMessage, tools []map[string]any, temperature float64, opts CacheOptions) int {
	domain := MakeDomain(tenantID, model, messages, tools, temperature, opts)
	if !domain.Enabled() {
		return 0
	}

	exact := ExactCacheKey(domain)
	exactKey := c.Keys(CacheKeyPrefix + exact)
	semantic := SemanticCacheKey(messages, domain, c.embed, c.SemanticDims)

	removed := c.l1Delete(exact)

	if c.rdb != nil {
		if semantic == "" {
			if raw, err := c.rdb.Get(ctxBackground(), exactKey).Result(); err == nil && raw != "" {
				if data := jsonObject(raw); data != nil {
					if candidate, ok := data["semantic_key"].(string); ok {
						semantic = candidate
					}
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
		}
	}
	return removed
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
