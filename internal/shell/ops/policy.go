package ops

// policy.go 迁移两个纯策略模块：
//
//	api-url-policy.cjs（49 行）：服务地址分级——能不能存、能不能带凭据
//	captcha-csp.cjs（62 行）：按启用的验证码厂商拼 CSP 来源表
//
// 两者都没有 IPC 通道：前者供 config 的 saveApiUrl 与 2c 的凭据发送判定使用，
// 后者供 2a 的 session CSP 注入使用（inventory G8：Wails 没有分区会话，
// 注入点改由 asset 中间件承担，见 policy.go 末尾说明）。因此这里只导出纯函数，
// 不注册服务。

import (
	"net/url"
	"os"
	"strings"
)

// loopbackHosts 对应 LOOPBACK_HOSTS。
var loopbackHosts = map[string]bool{
	"localhost": true,
	"127.0.0.1": true,
	"::1":       true,
}

// isLoopbackHost 对应 api-url-policy.cjs:5 的 isLoopbackHost。
//
// 口径：localhost / 127.0.0.0/8 / ::1。注意 `127.` 前缀判定是宽松的，
// 与源实现一致（例如 127.example.com 也会被判为回环）——这是源实现的行为，
// 迁移时不收紧，否则「改成拒绝」会把现网内网地址一起拒掉。
func isLoopbackHost(hostname string) bool {
	host := strings.ToLower(strings.TrimSpace(hostname))
	host = strings.TrimPrefix(host, "[")
	host = strings.TrimSuffix(host, "]")
	if loopbackHosts[host] {
		return true
	}
	return strings.HasPrefix(host, "127.")
}

// APIURLVerdict 对应 classifyApiUrl 的返回面。
type APIURLVerdict struct {
	OK         bool   `json:"ok"`
	Reason     string `json:"reason,omitempty"`
	Message    string `json:"message,omitempty"`
	URL        string `json:"url,omitempty"`
	IsLoopback bool   `json:"isLoopback"`
}

// classifyAPIURL 对应 api-url-policy.cjs:11 的 classifyApiUrl。
//
// 与源实现的四点对齐（都是 WHATWG URL 的语义，Go 的 net/url 默认不同）：
//   - 必须是绝对 URL（JS `new URL()` 无 base 时拒绝相对串）；
//   - 只接受 http:/https:；
//   - 不接受内嵌用户名/密码；
//   - 返回 **origin**（去默认端口、去路径、去尾部斜杠、主机小写）。
func classifyAPIURL(raw string, allowInsecure bool) APIURLVerdict {
	text := strings.TrimSpace(raw)
	if text == "" {
		return APIURLVerdict{OK: false, Reason: "empty", Message: "服务地址为空"}
	}
	parsed, err := url.Parse(text)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return APIURLVerdict{
			OK:      false,
			Reason:  "unparsable",
			Message: "无法解析的服务地址：" + text,
		}
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return APIURLVerdict{
			OK:      false,
			Reason:  "scheme",
			Message: "只接受 http(s) 地址，收到 " + scheme + ":",
		}
	}
	if parsed.User != nil && (parsed.User.Username() != "" || hasPassword(parsed)) {
		return APIURLVerdict{
			OK:      false,
			Reason:  "credentials-in-url",
			Message: "服务地址不能内嵌用户名/密码",
		}
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return APIURLVerdict{
			OK:      false,
			Reason:  "unparsable",
			Message: "无法解析的服务地址：" + text,
		}
	}
	loopback := isLoopbackHost(host)
	if scheme == "http" && !loopback && !allowInsecure {
		return APIURLVerdict{
			OK:         false,
			Reason:     "insecure-scheme",
			IsLoopback: false,
			Message:    "远程服务必须使用 HTTPS；如确需明文，请显式开启「允许不安全连接」",
		}
	}
	port := parsed.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	// IPv6 字面量在 origin 里要带方括号（与 WHATWG URL 的 url.origin 一致）。
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	origin := scheme + "://" + host
	if port != "" {
		origin += ":" + port
	}
	return APIURLVerdict{OK: true, URL: origin, IsLoopback: loopback}
}

func hasPassword(parsed *url.URL) bool {
	if parsed.User == nil {
		return false
	}
	_, ok := parsed.User.Password()
	return ok
}

// CanSendCredentials 对应 api-url-policy.cjs:41 的 canSendCredentials：
// https 或回环放行；http + 非回环必须显式 allowInsecure。
func CanSendCredentials(raw string, allowInsecure bool) (bool, string) {
	verdict := classifyAPIURL(raw, true)
	if !verdict.OK {
		return false, verdict.Reason
	}
	if strings.HasPrefix(verdict.URL, "https:") || verdict.IsLoopback {
		return true, ""
	}
	if strings.HasPrefix(verdict.URL, "http:") && allowInsecure {
		return true, ""
	}
	return false, "plaintext-non-loopback"
}

// ── captcha-csp.cjs ────────────────────────────────────────────────────────

// CaptchaProviderSpec 描述一个验证码厂商需要放行的来源。
type CaptchaProviderSpec struct {
	Script  []string `json:"script"`
	Frame   []string `json:"frame"`
	Connect []string `json:"connect"`
}

// CaptchaProviders 对应 CAPTCHA_PROVIDERS。
var CaptchaProviders = map[string]CaptchaProviderSpec{
	"turnstile": {
		Script:  []string{"https://challenges.cloudflare.com"},
		Frame:   []string{"https://challenges.cloudflare.com"},
		Connect: []string{"https://challenges.cloudflare.com"},
	},
	"recaptcha": {
		Script:  []string{"https://www.google.com", "https://www.gstatic.com"},
		Frame:   []string{"https://www.google.com", "https://www.gstatic.com"},
		Connect: []string{"https://www.google.com", "https://www.gstatic.com"},
	},
	"hcaptcha": {
		Script:  []string{"https://js.hcaptcha.com"},
		Frame:   []string{"https://js.hcaptcha.com", "https://newassets.hcaptcha.com"},
		Connect: []string{"https://js.hcaptcha.com", "https://newassets.hcaptcha.com"},
	},
	"tencent": {
		Script:  []string{"https://ssl.captcha.qq.com"},
		Frame:   []string{"https://ssl.captcha.qq.com", "https://turing.captcha.qcloud.com"},
		Connect: []string{"https://ssl.captcha.qq.com", "https://turing.captcha.qcloud.com"},
	},
}

// DefaultEnabledProviders 对应 DEFAULT_ENABLED_PROVIDERS。
var DefaultEnabledProviders = []string{"turnstile"}

// envCaptchaProviders 是启用列表的环境变量名（captcha-csp.cjs:38）。
const envCaptchaProviders = "CHIRON_CAPTCHA_PROVIDERS"

// ParseProviderList 对应 parseProviderList。
//
// 语义要逐条照抄：未设置（nil）→ 用默认表；设置了但解析为空（空串或全是逗号）
// → 返回**空表**而不是默认表；去重保序。
func ParseProviderList(raw *string, fallback []string) []string {
	if raw == nil {
		return append([]string{}, fallback...)
	}
	parts := strings.Split(*raw, ",")
	list := make([]string, 0, len(parts))
	for _, part := range parts {
		item := strings.ToLower(strings.TrimSpace(part))
		if item != "" {
			list = append(list, item)
		}
	}
	if len(list) == 0 {
		return []string{}
	}
	seen := make(map[string]bool, len(list))
	out := make([]string, 0, len(list))
	for _, item := range list {
		if seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

// EnabledProviders 对应 enabledProviders：读 CHIRON_CAPTCHA_PROVIDERS。
func EnabledProviders() []string {
	raw, present := os.LookupEnv(envCaptchaProviders)
	if !present {
		return ParseProviderList(nil, DefaultEnabledProviders)
	}
	return ParseProviderList(&raw, DefaultEnabledProviders)
}

// CaptchaCSP 是 buildCaptchaCsp 的返回面。
type CaptchaCSP struct {
	Script  []string `json:"script"`
	Frame   []string `json:"frame"`
	Connect []string `json:"connect"`
}

// BuildCaptchaCSP 对应 buildCaptchaCsp：按启用顺序累积来源，去重保序（JS Set 语义）。
func BuildCaptchaCSP(enabled []string) CaptchaCSP {
	script := newOrderedSet()
	frame := newOrderedSet()
	connect := newOrderedSet()
	for _, id := range enabled {
		spec, ok := CaptchaProviders[id]
		if !ok {
			continue
		}
		for _, origin := range spec.Script {
			script.add(origin)
		}
		for _, origin := range spec.Frame {
			frame.add(origin)
		}
		for _, origin := range spec.Connect {
			connect.add(origin)
		}
	}
	return CaptchaCSP{Script: script.values, Frame: frame.values, Connect: connect.values}
}

// orderedSet 模拟 JS Set 的插入序去重（JSON 输出顺序在前端是可见的，
// 而且 CSP 指令里来源顺序不影响语义，但保持与源实现同序便于对拍）。
type orderedSet struct {
	seen   map[string]bool
	values []string
}

func newOrderedSet() *orderedSet {
	return &orderedSet{seen: map[string]bool{}, values: []string{}}
}

func (s *orderedSet) add(value string) {
	if s.seen[value] {
		return
	}
	s.seen[value] = true
	s.values = append(s.values, value)
}
