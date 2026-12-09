package api

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const apiKeyLastUsedMinGap = time.Minute

const apiKeyUsageTrackerMaxEntries = 4096

type apiKeyUsageTracker struct {
	mu     sync.Mutex
	minGap time.Duration
	now    func() time.Time
	last   map[string]time.Time
}

func newAPIKeyUsageTracker(minGap time.Duration) *apiKeyUsageTracker {
	return &apiKeyUsageTracker{
		minGap: minGap,
		now:    time.Now,
		last:   make(map[string]time.Time),
	}
}

func (t *apiKeyUsageTracker) allow(keyID string) bool {
	if keyID == "" {
		return false
	}
	now := t.now()

	t.mu.Lock()
	defer t.mu.Unlock()

	if prev, ok := t.last[keyID]; ok && now.Sub(prev) < t.minGap {
		return false
	}
	if len(t.last) >= apiKeyUsageTrackerMaxEntries {
		t.evictLocked(now)
	}
	t.last[keyID] = now
	return true
}

func (t *apiKeyUsageTracker) evictLocked(now time.Time) {
	for id, at := range t.last {
		if now.Sub(at) >= t.minGap {
			delete(t.last, id)
		}
	}
}

var apiKeyUsage = newAPIKeyUsageTracker(apiKeyLastUsedMinGap)

const apiKeyLastUsedTimeout = 3 * time.Second

func markAPIKeyUsed(keyID string) {
	if !apiKeyUsage.allow(keyID) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), apiKeyLastUsedTimeout)
	defer cancel()
	if _, err := db.GlobalDBManager.Exec(ctx,
		apiKeyMarkUsedQuery, keyID); err != nil {
		slog.Warn("update api key last_used_at failed", "key_id", keyID, "error", err)
	}
}
