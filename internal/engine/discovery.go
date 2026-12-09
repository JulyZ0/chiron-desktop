package engine

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	engineDiscoveryInterval = 15 * time.Second
	engineDiscoveryTimeout  = 3 * time.Second
)

type engineInstanceRecord struct {
	URL         string  `json:"url"`
	Version     string  `json:"version,omitempty"`
	LastSeen    string  `json:"last_seen,omitempty"`
	InstanceID  string  `json:"instance_id,omitempty"`
	StartedAt   int64   `json:"started_at,omitempty"`
	ActiveTasks int     `json:"active_tasks,omitempty"`
	CPUPercent  float64 `json:"cpu_percent,omitempty"`
	MemoryMB    float64 `json:"memory_mb,omitempty"`
	Sig         string  `json:"sig,omitempty"`
}

var (
	errEngineURLInvalid    = errors.New("engine registration url invalid")
	errEngineURLNotAllowed = errors.New("engine registration url not allowed")
)

func engineAllowedHosts() map[string]bool {
	raw := strings.TrimSpace(os.Getenv("ENGINE_DISCOVERY_ALLOWED_HOSTS"))
	if raw == "" {
		return nil
	}
	out := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		if h := strings.ToLower(strings.TrimSpace(part)); h != "" {
			out[h] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func engineLoopbackAllowed() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("ENGINE_DISCOVERY_ALLOW_LOOPBACK")))
	return !(v == "0" || v == "false" || v == "no")
}

func ValidateEngineRegistrationURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errEngineURLInvalid
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errEngineURLInvalid
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errEngineURLInvalid
	}
	if u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", errEngineURLInvalid
	}
	if u.Path != "" && u.Path != "/" {
		return "", errEngineURLInvalid
	}

	host := strings.ToLower(u.Hostname())
	if host == "" || strings.ContainsAny(host, " \t\r\n\\/@") {
		return "", errEngineURLInvalid
	}
	if port := u.Port(); port != "" {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return "", errEngineURLInvalid
		}
	}

	if allowed := engineAllowedHosts(); allowed != nil && !allowed[host] {
		return "", errEngineURLNotAllowed
	}
	if isLocalOrPrivateHost(host) && !engineLoopbackAllowed() {
		return "", errEngineURLNotAllowed
	}
	return u.Scheme + "://" + u.Host, nil
}

func isLocalOrPrivateHost(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

func engineRegistrationSecret() string {
	return strings.TrimSpace(os.Getenv("ENGINE_DISCOVERY_SECRET"))
}

func verifyRegistrationSignature(instanceID string, rec engineInstanceRecord) bool {
	secret := engineRegistrationSecret()
	if secret == "" {
		return true
	}
	if rec.Sig == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(instanceID + "|" + rec.URL))
	want := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(strings.ToLower(rec.Sig)), []byte(want))
}

var engineAddressState struct {
	mu   sync.Mutex
	urls []string
}

func recordAddressChange(current []string) (added, removed []string) {
	engineAddressState.mu.Lock()
	defer engineAddressState.mu.Unlock()

	prev := map[string]bool{}
	for _, u := range engineAddressState.urls {
		prev[u] = true
	}
	now := map[string]bool{}
	for _, u := range current {
		now[u] = true
		if !prev[u] {
			added = append(added, u)
		}
	}
	for _, u := range engineAddressState.urls {
		if !now[u] {
			removed = append(removed, u)
		}
	}
	engineAddressState.urls = append([]string(nil), current...)
	sort.Strings(added)
	sort.Strings(removed)
	return added, removed
}

type EngineInstance struct {
	ID          string  `json:"id"`
	URL         string  `json:"url"`
	Version     string  `json:"version,omitempty"`
	LastSeen    string  `json:"last_seen,omitempty"`
	StartedAt   int64   `json:"started_at,omitempty"`
	ActiveTasks int     `json:"active_tasks"`
	CPUPercent  float64 `json:"cpu_percent"`
	MemoryMB    float64 `json:"memory_mb"`
}

func ListLiveInstances(ctx context.Context, rdb db.RedisClient) ([]EngineInstance, error) {
	if rdb == nil {
		return nil, errEngineRegistryUnavailable
	}
	prefix := db.RedisKey("engine:instance:")
	keys, err := rdb.ScanAll(ctx, prefix+"*", 200)
	if err != nil {
		return nil, err
	}
	out := make([]EngineInstance, 0, len(keys))
	for _, key := range keys {
		data, err := rdb.Get(ctx, key).Bytes()
		if err != nil {
			continue
		}
		var rec engineInstanceRecord
		if json.Unmarshal(data, &rec) != nil || rec.URL == "" {
			continue
		}
		instanceID := strings.TrimPrefix(key, prefix)
		if !verifyRegistrationSignature(instanceID, rec) {
			continue
		}
		if _, err := ValidateEngineRegistrationURL(rec.URL); err != nil {
			continue
		}
		out = append(out, EngineInstance{
			ID:          instanceID,
			URL:         rec.URL,
			Version:     rec.Version,
			LastSeen:    rec.LastSeen,
			StartedAt:   rec.StartedAt,
			ActiveTasks: rec.ActiveTasks,
			CPUPercent:  rec.CPUPercent,
			MemoryMB:    rec.MemoryMB,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

var errEngineRegistryUnavailable = errors.New("engine registry unavailable")

func StartEngineDiscovery(ctx context.Context, rdb db.RedisClient, client *PythonClient) {
	SetAffinityRedis(rdb)
	if rdb == nil || client == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(engineDiscoveryInterval)
		defer ticker.Stop()
		slog.Info("engine discovery started",
			"interval_seconds", int(engineDiscoveryInterval.Seconds()))
		for {
			select {
			case <-ctx.Done():
				slog.Info("engine discovery stopped")
				return
			case <-ticker.C:
				applyDiscovery(ctx, rdb, client)
			}
		}
	}()
}

func applyDiscovery(ctx context.Context, rdb db.RedisClient, client *PythonClient) {
	dctx, cancel := context.WithTimeout(ctx, engineDiscoveryTimeout)
	defer cancel()

	prefix := db.RedisKey("engine:instance:")
	urls := make([]string, 0, 4)
	var cursor uint64
	for {
		keys, next, err := rdb.Scan(dctx, cursor, prefix+"*", 100).Result()
		if err != nil {
			slog.Debug("engine discovery scan failed", "error", err)
			break
		}
		for _, k := range keys {
			data, err := rdb.Get(dctx, k).Bytes()
			if err != nil {
				continue
			}
			var rec engineInstanceRecord
			if err := json.Unmarshal(data, &rec); err != nil || rec.URL == "" {
				continue
			}
			instanceID := strings.TrimPrefix(k, prefix)
			if !verifyRegistrationSignature(instanceID, rec) {
				slog.Warn("engine registration rejected: signature mismatch",
					"instance", instanceID, "url", rec.URL)
				continue
			}
			normalized, verr := ValidateEngineRegistrationURL(rec.URL)
			if verr != nil {
				slog.Warn("engine registration rejected: invalid url",
					"instance", instanceID, "url", rec.URL, "error", verr)
				continue
			}
			urls = append(urls, normalized)
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}

	urls = sortUnique(urls)
	added, removed := recordAddressChange(urls)
	if len(added) > 0 || len(removed) > 0 {
		slog.Info("engine address rotation",
			"added", added, "removed", removed, "active", len(urls))
	}
	if len(urls) > 0 {
		if client.SetAddresses(urls) {
			slog.Info("engine addresses updated via discovery", "instances", len(urls))
		}
		return
	}
	static := client.StaticAddresses()
	if len(static) > 0 && client.SetAddresses(static) {
		slog.Warn("engine registry empty; falling back to static addresses", "instances", len(static))
	}
}
