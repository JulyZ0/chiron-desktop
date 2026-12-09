package api

import (
	"context"
	"errors"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	codeTriesTTL    = 15 * time.Minute
	codeDailyWindow = 24 * time.Hour
)

type codeStore interface {
	SetCode(ctx context.Context, id, code string, ttl time.Duration) error
	GetCode(ctx context.Context, id string) (string, error)
	DelCode(ctx context.Context, id string) error
	IncrTries(ctx context.Context, id string) (int, error)
	ResetTries(ctx context.Context, id string) error
	MarkCooldown(ctx context.Context, id string, ttl time.Duration) error
	InCooldown(ctx context.Context, id string) (bool, error)
	IncrDaily(ctx context.Context, id string) (int, error)
}

type redisCodeStore struct {
	rdb         db.RedisClient
	codePrefix  string
	triesPrefix string
	coolPrefix  string
	dailyPrefix string
}

func newRedisCodeStore(rdb db.RedisClient, namespace string) redisCodeStore {
	return redisCodeStore{
		rdb:         rdb,
		codePrefix:  db.RedisKey(namespace + "code:"),
		triesPrefix: db.RedisKey(namespace + "tries:"),
		coolPrefix:  db.RedisKey(namespace + "cool:"),
		dailyPrefix: db.RedisKey(namespace + "day:"),
	}
}

func (s redisCodeStore) SetCode(ctx context.Context, id, code string, ttl time.Duration) error {
	if s.rdb == nil {
		return errors.New("code store: redis unavailable")
	}
	return s.rdb.Set(ctx, s.codePrefix+id, code, ttl).Err()
}

func (s redisCodeStore) GetCode(ctx context.Context, id string) (string, error) {
	if s.rdb == nil {
		return "", errors.New("code store: redis unavailable")
	}
	v, err := s.rdb.Get(ctx, s.codePrefix+id).Result()
	if err != nil {
		return "", nil
	}
	return v, nil
}

func (s redisCodeStore) DelCode(ctx context.Context, id string) error {
	if s.rdb == nil {
		return errors.New("code store: redis unavailable")
	}
	return s.rdb.Del(ctx, s.codePrefix+id).Err()
}

func (s redisCodeStore) IncrTries(ctx context.Context, id string) (int, error) {
	if s.rdb == nil {
		return 0, errors.New("code store: redis unavailable")
	}
	key := s.triesPrefix + id
	n, err := s.rdb.Incr(ctx, key).Result()
	if err != nil {
		return 0, err
	}
	if n == 1 {
		s.rdb.Expire(ctx, key, codeTriesTTL)
	}
	return int(n), nil
}

func (s redisCodeStore) ResetTries(ctx context.Context, id string) error {
	if s.rdb == nil {
		return errors.New("code store: redis unavailable")
	}
	return s.rdb.Del(ctx, s.triesPrefix+id).Err()
}

func (s redisCodeStore) MarkCooldown(ctx context.Context, id string, ttl time.Duration) error {
	if s.rdb == nil {
		return errors.New("code store: redis unavailable")
	}
	return s.rdb.Set(ctx, s.coolPrefix+id, "1", ttl).Err()
}

func (s redisCodeStore) InCooldown(ctx context.Context, id string) (bool, error) {
	if s.rdb == nil {
		return false, errors.New("code store: redis unavailable")
	}
	n, err := s.rdb.Exists(ctx, s.coolPrefix+id).Result()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s redisCodeStore) IncrDaily(ctx context.Context, id string) (int, error) {
	if s.rdb == nil {
		return 0, errors.New("code store: redis unavailable")
	}
	key := s.dailyPrefix + id
	n, err := s.rdb.Incr(ctx, key).Result()
	if err != nil {
		return 0, err
	}
	if n == 1 {
		s.rdb.Expire(ctx, key, codeDailyWindow)
	}
	return int(n), nil
}
