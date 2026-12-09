package session

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/JulyZ0/chiron-desktop/internal/model"
	"github.com/jackc/pgx/v5/pgxpool"
)

var redisKeyPrefix = db.RedisKey("session:")

const (
	redisTTL = 2 * time.Hour
)

var ErrSessionNotFound = errors.New("session not found")

var ErrSessionForbidden = errors.New("session belongs to another user")

type Manager struct {
	pool *pgxpool.Pool
	rdb  db.RedisClient
}

func NewManager(pool *pgxpool.Pool, rdb db.RedisClient) *Manager {
	return &Manager{pool: pool, rdb: rdb}
}


type sessionCacheEntry struct {
	V int64          `json:"v"`
	D *model.Session `json:"d"`
}

const sessionCacheSetLua = `
local cur = redis.call('GET', KEYS[1])
if cur then
  local ok, old = pcall(cjson.decode, cur)
  if ok and old['v'] then
    local oldv = tonumber(old['v'])
    local newv = tonumber(ARGV[2])
    if oldv and newv and newv < oldv then
      return 0
    end
  end
end
redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[3])
return 1
`

func (m *Manager) cacheSession(ctx context.Context, s *model.Session) {
	if m.rdb == nil {
		return
	}
	payload, err := json.Marshal(sessionCacheEntry{V: s.UpdatedAt.UnixNano(), D: s})
	if err != nil {
		return
	}
	res, err := m.rdb.Eval(ctx, sessionCacheSetLua,
		[]string{redisKeyPrefix + s.ID},
		payload,
		strconv.FormatInt(s.UpdatedAt.UnixNano(), 10),
		int(redisTTL.Seconds()),
	).Result()
	if err != nil {
		slog.Warn("session cache set", "error", err)
		return
	}
	if n, ok := res.(int64); ok && n == 0 {
		slog.Debug("session cache set skipped (cached version is newer)", "session", s.ID)
	}
}

func (m *Manager) evictCache(ctx context.Context, id string) {
	if m.rdb == nil {
		return
	}
	m.rdb.Del(ctx, redisKeyPrefix+id)
}


func genID() (string, error) {
	return id.UUID()
}

func truncateTitle(s string) string {
	s = strings.TrimSpace(s)
	idx := strings.Index(s, "\n")
	if idx >= 0 {
		s = s[:idx]
	}
	if utf8.RuneCountInString(s) > 120 {
		runes := []rune(s)
		s = string(runes[:120])
	}
	if s == "" {
		s = "New Chat"
	}
	return s
}

func nullableStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
