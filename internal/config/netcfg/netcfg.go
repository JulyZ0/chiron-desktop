// Package netcfg 集中管理本机网络相关的地址、端口与就绪超时。
//
// 这些东西此前散落在多个包（栈、网关、隔离、API），各自写一份常量：
// 端口 18600 出现在栈里，8080 出现在桌壳里，回环地址出现在至少 4 个包里。
// 结果是"改一处不生效"，并且出现"前端打到 8080 而网关在 18600"这类真实故障。
//
// 本包只依赖标准库。
package netcfg

import (
	"fmt"
	"net"
	"strconv"
	"time"
)

// Loopback 是本机回环地址。所有内部监听都绑定它，不暴露到外网。
const Loopback = "127.0.0.1"

// DefaultPreferredPort 是网关首选端口。
//
// 固定端口让远程连接地址稳定（历史故障：每次启动端口都变，用户不得不反复改地址）。
const DefaultPreferredPort = 18600

// StandaloneGatewayPort 是**独立网关**（cmd/chiron）与 CLI 的默认端口。
//
// 与桌面版不同：桌面版把网关拉在进程内并用 DefaultPreferredPort，
// 独立网关是既有服务，端口 8080 是它对外的既定契约。
const StandaloneGatewayPort = 8080

// 本地伴随服务的默认端口（插件/工具会在本机回环上找它们）。
const (
	// XerjPort 是 xerj 插件的本地服务端口。
	XerjPort = 9200
	// BrokerPort 是本地 broker 服务的端口。
	BrokerPort = 8001
)

// Config 是本机网络配置。
type Config struct {
	// Gateway 是网关监听地址（默认回环）。
	Gateway string
	// PreferredPort 是网关首选端口：固定端口让远程连接地址稳定。
	PreferredPort int
	// PortSpan 是首选端口被占用时的顺延跨度。
	PortSpan int
	// PGReadyTimeout 等 PostgreSQL 可连接的上限。
	PGReadyTimeout time.Duration
	// RedisReadyTimeout 等 Redis 就绪的上限。
	RedisReadyTimeout time.Duration
	// ProbeTimeout 是单次探测/健康检查的超时。
	ProbeTimeout time.Duration
}

// Default 返回内置默认值。端口 18600 是既有事实（远程连接地址依赖它稳定）。
func Default() Config {
	return Config{
		Gateway:           Loopback,
		PreferredPort:     DefaultPreferredPort,
		PortSpan:          20,
		PGReadyTimeout:    60 * time.Second,
		RedisReadyTimeout: 30 * time.Second,
		ProbeTimeout:      3 * time.Second,
	}
}

// Addr 返回 host:port 形式的监听/连接地址。
func (c Config) Addr(port int) string {
	return net.JoinHostPort(c.Gateway, strconv.Itoa(port))
}

// GatewayURL 返回可给浏览器/前端使用的 base URL。
func (c Config) GatewayURL(port int) string {
	return fmt.Sprintf("http://%s", c.Addr(port))
}

// SyntheticHost 是内部派发用的**合成主机名**。
//
// 它不对应真实 DNS：仅用于构造一个"看起来像外部请求"的 *http.Request，
// 让内部 handler 走与外部请求相同的解析路径。改它等于改协议约定，不要随手改。
const SyntheticHost = "chiron.local"

// LocalURL 拼出本机回环地址的 http URL（scheme + host + port）。
//
// 供"本机伴随服务"使用：这些地址的主机恒为回环，只有端口会变，
// 单独写常量会把 127.0.0.1 复制到各处。
func LocalURL(port int) string {
	return fmt.Sprintf("http://%s", net.JoinHostPort(Loopback, strconv.Itoa(port)))
}

// LocalhostURL 拼出 `localhost` 主机的 http URL。
//
// 与 LocalURL 的区别只是主机名写成 localhost：给人类手工输入/CLI 默认值用，
// 用户看到 localhost 比看到 127.0.0.1 更直观。
func LocalhostURL(port int) string {
	return fmt.Sprintf("http://localhost:%d", port)
}

// Apply 应用配置文件里的覆盖项（非法值忽略，保持默认）。
func (c *Config) Apply(settings map[string]any) {
	if value, ok := stringValue(settings, "gateway"); ok {
		c.Gateway = value
	}
	if value, ok := intValue(settings, "preferred_port"); ok && value > 1024 && value < 65536 {
		c.PreferredPort = value
	}
	if value, ok := intValue(settings, "port_span"); ok && value >= 0 && value <= 1000 {
		c.PortSpan = value
	}
	if value, ok := intValue(settings, "pg_ready_timeout_seconds"); ok && value > 0 {
		c.PGReadyTimeout = time.Duration(value) * time.Second
	}
	if value, ok := intValue(settings, "redis_ready_timeout_seconds"); ok && value > 0 {
		c.RedisReadyTimeout = time.Duration(value) * time.Second
	}
	if value, ok := intValue(settings, "probe_timeout_seconds"); ok && value > 0 {
		c.ProbeTimeout = time.Duration(value) * time.Second
	}
}

func stringValue(settings map[string]any, key string) (string, bool) {
	raw, ok := settings[key]
	if !ok {
		return "", false
	}
	text, ok := raw.(string)
	if !ok || text == "" {
		return "", false
	}
	return text, true
}

func intValue(settings map[string]any, key string) (int, bool) {
	raw, ok := settings[key]
	if !ok {
		return 0, false
	}
	switch value := raw.(type) {
	case int64:
		return int(value), true
	case int:
		return value, true
	default:
		return 0, false
	}
}
