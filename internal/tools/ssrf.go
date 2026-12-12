package tools

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// 允许的 URL 协议。对应 _ALLOWED_SCHEMES。
var AllowedSchemes = map[string]struct{}{"http": {}, "https": {}}

// 允许的端口。对应 _ALLOWED_PORTS。
//
// **端口白名单而不是黑名单**：黑名单永远漏（SSH 22、MySQL 3306、
// Redis 6379、MongoDB 27017……）。白名单只放行 Web 常用端口。
var AllowedPorts = map[int]struct{}{
	80: {}, 443: {}, 3000: {}, 5000: {}, 8080: {}, 8443: {}, 9000: {},
}

// BlockedIPv4CIDRs 是禁止访问的 IPv4 网段。对应 _BLOCKED_IPV4。
var BlockedIPv4CIDRs = []string{
	"0.0.0.0/8",       // 本网络
	"10.0.0.0/8",      // 私有
	"100.64.0.0/10",   // CGNAT
	"127.0.0.0/8",     // 环回
	"169.254.0.0/16",  // 链路本地（云元数据 169.254.169.254）
	"172.16.0.0/12",   // 私有
	"192.0.0.0/24",    // IETF 协议分配
	"192.0.2.0/24",    // 文档示例
	"192.168.0.0/16",  // 私有
	"198.18.0.0/15",   // 基准测试
	"198.51.100.0/24", // 文档示例
	"203.0.113.0/24",  // 文档示例
	"224.0.0.0/4",     // 组播
	"240.0.0.0/4",     // 保留
}

// BlockedIPv6CIDRs 是禁止访问的 IPv6 网段。对应 _BLOCKED_IPV6。
//
// **比源实现多一条 `2001::/32`（Teredo）**：源实现靠 Python 的
// `ip.teredo` 属性解包内嵌的 IPv4 再递归检查。Go 没有等价 API，
// 手工解包要处理字节取反等细节，容易出错。
// 直接阻止整个 Teredo 段更安全——正常场景不会用到它。
var BlockedIPv6CIDRs = []string{
	"::/128",         // 未指定
	"::1/128",        // 环回
	"64:ff9b:1::/48", // 本地 NAT64
	"100::/64",       // 丢弃前缀
	"2001::/32",      // Teredo（内嵌 IPv4）
	"2001:db8::/32",  // 文档示例
	"fc00::/7",       // 唯一本地
	"fe80::/10",      // 链路本地
}

var blockedIPv4Nets = mustParseCIDRs(BlockedIPv4CIDRs)
var blockedIPv6Nets = mustParseCIDRs(BlockedIPv6CIDRs)

func mustParseCIDRs(cidrs []string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, cidr := range cidrs {
		if _, network, err := net.ParseCIDR(cidr); err == nil {
			out = append(out, network)
		}
	}
	return out
}

// IsBlockedIP 判断一个 IP 是否禁止访问。
//
// 对应 _is_blocked。四道检查：
//
//  1. **IPv6 内嵌的 IPv4**（`::ffff:127.0.0.1` 这类映射地址）
//     ——只看 IPv6 网段会漏掉它
//  2. 组播
//  3. 保留
//  4. 显式网段列表
//
// 第三道的"保留"在 Go 里没有 `is_global`，用 `IsGlobalUnicast`
// 加网段列表代替：列表已经覆盖了所有私有段。
func IsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}

	// 内嵌的 IPv4 要单独查
	if v4 := ip.To4(); v4 != nil && !isIPv4Address(ip) {
		// 这是 IPv6 里内嵌的 IPv4（比如 ::ffff:a.b.c.d）
		if IsBlockedIP(v4) {
			return true
		}
	}

	if ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	if ip.IsPrivate() {
		return true
	}

	nets := blockedIPv4Nets
	if ip.To4() == nil {
		nets = blockedIPv6Nets
	}
	for _, network := range nets {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

// isIPv4Address 判断原始地址是不是纯 IPv4。
func isIPv4Address(ip net.IP) bool {
	return len(ip) == net.IPv4len || (len(ip) == net.IPv6len && ip.To4() != nil &&
		ip[0] == 0 && ip[1] == 0 && ip[2] == 0 && ip[3] == 0 &&
		ip[4] == 0 && ip[5] == 0 && ip[6] == 0 && ip[7] == 0 &&
		ip[8] == 0 && ip[9] == 0 && ip[10] == 0xff && ip[11] == 0xff)
}

// AllowedPrivateHosts 返回环境变量里显式放行的主机。
//
// 对应 assert_safe_url 里的 `SSRF_ALLOW_PRIVATE_HOSTS` 解析。
// 这是给开发环境用的后门：本地服务（127.0.0.1:3000）在测试时
// 需要能访问。
func AllowedPrivateHosts() map[string]struct{} {
	raw := os.Getenv(AllowPrivateHostsEnv)
	out := map[string]struct{}{}
	for _, part := range strings.Split(raw, ",") {
		host := strings.ToLower(strings.TrimSpace(part))
		if host != "" {
			out[host] = struct{}{}
		}
	}
	return out
}

// AllowPrivateHostsEnv 是放行私有主机的环境变量名。
//
// 源实现用的是 `SSRF_ALLOW_PRIVATE_HOSTS`。Go 侧保持一致。
const AllowPrivateHostsEnv = "SSRF_ALLOW_PRIVATE_HOSTS"

// ValidateURL 校验一个 URL 是否可以安全访问（不含 DNS 解析）。
//
// 对应 assert_safe_url 里除 `resolve_validated_ips` 之外的部分。
// 返回空串表示通过。**DNS 解析部分由调用方用 ResolveValidatedIPs 做**：
// 校验与解析分开，才能测试不依赖网络。
func ValidateURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Sprintf("invalid url: %s", raw)
	}

	if _, ok := AllowedSchemes[parsed.Scheme]; !ok {
		return fmt.Sprintf("blocked scheme: %s (only http/https allowed)", parsed.Scheme)
	}

	host := parsed.Hostname()
	if host == "" {
		return fmt.Sprintf("invalid url: %s", raw)
	}

	// 环境变量里显式放行的主机直接通过
	if _, allowed := AllowedPrivateHosts()[strings.ToLower(host)]; allowed {
		return ""
	}

	// 端口白名单
	port := 0
	if rawPort := parsed.Port(); rawPort != "" {
		parsedPort, err := strconv.Atoi(rawPort)
		if err != nil {
			return fmt.Sprintf("invalid port: %s", rawPort)
		}
		port = parsedPort
	} else if parsed.Scheme == "https" {
		port = 443
	} else {
		port = 80
	}

	if _, ok := AllowedPorts[port]; !ok {
		return fmt.Sprintf("blocked port: %d (not in allowlist)", port)
	}

	// 主机是 IP 字面量时直接检查
	if ip := net.ParseIP(host); ip != nil {
		if IsBlockedIP(ip) {
			return fmt.Sprintf("blocked address (internal/private): %s", host)
		}
	}
	return ""
}

// ValidateAdminURL 校验管理员显式配置的外部服务地址。
//
// 与 ValidateURL 的差别：允许私有地址与任意端口——SearXNG 常跑在
// 内网 8080/8888。这里只做语法与 scheme 校验；**只有管理员**能写入
// 该地址（见 internal/api/search_settings.go），普通用户不可改。
func ValidateAdminURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Sprintf("invalid url: %s", raw)
	}
	if _, ok := AllowedSchemes[parsed.Scheme]; !ok {
		return fmt.Sprintf("blocked scheme: %s (only http/https allowed)", parsed.Scheme)
	}
	if parsed.Hostname() == "" {
		return fmt.Sprintf("invalid url: %s", raw)
	}
	if parsed.User != nil {
		return "url credentials are not allowed"
	}
	if rawPort := parsed.Port(); rawPort != "" {
		port, err := strconv.Atoi(rawPort)
		if err != nil || port <= 0 || port > 65535 {
			return fmt.Sprintf("invalid port: %s", rawPort)
		}
	}
	return ""
}

// AssertSafeIP 校验一个 IP（连接时复查用）。
//
// 对应 assert_safe_ip。**这一步防的是 DNS rebinding**：
// 校验时域名解析到公网 IP，实际连接时解析到 127.0.0.1。
// 所以连接前必须再查一次。
func AssertSafeIP(ipStr string) string {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return fmt.Sprintf("invalid ip for rebinding check: %s", ipStr)
	}
	if IsBlockedIP(ip) {
		return fmt.Sprintf("blocked address at connect time (DNS rebinding?): %s", ipStr)
	}
	return ""
}

// IPResolver 把主机名解析成 IP 列表。
type IPResolver func(host string, port int) ([]string, error)

// DefaultResolver 用系统 DNS 解析。
func DefaultResolver(host string, port int) ([]string, error) {
	infos, err := net.LookupHost(host)
	if err != nil {
		return nil, err
	}
	if port > 0 {
		// 用 LookupHost 就够了：端口不影响解析结果
		_ = port
	}
	return infos, nil
}

// ResolveValidatedIPs 解析主机名并逐个校验。
//
// 对应 resolve_validated_ips。**任何一个 IP 被阻止就整个拒绝**：
// 攻击者可以让域名解析出多个地址，只拦一部分等于没拦。
func ResolveValidatedIPs(host string, port int, resolver IPResolver) ([]string, string) {
	// IP 字面量不走 DNS
	if ip := net.ParseIP(host); ip != nil {
		if reason := AssertSafeIP(host); reason != "" {
			return nil, reason
		}
		return []string{host}, ""
	}

	if resolver == nil {
		resolver = DefaultResolver
	}

	addresses, err := resolver(host, port)
	if err != nil {
		return nil, fmt.Sprintf("cannot resolve host: %s", host)
	}

	out := make([]string, 0, len(addresses))
	seen := make(map[string]struct{}, len(addresses))

	for _, raw := range addresses {
		ip := net.ParseIP(raw)
		if ip == nil {
			continue
		}
		if IsBlockedIP(ip) {
			return nil, fmt.Sprintf("blocked address (internal/private): %s -> %s", host, raw)
		}
		if _, exists := seen[raw]; exists {
			continue
		}
		seen[raw] = struct{}{}
		out = append(out, raw)
	}

	if len(out) == 0 {
		return nil, fmt.Sprintf("cannot resolve host: %s", host)
	}
	return out, ""
}

// CommandPathOK 判断命令路径形态是否可接受。
//
// 对应 _command_path_ok。三条规则：
//   - 拒绝 UNC 路径（`\\server\share`、`//server/share`）
//   - 拒绝含 `..` 的路径
//   - 多段路径必须是绝对路径
//
// 后一条的理由：`a/b` 这种相对路径的解析结果取决于当前目录，
// 而当前目录是攻击者可以影响的。
func CommandPathOK(command string) bool {
	if command == "" {
		return false
	}
	if strings.HasPrefix(command, `\\`) || strings.HasPrefix(command, "//") {
		return false
	}

	parts := splitCommandPath(command)
	if len(parts) <= 1 {
		return true
	}
	for _, part := range parts {
		if part == ".." {
			return false
		}
	}

	if strings.HasPrefix(command, "/") {
		return true
	}
	// Windows 盘符
	matched, _ := regexp.MatchString(`^[A-Za-z]:[\\/]`, command)
	return matched
}

// splitCommandPath 按两种分隔符切分路径并去掉空段。
func splitCommandPath(command string) []string {
	parts := strings.FieldsFunc(command, func(char rune) bool {
		return char == '\\' || char == '/'
	})
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// AllowlistFileName 是插件命令白名单的文件名。
const AllowlistFileName = "command_allowlist.json"

// ParseCommandAllowlist 解析白名单文档。
//
// 对应 plugin_allowlist_file_entries 里解析 JSON 的部分。
// **含路径分隔符的名字一律跳过**：白名单里只该有命令名，
// 出现 `../evil` 说明文件被篡改了。
func ParseCommandAllowlist(raw []byte) []string {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}

	commands, ok := doc["commands"].([]any)
	if !ok {
		return nil
	}

	out := make([]string, 0, len(commands))
	for _, item := range commands {
		name, ok := item.(string)
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "" || name == "." || name == ".." {
			continue
		}
		if strings.ContainsAny(name, `/\`+"\x00\r\n") {
			continue
		}
		out = append(out, name)
	}
	return out
}

// CommandAllowed 判断插件命令是否在白名单内。
//
// 对应 command_allowed。四道检查：
//
//  1. 白名单非空（空白名单 = 全部拒绝，不是全部放行）
//  2. 路径形态可接受
//  3. **规范化后基名与原始基名一致**（`a/../../b` 规范化后是 `b`，
//     与原始基名 `b` 一致但路径已经逃逸——所以先查路径形态）
//  4. 基名在白名单里
func CommandAllowed(command string, allowed map[string]struct{}) bool {
	if len(allowed) == 0 {
		return false
	}
	if !CommandPathOK(command) {
		return false
	}

	parts := splitCommandPath(command)
	if len(parts) == 0 {
		return false
	}
	base := parts[len(parts)-1]

	// 规范化后再取基名，与原始基名比较
	normalized := filepath.Base(strings.ReplaceAll(command, `\`, "/"))
	if !strings.EqualFold(normalized, base) {
		return false
	}

	_, ok := allowed[base]
	return ok
}

// AllowlistFromEnv 从环境变量读白名单。
//
// 对应 command_allowed 里的 `PLUGIN_COMMAND_ALLOWLIST` 解析。
func AllowlistFromEnv() map[string]struct{} {
	raw := strings.TrimSpace(os.Getenv("PLUGIN_COMMAND_ALLOWLIST"))
	out := map[string]struct{}{}
	for _, part := range strings.Split(raw, ",") {
		name := strings.TrimSpace(part)
		if name != "" {
			out[name] = struct{}{}
		}
	}
	return out
}

// MergeAllowlists 合并多个白名单。
func MergeAllowlists(lists ...map[string]struct{}) map[string]struct{} {
	out := map[string]struct{}{}
	for _, list := range lists {
		for name := range list {
			out[name] = struct{}{}
		}
	}
	return out
}
