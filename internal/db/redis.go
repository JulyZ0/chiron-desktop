package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

var (
	redisMu sync.RWMutex
	Redis   RedisClient
)

var ErrRedisNotAvailable = errors.New("redis not available")

type RedisManager struct{}

func NewRedisManager() *RedisManager {
	return &RedisManager{}
}

func (m *RedisManager) GetClient() (RedisClient, error) {
	redisMu.RLock()
	client := Redis
	redisMu.RUnlock()
	if client == nil {
		return nil, ErrRedisNotAvailable
	}
	return client, nil
}

func (m *RedisManager) IsAvailable() bool {
	redisMu.RLock()
	client := Redis
	redisMu.RUnlock()
	return client != nil
}

func (m *RedisManager) Get(ctx context.Context, key string) (string, error) {
	client, err := m.GetClient()
	if err != nil {
		return "", fmt.Errorf("redis manager: %w", err)
	}
	cmd := client.Get(ctx, key)
	if cmd.Err() != nil {
		return "", cmd.Err()
	}
	return cmd.Val(), nil
}

func (m *RedisManager) Set(ctx context.Context, key string, value interface{}, expiration time.Duration) error {
	client, err := m.GetClient()
	if err != nil {
		return fmt.Errorf("redis manager: %w", err)
	}
	return client.Set(ctx, key, value, expiration).Err()
}

func (m *RedisManager) SetJSON(ctx context.Context, key string, value interface{}, expiration time.Duration) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("marshal failed: %w", err)
	}
	return m.Set(ctx, key, string(data), expiration)
}

func (m *RedisManager) GetJSON(ctx context.Context, key string, dest interface{}) error {
	val, err := m.Get(ctx, key)
	if err != nil {
		return err
	}
	if val == "" {
		return errors.New("key not found")
	}
	return json.Unmarshal([]byte(val), dest)
}

func (m *RedisManager) Del(ctx context.Context, keys ...string) error {
	client, err := m.GetClient()
	if err != nil {
		return fmt.Errorf("redis manager: %w", err)
	}
	return client.Del(ctx, keys...).Err()
}

func (m *RedisManager) Exists(ctx context.Context, keys ...string) (int64, error) {
	client, err := m.GetClient()
	if err != nil {
		return 0, fmt.Errorf("redis manager: %w", err)
	}
	return client.Exists(ctx, keys...).Val(), nil
}

func (m *RedisManager) Expire(ctx context.Context, key string, expiration time.Duration) error {
	client, err := m.GetClient()
	if err != nil {
		return fmt.Errorf("redis manager: %w", err)
	}
	return client.Expire(ctx, key, expiration).Err()
}

func (m *RedisManager) Incr(ctx context.Context, key string) (int64, error) {
	client, err := m.GetClient()
	if err != nil {
		return 0, fmt.Errorf("redis manager: %w", err)
	}
	return client.Incr(ctx, key).Val(), nil
}

func (m *RedisManager) Ping(ctx context.Context) error {
	client, err := m.GetClient()
	if err != nil {
		return err
	}
	return client.Ping(ctx).Err()
}

func (m *RedisManager) Publish(ctx context.Context, channel string, message interface{}) error {
	client, err := m.GetClient()
	if err != nil {
		return fmt.Errorf("redis manager: %w", err)
	}
	return client.Publish(ctx, channel, message).Err()
}

func (m *RedisManager) Subscribe(ctx context.Context, channels ...string) (*PubSubWrapper, error) {
	client, err := m.GetClient()
	if err != nil {
		return nil, fmt.Errorf("redis manager: %w", err)
	}
	pubsub := client.Subscribe(ctx, channels...)
	return &PubSubWrapper{pubsub: pubsub}, nil
}

func (m *RedisManager) Scan(ctx context.Context, match string, count int64) ([]string, error) {
	client, err := m.GetClient()
	if err != nil {
		return nil, fmt.Errorf("redis manager: %w", err)
	}

	var keys []string
	var cursor uint64
	for {
		scanCmd := client.Scan(ctx, cursor, match, count)
		if scanCmd.Err() != nil {
			return nil, scanCmd.Err()
		}

		k, nextCursor := scanCmd.Val()
		keys = append(keys, k...)
		cursor = nextCursor
		if cursor == 0 {
			break
		}
	}
	return keys, nil
}

func (m *RedisManager) Keys(ctx context.Context, pattern string) ([]string, error) {
	return m.Scan(ctx, pattern, 100)
}

func (m *RedisManager) HealthCheck(ctx context.Context) map[string]interface{} {
	result := map[string]interface{}{
		"available": m.IsAvailable(),
		"timestamp": time.Now().Unix(),
	}

	if !m.IsAvailable() {
		return result
	}

	client, _ := m.GetClient()
	if client != nil {
		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		err := client.Ping(pingCtx).Err()
		result["ping_ok"] = err == nil
		if err != nil {
			result["ping_error"] = err.Error()
		}

		if stats := client.Stats(); stats != nil {
			result["stats"] = map[string]interface{}{
				"total_conns": stats.TotalConns,
				"idle_conns":  stats.IdleConns,
				"hits":        stats.Hits,
				"misses":      stats.Misses,
				"timeouts":    stats.Timeouts,
			}
		}
	}

	return result
}

type PubSubWrapper struct {
	pubsub *redis.PubSub
}

func (p *PubSubWrapper) Close() error {
	return p.pubsub.Close()
}

var GlobalRedisManager = NewRedisManager()
