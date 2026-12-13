package api

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
	"github.com/redis/go-redis/v9"
)

// 后台「系统配置 → 缓存配置」的落点与读端。
//
// 为什么要有这个文件：配置从前端保存到 `system_settings`（category="cache"，
// 键名与前端表单一致：l1Capacity / l2Ttl / semanticThreshold / prefetchEnabled），
// 但历史实现里 **Go 侧没有任何代码读它** —— 保存成功、库里也有值，缓存层却
// 一直按内置默认跑，用户看到的就是"设置了但没有任何效果"。
//
// 接法：`gateway.SemanticCache.ConfigSource` 每次缓存操作回调 currentCacheConfig，
// 于是"保存 → 下一次请求就用新值"，不需要重启、也不需要订阅失效消息。

const (
	// settingsCategoryCache 是 system_settings 里的分类名（与前端 saveConfig('cache') 一致）。
	settingsCategoryCache = "cache"
	// cacheConfigReadTimeout 限制单次读配置的耗时。读配置在每请求热路径上，
	// 库卡住时宁可退回默认值，也不能把对话请求拖死。
	cacheConfigReadTimeout = 800 * time.Millisecond
	// desktopCacheTenantID 是桌面版没有租户上下文时使用的固定租户。
	desktopCacheTenantID = 1
	// desktopCacheUser 是桌面单用户场景下的缓存身份维度。
	desktopCacheUser = "desktop-local"
)

// 配置键名（与前端 CacheConfig 字段一一对应）。
const (
	cacheKeyEnabled           = "enabled"
	cacheKeyL1Capacity        = "l1Capacity"
	cacheKeyL2TTL             = "l2Ttl"
	cacheKeyL3TTL             = "l3Ttl"
	cacheKeySemanticThreshold = "semanticThreshold"
)

// cacheSettingsReader 读 category="cache" 的配置；测试可替换成假读取函数。
var cacheSettingsReader = readCacheSettingsFromStore

// readCacheSettingsFromStore 从库读缓存配置。
//
// 缓存配置里没有敏感键（不含 password/secret/token 之类），所以解密不参与；
// `settings.New` 的 appSecret 只为兼容 Store 的构造签名。
func readCacheSettingsFromStore(ctx context.Context, appSecret string) (map[string]interface{}, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	readCtx, cancel := context.WithTimeout(ctx, cacheConfigReadTimeout)
	defer cancel()
	return settings.New(db.Pool, appSecret).LoadConfig(readCtx, settingsCategoryCache)
}

// cacheConfigFromValues 把后台配置映射成缓存层参数。
//
// 缺省与非法值一律回落到内置默认（缓存是旁路，配置写错不该让请求失败）：
//
//	l1Capacity         1..100000，默认 2048
//	l2Ttl              秒，默认 3600
//	l3Ttl              秒，缺省跟随 l2Ttl
//	semanticThreshold  (0,1]，默认 0.95
//	enabled            缺省 true（表单里没有这一项时等价于"开"）
func cacheConfigFromValues(raw map[string]interface{}) gateway.CacheConfig {
	cfg := gateway.DefaultCacheConfig()
	if len(raw) == 0 {
		return cfg
	}

	if value, ok := raw[cacheKeyEnabled]; ok {
		if parsed, ok := boolFromValue(value); ok {
			cfg.Disabled = !parsed
		}
	}
	if capacity, ok := intFromSettings(raw[cacheKeyL1Capacity]); ok {
		cfg.L1Capacity = capacity
	}
	if seconds, ok := intFromSettings(raw[cacheKeyL2TTL]); ok {
		cfg.L2TTL = time.Duration(seconds) * time.Second
		// 没有单独配 L3 时跟随 L2（与历史实现"l3 缺省等于 l2"一致）。
		cfg.L3TTL = cfg.L2TTL
	}
	if seconds, ok := intFromSettings(raw[cacheKeyL3TTL]); ok {
		cfg.L3TTL = time.Duration(seconds) * time.Second
	}
	if threshold, ok := floatFromSettings(raw[cacheKeySemanticThreshold]); ok {
		cfg.SemanticThreshold = threshold
	}
	return cfg.WithDefaults()
}

// boolFromValue 解析布尔值（兼容 JSON true 与 "true"/1 这类字符串形式）。
func boolFromValue(value interface{}) (bool, bool) {
	switch typed := value.(type) {
	case bool:
		return typed, true
	case float64:
		return typed != 0, true
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "true", "1", "yes", "on":
			return true, true
		case "false", "0", "no", "off":
			return false, true
		}
	}
	return false, false
}

// intFromSettings 解析整数（兼容 float64 与数字字符串）。
func intFromSettings(value interface{}) (int, bool) {
	switch typed := value.(type) {
	case float64:
		if typed == 0 {
			return 0, false
		}
		return int(typed), true
	case int:
		if typed == 0 {
			return 0, false
		}
		return typed, true
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil || parsed == 0 {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}

// floatFromSettings 解析浮点（兼容 float64、int 与数字字符串）。
func floatFromSettings(value interface{}) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err != nil {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}

// currentCacheConfig 返回"现在生效"的缓存配置。
//
// 每次缓存操作都会调一次（见 gateway.SemanticCache.ConfigSource）：这样管理员
// 在「系统配置 → 缓存配置」点保存后，下一个请求就按新参数工作。
func currentCacheConfig(appSecret string) gateway.CacheConfig {
	raw, err := cacheSettingsReader(context.Background(), appSecret)
	if err != nil {
		// 库读不到就用默认值：缓存宁可退回出厂参数，也不能让请求失败。
		// 用 Debug 级别，避免每请求刷一条 Warn。
		slog.Debug("cache config: settings unavailable, using defaults", "error", err)
		return gateway.DefaultCacheConfig()
	}
	return cacheConfigFromValues(raw)
}

// liveCacheRedis 每次调用都取当前 db.Redis。
//
// 不能把接口值固定下来：Redis 客户端可能在编排器之后才建好，「系统配置 → Redis」
// 还会热切换实例。固定值会把这两件事都变成"缓存悄悄不工作"。
type liveCacheRedis struct{}

func (liveCacheRedis) Get(ctx context.Context, key string) *redis.StringCmd {
	if db.Redis == nil {
		cmd := redis.NewStringCmd(ctx)
		cmd.SetErr(redis.Nil)
		return cmd
	}
	return db.Redis.Get(ctx, key)
}

func (liveCacheRedis) Set(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.StatusCmd {
	if db.Redis == nil {
		cmd := redis.NewStatusCmd(ctx)
		cmd.SetErr(redis.Nil)
		return cmd
	}
	return db.Redis.Set(ctx, key, value, expiration)
}

func (liveCacheRedis) Del(ctx context.Context, keys ...string) *redis.IntCmd {
	if db.Redis == nil {
		cmd := redis.NewIntCmd(ctx)
		cmd.SetVal(0)
		return cmd
	}
	return db.Redis.Del(ctx, keys...)
}

// sharedCacheState 持有进程内唯一的语义缓存。
//
// 为什么是单例：面板统计（命中/条目/淘汰）挂在缓存对象上，而编排器会因
// "换 key / 改端点"被重建——统计不能跟着重建一起清零。
type sharedCacheState struct {
	mu     sync.Mutex
	cache  *gateway.SemanticCache
	secret string
}

var sharedCache sharedCacheState

// sharedSemanticCache 返回进程内语义缓存（首次调用时创建）。
func sharedSemanticCache(appSecret string) *gateway.SemanticCache {
	sharedCache.mu.Lock()
	defer sharedCache.mu.Unlock()
	if sharedCache.cache != nil {
		return sharedCache.cache
	}
	cache := gateway.NewSemanticCache(liveCacheRedis{}, nil, db.RedisKey, 0, 0)
	// 配置现读现用（见 currentCacheConfig 的说明）。
	cache.ConfigSource = func() gateway.CacheConfig { return currentCacheConfig(appSecret) }
	sharedCache.cache = cache
	sharedCache.secret = appSecret
	slog.Info("semantic cache ready", "category", settingsCategoryCache,
		"keys", "l1Capacity/l2Ttl/semanticThreshold")
	return cache
}

// currentSemanticCache 返回已创建的缓存；没有时返回 nil（面板据此报"未就绪"）。
func currentSemanticCache() *gateway.SemanticCache {
	sharedCache.mu.Lock()
	defer sharedCache.mu.Unlock()
	return sharedCache.cache
}

// resetSharedSemanticCacheForTest 丢掉进程内缓存（测试用）。
func resetSharedSemanticCacheForTest() {
	sharedCache.mu.Lock()
	sharedCache.cache = nil
	sharedCache.secret = ""
	sharedCache.mu.Unlock()
}

// attachSemanticCache 把 Go 侧缓存接到编排器上。
//
// 这一行是"缓存到底有没有在工作"的开关：`gateway.Orchestrator.Chat` 只在
// Cache 与 CacheIdentity 都非空时才查/写缓存。抽成函数是为了让单测能直接验它，
// 而不是必须起一个完整编排器。
func attachSemanticCache(orchestrator *gateway.Orchestrator, appSecret string) *gateway.Orchestrator {
	if orchestrator == nil {
		return nil
	}
	orchestrator.Cache = sharedSemanticCache(appSecret)
	orchestrator.CacheIdentity = localCacheIdentity
	return orchestrator
}

// localCacheIdentity 给桌面版一个确定的缓存身份。
//
// gateway.Orchestrator 只在 CacheIdentity 返回 "非 private + 租户非 0 + 用户非空"
// 时才查缓存；没有它，缓存对象挂在编排器上也一次都不会被调用。
//
// 规则：
//   - 请求显式声明 private=true → 不缓存（尊重调用方）
//   - 请求显式声明 private=false → 按共享处理
//   - 没声明时：桌面/单用户模式用固定身份；团队模式（多人共用租户）按 private
//     处理 —— 那里拿不到用户身份，跨用户复用回答是数据泄漏而不是优化。
func localCacheIdentity(tenantID int64, private *bool) (int64, string, bool) {
	if private != nil && *private {
		return tenantID, "", true
	}
	if private == nil && serviceModeEnabled.Load() {
		return tenantID, "", true
	}
	if tenantID == 0 {
		tenantID = desktopCacheTenantID
	}
	return tenantID, desktopCacheUser, false
}
