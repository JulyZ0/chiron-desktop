package api

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

var semaphoreKeyPrefix = db.RedisKey("sem:")

const (
	semaphoreTTL   = 5 * time.Minute
	semaphoreRenew = 100 * time.Second
	semaphorePoll  = 100 * time.Millisecond
)

const semAcquireLua = `
local v = redis.call('INCR', KEYS[1])
if v > tonumber(ARGV[1]) then
  redis.call('DECR', KEYS[1])
  return 0
end
redis.call('EXPIRE', KEYS[1], ARGV[2])
return 1
`

const semReleaseLua = `
local cur = redis.call('GET', KEYS[1])
if not cur then
  return 0
end
local n = tonumber(cur)
if not n or n <= 0 then
  return 0
end
redis.call('DECR', KEYS[1])
return 1
`

type SharedSemaphore struct {
	name  string
	limit int64
	local chan struct{}
	rdb   db.RedisClient

	mu     sync.Mutex
	warned bool

	renewMu     sync.Mutex
	heldSlots   int
	renewCancel context.CancelFunc
}

func NewSharedSemaphore(rdb db.RedisClient, name string, limit int) *SharedSemaphore {
	if limit < 0 {
		limit = 0
	}
	localCap := limit
	if localCap == 0 {
		localCap = 1
	}
	return &SharedSemaphore{
		name:  name,
		limit: int64(limit),
		local: make(chan struct{}, localCap),
		rdb:   rdb,
	}
}

type UserSemaphorePool struct {
	mu    sync.Mutex
	rdb   db.RedisClient
	limit int
	sems  map[string]*SharedSemaphore
}

func NewUserSemaphorePool(rdb db.RedisClient, limit int) *UserSemaphorePool {
	return &UserSemaphorePool{rdb: rdb, limit: limit, sems: map[string]*SharedSemaphore{}}
}

func (p *UserSemaphorePool) semFor(key string) *SharedSemaphore {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.sems[key]
	if s == nil {
		s = NewSharedSemaphore(p.rdb, "user:"+key, p.limit)
		p.sems[key] = s
	}
	return s
}

func (p *UserSemaphorePool) TryAcquire(ctx context.Context, tenant, user string) (release func(), ok bool) {
	if p == nil || p.limit == 0 {
		return func() {}, true
	}
	return p.semFor(tenant + "\x00" + user).TryAcquire(ctx)
}

func userConcurrencyMW(pool *UserSemaphorePool, next http.Handler) http.Handler {
	if pool == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			next.ServeHTTP(w, r)
			return
		}
		release, ok := pool.TryAcquire(r.Context(), smTenant(claims), claims.UserID)
		if !ok {
			TooManyRequests(w)
			return
		}
		defer release()
		next.ServeHTTP(w, r)
	})
}

func (s *SharedSemaphore) TryAcquire(ctx context.Context) (release func(), ok bool) {
	if s.limit == 0 {
		return func() {}, true
	}
	if s.rdb != nil {
		res := s.rdb.Eval(ctx, semAcquireLua, []string{semaphoreKeyPrefix + s.name},
			s.limit, int(semaphoreTTL.Seconds()))
		resErr := res.Err()
		if resErr == nil {
			if n, err := res.Int(); err == nil && n == 1 {
				s.trackRenewal()
				var once sync.Once
				return func() {
					once.Do(func() {
						s.untrackRenewal()
						_ = s.rdb.Eval(context.Background(), semReleaseLua,
							[]string{semaphoreKeyPrefix + s.name}).Err()
					})
				}, true
			}
			return nil, false
		}
		s.warnDegrade(resErr)
	}
	select {
	case s.local <- struct{}{}:
		return func() { <-s.local }, true
	default:
		return nil, false
	}
}

func (s *SharedSemaphore) Acquire(ctx context.Context) (release func(), ok bool) {
	if s.limit == 0 {
		return func() {}, true
	}
	for {
		if release, ok := s.TryAcquire(ctx); ok {
			return release, true
		}
		select {
		case <-ctx.Done():
			return nil, false
		case <-time.After(semaphorePoll):
		}
	}
}

func (s *SharedSemaphore) trackRenewal() {
	s.renewMu.Lock()
	defer s.renewMu.Unlock()
	s.heldSlots++
	if s.heldSlots != 1 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.renewCancel = cancel
	if s.rdb != nil {
		go s.renewLoop(ctx)
	}
}

func (s *SharedSemaphore) untrackRenewal() {
	s.renewMu.Lock()
	defer s.renewMu.Unlock()
	if s.heldSlots > 0 {
		s.heldSlots--
	}
	if s.heldSlots == 0 && s.renewCancel != nil {
		s.renewCancel()
		s.renewCancel = nil
	}
}

func (s *SharedSemaphore) renewLoop(ctx context.Context) {
	ticker := time.NewTicker(semaphoreRenew)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.rdb.Expire(ctx, semaphoreKeyPrefix+s.name, semaphoreTTL).Err(); err != nil {
				slog.Debug("shared semaphore renew failed", "sem", s.name, "error", err)
			}
		}
	}
}

func (s *SharedSemaphore) warnDegrade(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.warned {
		s.warned = true
		slog.Warn("shared semaphore degraded to in-process (Redis unavailable)",
			"sem", s.name, "error", err)
	}
}
