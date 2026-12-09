package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

type DistributedRateLimiter struct {
	rdb db.RedisClient

	globalRPM atomic.Int64
	tenantRPM atomic.Int64
	userRPM   atomic.Int64
}

func NewDistributedRateLimiter(rdb db.RedisClient, globalRPM, tenantRPM, userRPM int) *DistributedRateLimiter {
	if globalRPM <= 0 {
		globalRPM = 1000
	}
	if tenantRPM <= 0 {
		tenantRPM = 100
	}
	if userRPM <= 0 {
		userRPM = 30
	}
	l := &DistributedRateLimiter{rdb: rdb}
	l.globalRPM.Store(int64(globalRPM))
	l.tenantRPM.Store(int64(tenantRPM))
	l.userRPM.Store(int64(userRPM))
	return l
}

func (l *DistributedRateLimiter) Configure(globalRPM, tenantRPM, userRPM int) {
	if globalRPM > 0 {
		l.globalRPM.Store(int64(globalRPM))
	}
	if tenantRPM > 0 {
		l.tenantRPM.Store(int64(tenantRPM))
	}
	if userRPM > 0 {
		l.userRPM.Store(int64(userRPM))
	}
}

const rateLimitLua = `
local function refill(key, rate_str, cap_str)
    if key == "" then return true end
    local rate = tonumber(rate_str)
    local cap = tonumber(cap_str)
    if rate <= 0 or cap <= 0 then return true end
    local t = redis.call("TIME")
    local now = tonumber(t[1]) + tonumber(t[2]) / 1000000
    local cur = cap
    local last = now
    local st = redis.call("HMGET", key, "v", "t")
    if st[1] then
        cur = tonumber(st[1])
        last = tonumber(st[2])
        if not last then last = now end
    end
    cur = cur + (now - last) * rate
    if cur > cap then cur = cap end
    if cur < 1 then return false end
    redis.call("HSET", key, "v", cur - 1, "t", now)
    redis.call("EXPIRE", key, ARGV[7])
    return true
end
if not refill(KEYS[1], ARGV[1], ARGV[2]) then return "global" end
if not refill(KEYS[2], ARGV[3], ARGV[4]) then return "tenant" end
if not refill(KEYS[3], ARGV[5], ARGV[6]) then return "user" end
return "ok"
`

const rateLimitHashTag = "{ratelimit}"

func rateLimitKeys(tenantID, userID string) (string, string, string) {
	globalKey := db.RedisKey("ratelimit:" + rateLimitHashTag + ":global")
	tenantKey := db.RedisKey("ratelimit:" + rateLimitHashTag + ":tenant:" + tenantID)
	userKey := ""
	if userID != "" {
		userKey = db.RedisKey("ratelimit:" + rateLimitHashTag + ":user:" + userID)
	}
	return globalKey, tenantKey, userKey
}

func rpmRateArgs(rpm int64) (string, string) {
	if rpm <= 0 {
		return "0", "0"
	}
	return strconv.FormatFloat(float64(rpm)/60.0, 'f', -1, 64),
		strconv.FormatFloat(float64(rpm), 'f', -1, 64)
}

var ErrRateLimitExceeded = errors.New("rate limit exceeded")

func rateLimitDecision(result, tenantID, userID string) (bool, error) {
	switch result {
	case "global":
		return false, fmt.Errorf("%w: 全局请求频率超限", ErrRateLimitExceeded)
	case "tenant":
		return false, fmt.Errorf("%w: 租户 %s 请求频率超限", ErrRateLimitExceeded, tenantID)
	case "user":
		return false, fmt.Errorf("%w: 用户 %s 请求频率超限", ErrRateLimitExceeded, userID)
	default:
		return true, nil
	}
}

func (l *DistributedRateLimiter) Allow(ctx context.Context, tenantID, userID, remoteAddr string) (bool, error) {
	if l.rdb == nil {
		return false, fmt.Errorf("限流 Redis 不可用，按 fail-close 拒绝请求")
	}
	if tenantID == "" {
		tenantID = "public"
	}
	if userID == "" && remoteAddr != "" {
		userID = "ip:" + hostOnly(remoteAddr)
	}

	globalKey, tenantKey, userKey := rateLimitKeys(tenantID, userID)

	gRate, gCap := rpmRateArgs(l.globalRPM.Load())
	tRate, tCap := rpmRateArgs(l.tenantRPM.Load())
	uRate, uCap := rpmRateArgs(l.userRPM.Load())
	if userKey == "" {
		uRate, uCap = "0", "0"
	}

	result, err := l.rdb.Eval(ctx, rateLimitLua,
		[]string{globalKey, tenantKey, userKey},
		gRate, gCap, tRate, tCap, uRate, uCap, 600).Text()
	if err != nil {
		slog.Error("限流检查失败（fail-close）", "error", err, "tenant", tenantID)
		return false, fmt.Errorf("限流服务暂时不可用: %w", err)
	}

	return rateLimitDecision(result, tenantID, userID)
}

func DistributedRateLimitMiddleware(limiter *DistributedRateLimiter) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var tenantID, userID string
			claims := auth.GetClaims(r.Context())
			if claims != nil {
				tenantID = tenantStr(claims.TenantID)
				userID = claims.UserID
			}

			allowed, err := limiter.Allow(r.Context(), tenantID, userID, r.RemoteAddr)
			if writeRateLimitRejection(w, err, userID, r.URL.Path) {
				return
			}
			if !allowed {
				TooManyRequestsAfterSeconds(w, 60)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

func writeRateLimitRejection(w http.ResponseWriter, err error, userID, path string) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrRateLimitExceeded) {
		TooManyRequestsAfterSeconds(w, 60)
		return true
	}
	slog.Error("限流服务不可用（fail-close）", "error", err, "user", userID, "path", path)
	ServiceUnavailable(w, "rate limiter unavailable")
	return true
}

func hostOnly(addr string) string {
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return strings.Trim(addr, "[]")
}
