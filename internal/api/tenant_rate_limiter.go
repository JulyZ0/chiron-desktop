package api

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const tenantBucketLua = `
local key = KEYS[1]
local capacity = tonumber(ARGV[1])
local refill = tonumber(ARGV[2])
local now = tonumber(ARGV[3])
local req = tonumber(ARGV[4])

local data = redis.call("HMGET", key, "tokens", "ts")
local tokens = tonumber(data[1])
local ts = tonumber(data[2])
if tokens == nil then
  tokens = capacity
  ts = now
end

local elapsed = math.max(0, now - ts)
tokens = math.min(capacity, tokens + elapsed * refill)

local allowed = 0
if tokens >= req then
  tokens = tokens - req
  allowed = 1
end

redis.call("HMSET", key, "tokens", tostring(tokens), "ts", tostring(now))
redis.call("EXPIRE", key, 300)
return tostring(allowed)
`

// TenantRateLimiter 是按租户 + 资源维度的令牌桶限流器。
//
// **限流状态全部在 Redis 里**（见文件顶部的 Lua 脚本），进程内不保留任何
// 桶。所以这个结构体只是一个「配置 + Redis 句柄」的载体，本身无状态。
//
// 早先的实现有 `mu` / `tokens` / `tokenBucketLocal` 三个字段做进程内
// 令牌桶，改成 Redis Lua 后它们就成了残留——第 225 轮由
// `golangci-lint --enable=unused` 发现并删除。
type TenantRateLimiter struct {
	rdb          db.RedisClient
	maxBurst     int
	refillPerSec float64
}

func NewTenantRateLimiter(rdb db.RedisClient, maxQPS, burst int) *TenantRateLimiter {
	return &TenantRateLimiter{
		rdb:          rdb,
		maxBurst:     burst,
		refillPerSec: float64(maxQPS),
	}
}

func (rl *TenantRateLimiter) Allow(ctx context.Context, resource, tenantID string) (bool, float64) {
	if rl.rdb == nil {
		return false, 1
	}
	if tenantID == "" {
		return false, 1
	}

	key := fmt.Sprintf("tenantbucket:%s:%s", resource, tenantID)
	now := float64(time.Now().UnixMicro()) / 1e6

	result, err := rl.rdb.Eval(ctx, tenantBucketLua,
		[]string{key},
		rl.maxBurst, rl.refillPerSec, now, 1.0).Text()
	if err != nil {
		slog.Error("tenant rate limit Redis eval failed (fail-close)",
			"error", err, "tenant", tenantID, "resource", resource)
		return false, 1
	}
	if result == "1" {
		return true, 0
	}
	return false, 1
}

func (rl *TenantRateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil || claims.TenantID == 0 {
			Unauthorized(w, ErrAuthRequired)
			return
		}
		tenantID := claims.TenantID
		resource := extractResource(r.URL.Path)

		allowed, retryAfter := rl.Allow(r.Context(), resource, tenantStr(tenantID))
		if !allowed {
			slog.Warn("tenant rate limit exceeded",
				"resource", resource, "tenant", tenantID, "retry_after", retryAfter)
			TooManyRequestsAfterSeconds(w, int(math.Ceil(retryAfter)))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func extractResource(path string) string {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return "unknown"
	}
	parts := strings.SplitN(trimmed, "/", 4)
	if len(parts) >= 2 {
		resource := parts[1]
		if len(parts) >= 3 {
			action := parts[2]
			if action == "query" || action == "build" || action == "test" {
				return resource + "_" + action
			}
		}
		return resource
	}
	return "unknown"
}
