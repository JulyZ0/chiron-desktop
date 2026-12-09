package api


import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const providerCacheTTL = 10 * time.Minute

const providerCacheMaxEntries = 4096

type providerCacheEntry struct {
	provider  string
	fetchedAt time.Time
}

var (
	providerCacheMu sync.RWMutex
	providerCache   = map[string]providerCacheEntry{}
)

func resolveProviderForModel(ctx context.Context, model string) string {
	model = strings.TrimSpace(model)
	if model == "" || db.GlobalDBManager == nil {
		return ""
	}

	now := time.Now()
	providerCacheMu.RLock()
	cached, ok := providerCache[model]
	providerCacheMu.RUnlock()
	if ok && now.Sub(cached.fetchedAt) < providerCacheTTL {
		return cached.provider
	}

	provider, failed := lookupProviderForModel(ctx, model)
	if failed {
		return provider
	}

	providerCacheMu.Lock()
	if len(providerCache) >= providerCacheMaxEntries {
		providerCache = make(map[string]providerCacheEntry)
	}
	providerCache[model] = providerCacheEntry{provider: provider, fetchedAt: now}
	providerCacheMu.Unlock()
	return provider
}

func lookupProviderForModel(ctx context.Context, model string) (string, bool) {
	row, err := db.GlobalDBManager.FetchOne(ctx, `
		SELECT COALESCE(NULLIF(provider, ''), '') AS provider
		  FROM llm_models
		 WHERE lower(COALESCE(name, '')) = lower($1)
		    OR lower(id) = lower($1)
		 ORDER BY enabled DESC NULLS LAST
		 LIMIT 1`, model)
	if err != nil {
		return "", true
	}
	if row != nil {
		if provider := strings.TrimSpace(stringOf(row["provider"])); provider != "" {
			return provider, false
		}
	}

	row, err = db.GlobalDBManager.FetchOne(ctx, `
		SELECT COALESCE(NULLIF(provider, ''), '') AS provider
		  FROM model_prices
		 WHERE lower(model) = lower($1)
		   AND COALESCE(provider, '') <> ''
		 ORDER BY verified_at DESC NULLS LAST
		 LIMIT 1`, model)
	if err != nil {
		return "", true
	}
	if row != nil {
		if provider := strings.TrimSpace(stringOf(row["provider"])); provider != "" {
			return provider, false
		}
	}
	return "", false
}

func clearProviderCache() {
	providerCacheMu.Lock()
	providerCache = map[string]providerCacheEntry{}
	providerCacheMu.Unlock()
}
