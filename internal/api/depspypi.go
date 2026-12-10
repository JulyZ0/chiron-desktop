package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// 这一层对应 `python-engine/app/api/deps.py` 的 PyPI 查询部分
// （`_lookup_pypi` / `_cache_get` / `_cache_put`）。
//
// 三条行为要点：
//
//	404         → 正常返回「没找到」，不是错误
//	>=500 / 非 JSON → 502（PyPI 侧坏了，不是用户输错了）
//	缓存 60 秒   → PyPI 的同一查询在管理页会被连点，没有缓存就是连发请求
const (
	// DepsPyPITimeout 是单次 PyPI 请求的超时。
	DepsPyPITimeout = 8 * time.Second
	// DepsPyPICacheTTL 是缓存有效期。
	DepsPyPICacheTTL = 60 * time.Second
	// DepsPyPICacheMaxEntries 是缓存条数上限。
	DepsPyPICacheMaxEntries = 200
)

// DepsPyPIBaseURL 是 PyPI 的根地址。
//
// 是变量而不是常量：测试要把它指到 httptest 上。生产路径不读环境变量——
// 换索引源是 pip 的事（`PIP_INDEX_URL`），元数据查询就该问官方 PyPI，
// 否则「搜到的版本」与「装上的版本」会来自两个不同的索引。
var DepsPyPIBaseURL = "https://pypi.org"

// DepsPyPIClient 是查询用的 HTTP 客户端。
var DepsPyPIClient = &http.Client{Timeout: DepsPyPITimeout}

// DepsPyPIDirectClient 在代理配置坏掉时兜底：不读环境里的代理。
//
// 对应 Python 侧 `httpx.InvalidURL` 之后 `trust_env=False` 的重试：
// 一个写错的 `HTTPS_PROXY` 不该让「搜个包」永久失败。
var DepsPyPIDirectClient = &http.Client{
	Timeout: DepsPyPITimeout,
	Transport: &http.Transport{
		Proxy: nil,
	},
}

// DepsPyPICacheEntry 是一条缓存。
type DepsPyPICacheEntry struct {
	StoredAt time.Time
	Value    map[string]any
}

var (
	depsPyPICacheMu  sync.Mutex
	depsPyPICache    = map[string]DepsPyPICacheEntry{}
	depsPyPICacheKey []string
	depsPyPINow      = time.Now
)

// depsPyPICacheGet 取缓存。
//
// 对应 `_cache_get`。过期的条目**顺手删掉**，不让它占着名额。
func depsPyPICacheGet(key string) (map[string]any, bool) {
	depsPyPICacheMu.Lock()
	defer depsPyPICacheMu.Unlock()
	entry, ok := depsPyPICache[key]
	if !ok {
		return nil, false
	}
	if depsPyPINow().Sub(entry.StoredAt) > DepsPyPICacheTTL {
		delete(depsPyPICache, key)
		depsPyPICacheKey = depsRemoveString(depsPyPICacheKey, key)
		return nil, false
	}
	return entry.Value, true
}

// depsPyPICachePut 写缓存。
//
// 对应 `_cache_put`。满了就**丢掉最早的一半**，而不是丢一条：
// 一条条丢会让每次写都触发一次淘汰，一半一半地丢摊薄了那个代价。
func depsPyPICachePut(key string, value map[string]any) {
	depsPyPICacheMu.Lock()
	defer depsPyPICacheMu.Unlock()
	if _, exists := depsPyPICache[key]; !exists {
		if len(depsPyPICacheKey) >= DepsPyPICacheMaxEntries {
			drop := DepsPyPICacheMaxEntries / 2
			for _, stale := range depsPyPICacheKey[:drop] {
				delete(depsPyPICache, stale)
			}
			depsPyPICacheKey = append([]string(nil), depsPyPICacheKey[drop:]...)
		}
		depsPyPICacheKey = append(depsPyPICacheKey, key)
	}
	depsPyPICache[key] = DepsPyPICacheEntry{StoredAt: depsPyPINow(), Value: value}
}

// depsResetPyPICache 清空缓存（测试用）。
func depsResetPyPICache() {
	depsPyPICacheMu.Lock()
	defer depsPyPICacheMu.Unlock()
	depsPyPICache = map[string]DepsPyPICacheEntry{}
	depsPyPICacheKey = nil
}

func depsRemoveString(values []string, target string) []string {
	out := values[:0]
	for _, value := range values {
		if value == target {
			continue
		}
		out = append(out, value)
	}
	return out
}

// DepsPyPILookupError 是 PyPI 查询失败。
//
// 保留状态码：调用方要区分「PyPI 挂了（>=500）」与「这个包不存在（404）」。
type DepsPyPILookupError struct {
	Status  int
	Message string
}

func (e *DepsPyPILookupError) Error() string {
	if e.Status > 0 {
		return fmt.Sprintf("%s (status %d)", e.Message, e.Status)
	}
	return e.Message
}

// LookupDepsPyPI 查一个包在 PyPI 上的元信息。
//
// 对应 `_lookup_pypi`。返回的 map 是**响应体本身**（`query` / `results` /
// `count` / `found`），handler 只再加一个 `cached` 字段——与 Python 的
// `{**result, "cached": False}` 一致。
func LookupDepsPyPI(ctx context.Context, name string) (map[string]any, error) {
	target := strings.TrimRight(DepsPyPIBaseURL, "/") + "/pypi/" + url.PathEscape(name) + "/json"
	body, status, err := depsFetchPyPI(ctx, target)
	if err != nil {
		return nil, err
	}

	switch {
	case status == http.StatusNotFound:
		return map[string]any{
			"query": name, "results": []any{}, "count": 0, "found": false,
		}, nil
	case status >= 500:
		return nil, &DepsPyPILookupError{
			Status:  status,
			Message: fmt.Sprintf("PyPI returned %d", status),
		}
	case status < 200 || status >= 300:
		return nil, &DepsPyPILookupError{
			Status:  status,
			Message: fmt.Sprintf("PyPI returned %d", status),
		}
	}

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("PyPI returned non-JSON payload: %v", err)
	}
	info, ok := payload["info"].(map[string]any)
	if !ok {
		return map[string]any{
			"query": name, "results": []any{}, "count": 0, "found": false,
		}, nil
	}

	projectURL := depsAnyString(info["project_url"])
	homePage := depsAnyString(info["home_page"])
	pkgName := depsAnyString(info["name"])
	if pkgName == "" {
		pkgName = name
	}
	entry := map[string]any{
		"name":            pkgName,
		"version":         depsAnyString(info["version"]),
		"summary":         depsAnyString(info["summary"]),
		"requires_python": depsAnyString(info["requires_python"]),
		"homepage":        depsFirstNonEmpty(homePage, projectURL),
	}
	return map[string]any{
		"query":   name,
		"results": []any{entry},
		"count":   1,
		"found":   true,
	}, nil
}

// depsFetchPyPI 发一次请求，返回体与状态码。
//
// 代理配置坏掉时（URL 解析失败 / 连接建立失败），用不读环境代理的
// 客户端再试一次——对应 Python 侧捕获 `httpx.InvalidURL` 之后的直连重试。
func depsFetchPyPI(ctx context.Context, target string) ([]byte, int, error) {
	read := func(client *http.Client) ([]byte, int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Accept", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			return nil, resp.StatusCode, err
		}
		return body, resp.StatusCode, nil
	}

	body, status, err := read(DepsPyPIClient)
	if err == nil {
		return body, status, nil
	}
	if DepsPyPIDirectClient == nil {
		return nil, 0, err
	}
	body, status, directErr := read(DepsPyPIDirectClient)
	if directErr != nil {
		return nil, 0, err
	}
	return body, status, nil
}

// depsAnyString 把 JSON 值转成字符串（缺省空串）。
func depsAnyString(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// depsFirstNonEmpty 返回第一个非空值。
func depsFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
