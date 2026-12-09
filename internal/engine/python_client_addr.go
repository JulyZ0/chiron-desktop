package engine

import (
	"context"
	"hash/fnv"
	"log/slog"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

type pyAddrEntry struct {
	url           string
	cooldownUntil int64
}

func normalizeURLs(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		a := strings.TrimSpace(raw)
		if a == "" {
			continue
		}
		if !strings.HasPrefix(a, "http://") && !strings.HasPrefix(a, "https://") {
			a = "http://" + a
		}
		if _, dup := seen[a]; dup {
			continue
		}
		seen[a] = struct{}{}
		out = append(out, a)
	}
	return out
}
func (c *PythonClient) snapshot() []pyAddrEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]pyAddrEntry, len(c.addrs))
	copy(out, c.addrs)
	return out
}
func (c *PythonClient) StaticAddresses() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]string(nil), c.staticAddrs...)
}
func (c *PythonClient) SetAddresses(urls []string) bool {
	list := normalizeURLs(urls)
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(list) == len(c.addrs) {
		same := true
		for i := range list {
			if c.addrs[i].url != list[i] {
				same = false
				break
			}
		}
		if same {
			return false
		}
	}

	old := make(map[string]int64, len(c.addrs))
	for _, e := range c.addrs {
		old[e.url] = e.cooldownUntil
	}
	next := make([]pyAddrEntry, len(list))
	for i, u := range list {
		next[i] = pyAddrEntry{url: u, cooldownUntil: old[u]}
	}
	c.addrs = next
	return true
}
func (c *PythonClient) markFailure(addr string) {
	until := time.Now().Add(pythonCooldown).Unix()
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.addrs {
		if c.addrs[i].url == addr {
			c.addrs[i].cooldownUntil = until
			return
		}
	}
}
func (c *PythonClient) markSuccess(addr string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.addrs {
		if c.addrs[i].url == addr {
			c.addrs[i].cooldownUntil = 0
			return
		}
	}
}
func (c *PythonClient) pickAddress() string {
	entries := c.snapshot()
	if len(entries) == 0 {
		return "http://localhost:8000"
	}
	now := time.Now().Unix()
	start := int(atomic.AddUint64(&c.counter, 1)) % len(entries)
	for i := 0; i < len(entries); i++ {
		idx := (start + i) % len(entries)
		if entries[idx].cooldownUntil <= now {
			return entries[idx].url
		}
	}
	earliestIdx := 0
	for i := 1; i < len(entries); i++ {
		if entries[i].cooldownUntil < entries[earliestIdx].cooldownUntil {
			earliestIdx = i
		}
	}
	return entries[earliestIdx].url
}
func (c *PythonClient) addressFor(ctx context.Context) string {
	entries := c.snapshot()
	if len(entries) == 0 {
		return c.pickAddress()
	}
	key := sessionFromCtx(ctx)
	if key == "" {
		return c.pickAddress()
	}
	if runAffinityFromCtx(ctx) {
		if url, rec, ok := RunOwnerURL(ctx, key); ok {
			if c.isKnownHealthy(url) {
				return url
			}
			slog.Info("python engine: run owner instance unavailable, falling back to hash",
				"session", key[:min(len(key), 16)],
				"owner_instance", rec.InstanceID, "owner_url", url)
		}
	}
	now := time.Now().Unix()
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	start := int(h.Sum32()) % len(entries)
	for i := 0; i < len(entries); i++ {
		idx := (start + i) % len(entries)
		if entries[idx].cooldownUntil <= now {
			if i > 0 {
				slog.Info("python engine: session affinity drifted",
					"session", key[:min(len(key), 16)], "from", entries[start].url, "to", entries[idx].url)
			}
			return entries[idx].url
		}
	}
	earliestIdx := 0
	for i := 1; i < len(entries); i++ {
		if entries[i].cooldownUntil < entries[earliestIdx].cooldownUntil {
			earliestIdx = i
		}
	}
	return entries[earliestIdx].url
}
func sortUnique(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	sort.Strings(in)
	out := in[:1]
	for _, s := range in[1:] {
		if s != out[len(out)-1] {
			out = append(out, s)
		}
	}
	return out
}
