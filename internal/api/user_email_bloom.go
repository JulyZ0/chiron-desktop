package api

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/bloom"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	emailBloomChannelSuffix = "users:email:bloom:sync"
	emailBloomWarmupBatch   = 2000
	emailBloomMinCapacity   = 1024
)

type bloomRows interface {
	Next() bool
	Scan(dest ...any) error
	Close()
	Err() error
}

type bloomQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (bloomRows, error)
}

type pgBloomQuerier struct{}

func (pgBloomQuerier) Query(ctx context.Context, sql string, args ...any) (bloomRows, error) {
	rows, err := db.GlobalDBManager.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

type userEmailBloom struct {
	mu       sync.RWMutex
	shards   map[string]*bloom.Filter
	capacity uint64
	fpRate   float64
	ready    atomic.Bool

	skipped  atomic.Uint64
	fellback atomic.Uint64
}

func newUserEmailBloom(capacity uint64, fpRate float64) *userEmailBloom {
	if capacity < emailBloomMinCapacity {
		capacity = emailBloomMinCapacity
	}
	return &userEmailBloom{
		shards:   make(map[string]*bloom.Filter),
		capacity: capacity,
		fpRate:   fpRate,
	}
}

func emailBloomKey(tenantID, email string) []byte {
	buf := make([]byte, 0, len(tenantID)+1+len(email))
	buf = append(buf, tenantID...)
	buf = append(buf, 0)
	buf = append(buf, email...)
	return buf
}

func (b *userEmailBloom) MightExist(tenantID, email string) bool {
	if b == nil || tenantID == "" || email == "" {
		return true
	}
	if !b.ready.Load() {
		return true
	}
	f := b.shard(tenantID)
	if f == nil {
		return false
	}
	if f.Test(emailBloomKey(tenantID, email)) {
		b.fellback.Add(1)
		return true
	}
	b.skipped.Add(1)
	return false
}

func (b *userEmailBloom) Add(tenantID, email string) {
	if b == nil || tenantID == "" || email == "" {
		return
	}
	b.getOrCreate(tenantID, b.capacity).Add(emailBloomKey(tenantID, email))
}

func (b *userEmailBloom) shard(tenantID string) *bloom.Filter {
	b.mu.RLock()
	f := b.shards[tenantID]
	b.mu.RUnlock()
	return f
}

func (b *userEmailBloom) getOrCreate(tenantID string, capacity uint64) *bloom.Filter {
	if f := b.shard(tenantID); f != nil {
		return f
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if f := b.shards[tenantID]; f != nil {
		return f
	}
	if capacity <= 0 {
		capacity = b.capacity
	}
	f := bloom.New(capacity, b.fpRate)
	b.shards[tenantID] = f
	return f
}

func (b *userEmailBloom) Ready() bool { return b != nil && b.ready.Load() }

func (b *userEmailBloom) ShardCount() int {
	if b == nil {
		return 0
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.shards)
}

type BloomStats struct {
	Ready             bool
	Shards            int
	SkippedDBLookups  uint64
	FellbackDBLookups uint64
}

func (b *userEmailBloom) Stats() BloomStats {
	if b == nil {
		return BloomStats{}
	}
	return BloomStats{
		Ready:             b.ready.Load(),
		Shards:            b.ShardCount(),
		SkippedDBLookups:  b.skipped.Load(),
		FellbackDBLookups: b.fellback.Load(),
	}
}

func (b *userEmailBloom) Warmup(ctx context.Context, q bloomQuerier) {
	if b == nil || q == nil {
		return
	}
	start := time.Now()

	if err := b.warmupSizing(ctx, q); err != nil {
		slog.Warn("email bloom warmup: sizing query failed, using uniform capacity", "error", err)
	}

	total := 0
	lastID := ""
	for {
		if ctx.Err() != nil {
			slog.Info("email bloom warmup aborted by context", "entries", total)
			return
		}
		rows, err := q.Query(ctx,
			`SELECT id, tenant_id, email FROM users
			  WHERE id > $1 AND email IS NOT NULL AND email <> '' AND tenant_id IS NOT NULL
			  ORDER BY id LIMIT $2`, lastID, emailBloomWarmupBatch)
		if err != nil {
			slog.Warn("email bloom warmup: scan failed, staying in conservative mode", "error", err)
			return
		}

		n := 0
		for rows.Next() {
			var id, tenant, email string
			if err := rows.Scan(&id, &tenant, &email); err != nil {
				continue
			}
			b.Add(tenant, email)
			lastID = id
			n++
			total++
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			slog.Warn("email bloom warmup: row iteration failed, staying in conservative mode", "error", err)
			return
		}
		if n < emailBloomWarmupBatch {
			break
		}
	}

	b.ready.Store(true)
	slog.Info("email bloom warmup complete",
		"entries", total, "shards", b.ShardCount(), "duration", time.Since(start).String())
}

func (b *userEmailBloom) warmupSizing(ctx context.Context, q bloomQuerier) error {
	rows, err := q.Query(ctx,
		`SELECT tenant_id, COUNT(*) FROM users
		  WHERE email IS NOT NULL AND email <> '' AND tenant_id IS NOT NULL
		  GROUP BY tenant_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var tenant string
		var cnt int64
		if err := rows.Scan(&tenant, &cnt); err != nil {
			continue
		}
		if cnt < 0 {
			cnt = 0
		}
		b.getOrCreate(tenant, uint64(float64(cnt)*1.5)+emailBloomMinCapacity)
	}
	return rows.Err()
}

func broadcastUserEmailBloomAdd(tenantID, email string) {
	if db.Redis == nil || tenantID == "" || email == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	payload := tenantID + "\t" + email
	if err := db.Redis.Publish(ctx, db.RedisKey(emailBloomChannelSuffix), payload).Err(); err != nil {
		slog.Warn("failed to broadcast email bloom add", "error", err)
	}
}

func parseEmailBloomBroadcast(payload string) (tenantID, email string, ok bool) {
	tenantID, email, found := strings.Cut(payload, "\t")
	if !found || tenantID == "" || email == "" {
		return "", "", false
	}
	return tenantID, email, true
}

func StartUserEmailBloomSubscriber(ctx context.Context, b *userEmailBloom) {
	if b == nil {
		return
	}
	if db.Redis == nil {
		slog.Warn("Redis not available, email bloom cross-instance sync disabled")
		return
	}

	go func() {
		pubsub := db.Redis.Subscribe(ctx, db.RedisKey(emailBloomChannelSuffix))
		defer func() { _ = pubsub.Close() }()

		ch := pubsub.Channel()
		slog.Info("email bloom Pub/Sub listener started")

		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					slog.Warn("email bloom Pub/Sub channel closed")
					return
				}
				tenant, email, ok := parseEmailBloomBroadcast(msg.Payload)
				if !ok {
					continue
				}
				b.Add(tenant, email)
			}
		}
	}()
}
