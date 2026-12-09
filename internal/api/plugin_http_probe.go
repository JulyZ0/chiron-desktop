package api


import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const mcpProbeMaxBody = 64 << 10

var mcpProbeClient = &http.Client{
	Timeout: 8 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func pluginURLHostRestricted(host string) bool {
	if host == "" {
		return false
	}
	lower := strings.ToLower(host)
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return isRestrictedIP(ip)
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return false
	}
	for _, ip := range ips {
		if isRestrictedIP(ip) {
			return true
		}
	}
	return false
}

func isRestrictedIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

func probeMCPHTTPServer(ctx context.Context, plugin MCPPlugin) (bool, string) {
	raw := strings.TrimSpace(plugin.URL)
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return false, "无效的 MCP 端点 URL"
	}
	if pluginURLHostRestricted(u.Hostname()) {
		return false, fmt.Sprintf(
			"SSRF 防护：%s 解析到环回/私网地址，引擎侧会拒绝连接该 server",
			u.Hostname(),
		)
	}
	endpoint := strings.TrimSuffix(raw, "/") + "/messages"
	payload := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":` +
		`{"protocolVersion":"2025-06-18","capabilities":{},` +
		`"clientInfo":{"name":"chiron","version":"1.0"}}}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint,
		strings.NewReader(payload))
	if err != nil {
		return false, "构造探测请求失败：" + err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")

	resp, err := mcpProbeClient.Do(req)
	if err != nil {
		return false, "连接失败：" + err.Error()
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return false, fmt.Sprintf(
			"端点可达，但需要授权（HTTP %d）。请先完成该 server 的 OAuth 授权或补全 token",
			resp.StatusCode,
		)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, mcpProbeMaxBody))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, fmt.Sprintf("端点返回 HTTP %d：%s", resp.StatusCode,
			strings.TrimSpace(string(body)))
	}
	if !strings.Contains(string(body), "jsonrpc") {
		return false, "响应不是 MCP JSON-RPC（未找到 initialize 应答）"
	}
	return true, "MCP 握手成功（HTTP SSE）"
}
