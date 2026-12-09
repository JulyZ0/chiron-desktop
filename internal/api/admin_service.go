package api

import (
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
)

var serviceModeEnabled atomic.Bool

func ServiceModeEnabled() bool { return serviceModeEnabled.Load() }

const settingsCategoryService = "service"

const bindAllInterfaces = "0.0.0.0"

const bindLoopback = "127.0.0.1"

type AdminServiceInfo struct {
	ListenAddr      string `json:"listen_addr"`
	Port            string `json:"port"`
	BindHost        string `json:"bind_host"`
	PublicBaseURL   string `json:"public_base_url"`
	ServiceMode     bool   `json:"service_mode"`
	CookieSecure    bool   `json:"cookie_secure"`
	RestartRequired bool   `json:"restart_required"`

	SavedBindHost      string `json:"saved_bind_host"`
	SavedPublicBaseURL string `json:"saved_public_base_url"`

	LocalAddresses []string `json:"local_addresses"`

	Warning string `json:"warning"`
}

func (h *AdminHandler) GetServiceInfo(w http.ResponseWriter, r *http.Request) {
	OK(w, h.buildServiceInfo(r, ""))
}

func (h *AdminHandler) buildServiceInfo(r *http.Request, warning string) AdminServiceInfo {
	info := AdminServiceInfo{
		ListenAddr:     h.cfg.ListenAddr(),
		Port:           h.cfg.Port,
		BindHost:       normalizeBindHost(h.cfg.BindHost),
		PublicBaseURL:  strings.TrimSpace(h.cfg.PublicBaseURL),
		ServiceMode:    serviceModeEnabled.Load(),
		CookieSecure:   h.cfg.CookieSecure,
		LocalAddresses: localIPv4Addrs(),
		Warning:        warning,
	}

	info.SavedBindHost, info.SavedPublicBaseURL = savedServiceConfig(
		info.BindHost, info.PublicBaseURL, h.loadSavedServiceConfig(r))
	info.RestartRequired = serviceRestartRequired(info)

	return info
}

func (h *AdminHandler) loadSavedServiceConfig(r *http.Request) map[string]interface{} {
	s := h.ensureSettingsStore()
	if s == nil {
		return nil
	}
	m, err := s.LoadConfig(r.Context(), settingsCategoryService)
	if err != nil {
		return nil
	}
	return m
}

func savedServiceConfig(
	effectiveBindHost, effectivePublicBaseURL string,
	saved map[string]interface{},
) (bindHost, publicBaseURL string) {
	bindHost = effectiveBindHost
	publicBaseURL = effectivePublicBaseURL
	if v, ok := saved["bind_host"].(string); ok {
		bindHost = normalizeBindHost(v)
	}
	if v, ok := saved["public_base_url"].(string); ok {
		publicBaseURL = strings.TrimSpace(v)
	}
	return bindHost, publicBaseURL
}

func serviceRestartRequired(info AdminServiceInfo) bool {
	return info.SavedBindHost != info.BindHost ||
		info.SavedPublicBaseURL != info.PublicBaseURL
}

func (h *AdminHandler) SaveServiceInfo(w http.ResponseWriter, r *http.Request) {
	var body struct {
		BindHost      *string `json:"bind_host"`
		PublicBaseURL *string `json:"public_base_url"`
		ServiceMode   *bool   `json:"service_mode"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}

	cfgMap := map[string]interface{}{}
	if body.BindHost != nil {
		host, err := normalizeBindHostInput(*body.BindHost)
		if err != nil {
			BadRequest(w, err.Error())
			return
		}
		cfgMap["bind_host"] = host
	}
	if body.PublicBaseURL != nil {
		u, err := normalizePublicBaseURL(*body.PublicBaseURL)
		if err != nil {
			BadRequest(w, err.Error())
			return
		}
		cfgMap["public_base_url"] = u
	}
	if body.ServiceMode != nil {
		cfgMap["service_mode"] = *body.ServiceMode
	}
	if len(cfgMap) == 0 {
		BadRequest(w, "nothing to save: provide bind_host, public_base_url and/or service_mode")
		return
	}

	effectiveHost := h.cfg.BindHost
	if v, ok := cfgMap["bind_host"].(string); ok {
		effectiveHost = v
	}
	effectiveURL := h.cfg.PublicBaseURL
	if v, ok := cfgMap["public_base_url"].(string); ok {
		effectiveURL = v
	}
	warning := serviceConfigWarning(effectiveHost, effectiveURL)

	s := h.ensureSettingsStore()
	if s == nil {
		InternalError(w, "settings store unavailable")
		return
	}
	userID := ""
	if claims := auth.GetClaims(r.Context()); claims != nil {
		userID = claims.ID
	}
	if err := s.SaveConfig(r.Context(), settingsCategoryService, cfgMap, userID); err != nil {
		if err == settings.ErrEncryptedKeyNotFound {
			InternalError(w, "APP_SECRET not configured; cannot encrypt sensitive settings")
			return
		}
		InternalError(w, "failed to save service settings")
		return
	}

	if body.ServiceMode != nil {
		serviceModeEnabled.Store(*body.ServiceMode)
	}

	if err := PublishSettingsChanged(r.Context(), settingsCategoryService, cfgMap); err != nil {
		slog.Warn("publish service settings changed failed", "error", err)
	}
	slog.Info("service settings saved", "keys", len(cfgMap))

	OK(w, h.buildServiceInfo(r, warning))
}

func serviceConfigWarning(bindHost, publicBaseURL string) string {
	host := normalizeBindHost(bindHost)
	urlLower := strings.ToLower(strings.TrimSpace(publicBaseURL))

	if host == bindLoopback && urlLower != "" {
		return "bind_host 为 127.0.0.1：其它设备无法访问该对外地址。" +
			"要开放局域网/公网访问，请把监听地址改为 0.0.0.0 并重启网关。"
	}
	if strings.HasPrefix(urlLower, "https://") {
		return "对外地址为 https，Cookie 将带 Secure：若仍有设备用 http 访问，登录态不会被携带。"
	}
	return ""
}

func normalizeBindHost(host string) string {
	h := strings.TrimSpace(host)
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	if h == "" || h == "::" || h == "*" {
		return bindAllInterfaces
	}
	return h
}

func normalizeBindHostInput(raw string) (string, error) {
	h := strings.TrimSpace(raw)
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	if h == "" || h == "*" {
		return bindAllInterfaces, nil
	}
	ip := net.ParseIP(h)
	if ip == nil {
		return "", invalidInput("bind_host must be an IP address such as 127.0.0.1 or 0.0.0.0")
	}
	if ip4 := ip.To4(); ip4 != nil {
		return ip4.String(), nil
	}
	return ip.String(), nil
}

func normalizePublicBaseURL(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	u, err := url.Parse(v)
	if err != nil {
		return "", invalidInput("public_base_url is not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", invalidInput("public_base_url must start with http:// or https://")
	}
	if u.Host == "" {
		return "", invalidInput("public_base_url must include a host, e.g. https://chat.example.com")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

type invalidInput string

func (e invalidInput) Error() string { return string(e) }

func localIPv4Addrs() []string {
	out := []string{}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok || ipnet.IP.IsLoopback() {
			continue
		}
		ip4 := ipnet.IP.To4()
		if ip4 == nil {
			continue
		}
		out = append(out, ip4.String())
	}
	sort.Strings(out)
	return out
}
