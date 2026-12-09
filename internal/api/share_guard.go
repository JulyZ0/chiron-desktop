package api

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	sharePasswordMaxFailures   = 5
	sharePasswordFailureWindow = 10 * time.Minute
	sharePasswordLockTTL       = 60 * time.Second
	shareGuardRedisTimeout     = 1 * time.Second
)

type sharePasswordGuard interface {
	locked(ctx context.Context, shareID, ipHash string) (time.Duration, bool)
	recordFailure(ctx context.Context, shareID, ipHash string) (time.Duration, bool)
	clearFailures(ctx context.Context, shareID, ipHash string)
}

type redisSharePasswordGuard struct{}

func sharePasswordFailKey(shareID, ipHash string) string {
	return db.RedisKey("share:{" + shareID + "}:pwfail:" + ipHash)
}

func sharePasswordLockKey(shareID, ipHash string) string {
	return db.RedisKey("share:{" + shareID + "}:pwlock:" + ipHash)
}

func (redisSharePasswordGuard) client(ctx context.Context) (db.RedisClient, context.Context, context.CancelFunc, bool) {
	client, err := db.GlobalRedisManager.GetClient()
	if err != nil {
		return nil, ctx, func() {}, false
	}
	ctx, cancel := context.WithTimeout(ctx, shareGuardRedisTimeout)
	return client, ctx, cancel, true
}

func (g redisSharePasswordGuard) locked(ctx context.Context, shareID, ipHash string) (time.Duration, bool) {
	client, ctx, cancel, ok := g.client(ctx)
	if !ok {
		return 0, false
	}
	defer cancel()
	ttl, err := client.Do(ctx, "PTTL", sharePasswordLockKey(shareID, ipHash)).Int64()
	if err != nil {
		slog.Warn("share: read password lock failed", "err", err)
		return 0, false
	}
	if ttl <= 0 {
		return 0, false
	}
	return time.Duration(ttl) * time.Millisecond, true
}

const sharePasswordFailLua = `
local n = redis.call('INCR', KEYS[1])
if n == 1 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
end
if n >= tonumber(ARGV[2]) then
  redis.call('SET', KEYS[2], '1', 'PX', ARGV[3])
  redis.call('DEL', KEYS[1])
end
return n
`

func (g redisSharePasswordGuard) recordFailure(ctx context.Context, shareID, ipHash string) (time.Duration, bool) {
	client, ctx, cancel, ok := g.client(ctx)
	if !ok {
		return 0, false
	}
	defer cancel()
	keys := []string{
		sharePasswordFailKey(shareID, ipHash),
		sharePasswordLockKey(shareID, ipHash),
	}
	args := []interface{}{
		int64(sharePasswordFailureWindow / time.Millisecond),
		sharePasswordMaxFailures,
		int64(sharePasswordLockTTL / time.Millisecond),
	}
	n, err := client.Eval(ctx, sharePasswordFailLua, keys, args...).Int64()
	if err != nil {
		slog.Warn("share: record password failure failed", "err", err)
		return 0, false
	}
	if n >= sharePasswordMaxFailures {
		return sharePasswordLockTTL, true
	}
	return 0, false
}

func (g redisSharePasswordGuard) clearFailures(ctx context.Context, shareID, ipHash string) {
	client, ctx, cancel, ok := g.client(ctx)
	if !ok {
		return
	}
	defer cancel()
	if err := client.Del(ctx, sharePasswordFailKey(shareID, ipHash)).Err(); err != nil {
		slog.Warn("share: clear password failures failed", "err", err)
	}
}

func rejectSharePasswordLocked(w http.ResponseWriter, retry time.Duration) {
	seconds := int(math.Ceil(retry.Seconds()))
	if seconds < 1 {
		seconds = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	JSONWithCode(w, http.StatusTooManyRequests, CodeShareLocked,
		map[string]interface{}{"retry_after_seconds": seconds}, "too many password attempts")
}
