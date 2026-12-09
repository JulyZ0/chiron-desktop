package api


import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

type oauthStateStore interface {
	put(state string, entry oauthPendingEntry) error
	take(state string) (oauthPendingEntry, bool)
}

func oauthStateKey(state string) string {
	return db.RedisKey("oauth:state:" + state)
}

type oauthStateRedis interface {
	Do(ctx context.Context, args ...interface{}) *redis.Cmd
	Eval(ctx context.Context, script string, keys []string, args ...interface{}) *redis.Cmd
}


type redisOAuthStateStore struct {
	client oauthStateRedis
}

func (s redisOAuthStateStore) put(state string, entry oauthPendingEntry) error {
	encoded, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = s.client.Do(ctx, "SET", oauthStateKey(state), encoded, "NX", "EX", int(oauthStateTTL.Seconds())).Text()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return fmt.Errorf("oauth state already exists")
		}
		return err
	}
	return nil
}

func (s redisOAuthStateStore) take(state string) (oauthPendingEntry, bool) {
	const script = `
local v = redis.call('GET', KEYS[1])
if v then redis.call('DEL', KEYS[1]) end
return v
`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := s.client.Eval(ctx, script, []string{oauthStateKey(state)}).Text()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return oauthPendingEntry{}, false
		}
		slog.Warn("mcp oauth: failed to read state from redis", "error", err)
		return oauthPendingEntry{}, false
	}
	var entry oauthPendingEntry
	if json.Unmarshal([]byte(raw), &entry) != nil {
		return oauthPendingEntry{}, false
	}
	if entry.ExpiresAt <= time.Now().Unix() {
		return oauthPendingEntry{}, false
	}
	return entry, true
}


type fileOAuthStateStore struct {
	h *PluginHandler
}

func (s fileOAuthStateStore) put(state string, entry oauthPendingEntry) error {
	return s.h.putOAuthStateFile(state, entry)
}

func (s fileOAuthStateStore) take(state string) (oauthPendingEntry, bool) {
	return s.h.takeOAuthStateFile(state)
}

func (h *PluginHandler) stateStore() oauthStateStore {
	if db.Redis != nil {
		return redisOAuthStateStore{client: db.Redis}
	}
	return fileOAuthStateStore{h: h}
}

func (h *PluginHandler) putOAuthState(state string, entry oauthPendingEntry) error {
	return h.stateStore().put(state, entry)
}

func (h *PluginHandler) takeOAuthState(state string) (oauthPendingEntry, bool) {
	return h.stateStore().take(state)
}
