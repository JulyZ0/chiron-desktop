package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
)

type settingsChangedEvent struct {
	Category string                 `json:"category"`
	Action   string                 `json:"action"`
	Version  string                 `json:"version,omitempty"`
	Config   map[string]interface{} `json:"config,omitempty"`
	Ts       int64                  `json:"ts"`
}

const settingsStaleWindow = 10 * time.Second

var settingsBroadcastAllowlist = map[string][]string{
	"rate_limit": {"global", "tenant", "user"},
	"cors":       {"origins"},
	"service":    {"service_mode"},
}

func settingsChangedChannel() string {
	return db.RedisKey("chiron:settings:changed")
}

func broadcastableSettings(category string, config map[string]interface{}) map[string]interface{} {
	keys, ok := settingsBroadcastAllowlist[category]
	if !ok || len(config) == 0 {
		return nil
	}
	out := make(map[string]interface{}, len(keys))
	for _, k := range keys {
		v, present := config[k]
		if !present || v == nil {
			continue
		}
		if settings.IsSensitive(k) {
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func settingsConfigVersion(category string, config map[string]interface{}) string {
	if len(config) == 0 {
		return ""
	}
	data, err := json.Marshal(config)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(append([]byte(category+"\x00"), data...))
	return hex.EncodeToString(sum[:])[:12]
}

func PublishSettingsChanged(ctx context.Context, category string, config map[string]interface{}) error {
	if db.Redis == nil {
		return nil
	}
	ev := settingsChangedEvent{
		Category: category,
		Action:   "invalidate",
		Version:  settingsConfigVersion(category, config),
		Config:   broadcastableSettings(category, config),
		Ts:       time.Now().UnixMilli(),
	}
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	slog.Info("settings change broadcast",
		"category", category, "version", ev.Version,
		"fields", len(ev.Config), "fields_omitted", len(config)-len(ev.Config))
	return db.Redis.Publish(ctx, settingsChangedChannel(), data).Err()
}

func StartSettingsSubscriber(ctx context.Context, rdb db.RedisClient, limiter *DistributedRateLimiter, store *settings.Store, atomicStore *storage.AtomicStore) {
	if rdb == nil {
		return
	}
	pubsub := rdb.Subscribe(context.Background(), settingsChangedChannel())
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("settings subscriber panic", "panic", r)
			}
		}()
		for msg := range pubsub.Channel() {
			var ev settingsChangedEvent
			if err := json.Unmarshal([]byte(msg.Payload), &ev); err != nil {
				slog.Warn("settings broadcast unmarshal failed", "error", err)
				continue
			}
			if ev.Ts > 0 && time.Since(time.UnixMilli(ev.Ts)) > settingsStaleWindow {
				continue
			}
			reloadFromDB := func(category string) map[string]interface{} {
				if store == nil {
					return nil
				}
				cfg, err := store.LoadConfig(ctx, category)
				if err != nil {
					slog.Warn("settings reload from db failed", "category", category, "error", err)
					return nil
				}
				return cfg
			}
			effective := ev.Config
			switch ev.Category {
			case "rate_limit":
				if limiter == nil {
					continue
				}
				if len(effective) == 0 {
					effective = reloadFromDB("rate_limit")
				}
				limiter.Configure(
					intFromValue(effective["global"], 0),
					intFromValue(effective["tenant"], 0),
					intFromValue(effective["user"], 0),
				)
				slog.Info("rate limiter hot-reloaded via settings broadcast", "version", ev.Version)
			case "cors":
				origins, ok := effective["origins"].(string)
				if !ok && len(effective) == 0 {
					cfg := reloadFromDB("cors")
					origins, ok = cfg["origins"].(string)
				}
				if ok {
					SetCORSAllowOrigin(origins)
					slog.Info("cors allowlist hot-reloaded via settings broadcast", "version", ev.Version)
				}
			case "service":
				mode, ok := effective["service_mode"].(bool)
				if !ok && len(effective) == 0 {
					cfg := reloadFromDB("service")
					mode, ok = cfg["service_mode"].(bool)
				}
				if ok {
					serviceModeEnabled.Store(mode)
					slog.Info("service mode hot-reloaded via settings broadcast",
						"enabled", mode, "version", ev.Version)
				}
			case "storage":
				applyStorageFromSettings(ctx, store, atomicStore)
				slog.Info("storage backend hot-reloaded from db", "version", ev.Version)
			default:
				slog.Warn("system settings changed on category; rolling restart required to apply",
					"category", ev.Category, "version", ev.Version)
			}
			for k := range ev.Config {
				if settings.IsSensitive(k) {
					slog.Error("settings broadcast carried sensitive field; ignoring",
						"category", ev.Category, "field", fmt.Sprintf("%v", k))
					delete(ev.Config, k)
				}
			}
		}
	}()
}
