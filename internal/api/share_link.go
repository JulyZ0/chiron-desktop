package api


import (
	"net/http"
	"strings"

	"github.com/JulyZ0/chiron-desktop/config"
)

const sharePathPrefix = "/s/"

func publicBaseURL(cfg *config.Config, r *http.Request) string {
	if cfg != nil {
		if base := strings.TrimSpace(cfg.PublicBaseURL); base != "" {
			return strings.TrimRight(base, "/")
		}
	}
	if r == nil {
		return ""
	}

	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Host)

	if cfg != nil && isTrustedProxyPeer(r.RemoteAddr, cfg.TrustedProxyCIDRs) {
		if proto := firstHeaderValue(r.Header.Get("X-Forwarded-Proto")); proto != "" {
			scheme = strings.ToLower(proto)
		} else if proto := firstHeaderValue(r.Header.Get("X-Forwarded-Protocol")); proto != "" {
			scheme = strings.ToLower(proto)
		}
		if forwardedHost := firstHeaderValue(r.Header.Get("X-Forwarded-Host")); forwardedHost != "" {
			host = forwardedHost
		}
	}
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

func sharePublicURL(cfg *config.Config, r *http.Request, token string) string {
	token = strings.TrimSpace(token)
	if token == "" {
		return ""
	}
	base := publicBaseURL(cfg, r)
	if base == "" {
		return ""
	}
	return base + sharePathPrefix + token
}

func firstHeaderValue(raw string) string {
	if raw == "" {
		return ""
	}
	if i := strings.IndexByte(raw, ','); i >= 0 {
		raw = raw[:i]
	}
	return strings.TrimSpace(raw)
}
