package api

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

var (
	agentRunLockPrefix = db.RedisKey("agent:run-lock:")
	agentCancelChannel = db.RedisKey("agent:cancel")
)

const (
	agentRunLockTTL         = 5 * time.Minute
	sessionRunLockHeartbeat = 60 * time.Second
)

const sessionRunLockAcquireLua = `
if redis.call('SET', KEYS[1], ARGV[1], 'NX', 'EX', ARGV[2]) then
  return 1
end
return 0
`

const sessionRunLockRenewLua = `
local v = redis.call('GET', KEYS[1])
if v == false then
  return -1
end
if v == ARGV[1] then
  redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
  return 1
end
return 0
`

const sessionRunLockReclaimLua = `
return redis.call('SET', KEYS[1], ARGV[1], 'NX', 'EX', ARGV[2]) and 1 or 0
`

const sessionRunLockReleaseLua = `
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`

var errRedisUnavailable = errors.New("redis unavailable")

func AcquireSessionRunLock(ctx context.Context, sessionID, runToken string) (release func(), ok bool, err error) {
	if db.Redis == nil {
		return nil, false, errRedisUnavailable
	}
	key := agentRunLockPrefix + sessionID
	res := db.Redis.Eval(ctx, sessionRunLockAcquireLua,
		[]string{key}, runToken, int(agentRunLockTTL.Seconds()))
	if resErr := res.Err(); resErr != nil {
		return nil, false, resErr
	}
	n, _ := res.Int()
	if n != 1 {
		return nil, false, nil
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = releaseSessionRunLock(context.Background(), key, runToken)
		})
	}, true, nil
}

func RefreshSessionRunLock(ctx context.Context, sessionID, runToken string) (state string, err error) {
	if db.Redis == nil {
		return "lost", errRedisUnavailable
	}
	key := agentRunLockPrefix + sessionID
	res := db.Redis.Eval(ctx, sessionRunLockRenewLua,
		[]string{key}, runToken, int(agentRunLockTTL.Seconds()))
	if resErr := res.Err(); resErr != nil {
		return "lost", resErr
	}
	n, convErr := res.Int()
	if convErr != nil {
		return "lost", convErr
	}
	switch n {
	case 1:
		return "renewed", nil
	case -1:
		rec := db.Redis.Eval(ctx, sessionRunLockReclaimLua,
			[]string{key}, runToken, int(agentRunLockTTL.Seconds()))
		if rec.Err() != nil {
			return "lost", rec.Err()
		}
		if got, _ := rec.Int(); got == 1 {
			slog.Warn("session run lock was lost to expiry and has been reclaimed",
				"session_id", sessionID)
			return "renewed", nil
		}
		return "lost", nil
	default:
		return "lost", nil
	}
}

func releaseSessionRunLock(ctx context.Context, key, runToken string) error {
	if db.Redis == nil {
		return errRedisUnavailable
	}
	res := db.Redis.Eval(ctx, sessionRunLockReleaseLua, []string{key}, runToken)
	return res.Err()
}

func StartSessionRunLockHeartbeat(ctx context.Context, sessionID, runToken string) func() {
	if db.Redis == nil {
		return func() {}
	}
	stop := make(chan struct{})
	var once sync.Once
	go func() {
		ticker := time.NewTicker(sessionRunLockHeartbeat)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-ticker.C:
				state, err := RefreshSessionRunLock(ctx, sessionID, runToken)
				if err != nil {
					slog.Warn("session run lock heartbeat refresh failed (retrying next tick)",
						"session_id", sessionID, "error", err)
					continue
				}
				if state == "lost" {
					slog.Warn("session run lock heartbeat stopped: lock now held by another owner",
						"session_id", sessionID)
					return
				}
			}
		}
	}()
	return func() { once.Do(func() { close(stop) }) }
}

func CancelSessionBroadcast(ctx context.Context, sessionID, userID string) error {
	if db.Redis == nil {
		return errRedisUnavailable
	}
	payload := sessionID + "|" + userID
	if err := db.Redis.Publish(ctx, agentCancelChannel, payload).Err(); err != nil {
		return err
	}
	if err := BroadcastSubagentSessionCancel(ctx, sessionID, "parent"); err != nil {
		slog.Warn("subagent session cancel broadcast failed",
			"session_id", sessionID, "error", err)
	}
	slog.Info("session cancel broadcast", "session_id", sessionID)
	return nil
}

func StartAgentCancelSubscriber(ctx context.Context) {
	if db.Redis == nil {
		slog.Warn("agent cancel subscriber disabled: redis unavailable")
		return
	}
	go func() {
		pubsub := db.Redis.Subscribe(ctx, agentCancelChannel)
		defer func() { _ = pubsub.Close() }()
		ch := pubsub.Channel()
		slog.Info("agent cancel subscriber started")
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					slog.Warn("agent cancel subscriber channel closed")
					return
				}
				parts := strings.SplitN(msg.Payload, "|", 2)
				if len(parts) != 2 {
					continue
				}
				sessionID, userID := parts[0], parts[1]
				if v, loaded := sessionCancels.Load(sessionID); loaded {
					sc := v.(*sessionCancel)
					if sc.userID != userID {
						continue
					}
					if !sessionCancels.CompareAndDelete(sessionID, v) {
						continue
					}
					markUserStop(ctx, sessionID)
					sc.cancel()
					slog.Info("session cancelled via cross-instance broadcast",
						"session_id", sessionID)
				}
			}
		}
	}()
}
