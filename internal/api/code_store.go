package api

// 验证码存储的 Redis 实现。
//
// **当前状态：已迁移完成、有测试覆盖，但业务层未接线。**
//
// `golangci-lint --enable=unused` 会把本文件的 13 个符号全部报为未使用
// ——这是准确的：没有任何代码构造 `redisCodeStore`。真正的使用方（发码、
// 校验、限流）在 Python 的 `api/auth.py` 里，那一层是组装层的一部分，
// 尚未迁移。
//
// 保留而不删除的理由：这是完整且经过验证的存储层，删掉会丢已完成的
// 迁移工作；而它实现的八件事（存码、取码、删码、尝试计数、计数重置、
// 冷却标记、冷却查询、每日配额）都是从源实现逐条对照来的。
//
// **`GetCode` 会把任何 Redis 错误吞成空串**（见该方法的注释与
// `TestCodeStoreGetSwallowsError`）——这是源实现的行为，锁在测试里了。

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

//nolint:unused // 保留：短信/邮件验证码存储抽象，待注册/登录流程接线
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
