package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// SearXNG 后端：管理员配置实例地址后，web_search 优先走它；任何失败都
// 回退 DuckDuckGo HTML，结果里保留 fallback_reason（见 webSearch）。
//
// 请求契约：
//
//	GET  <base_url>/search?q=...&format=json[&language=...]
//	Accept: application/json
//	→ {"results":[{"title","url","content"}, ...]}
//
// 实例必须在 settings.yml 的 search.formats 里启用 json；否则会返回
// HTML 或 403，这里给出可操作的中文提示，而不是一句 "decode failed"。
const searxngMaxBodyBytes = 4 << 20

func (e *Executor) searxngSearch(query string, maxResults int, cfg SearchConfig) (map[string]any, error) {
	results, err := fetchSearXNG(context.Background(), cfg, query, maxResults)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"query":    query,
		"count":    len(results),
		"results":  results,
		"provider": "searxng",
	}, nil
}

func fetchSearXNG(ctx context.Context, cfg SearchConfig, query string, maxResults int) ([]map[string]any, error) {
	if maxResults <= 0 {
		maxResults = SearchMaxResults
	}
	cfg = cfg.normalized()
	if cfg.BaseURL == "" {
		return nil, fmt.Errorf("searxng base_url 为空")
	}

	target := cfg.BaseURL + "/search"
	values := url.Values{"q": {query}, "format": {"json"}}
	if !strings.EqualFold(cfg.Language, "auto") {
		values.Set("language", cfg.Language)
	}
	target += "?" + values.Encode()

	if reason := validateSearchTarget(target, cfg.AllowPrivate); reason != "" {
		return nil, fmt.Errorf("unsafe searxng url: %s", reason)
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid searxng url: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "ChironDesktop/1.0 (+local)")

	response, err := newSearchHTTPClient(cfg).Do(request)
	if err != nil {
		return nil, fmt.Errorf("searxng request failed: %w", err)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusUnauthorized {
		return nil, fmt.Errorf("searxng returned HTTP %d：实例可能未启用 JSON 输出，请在 settings.yml 的 search.formats 中加入 json", response.StatusCode)
	}
	if response.StatusCode >= 400 {
		return nil, fmt.Errorf("searxng returned HTTP %d", response.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, searxngMaxBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("read searxng response: %w", err)
	}

	var payload struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		if strings.Contains(strings.ToLower(string(body)), "<html") {
			return nil, fmt.Errorf("searxng 未返回 JSON：请在 settings.yml 的 search.formats 中加入 json")
		}
		return nil, fmt.Errorf("decode searxng response: %w", err)
	}

	limit := maxResults
	if len(payload.Results) < limit {
		limit = len(payload.Results)
	}
	out := make([]map[string]any, 0, limit)
	for _, item := range payload.Results {
		if len(out) >= maxResults {
			break
		}
		title := strings.TrimSpace(item.Title)
		link := strings.TrimSpace(item.URL)
		if title == "" || link == "" {
			continue
		}
		snippet := strings.TrimSpace(item.Content)
		if snippet != "" {
			snippet = externalWebNotice + "\n" + snippet
		}
		out = append(out, map[string]any{"title": title, "url": link, "snippet": snippet})
	}
	return out, nil
}

// ProbeSearXNG 供管理端"测试连接"使用：请求一次最小查询，返回可读结果。
func ProbeSearXNG(ctx context.Context, cfg SearchConfig) map[string]any {
	results, err := fetchSearXNG(ctx, cfg, "chiron", 1)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	return map[string]any{"ok": true, "result_count": len(results)}
}

func validateSearchTarget(raw string, allowPrivate bool) string {
	if allowPrivate {
		return ValidateAdminURL(raw)
	}
	return ValidateURL(raw)
}

// newSearchHTTPClient 为 SearXNG 构造带 SSRF 保护的客户端。
//
// allow_private=true 时跳过私网检查（管理员明确配置的内网实例）；
// 否则与 web_fetch 一样，在 DNS 解析与连接两个阶段都复查。
func newSearchHTTPClient(cfg SearchConfig) *http.Client {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = SearchTimeout
	}
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return fmt.Errorf("too many redirects")
			}
			if reason := validateSearchTarget(req.URL.String(), cfg.AllowPrivate); reason != "" {
				return fmt.Errorf("redirect to unsafe url: %s", reason)
			}
			return nil
		},
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				host, portText, splitErr := net.SplitHostPort(address)
				if splitErr != nil {
					host, portText = address, ""
				}
				port := 0
				if portText != "" {
					_, _ = fmt.Sscanf(portText, "%d", &port)
				}
				if !cfg.AllowPrivate {
					if _, reason := ResolveValidatedIPs(host, port, DefaultResolver); reason != "" {
						return nil, fmt.Errorf("blocked at connect: %s", reason)
					}
				}
				dialer := &net.Dialer{Timeout: 10 * time.Second}
				return dialer.DialContext(ctx, network, address)
			},
		},
	}
}
