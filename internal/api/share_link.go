package api

import (
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/JulyZ0/chiron-desktop/config"
)

// sharePathPrefix 是前端路由 /s/:token 对应的路径前缀。
const sharePathPrefix = "/s/"

// 分享链接的来源。前端用它说明「这条链接为什么只能在跑服务的那台机器上打开」。
const (
	shareSourcePublicBase = "public_base_url"
	shareSourceRequest    = "request"
	shareSourceLoopback   = "loopback"
)

// shareLinkNotePublicBaseMissing 与邀请链接的 email_note 同名：没有对外地址时
// 链接要么只剩本机可达，要么根本拼不出来，前端据此提示去后台配「对外地址」。
const shareLinkNotePublicBaseMissing = "public_base_url_missing"

// shareLink 是一次分享链接解析的结果。
//
// URL 为空表示拼不出可用地址（既没配对外地址、请求里也没有可信 authority、
// 连本机端口都拿不到）。这种情况必须让调用方连同 Note 一起返回，
// 绝不能回一个看起来能用、实际打不开的链接。
type shareLink struct {
	URL       string
	LocalOnly bool
	Source    string
	Note      string
}

// fieldMap 把链接结果折成响应字段。Create / GetActive / List / 后台列表共用，
// 免得四份响应各写一遍、再漂移出四种字段名。
func (l shareLink) fieldMap() map[string]interface{} {
	out := map[string]interface{}{
		"url":            l.URL,
		"url_source":     l.Source,
		"url_local_only": l.LocalOnly,
	}
	if l.Note != "" {
		out["url_note"] = l.Note
	}
	return out
}

// shareLinkFor 解析分享链接前缀，顺序是「谁能被访问到就用谁」：
//
//  1. 配置里的 PUBLIC_BASE_URL（后台「服务 → 对外地址」，启动时由系统设置同步进来）
//  2. 本次请求的真实 scheme+host
//  3. 本进程自己监听的回环地址（桌面版的进程内桥没有真实 Host）
//
// 第 2 步必须过滤进程内桥的假 authority：桌面版的 API 调用不经 TCP，
// gatewaybridge 给 r.Host 填的是 "local"（bridge.go 的 localAuthority），
// 拼出来的 http://local/s/<token> 谁也打不开 —— 那比返回空值更坏，
// 因为它看起来像个能用的链接。这正是用户报告的 `http://local/s/15aumplina0buvsa`。
//
// 第 3 步给的是 http://127.0.0.1:<本进程端口>：链路真实存在（桌面壳就用这个口
// 起监听），但只有跑了服务的那台机器能打开，所以 LocalOnly 必须为真，
// 响应里要说清楚，别让它冒充可外发的链接。
func shareLinkFor(cfg *config.Config, r *http.Request, token string) shareLink {
	token = strings.TrimSpace(token)
	if token == "" {
		return shareLink{}
	}

	if cfg != nil {
		// 配了也要过一遍可用性：后台允许保存 http://local 这种「有 host 但谁也
		// 访问不到」的值，直接用等于把用户送进同一个坑。
		if base := normalizePublicBase(cfg.PublicBaseURL); base != "" && requestAuthorityUsable(base) {
			return shareLink{
				URL:       base + sharePathPrefix + token,
				LocalOnly: isLoopbackBase(base),
				Source:    shareSourcePublicBase,
			}
		}
	}

	// 只用请求本身的 scheme+host：把 PublicBaseURL 清掉再算，免得上一步那个
	// 「配了但格式不对」的值又被 publicBaseURL 原样带回来（与 invite.go 一致）。
	reqCfg := cfg
	if cfg != nil {
		cfgCopy := *cfg
		cfgCopy.PublicBaseURL = ""
		reqCfg = &cfgCopy
	}
	if base := normalizePublicBase(publicBaseURL(reqCfg, r)); base != "" && requestAuthorityUsable(base) {
		return shareLink{
			URL:       base + sharePathPrefix + token,
			LocalOnly: isLoopbackBase(base),
			Source:    shareSourceRequest,
		}
	}

	if base := loopbackShareBase(cfg); base != "" {
		return shareLink{
			URL:       base + sharePathPrefix + token,
			LocalOnly: true,
			Source:    shareSourceLoopback,
			Note:      shareLinkNotePublicBaseMissing,
		}
	}

	return shareLink{Note: shareLinkNotePublicBaseMissing}
}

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

// loopbackShareBase 是本机可达的兜底前缀：端口取进程实际监听的那个
// （桌面壳通过 PORT 环境变量注入，见 internal/shell/stack 的 StartLocalBackend），
// host 优先用绑定的具体 IP，绑定是 0.0.0.0/空时退回 127.0.0.1。
func loopbackShareBase(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	port := strings.TrimSpace(cfg.Port)
	if port == "" {
		return ""
	}
	if n, err := strconv.Atoi(port); err != nil || n <= 0 || n > 65535 {
		return ""
	}
	host := "127.0.0.1"
	if bound := normalizeBindHost(cfg.BindHost); bound != bindAllInterfaces {
		host = bound
	}
	return "http://" + net.JoinHostPort(host, port)
}

// isLoopbackBase 判断前缀是否只对本机有意义（127.0.0.0/8、::1、localhost）。
func isLoopbackBase(base string) bool {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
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
