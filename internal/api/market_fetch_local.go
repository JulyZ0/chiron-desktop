package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// 市场文档抓取（`/v1/internal/market/fetch`）的 Go 实现。
//
// 对应 Python `app/api/internal_market.py`：
//
//	强制 https（`SSRF_ALLOW_PRIVATE_HOSTS` 里的主机可放宽到 http）
//	**手动跟随重定向**：每一跳都重新做 SSRF 校验（用 `http.Client` 的自动跟随
//	就校验不到中间跳）
//	先看 `Content-Length`，再在流式读取时累计，两处都卡 `max_bytes`
//	返回 {ok, body(base64), sha256, content_type, bytes} 或 {ok:false, error, detail, max_bytes}
//
// 错误码与 Python `_classify` 一一对应：`insecure_scheme` / `blocked_url` /
// `too_many_redirects` / `invalid_url` / `source_timeout` / `payload_too_large` /
// `bad_status` / `source_unreachable`。**码值是契约**，网关下游按它做卡片文案。
const (
	// marketMaxRedirects 是最多重定向跳数（与 Python `_MAX_REDIRECTS` 一致）。
	marketMaxRedirects = 5
)

// marketFetchHopTimeout 是单跳超时。
//
// 不复用 `marketFetchTimeout(cfg)`：那是"整个文档抓取的预算"（来自配置），
// 而这里是单次 HTTP 请求的超时，语义不同。
const marketFetchHopTimeout = 30 * time.Second

// marketRedirectStatus 是会被跟随的状态码。
var marketRedirectStatus = map[int]bool{301: true, 302: true, 303: true, 307: true, 308: true}

// MarketFetchResult 是对外的抓取结果。
type MarketFetchResult struct {
	OK          bool   `json:"ok"`
	Body        string `json:"body,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	Bytes       int    `json:"bytes,omitempty"`
	Error       string `json:"error,omitempty"`
	Detail      string `json:"detail,omitempty"`
	MaxBytes    int    `json:"max_bytes,omitempty"`
}

// FetchMarketDocument 抓取一个市场文档。
func FetchMarketDocument(ctx context.Context, rawURL string, maxBytes int) MarketFetchResult {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return MarketFetchResult{Error: "invalid_url", Detail: "url is empty"}
	}
	if maxBytes <= 0 {
		maxBytes = MarketMaxDocumentBytes
	}
	if maxBytes > MarketMaxDocumentBytes {
		maxBytes = MarketMaxDocumentBytes
	}

	raw, contentType, code, detail := fetchMarketBody(ctx, trimmed, maxBytes)
	if code != "" {
		return MarketFetchResult{Error: code, Detail: detail, MaxBytes: maxBytes}
	}
	sum := sha256.Sum256(raw)
	return MarketFetchResult{
		OK:          true,
		Body:        base64Std(raw),
		SHA256:      hex.EncodeToString(sum[:]),
		ContentType: contentType,
		Bytes:       len(raw),
	}
}

// fetchMarketBody 执行抓取（含重定向与大小限制）。
func fetchMarketBody(ctx context.Context, startURL string, maxBytes int) ([]byte, string, string, string) {
	if code, detail := requireMarketHTTPS(startURL); code != "" {
		return nil, "", code, detail
	}

	client := &http.Client{
		Timeout: marketFetchHopTimeout,
		// **禁止自动跟随**：每一跳都要自己校验。
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	current := startURL
	for hop := 0; hop <= marketMaxRedirects; hop++ {
		if reason := tools.ValidateURL(current); reason != "" {
			return nil, "", classifyMarketURLProblem(reason), reason
		}
		parsed, parseErr := url.Parse(current)
		if parseErr != nil {
			return nil, "", "invalid_url", parseErr.Error()
		}
		port := 80
		if parsed.Scheme == "https" {
			port = 443
		}
		if !marketPrivateHostAllowed(parsed.Hostname()) {
			if _, reason := tools.ResolveValidatedIPs(parsed.Hostname(), port, tools.DefaultResolver); reason != "" {
				return nil, "", "blocked_url", reason
			}
		}

		request, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, current, nil)
		if reqErr != nil {
			return nil, "", "invalid_url", reqErr.Error()
		}
		request.Header.Set("User-Agent", "ChironDesktop/1.0 (+market)")

		response, doErr := client.Do(request)
		if doErr != nil {
			if errors.Is(doErr, context.DeadlineExceeded) {
				return nil, "", "source_timeout", doErr.Error()
			}
			return nil, "", "source_unreachable", doErr.Error()
		}

		if marketRedirectStatus[response.StatusCode] {
			location := strings.TrimSpace(response.Header.Get("Location"))
			_ = response.Body.Close()
			if location == "" {
				return nil, "", "invalid_url", "redirect without location header"
			}
			next, resolveErr := parsed.Parse(location)
			if resolveErr != nil {
				return nil, "", "invalid_url", resolveErr.Error()
			}
			current = next.String()
			continue
		}

		if response.StatusCode >= 400 {
			_ = response.Body.Close()
			return nil, "", "bad_status", fmt.Sprintf("HTTP %d", response.StatusCode)
		}

		if declared := strings.TrimSpace(response.Header.Get("Content-Length")); declared != "" {
			if size, convErr := parsePositiveInt(declared); convErr == nil && size > int64(maxBytes) {
				_ = response.Body.Close()
				return nil, "", "payload_too_large",
					fmt.Sprintf("declared size %d exceeds limit %d", size, maxBytes)
			}
		}

		body, readErr := readCapped(response.Body, maxBytes)
		contentType := response.Header.Get("Content-Type")
		_ = response.Body.Close()
		if readErr != nil {
			return nil, "", "payload_too_large", readErr.Error()
		}
		return body, contentType, "", ""
	}
	return nil, "", "too_many_redirects", fmt.Sprintf("too many redirects: %s", startURL)
}

// requireMarketHTTPS 强制 https（放行名单里的主机可用 http）。
func requireMarketHTTPS(raw string) (string, string) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "invalid_url", err.Error()
	}
	if parsed.Scheme == "https" {
		return "", ""
	}
	host := strings.ToLower(parsed.Hostname())
	if parsed.Scheme == "http" && host != "" && marketPrivateHostAllowed(host) {
		return "", ""
	}
	return "insecure_scheme",
		fmt.Sprintf("blocked scheme: %s (market sources must use https)", parsed.Scheme)
}

// classifyMarketURLProblem 把 SSRF 的拒绝原因映射成错误码。
func classifyMarketURLProblem(reason string) string {
	lower := strings.ToLower(reason)
	switch {
	case strings.Contains(lower, "blocked scheme"):
		return "insecure_scheme"
	case strings.Contains(lower, "cannot resolve"):
		return "source_unreachable"
	case strings.Contains(lower, "blocked"):
		return "blocked_url"
	default:
		return "invalid_url"
	}
}

// marketPrivateHostAllowed 判断主机是否在 SSRF 放行名单里。
func marketPrivateHostAllowed(host string) bool {
	_, ok := tools.AllowedPrivateHosts()[strings.ToLower(strings.TrimSpace(host))]
	return ok
}

// readCapped 流式读取并卡上限。
func readCapped(reader io.Reader, limit int) ([]byte, error) {
	buffer := make([]byte, 0, 64*1024)
	chunk := make([]byte, 64*1024)
	total := 0
	for {
		n, err := reader.Read(chunk)
		if n > 0 {
			total += n
			if total > limit {
				return nil, fmt.Errorf("payload exceeds %d bytes", limit)
			}
			buffer = append(buffer, chunk[:n]...)
		}
		if err == io.EOF {
			return buffer, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// base64Std 是标准 base64（Python 侧用 base64.b64encode，不带换行）。
func base64Std(raw []byte) string {
	return base64.StdEncoding.EncodeToString(raw)
}

// parsePositiveInt 解析十进制非负整数。
func parsePositiveInt(text string) (int64, error) {
	var value int64
	if text == "" {
		return 0, errors.New("empty")
	}
	for _, ch := range text {
		if ch < '0' || ch > '9' {
			return 0, errors.New("not a number")
		}
		value = value*10 + int64(ch-'0')
		if value < 0 {
			return 0, errors.New("overflow")
		}
	}
	return value, nil
}
