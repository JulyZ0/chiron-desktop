package isolation

import (
	"fmt"
	"net"
	"net/url"
	"path"
	"strings"
)

// 策略环境变量键。对应 isolation_policy.py:10-12。
const (
	// NetworkEnvKey 是网络策略的环境变量名。
	NetworkEnvKey = "isolation_network_policy"
	// CredentialEnvKey 是凭证策略的环境变量名。
	CredentialEnvKey = "isolation_credential_policy"
	// GitNetworkEnvKey 是 git 网络策略的环境变量名。
	GitNetworkEnvKey = "isolation_git_network_policy"
)

// 网络策略。
const (
	// NetworkPolicyDefault 表示默认（联网）。
	NetworkPolicyDefault = "default"
	// NetworkPolicyOffline 表示离线。
	NetworkPolicyOffline = "offline"
)

// 凭证策略。
const (
	// CredentialPolicyStandard 表示标准（可读写密钥）。
	CredentialPolicyStandard = "standard"
	// CredentialPolicyIsolated 表示隔离（密钥被遮蔽）。
	CredentialPolicyIsolated = "isolated"
)

// git 网络策略。
const (
	// GitNetworkPolicyAllow 表示允许 git 联网命令。
	GitNetworkPolicyAllow = "allow"
	// GitNetworkPolicyDeny 表示禁止。
	GitNetworkPolicyDeny = "deny"
)

// GitNetworkSubcommands 是需要联网的 git 子命令。
//
// 对应 GIT_NETWORK_SUBCOMMANDS。**`remote` 也在里面**：
// `git remote update` 会联网；只读的 `git remote -v` 不联网，
// 但无法从子命令名区分，保守地一并禁止。
var GitNetworkSubcommands = map[string]struct{}{
	"clone": {}, "fetch": {}, "pull": {}, "push": {},
	"remote": {}, "submodule": {}, "archive": {}, "ls-remote": {},
}

// NetworkToolNames 是联网工具的名单。
var NetworkToolNames = map[string]struct{}{
	"web_search": {}, "web_fetch": {},
	"browser_navigate": {}, "browser_click": {}, "browser_type": {},
	"browser_read": {}, "browser_screenshot": {}, "browser_scroll": {},
	"browser_get_state": {}, "browser_tab_list": {}, "browser_tab_create": {},
	"browser_tab_switch": {}, "browser_tab_close": {},
	"use_capability": {},
}

// BrowserToolPrefix 是浏览器工具的前缀。
const BrowserToolPrefix = "browser_"

// ComputerToolPrefix 是桌面控制工具的前缀。
const ComputerToolPrefix = "computer_"

// CredentialProxyToolNames 是可能接触凭证的代理工具。
var CredentialProxyToolNames = map[string]struct{}{
	"use_capability": {},
}

// NetworkAdminToolNames 是需要联网的管理工具。
var NetworkAdminToolNames = map[string]struct{}{
	"skill_install": {}, "plugin_install": {}, "market_install": {},
	"kb_sync": {}, "kb_reindex_remote": {},
}

// SecretDirNames 是密钥目录名。
var SecretDirNames = map[string]struct{}{
	".ssh": {}, ".aws": {}, ".gnupg": {},
}

// SecretFileNames 是密钥文件名。
var SecretFileNames = map[string]struct{}{
	".env": {}, ".npmrc": {}, ".netrc": {},
	"credentials": {}, "credentials.json": {},
}

// SecretSuffixes 是密钥文件后缀。
var SecretSuffixes = []string{
	".pem", ".key", ".p12", ".pfx", ".keystore", ".jks", ".ppk", ".kdbx",
}

// SecretPrefixes 是密钥文件前缀。
var SecretPrefixes = []string{"id_rsa", "id_ed25519", "id_ecdsa", "id_dsa"}

// SecretTemplateNames 是密钥文件的模板名。
//
// **这些不算密钥**：它们是可提交的样例。禁读会让模型
// 无法了解配置格式，而样例里本来就没有真实值。
var SecretTemplateNames = map[string]struct{}{
	".env.example": {}, ".env.sample": {}, ".env.template": {},
	".env.dist": {}, ".env.defaults": {}, ".env.example.local": {},
}

// BrowserLocalTools 是只在本地起作用的浏览器工具。
var BrowserLocalTools = map[string]struct{}{
	"browser_tab_list": {}, "browser_tab_create": {}, "browser_tab_switch": {},
	"browser_tab_close": {}, "browser_read": {}, "browser_screenshot": {},
	"browser_scroll": {}, "browser_get_state": {},
}

// IsolationPolicy 是隔离策略。
type IsolationPolicy struct {
	Network     string
	Credentials string
	GitNetwork  string
	// 三个 Source 字段记录这个值来自哪一层配置。
	SourceNetwork     string
	SourceCredentials string
	SourceGitNetwork  string
}

// DefaultIsolationPolicy 是默认策略。
//
// **三个默认值方向不同**：
//
//	network     default（联网）
//	credentials standard（可读写密钥）
//	git_network allow（允许）
//
// 隔离是「主动开启的收紧」，不是默认状态。
var DefaultIsolationPolicy = IsolationPolicy{
	Network:           NetworkPolicyDefault,
	Credentials:       CredentialPolicyStandard,
	GitNetwork:        GitNetworkPolicyAllow,
	SourceNetwork:     "default",
	SourceCredentials: "default",
	SourceGitNetwork:  "default",
}

// Offline 判断是否离线。
func (p IsolationPolicy) Offline() bool {
	return p.Network == NetworkPolicyOffline
}

// IsolatedCredentials 判断凭证是否隔离。
func (p IsolationPolicy) IsolatedCredentials() bool {
	return p.Credentials == CredentialPolicyIsolated
}

// GitOnline 判断 git 网络命令是否可用。
func (p IsolationPolicy) GitOnline() bool {
	return p.GitNetwork == GitNetworkPolicyAllow
}

// Dict 转成对外字典。
func (p IsolationPolicy) Dict() map[string]any {
	return map[string]any{
		"network":            p.Network,
		"credentials":        p.Credentials,
		"git_network":        p.GitNetwork,
		"source_network":     p.SourceNetwork,
		"source_credentials": p.SourceCredentials,
		"source_git_network": p.SourceGitNetwork,
	}
}

// parsePolicyEnum 解析枚举值，非法时用兜底。
//
// 对应 _parse_enum。**非法值静默回落而不是报错**：
// 策略字段来自前端配置，一个拼错的值不该让整个会话无法工作。
func parsePolicyEnum(value any, allowed map[string]struct{}, fallback string) string {
	text := strings.ToLower(strings.TrimSpace(stringValueOf(value)))
	if _, ok := allowed[text]; ok {
		return text
	}
	return fallback
}

// stringValueOf 把值转成字符串。
func stringValueOf(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// PolicyContext 是解析策略所需的上下文。
//
// 对应 `get_tool_context("isolation")` 与 `get_tool_context("shadow_root")`。
type PolicyContext struct {
	// Raw 是 `isolation` 上下文字典（nil 表示未设置）。
	Raw map[string]any
	// ShadowRoot 是影子工作区根（空表示没有影子）。
	ShadowRoot string
}

// PolicyFromContext 从上下文解析策略。
//
// 对应 policy_from_context。**关键的一条降级**：
//
//	if credentials is ISOLATED and not shadow_root:
//	    credentials = STANDARD
//
// **凭证隔离只在有影子工作区时生效**。没有影子就没有隔离的
// 容器去遮蔽密钥文件，声明 `isolated` 只会给出虚假的安全感——
// 模型以为密钥被遮了，实际能读到真实值。
func PolicyFromContext(context PolicyContext) IsolationPolicy {
	if context.Raw == nil {
		return DefaultIsolationPolicy
	}

	network := parsePolicyEnum(context.Raw["network"],
		map[string]struct{}{NetworkPolicyDefault: {}, NetworkPolicyOffline: {}},
		NetworkPolicyDefault)
	credentials := parsePolicyEnum(context.Raw["credentials"],
		map[string]struct{}{CredentialPolicyStandard: {}, CredentialPolicyIsolated: {}},
		CredentialPolicyStandard)
	gitNetwork := parsePolicyEnum(context.Raw["git_network"],
		map[string]struct{}{GitNetworkPolicyAllow: {}, GitNetworkPolicyDeny: {}},
		GitNetworkPolicyAllow)

	// **没有影子就没有凭证隔离**
	if credentials == CredentialPolicyIsolated && context.ShadowRoot == "" {
		credentials = CredentialPolicyStandard
	}

	return IsolationPolicy{
		Network:           network,
		Credentials:       credentials,
		GitNetwork:        gitNetwork,
		SourceNetwork:     sourceOf(context.Raw["source_network"]),
		SourceCredentials: sourceOf(context.Raw["source_credentials"]),
		SourceGitNetwork:  sourceOf(context.Raw["source_git_network"]),
	}
}

// sourceOf 取来源标签，空值用 default。
func sourceOf(value any) string {
	text := stringValueOf(value)
	if text == "" {
		return "default"
	}
	return text
}

// IsSecretPath 判断路径是否指向密钥文件。
//
// 对应 is_secret_path。**判断顺序有讲究**：
//
//  1. 路径中任一段命中密钥目录（`.ssh` / `.aws` / `.gnupg`）→ 是
//  2. **模板名 → 否**（`.env.example` 等，先于文件名的判断）
//  3. 文件名命中密钥名 → 是
//  4. `.env.*` 前缀 / `*.env` 后缀 → 是
//  5. `id_rsa*` 等前缀 → 是
//  6. 密钥后缀 → 是
//  7. `credentials.*` 通配 → 是
//
// 第 2 条必须在第 3 条之前：`.env.example` 不在 SECRET_FILE_NAMES 里，
// 但包含了 `.env` 的语义；顺序反了会把模板判成密钥。
func IsSecretPath(filePath string) bool {
	normalized := strings.TrimSpace(strings.ReplaceAll(filePath, "\\", "/"))
	if normalized == "" {
		return false
	}

	parts := make([]string, 0, 8)
	for _, piece := range strings.Split(normalized, "/") {
		if piece == "" || piece == "." {
			continue
		}
		parts = append(parts, piece)
	}

	// 1. 密钥目录
	for _, piece := range parts {
		if _, ok := SecretDirNames[strings.ToLower(piece)]; ok {
			return true
		}
	}

	base := strings.ToLower(normalized)
	if len(parts) > 0 {
		base = strings.ToLower(parts[len(parts)-1])
	}

	// 2. **模板先于密钥名判断**
	if _, ok := SecretTemplateNames[base]; ok {
		return false
	}

	// 3. 密钥文件名
	if _, ok := SecretFileNames[base]; ok {
		return true
	}

	// 4. `.env.*` 与 `*.env`
	if strings.HasPrefix(base, ".env.") {
		return true
	}
	if strings.HasSuffix(base, ".env") {
		return true
	}

	// 5. 密钥前缀
	for _, prefix := range SecretPrefixes {
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}

	// 6. 密钥后缀
	for _, suffix := range SecretSuffixes {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}

	// 7. credentials.* 通配
	if matched, _ := path.Match("credentials.*", base); matched {
		return true
	}

	return false
}

// NetworkToolDenial 判断联网工具是否被离线策略拒绝。
//
// 对应 network_tool_denial。返回空串表示允许。
//
// **浏览器工具先被排除**：它们在离线时仍允许，因为
// `BrowserURLDenial` 会在 URL 层面逐条把关。粗粒度拒绝
// 会让本可访问的 localhost 也进不去。
func NetworkToolDenial(policy IsolationPolicy, toolName, source string) string {
	if !policy.Offline() {
		return ""
	}

	name := strings.TrimSpace(toolName)
	if strings.HasPrefix(name, BrowserToolPrefix) {
		return ""
	}

	guarded := source == "mcp" ||
		containsKey(NetworkToolNames, name) ||
		containsKey(NetworkAdminToolNames, name) ||
		strings.HasPrefix(name, ComputerToolPrefix)

	if !guarded {
		return ""
	}

	return fmt.Sprintf(
		"isolation_network_denied: tool '%s' is not allowed when "+
			"network policy is %s (source=%s)",
		name, policy.Network, policy.SourceNetwork)
}

// CredentialToolDenial 判断工具是否被凭证隔离策略拒绝。
//
// 对应 credential_tool_denial。**四类工具**：
//
//  1. 浏览器工具——能连 CDP 触达已登录会话
//  2. 桌面控制——能读任何应用（含凭证库）
//  3. `use_capability`——外部能力无法证明只读
//  4. MCP 且未声明只读
//
// 第 1 与第 2 条与网络策略**相反**：网络策略放行浏览器，
// 凭证策略拒绝浏览器。因为前者关心「能不能联网」，
// 后者关心「能不能碰到密钥」——同一个工具两个维度不同结论。
func CredentialToolDenial(policy IsolationPolicy, toolName, source string, readOnly bool) string {
	if !policy.IsolatedCredentials() {
		return ""
	}

	name := strings.TrimSpace(toolName)
	suffix := fmt.Sprintf(
		"credential policy %s (source=%s); switch this session to 'standard' if you need it",
		policy.Credentials, policy.SourceCredentials)

	if strings.HasPrefix(name, BrowserToolPrefix) {
		return "isolation_credential_denied: browser tools can connect to your browser " +
			"profile (CDP) and reach logged-in sessions; disabled under " + suffix
	}
	if strings.HasPrefix(name, ComputerToolPrefix) {
		return "isolation_credential_denied: computer control can read any desktop app " +
			"(including credential stores) and is disabled under " + suffix
	}
	if containsKey(CredentialProxyToolNames, name) {
		return "isolation_credential_denied: external capabilities cannot be verified as " +
			"read-only and are disabled under " + suffix
	}
	if source == "mcp" && !readOnly {
		return "isolation_credential_denied: MCP tool from a server not declared read-only is " +
			"disabled under " + suffix
	}
	return ""
}

// CredentialWriteDenial 判断写入路径是否被凭证隔离策略拒绝。
//
// 对应 credential_write_denial。
func CredentialWriteDenial(policy IsolationPolicy, filePath string) string {
	if !policy.IsolatedCredentials() {
		return ""
	}
	if !IsSecretPath(filePath) {
		return ""
	}
	return "isolation_credential_denied: project secret files are masked under " +
		fmt.Sprintf("credential policy %s ", policy.Credentials) +
		fmt.Sprintf("(source=%s); switch this session to 'standard' ", policy.SourceCredentials) +
		"if you need to edit them"
}

// GitNetworkDenial 判断 git 子命令是否被网络策略拒绝。
//
// 对应 git_network_denial。
func GitNetworkDenial(policy IsolationPolicy, subcommand string) string {
	if policy.GitOnline() {
		return ""
	}

	sub := strings.ToLower(strings.TrimSpace(subcommand))
	if _, ok := GitNetworkSubcommands[sub]; !ok {
		return ""
	}

	return fmt.Sprintf(
		"git_network_denied: 'git %s' needs network access but git network "+
			"commands are disabled (source=%s); "+
			"enable git network commands for this project or session if you need it",
		sub, policy.SourceGitNetwork)
}

// IsLoopbackHost 判断主机名是否是回环。
//
// 对应 is_loopback_host。**纯字面判断**，不做 DNS。
func IsLoopbackHost(host string) bool {
	value := strings.ToLower(strings.TrimSpace(host))
	if value == "localhost" || value == "127.0.0.1" || value == "::1" {
		return true
	}
	return strings.HasSuffix(value, ".localhost")
}

// EnvIsOffline 判断环境变量是否声明离线。
//
// 对应 env_is_offline。**只读环境变量**，不查上下文——
// 给 fail-closed 路径用的独立信号。
func EnvIsOffline(lookup func(string) string) bool {
	if lookup == nil {
		return false
	}
	return strings.ToLower(strings.TrimSpace(lookup(NetworkEnvKey))) == NetworkPolicyOffline
}

// HostResolver 把主机名解析成地址列表。
type HostResolver func(host string) []string

// HostIsLocal 判断主机名是否指向本地/私网。
//
// 对应 _host_is_local。**要求全部解析结果都是私网**：
//
//	return bool(addrs) and all(_private(a) for a in addrs)
//
// 只要有一个公网地址就判为「不本地」——这是防 DNS 重绑定：
// 攻击者控制的域名可以同时解析出 127.0.0.1 与公网地址，
// 只要不全部私网就拒绝。
//
// **解析失败按外网对待**（返回 false）：解析不了就无法确认
// 目标是本地的，那就不该放行。
func HostIsLocal(host string, resolver HostResolver) bool {
	name := strings.ToLower(strings.TrimSpace(strings.Trim(host, "[]")))
	if name == "" {
		return false
	}
	if name == "localhost" || name == "localhost.localdomain" ||
		strings.HasSuffix(name, ".localhost") {
		return true
	}

	// 字面 IP 直接判
	if isPrivateAddressText(name) {
		return true
	}

	if resolver == nil {
		return false
	}
	addresses := resolver(name)
	if len(addresses) == 0 {
		return false
	}
	for _, address := range addresses {
		if !isPrivateAddressText(address) {
			return false
		}
	}
	return true
}

// isPrivateAddressText 判断地址文本是否本地/私网/链路本地。
func isPrivateAddressText(text string) bool {
	trimmed := strings.TrimSpace(strings.Trim(text, "[]"))
	if trimmed == "" {
		return false
	}

	address := net.ParseIP(trimmed)
	if address == nil {
		return false
	}
	if address.IsLoopback() || address.IsLinkLocalUnicast() || address.IsPrivate() {
		return true
	}
	// IPv4-mapped IPv6
	if v4 := address.To4(); v4 != nil && !address.Equal(net.IPv4zero) {
		mapped := net.ParseIP(v4.String())
		if mapped != nil && (mapped.IsLoopback() || mapped.IsLinkLocalUnicast() || mapped.IsPrivate()) {
			return true
		}
	}
	return false
}

// BrowserURLDenial 判断浏览器导航是否被离线策略拒绝。
//
// 对应 browser_url_denial。**只允许 http/https，且目标是本地/私网**。
//
// 注意这里用 `HostIsLocal`（会解析 DNS），因为导航目标
// 是用户给的外部 URL，需要确认真实地址。
func BrowserURLDenial(policy IsolationPolicy, rawURL, toolName string, resolver HostResolver) string {
	if !policy.Offline() {
		return ""
	}

	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return ""
	}
	if toolName == "" {
		toolName = "browser_navigate"
	}

	parsed, err := url.Parse(raw)
	scheme := ""
	host := ""
	if err == nil {
		scheme = strings.ToLower(parsed.Scheme)
		host = parsed.Hostname()
	}

	if scheme != "http" && scheme != "https" {
		return fmt.Sprintf(
			"isolation_network_denied: tool '%s' only allows http/https "+
				"when network policy is %s", toolName, policy.Network)
	}

	if HostIsLocal(host, resolver) {
		return ""
	}

	return fmt.Sprintf(
		"isolation_network_denied: tool '%s' cannot reach '%s' "+
			"when network policy is %s (only local/private hosts are "+
			"allowed; source=%s)", toolName, host, policy.Network, policy.SourceNetwork)
}

// URLHostIsLocalLiteral 判断 URL 主机是否是本地（不解析 DNS）。
//
// 对应 url_host_is_local_literal。用于**页面子请求**：
// 浏览器自己会解析地址，这里只做字面判断。
func URLHostIsLocalLiteral(host string) bool {
	name := strings.ToLower(strings.TrimSpace(strings.Trim(host, "[]")))
	if name == "" {
		return false
	}
	if name == "localhost" || name == "localhost.localdomain" ||
		strings.HasSuffix(name, ".localhost") {
		return true
	}
	return isPrivateAddressText(name)
}

// noNetworkSchemes 是不联网的 URL scheme。
//
// 对应 `data/blob/about/file/chrome/devtools` 直接放行。
//
// **`file` 放行值得注意**：页面加载本地资源不是网络访问。
// 真正需要拦的是 http/https。
var noNetworkSchemes = map[string]struct{}{
	"data": {}, "blob": {}, "about": {}, "file": {}, "chrome": {}, "devtools": {},
}

// networkSchemes 是需要本地/私网才放行的 scheme。
var networkSchemes = map[string]struct{}{
	"http": {}, "https": {}, "ws": {}, "wss": {},
}

// RequestURLDenial 判断页面子请求是否被离线策略拒绝。
//
// 对应 request_url_denial。**四道分支**：
//
//  1. 不联网的 scheme（data/blob/about/file/chrome/devtools）→ 放行
//  2. 其他未知 scheme → 拒绝
//  3. 网络 scheme + 字面本地 → 放行
//  4. 网络 scheme + 非本地 → 拒绝
//
// 第 1 条覆盖「离线阻断的是页面子请求，不只是导航」这个语义：
// 一个 http 页面可以在加载后把数据发到公网，所以子请求也要拦。
func RequestURLDenial(rawURL string) string {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return ""
	}

	parsed, err := url.Parse(raw)
	if err != nil {
		// **解析不了就不能放行**
		return "isolation_network_denied: malformed url under offline policy"
	}

	scheme := strings.ToLower(parsed.Scheme)
	if _, ok := noNetworkSchemes[scheme]; ok {
		return ""
	}
	if _, ok := networkSchemes[scheme]; !ok {
		return fmt.Sprintf("isolation_network_denied: scheme '%s' is not allowed offline", scheme)
	}

	host := parsed.Hostname()
	if URLHostIsLocalLiteral(host) {
		return ""
	}

	return fmt.Sprintf(
		"isolation_network_denied: '%s' is not a local/private host "+
			"(offline policy blocks page sub-requests, not just navigation)", host)
}

// isNetworkGuardedTool 判断工具是否受网络策略管辖。
//
// 网络拒绝与 fail-closed 共用这一份判断，避免两处口径分叉。
func isNetworkGuardedTool(toolName, source string) bool {
	name := strings.TrimSpace(toolName)
	if strings.HasPrefix(name, BrowserToolPrefix) {
		return false
	}
	return source == "mcp" ||
		containsKey(NetworkToolNames, name) ||
		containsKey(NetworkAdminToolNames, name) ||
		strings.HasPrefix(name, ComputerToolPrefix)
}

// FailClosedNetworkDenial 是策略门失败时的网络兜底。
//
// 对应 fail_closed_network_denial。**策略读不到时拒绝**，
// 并且明确说明「门失败了所以 fail closed」——
// 这样调用方知道该去修策略而不是以为配置生效了。
//
// 也是「环境变量声明离线」与「策略未定」的区分点：
// reason 分别写 `offline` 与 `undetermined (policy gate failed)`。
func FailClosedNetworkDenial(toolName, source string, lookup func(string) string) string {
	name := strings.TrimSpace(toolName)
	if !isNetworkGuardedTool(name, source) {
		return ""
	}

	reason := "undetermined (policy gate failed)"
	if EnvIsOffline(lookup) {
		reason = "offline"
	}

	return fmt.Sprintf(
		"isolation_network_denied: tool '%s' denied under %s network policy "+
			"(source=%s); the isolation policy gate failed, so it fails closed",
		name, reason, source)
}

// FailClosedCredentialDenial 是策略门失败时的凭证兜底。
//
// 对应 fail_closed_credential_denial。**四类工具与
// `CredentialToolDenial` 一致**，只是措辞改成「门失败」。
func FailClosedCredentialDenial(toolName, source string, readOnly bool) string {
	name := strings.TrimSpace(toolName)

	if strings.HasPrefix(name, BrowserToolPrefix) {
		return "isolation_credential_denied: browser tools can reach logged-in sessions; " +
			"denied because the credential policy gate failed (fails closed)"
	}
	if strings.HasPrefix(name, ComputerToolPrefix) {
		return "isolation_credential_denied: computer control can read credential stores; " +
			"denied because the credential policy gate failed (fails closed)"
	}
	if containsKey(CredentialProxyToolNames, name) {
		return "isolation_credential_denied: external capabilities cannot be verified as " +
			"read-only; denied because the credential policy gate failed (fails closed)"
	}
	if source == "mcp" && !readOnly {
		return "isolation_credential_denied: MCP tool not declared read-only; " +
			"denied because the credential policy gate failed (fails closed)"
	}
	return ""
}

// FailClosedBrowserURLDenial 是策略门失败时的浏览器 URL 兜底。
//
// 对应 fail_closed_browser_url_denial。**只有 http/https 且
// 本地目标才放行**，其余一律拒绝。
func FailClosedBrowserURLDenial(rawURL, toolName string, resolver HostResolver) string {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return ""
	}
	if toolName == "" {
		toolName = "browser_navigate"
	}

	scheme := ""
	host := raw

	if parsed, err := url.Parse(raw); err == nil {
		scheme = strings.ToLower(parsed.Scheme)
		if parsed.Hostname() != "" {
			host = parsed.Hostname()
		}
		if (scheme == "http" || scheme == "https") && HostIsLocal(host, resolver) {
			return ""
		}
	}

	if scheme == "" {
		scheme = "unknown"
	}
	return fmt.Sprintf(
		"isolation_network_denied: tool '%s' cannot reach '%s' "+
			"(scheme=%s); only local/private http(s) hosts are allowed "+
			"because the isolation policy gate failed (fails closed)",
		toolName, host, scheme)
}

// containsKey 判断集合里是否有该键。
func containsKey(set map[string]struct{}, key string) bool {
	_, ok := set[key]
	return ok
}

// DescribeIsolationPolicy 返回策略的一行描述。
func DescribeIsolationPolicy(policy IsolationPolicy) string {
	return fmt.Sprintf("isolation: network=%s credentials=%s git=%s",
		policy.Network, policy.Credentials, policy.GitNetwork)
}
