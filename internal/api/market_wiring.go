package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/market"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
)

const settingsCategoryMarket = "market"

const (
	settingMarketRemoteEnabled    = "remote_enabled"
	settingMarketCatalogSources   = "catalog_sources"
	settingMarketAllowUserSources = "allow_user_sources"
	settingMarketAllowRemoteMCP   = "allow_remote_mcp"
	settingMarketMaxSources       = "max_sources"
)

func newMarketService(cfg *config.Config, py *engine.UpstreamClient, store *settings.Store) *market.Service {
	mcfg := buildMarketConfig(cfg, loadMarketSettings(store))

	var fetcher market.Fetcher
	if py != nil {
		fetcher = market.NewRemoteFetcher(engineDocumentFetcher{py: py}, market.RemoteOptions{
			TTL:         marketTTL(cfg),
			Timeout:     marketFetchTimeout(cfg),
			TrustedKeys: mcfg.TrustedKeys,
		})
	}

	svc := market.NewService(fetcher)
	svc.Configure(mcfg)
	svc.SetUserStore(market.NewFileSourceStore(marketUserSourceDir(cfg)))
	return svc
}

func marketUserSourceDir(cfg *config.Config) string {
	if cfg == nil || strings.TrimSpace(cfg.PluginDataDir) == "" {
		return ""
	}
	return filepath.Join(cfg.PluginDataDir, "market")
}

func marketTTL(cfg *config.Config) time.Duration {
	if cfg == nil {
		return 0
	}
	return cfg.MarketCatalogTTL
}

func marketFetchTimeout(cfg *config.Config) time.Duration {
	if cfg == nil {
		return 0
	}
	return cfg.MarketFetchTimeout
}

func loadMarketSettings(store *settings.Store) map[string]interface{} {
	if store == nil {
		return nil
	}
	dbCfg, err := store.LoadConfig(context.Background(), settingsCategoryMarket)
	if err != nil {
		slog.Warn("market: load settings from db failed, falling back to env", "error", err)
		return nil
	}
	return dbCfg
}

func buildMarketConfig(cfg *config.Config, dbCfg map[string]interface{}) market.Config {
	out := market.Config{}
	if cfg != nil {
		out.RemoteEnabled = cfg.MarketRemoteEnabled
		out.OperatorSources = cfg.MarketCatalogSources
		out.AllowUserSources = cfg.MarketAllowUserSources
		out.AllowRemoteMCP = cfg.MarketAllowRemoteMCP
		out.MaxSources = cfg.MarketMaxSources
		out.TrustedKeys = cfg.MarketTrustedKeys
	}

	if v, ok := dbBool(dbCfg[settingMarketRemoteEnabled]); ok {
		out.RemoteEnabled = out.RemoteEnabled || v
	}
	if list, ok := dbStringList(dbCfg[settingMarketCatalogSources]); ok {
		out.OperatorSources = list
	}
	if v, ok := dbBool(dbCfg[settingMarketAllowUserSources]); ok {
		out.AllowUserSources = v
	}
	if v, ok := dbBool(dbCfg[settingMarketAllowRemoteMCP]); ok {
		out.AllowRemoteMCP = v
	}
	if v, ok := dbInt(dbCfg[settingMarketMaxSources]); ok {
		out.MaxSources = v
	}
	return out.Normalized()
}

func dbBool(v interface{}) (val bool, ok bool) {
	switch t := v.(type) {
	case bool:
		return t, true
	case string:
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "1", "true", "yes", "on":
			return true, true
		case "0", "false", "no", "off":
			return false, true
		}
	case float64:
		return t != 0, true
	}
	return false, false
}

func dbInt(v interface{}) (int, bool) {
	switch t := v.(type) {
	case float64:
		return int(t), true
	case int:
		return t, true
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return i, true
		}
	}
	return 0, false
}

func dbStringList(v interface{}) ([]string, bool) {
	switch t := v.(type) {
	case []interface{}:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out, true
	case []string:
		return append([]string(nil), t...), true
	case string:
		trimmed := strings.TrimSpace(t)
		if trimmed == "" {
			return []string{}, true
		}
		var list []string
		if err := json.Unmarshal([]byte(trimmed), &list); err == nil {
			return list, true
		}
		parts := strings.FieldsFunc(trimmed, func(r rune) bool {
			return r == ',' || r == '\n' || r == ';'
		})
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out, true
	}
	return nil, false
}
