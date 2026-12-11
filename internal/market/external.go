package market

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"
)

type DocumentFetcher interface {
	FetchDocument(ctx context.Context, url string, maxBytes int) ([]byte, error)
}

const (
	MaxDocumentBytes     = 1 << 20
	MaxItemsPerSource    = 200
	maxConcurrentFetches = 4
	sourceRateWindow     = time.Minute
	sourceRateLimit      = 30
	maxCacheBytes        = 8 << 20
)

type Signature struct {
	KeyID string `json:"key_id"`
	Value string `json:"value"`
}

type cacheEntry struct {
	items     []Item
	fetchedAt time.Time
	bytes     int
}

type RemoteFetcher struct {
	docs        DocumentFetcher
	ttl         time.Duration
	timeout     time.Duration
	trustedKeys map[string]ed25519.PublicKey

	sem chan struct{}

	mu      sync.Mutex
	cache   map[string]*cacheEntry
	order   []string
	bytes   int
	flight  map[string]*flightCall
	recent  map[string][]time.Time
	nowFunc func() time.Time
}

type flightCall struct {
	done  chan struct{}
	items []Item
	stale bool
	err   error
}

type RemoteOptions struct {
	TTL         time.Duration
	Timeout     time.Duration
	TrustedKeys map[string]string
}

const (
	defaultCatalogTTL   = 5 * time.Minute
	defaultFetchTimeout = 8 * time.Second
	maxCatalogTTL       = time.Hour
	maxFetchTimeout     = time.Minute
)

func NewRemoteFetcher(docs DocumentFetcher, opts RemoteOptions) *RemoteFetcher {
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = defaultCatalogTTL
	}
	if ttl > maxCatalogTTL {
		ttl = maxCatalogTTL
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultFetchTimeout
	}
	if timeout > maxFetchTimeout {
		timeout = maxFetchTimeout
	}
	return &RemoteFetcher{
		docs:        docs,
		ttl:         ttl,
		timeout:     timeout,
		trustedKeys: parseTrustedKeys(opts.TrustedKeys),
		sem:         make(chan struct{}, maxConcurrentFetches),
		cache:       make(map[string]*cacheEntry),
		flight:      make(map[string]*flightCall),
		recent:      make(map[string][]time.Time),
		nowFunc:     time.Now,
	}
}

func parseTrustedKeys(in map[string]string) map[string]ed25519.PublicKey {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]ed25519.PublicKey, len(in))
	for id, b64 := range in {
		id = strings.TrimSpace(id)
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
		if err != nil || len(raw) != ed25519.PublicKeySize {
			slog.Warn("market: skip invalid trusted key", "key_id", id, "error", err)
			continue
		}
		out[id] = ed25519.PublicKey(raw)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (f *RemoteFetcher) Fetch(ctx context.Context, src Source) (FetchResult, error) {
	if strings.TrimSpace(src.URL) == "" {
		return FetchResult{}, NewSourceError("unknown_source", "source has no url")
	}

	if items, ok := f.fromCache(src.URL); ok {
		return FetchResult{Items: items}, nil
	}

	res := f.singleflight(ctx, src)
	return res, res.err
}

func (f *RemoteFetcher) singleflight(ctx context.Context, src Source) FetchResult {
	f.mu.Lock()
	if call, ok := f.flight[src.URL]; ok {
		f.mu.Unlock()
		select {
		case <-call.done:
			return FetchResult{Items: call.items, Stale: call.stale, err: call.err}
		case <-ctx.Done():
			return FetchResult{err: NewSourceError("source_timeout", "request cancelled")}
		}
	}
	call := &flightCall{done: make(chan struct{})}
	f.flight[src.URL] = call
	f.mu.Unlock()

	res := f.fetchAndParse(ctx, src)

	f.mu.Lock()
	call.items, call.stale, call.err = res.Items, res.Stale, res.err
	delete(f.flight, src.URL)
	f.mu.Unlock()
	close(call.done)
	return res
}

func (f *RemoteFetcher) fetchAndParse(ctx context.Context, src Source) FetchResult {
	if !f.allow(src.URL) {
		return f.degrade(src, NewSourceError("source_rate_limited", "too many fetches for this source"))
	}

	select {
	case f.sem <- struct{}{}:
		defer func() { <-f.sem }()
	case <-ctx.Done():
		return FetchResult{err: NewSourceError("source_timeout", "request cancelled")}
	}

	fetchCtx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()

	raw, err := f.docs.FetchDocument(fetchCtx, src.URL, MaxDocumentBytes)
	if err != nil {
		return f.degrade(src, classifyFetchError(err))
	}

	items, warns, perr := parseRemoteCatalog(raw, src.ID, src.URL)
	if perr != nil {
		return f.degrade(src, perr)
	}

	unsigned := 0
	for i := range items {
		items[i].Signed = items[i].Signature != nil
		if !items[i].Signed {
			unsigned++
		}
	}
	if unsigned > 0 {
		warns = append(warns, Warning{
			Source: src.ID,
			Reason: "unsigned_items",
			Detail: fmt.Sprintf("%d", unsigned),
		})
	}

	f.store(src.URL, items)
	return FetchResult{Items: items, Warnings: warns}
}

func (f *RemoteFetcher) degrade(src Source, err error) FetchResult {
	f.mu.Lock()
	entry, ok := f.cache[src.URL]
	f.mu.Unlock()
	if ok && len(entry.items) > 0 {
		stale := make([]Item, len(entry.items))
		copy(stale, entry.items)
		for i := range stale {
			stale[i].Stale = true
		}
		return FetchResult{
			Items:       stale,
			Stale:       true,
			StaleReason: errReason(err),
			err:         nil,
			Warnings: []Warning{{
				Source: src.ID,
				Reason: "stale_snapshot",
				Detail: errReason(err),
			}},
		}
	}
	return FetchResult{err: err}
}

// verify 用 ed25519 校验一个签名。
//
// **当前状态：完整实现，但未被调用。**
//
// `fetchAndParse` 做的是「签名存在性检查」而不是「签名有效性验证」：
//
//	items[i].Signed = items[i].Signature != nil
//	if !items[i].Signed { unsigned++ }
//	if unsigned > 0 { warns = append(..., Warning{Reason: "unsigned_items"}) }
//
// 也就是说，一个 JSON 里带 `"signature": {"key_id": "x", "value": "y"}`
// 的条目会被标成 `Signed: true`，**哪怕那个签名是随便编的**——它只是
// 让 `unsigned_items` 警告消失。
//
// `trustedKeys` 字段（`parseTrustedKeys` 解析出的公钥表）同样从未被读取。
//
// **没有接上的原因是签名覆盖范围未定义**：`Item.Signature` 是**每个
// 条目**的签名，而 `fetchAndParse` 手里只有整份目录文档的 `raw`。
// 要验证单个条目的签名，需要拿到**该条目的原始 JSON 片段**——而
// `parseRemoteItem(raw json.RawMessage, ...)` 里的那个 `raw` 正好是它，
// 但它没有向上传递。
//
// 所以正确的接线需要先改 `parseRemoteItem` 的返回（多返回原始字节）
// 或给 `Item` 加一个未导出字段。那是设计决策，不是顺手能改的。
//
// **这是 Python 源里没有的功能**（`python-engine` 没有 market 目录），
// 所以不是迁移遗漏，是 Go 侧新写但未完成的安全能力。
//
//nolint:unused // 保留：市场签名校验，见上方长注释（缺逐项原始字节，接线前无法生效）
func (f *RemoteFetcher) verify(sig *Signature, digest [32]byte) error {
	if f.trustedKeys == nil {
		return fmt.Errorf("no trusted keys configured")
	}
	pub, ok := f.trustedKeys[sig.KeyID]
	if !ok {
		return fmt.Errorf("unknown key_id %q", sig.KeyID)
	}
	raw, err := base64.StdEncoding.DecodeString(sig.Value)
	if err != nil {
		return fmt.Errorf("signature is not valid base64")
	}
	if !ed25519.Verify(pub, digest[:], raw) {
		return fmt.Errorf("ed25519 verify failed")
	}
	return nil
}

func (f *RemoteFetcher) allow(key string) bool {
	now := f.nowFunc()
	f.mu.Lock()
	defer f.mu.Unlock()
	window := f.recent[key]
	cut := now.Add(-sourceRateWindow)
	kept := window[:0]
	for _, t := range window {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= sourceRateLimit {
		f.recent[key] = kept
		return false
	}
	f.recent[key] = append(kept, now)
	return true
}

func (f *RemoteFetcher) fromCache(key string) ([]Item, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry, ok := f.cache[key]
	if !ok {
		return nil, false
	}
	if f.nowFunc().Sub(entry.fetchedAt) > f.ttl {
		return nil, false
	}
	out := make([]Item, len(entry.items))
	copy(out, entry.items)
	f.touchLocked(key)
	return out, true
}

func (f *RemoteFetcher) store(key string, items []Item) {
	size := estimateSize(items)
	f.mu.Lock()
	defer f.mu.Unlock()
	if old, ok := f.cache[key]; ok {
		f.bytes -= old.bytes
	}
	f.cache[key] = &cacheEntry{items: items, fetchedAt: f.nowFunc(), bytes: size}
	f.bytes += size
	f.touchLocked(key)
	f.evictLocked()
}

func (f *RemoteFetcher) touchLocked(key string) {
	for i, k := range f.order {
		if k == key {
			f.order = append(f.order[:i], f.order[i+1:]...)
			break
		}
	}
	f.order = append(f.order, key)
}

func (f *RemoteFetcher) evictLocked() {
	for f.bytes > maxCacheBytes && len(f.order) > 0 {
		victim := f.order[0]
		f.order = f.order[1:]
		if entry, ok := f.cache[victim]; ok {
			f.bytes -= entry.bytes
			delete(f.cache, victim)
		}
	}
}

func estimateSize(items []Item) int {
	total := 0
	for _, it := range items {
		total += len(it.ID) + len(it.Name) + len(it.Description) + len(it.Payload) + 128
	}
	return total
}

func classifyFetchError(err error) error {
	var se *SourceError
	if errors.As(err, &se) {
		return se
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline exceeded"):
		return NewSourceError("source_timeout", err.Error())
	case strings.Contains(msg, "payload_too_large") || strings.Contains(msg, "too large"):
		return NewSourceError("payload_too_large", err.Error())
	}
	return NewSourceError("source_unreachable", err.Error())
}

type remoteCatalog struct {
	Version int               `json:"version"`
	Items   []json.RawMessage `json:"items"`
}

var remoteCatalogKeys = map[string]bool{
	"version":   true,
	"items":     true,
	"signature": true,
}

var remoteItemKeys = map[string]bool{
	"kind":         true,
	"id":           true,
	"name":         true,
	"description":  true,
	"version":      true,
	"author":       true,
	"tags":         true,
	"homepage":     true,
	"payload":      true,
	"requires":     true,
	"manifest_url": true,
	"sha256":       true,
	"signature":    true,
	"min_engine":   true,
}

func parseRemoteCatalog(raw []byte, sourceID, sourceURL string) ([]Item, []Warning, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, nil, NewSourceError("source_invalid", "catalog is not a JSON object")
	}
	for k := range top {
		if !remoteCatalogKeys[k] {
			return nil, nil, NewSourceError("source_invalid", "unexpected top-level field: "+k)
		}
	}

	var cat remoteCatalog
	if err := json.Unmarshal(raw, &cat); err != nil {
		return nil, nil, NewSourceError("source_invalid", "catalog shape is invalid: "+err.Error())
	}
	if cat.Version != 1 {
		return nil, nil, NewSourceError("source_invalid", "unsupported catalog version")
	}

	items := make([]Item, 0, len(cat.Items))
	warnings := make([]Warning, 0, 4)
	for _, rawItem := range cat.Items {
		if len(items) >= MaxItemsPerSource {
			warnings = append(warnings, Warning{
				Source: sourceID,
				Reason: "items_truncated",
				Detail: fmt.Sprintf("%d", MaxItemsPerSource),
			})
			break
		}
		item, reason := parseRemoteItem(rawItem, sourceID)
		if reason != "" {
			warnings = append(warnings, Warning{Source: sourceID, Reason: reason})
			continue
		}
		items = append(items, item)
	}
	return items, warnings, nil
}

func parseRemoteItem(raw json.RawMessage, sourceID string) (Item, string) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return Item{}, "invalid_item"
	}
	for k := range probe {
		if !remoteItemKeys[k] {
			return Item{}, "unknown_item_field"
		}
	}

	var def itemDef
	if err := json.Unmarshal(raw, &def); err != nil {
		return Item{}, "invalid_item"
	}
	if _, err := ParseKind(string(def.Kind)); err != nil {
		return Item{}, "unsupported_kind"
	}
	if msg := validateRemoteDef(def); msg != "" {
		return Item{}, "invalid_item"
	}

	item := Item{
		Kind:        def.Kind,
		ID:          def.ID,
		Name:        def.Name,
		Description: def.Description,
		Version:     def.Version,
		Author:      def.Author,
		Tags:        def.Tags,
		Homepage:    def.Homepage,
		Payload:     def.Payload,
		Requires:    def.Requires,
		Source:      sourceID,
		ManifestURL: def.ManifestURL,
		SHA256:      strings.ToLower(strings.TrimSpace(def.SHA256)),
		Signature:   def.Signature,
		MinEngine:   def.MinEngine,
	}
	if item.ManifestURL == "" {
		return Item{}, "missing_manifest_url"
	}
	return item, ""
}

func validateRemoteDef(d itemDef) string {
	if strings.TrimSpace(d.ID) == "" {
		return "id is required"
	}
	if !strings.HasPrefix(d.ID, string(d.Kind)+":") {
		return fmt.Sprintf("id %q must be prefixed with %q", d.ID, string(d.Kind)+":")
	}
	if strings.TrimSpace(d.Name) == "" {
		return "name is required"
	}
	manifest := strings.TrimSpace(d.ManifestURL)
	if manifest == "" {
		return "manifest_url is required"
	}
	if !strings.HasPrefix(strings.ToLower(manifest), "https://") {
		return "manifest_url must use https"
	}
	if len(d.Payload) > 0 && string(d.Payload) != "null" {
		var probe map[string]any
		if err := json.Unmarshal(d.Payload, &probe); err != nil {
			return "payload must be a JSON object"
		}
	}
	if h := strings.TrimSpace(d.SHA256); h != "" {
		if len(h) != 64 {
			return "sha256 must be 64 hex characters"
		}
		if _, err := hex.DecodeString(h); err != nil {
			return "sha256 must be hex"
		}
	}
	if sig := d.Signature; sig != nil {
		if strings.TrimSpace(sig.KeyID) == "" || strings.TrimSpace(sig.Value) == "" {
			return "signature requires key_id and value"
		}
	}
	return ""
}

func SourceIDFromURL(url string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(url)))
	return "src_" + hex.EncodeToString(sum[:8])
}

func SourceNameFromURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return trimmed
	}
	path := strings.TrimSuffix(u.Path, "/")
	name := u.Host
	if idx := strings.LastIndex(path, "/"); idx >= 0 && idx+1 < len(path) {
		last := path[idx+1:]
		last = strings.TrimSuffix(last, ".json")
		if last != "" {
			name = u.Host + "/" + last
		}
	}
	return name
}
