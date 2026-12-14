package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	netcfg "github.com/JulyZ0/chiron-desktop/internal/config/netcfg"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"net"
)

type PluginOAuth struct {
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	Scopes       string `json:"scopes,omitempty"`
	RedirectURI  string `json:"redirect_uri,omitempty"`
}

const oauthStateTTL = 10 * time.Minute

func normalizePluginOAuth(in *PluginOAuth) *PluginOAuth {
	if in == nil {
		return nil
	}
	out := &PluginOAuth{
		ClientID:     strings.TrimSpace(in.ClientID),
		ClientSecret: strings.TrimSpace(in.ClientSecret),
		Scopes:       normalizeScopes(in.Scopes),
		RedirectURI:  strings.TrimSpace(in.RedirectURI),
	}
	if out.ClientID == "" && out.ClientSecret == "" && out.Scopes == "" && out.RedirectURI == "" {
		return nil
	}
	return out
}

func validatePluginOAuth(in *PluginOAuth, transport string) error {
	o := normalizePluginOAuth(in)
	if o == nil {
		return nil
	}
	t := strings.TrimSpace(transport)
	if t == "" {
		t = TransportStdio
	}
	if t != TransportHTTPSSE {
		return fmt.Errorf("oauth is only valid for %s transport", TransportHTTPSSE)
	}
	if o.ClientID == "" && (o.ClientSecret != "" || o.Scopes != "") {
		return fmt.Errorf("oauth.client_id is required when oauth.client_secret or oauth.scopes is set")
	}
	if o.RedirectURI != "" {
		if err := validatePluginURL(o.RedirectURI); err != nil {
			return fmt.Errorf("oauth.redirect_uri: %v", err)
		}
	}
	return nil
}

type oauthPendingEntry struct {
	UserID    string `json:"user_id"`
	Name      string `json:"name"`
	ExpiresAt int64  `json:"expires_at"`
}

func (h *PluginHandler) oauthStatePath() string {
	return filepath.Join(h.dataDir, "oauth_state.json")
}

func (h *PluginHandler) readOAuthStates() map[string]oauthPendingEntry {
	data, err := os.ReadFile(h.oauthStatePath())
	if err != nil {
		return map[string]oauthPendingEntry{}
	}
	var out map[string]oauthPendingEntry
	if json.Unmarshal(data, &out) != nil || out == nil {
		return map[string]oauthPendingEntry{}
	}
	return out
}

func (h *PluginHandler) writeOAuthStates(states map[string]oauthPendingEntry) error {
	if err := os.MkdirAll(h.dataDir, 0o700); err != nil {
		return err
	}
	encoded, err := json.Marshal(states)
	if err != nil {
		return err
	}
	tmp := h.oauthStatePath() + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, h.oauthStatePath())
}

func (h *PluginHandler) putOAuthStateFile(state string, entry oauthPendingEntry) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	states := h.readOAuthStates()
	now := time.Now().Unix()
	for k, v := range states {
		if v.ExpiresAt <= now {
			delete(states, k)
		}
	}
	states[state] = entry
	return h.writeOAuthStates(states)
}

func (h *PluginHandler) takeOAuthStateFile(state string) (oauthPendingEntry, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	states := h.readOAuthStates()
	entry, ok := states[state]
	if !ok {
		return oauthPendingEntry{}, false
	}
	delete(states, state)
	if err := h.writeOAuthStates(states); err != nil {
		slog.Warn("mcp oauth: failed to persist state store", "error", err)
	}
	if entry.ExpiresAt <= time.Now().Unix() {
		return oauthPendingEntry{}, false
	}
	return entry, true
}

func (h *PluginHandler) oauthRedirectURI(p MCPPlugin) string {
	if p.OAuth != nil && strings.TrimSpace(p.OAuth.RedirectURI) != "" {
		return strings.TrimSpace(p.OAuth.RedirectURI)
	}
	base := strings.TrimSpace(h.cfg.PublicBaseURL)
	if base == "" {
		port := strings.TrimSpace(h.cfg.Port)
		if port == "" {
			port = "8080"
		}
		base = "http://" + net.JoinHostPort(netcfg.Loopback, port)
	}
	return strings.TrimRight(base, "/") + "/v1/plugins/oauth/callback"
}

type pyOAuthBeginResp struct {
	AuthorizeURL string `json:"authorize_url"`
	State        string `json:"state"`
}

type pyOAuthStatusResp struct {
	Authorized bool    `json:"authorized"`
	Scope      string  `json:"scope"`
	ExpiresAt  float64 `json:"expires_at"`
	Expired    bool    `json:"expired"`
}

func (h *PluginHandler) BeginOAuth(w http.ResponseWriter, r *http.Request) {
	userID := h.resolveUser(r)
	if userID == "" {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	name := r.PathValue("name")
	plugins, err := h.readPlugins(userID)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "读取插件配置失败"})
		return
	}
	idx := -1
	for i := range plugins {
		if plugins[i].Name == name {
			idx = i
			break
		}
	}
	if idx < 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "插件不存在"})
		return
	}
	plugin := plugins[idx]
	if transportOf(plugin) != TransportHTTPSSE {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "只有 http_sse 传输的插件需要 OAuth 授权"})
		return
	}
	if !pluginApprovedFor(plugin) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "请先在该插件卡片上点「授权」确认运行它，再发起 OAuth 授权"})
		return
	}
	if plugin.OAuth == nil || strings.TrimSpace(plugin.OAuth.ClientID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "该插件未配置 OAuth client_id"})
		return
	}
	if h.python == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "引擎未就绪"})
		return
	}
	req := map[string]any{
		"user_id":      userID,
		"server_name":  plugin.Name,
		"server_url":   plugin.URL,
		"client_id":    strings.TrimSpace(plugin.OAuth.ClientID),
		"redirect_uri": h.oauthRedirectURI(plugin),
		"scopes":       strings.TrimSpace(plugin.OAuth.Scopes),
	}
	var out pyOAuthBeginResp
	if err := h.python.PostJSON(r.Context(), "/v1/internal/mcp-oauth/begin", req, &out); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": oauthUpstreamMessage(err)})
		return
	}
	if out.AuthorizeURL == "" || out.State == "" {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "授权服务器未返回可用的授权地址"})
		return
	}
	if err := h.putOAuthState(out.State, oauthPendingEntry{
		UserID:    userID,
		Name:      plugin.Name,
		ExpiresAt: time.Now().Add(oauthStateTTL).Unix(),
	}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "保存授权状态失败"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"authorize_url": out.AuthorizeURL})
}

func (h *PluginHandler) OAuthCallback(w http.ResponseWriter, r *http.Request) {
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if state == "" || code == "" {
		writeOAuthResultPage(w, http.StatusBadRequest, false, "授权回调缺少参数")
		return
	}
	entry, ok := h.takeOAuthState(state)
	if !ok {
		writeOAuthResultPage(w, http.StatusBadRequest, false, "授权状态不存在或已过期，请回到应用中重新发起授权")
		return
	}
	if h.python == nil {
		writeOAuthResultPage(w, http.StatusServiceUnavailable, false, "引擎未就绪，请稍后重试")
		return
	}
	var out struct {
		Server string `json:"server"`
		Scope  string `json:"scope"`
	}
	err := h.python.PostJSON(r.Context(), "/v1/internal/mcp-oauth/complete", map[string]string{
		"user_id": entry.UserID,
		"state":   state,
		"code":    code,
	}, &out)
	if err != nil {
		slog.Warn("mcp oauth: callback exchange failed", "server", entry.Name, "error", err)
		writeOAuthResultPage(w, http.StatusBadGateway, false, "授权未完成："+oauthUpstreamMessage(err))
		return
	}
	writeOAuthResultPage(w, http.StatusOK, true, "「"+entry.Name+"」授权完成，可以关闭此页面并回到应用")
}

func writeOAuthResultPage(w http.ResponseWriter, status int, ok bool, msg string) {
	title, color := "授权失败", "#d4380d"
	if ok {
		title, color = "授权成功", "#389e0d"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">` +
		`<meta name="viewport" content="width=device-width,initial-scale=1">` +
		`<title>` + html.EscapeString(title) + `</title></head>` +
		`<body style="margin:0;font-family:system-ui,-apple-system,'Segoe UI',sans-serif;` +
		`display:flex;min-height:100vh;align-items:center;justify-content:center;background:#f5f5f5">` +
		`<div style="background:#fff;border-radius:12px;padding:40px 48px;max-width:520px;` +
		`box-shadow:0 2px 12px rgba(0,0,0,.08);text-align:center">` +
		`<div style="font-size:20px;font-weight:600;color:` + color + `">` + html.EscapeString(title) + `</div>` +
		`<p style="margin:16px 0 0;color:#555;line-height:1.6">` + html.EscapeString(msg) + `</p>` +
		`</div></body></html>`))
}

func (h *PluginHandler) OAuthStatus(w http.ResponseWriter, r *http.Request) {
	userID := h.resolveUser(r)
	if userID == "" {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	name := r.PathValue("name")
	if h.python == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "引擎未就绪"})
		return
	}
	path := "/v1/internal/mcp-oauth/status?user_id=" + url.QueryEscape(userID) +
		"&server_name=" + url.QueryEscape(name)
	var out pyOAuthStatusResp
	if err := h.python.GetJSON(r.Context(), path, &out); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": oauthUpstreamMessage(err)})
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *PluginHandler) RevokeOAuth(w http.ResponseWriter, r *http.Request) {
	userID := h.resolveUser(r)
	if userID == "" {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	name := r.PathValue("name")
	if h.python == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "引擎未就绪"})
		return
	}
	path := "/v1/internal/mcp-oauth/" + url.PathEscape(name) + "?user_id=" + url.QueryEscape(userID)
	var out map[string]any
	if err := h.python.DeleteJSON(r.Context(), path, &out); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": oauthUpstreamMessage(err)})
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func oauthUpstreamMessage(err error) string {
	var upstream *engine.UpstreamError
	if errors.As(err, &upstream) {
		var payload struct {
			Detail string `json:"detail"`
		}
		if json.Unmarshal([]byte(upstream.Body), &payload) == nil && payload.Detail != "" {
			return payload.Detail
		}
		if upstream.Status == http.StatusNotFound {
			return "引擎不支持 MCP OAuth 授权（版本过旧）"
		}
	}
	return "引擎侧授权失败，请查看日志"
}
