package isolation

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// HelperReadyTTL 是「助手就绪」探测结果的缓存时长。对应 elevated_client.py:21。
//
// 10 秒：每次请求都探活会拖慢调用路径，缓存太久又会让「助手刚挂掉」
// 在一段时间内仍被当成可用。
const HelperReadyTTL = 10 * time.Second

// HelperPingTimeout 是单次探活超时。对应 elevated_protocol 的 PING_TIMEOUT_SECONDS。
const HelperPingTimeout = 2 * time.Second

// HelperAvailable 是一次可用性探测的结果。
type HelperAvailable struct {
	Available bool
	// Elevated 表示助手进程确实带提权令牌。
	Elevated bool
	// Protocol 是助手报告的协议版本，0 表示没探到。
	Protocol int
	// Reason 是不可用的原因，可用时为空。
	Reason string
	// Degraded 是「能合作但有功能缺口」的说明。
	Degraded string
}

// HelperClient 是提权助手的客户端。
//
// 对应 elevated_client.py 的整体。助手是一个跑在回环端口上的独立进程，
// 引擎通过带 HMAC 签名的 HTTP 请求与它通信。
type HelperClient struct {
	// BaseURL 覆盖默认的 `http://127.0.0.1:<port>`，测试用。
	BaseURL string
	// HTTPClient 覆盖默认客户端，测试用。
	HTTPClient *http.Client
	// Now 覆盖时钟，测试用。
	Now func() time.Time

	mu       sync.Mutex
	ready    *HelperAvailable
	probedAt time.Time
	protocol int
}

// NewHelperClient 返回助手客户端。
func NewHelperClient() *HelperClient {
	return &HelperClient{}
}

func (c *HelperClient) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *HelperClient) client() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: HelperPingTimeout}
}

// ResetProbe 清除探测缓存。对应 reset_probe。
func (c *HelperClient) ResetProbe() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ready = nil
	c.probedAt = time.Time{}
	c.protocol = 0
}

// ProtocolVersion 返回最近一次探到的助手协议版本，0 表示未知。
func (c *HelperClient) ProtocolVersion() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.protocol
}

// EnsureKey 返回助手通信密钥，没有就生成一个。
//
// 对应 ensure_key。返回值第二项是「写入成功但权限没收紧」之类的提示，
// 空串表示完全正常。
func (c *HelperClient) EnsureKey() ([]byte, string) {
	if existing := ReadKey(""); existing != nil {
		return existing, ""
	}

	key := make([]byte, KeyBytes)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Sprintf("生成密钥失败: %v", err)
	}
	warning := WriteKey(key, "")

	// 写完再读一次：并发场景下另一个进程可能已经抢先写入，
	// 此时应该用那个而不是自己这份。
	if stored := ReadKey(""); stored != nil {
		return stored, warning
	}
	return key, warning
}

// ReadPort 从端口文件读助手监听的端口，读不到返回 0。
//
// 对应 _read_port。返回 0 而不是错误：调用方对「没有端口文件」和
// 「端口文件损坏」的处理是一样的——都当作助手没起来。
func ReadPort(path string) int {
	if path == "" {
		path = PortPath()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	port, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || port <= 0 || port > 65535 {
		return 0
	}
	return port
}

// Ping 探测助手是否可用。
//
// 对应 _ping。返回可用性、是否提权、以及失败原因。
//
// 协议版本的兼容性检查在这里做：版本不兼容的助手比没有助手更危险——
// 它会接受请求但按旧语义执行。
func (c *HelperClient) Ping(ctx context.Context, port int, key []byte) HelperAvailable {
	if port == 0 {
		return HelperAvailable{Reason: "助手端口未知"}
	}

	baseURL := c.BaseURL
	if baseURL == "" {
		baseURL = "http://" + Loopback + ":" + strconv.Itoa(port)
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/ping", nil)
	if err != nil {
		return HelperAvailable{Reason: err.Error()}
	}
	// 空 body 的签名：ping 没有载荷，但签名仍然要做，
	// 否则任何本机进程都能探测到助手的存在。
	request.Header.Set(SignatureHeader, Sign(key, nil))

	response, err := c.client().Do(request)
	if err != nil {
		return HelperAvailable{Reason: err.Error()}
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		return HelperAvailable{Reason: fmt.Sprintf("ping HTTP %d", response.StatusCode)}
	}

	raw, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil {
		return HelperAvailable{Reason: err.Error()}
	}

	var payload struct {
		Protocol any  `json:"protocol"`
		Elevated bool `json:"elevated"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return HelperAvailable{Reason: "响应不是合法 JSON: " + err.Error()}
	}

	if !Compatible(payload.Protocol) {
		return HelperAvailable{
			Reason: IncompatibleReason(payload.Protocol),
		}
	}

	version, _ := toInt(payload.Protocol)
	c.mu.Lock()
	c.protocol = version
	c.mu.Unlock()

	return HelperAvailable{
		Available: true,
		Elevated:  payload.Elevated,
		Protocol:  version,
		Degraded:  DegradeNote(payload.Protocol),
	}
}

// Available 返回助手是否可用，结果带 TTL 缓存。
//
// 对应 available。缓存的意义：这个函数会在每次需要受限执行时被调用，
// 每次都探活会让调用路径多出一次 HTTP 往返。
func (c *HelperClient) Available(ctx context.Context) HelperAvailable {
	return c.AvailableWith(ctx, false)
}

// AvailableWith 可强制刷新探测缓存。
func (c *HelperClient) AvailableWith(ctx context.Context, force bool) HelperAvailable {
	c.mu.Lock()
	cached := c.ready
	probedAt := c.probedAt
	c.mu.Unlock()

	if !force && cached != nil && c.now().Sub(probedAt) < HelperReadyTTL {
		return *cached
	}

	key, _ := c.EnsureKey()
	if key == nil {
		result := HelperAvailable{Reason: "助手密钥不可用"}
		c.store(result)
		return result
	}

	port := ReadPort("")
	result := c.Ping(ctx, port, key)
	c.store(result)
	return result
}

func (c *HelperClient) store(result HelperAvailable) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ready = &result
	c.probedAt = c.now()
}

// UnavailableReason 返回助手不可用的原因，可用时返回空串。
func (c *HelperClient) UnavailableReason(ctx context.Context) string {
	return c.Available(ctx).Reason
}

// ClearPortFile 删除端口文件。
//
// 对应 _clear_port_file。expectedPort 非 0 时只在文件内容匹配时删除——
// 避免误删另一个实例刚写的新端口。
func ClearPortFile(path string, expectedPort int) bool {
	if path == "" {
		path = PortPath()
	}
	if expectedPort != 0 {
		if ReadPort(path) != expectedPort {
			return false
		}
	}
	return os.Remove(path) == nil
}

// HelperArgv 构造助手进程的启动参数。
//
// 对应 helper_argv。参数里带父进程 PID：助手据此发现引擎退出后自行收尾，
// 否则引擎崩溃会留下一堆提权进程。
func HelperArgv(parentPID int, stateDir string, execPath string) []string {
	argv := []string{execPath, "helper", "--parent-pid", strconv.Itoa(parentPID)}
	if stateDir != "" {
		argv = append(argv, "--state-dir", stateDir)
	}
	return argv
}

// WritableEnvKeys 是判断「工作目录是否在可写区」时要检查的环境变量。
// 对应 elevated_client.py:320 的 _WRITABLE_ENV_KEYS。
var WritableEnvKeys = []string{"TEMP", "TMP", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "HOMEDRIVE"}

// HelperLoadingDirIsProtected 判断工作目录是否落在受保护位置。
//
// 对应 helper_loading_dir_is_protected。助手以提权身份加载 DLL，
// 如果从用户可写的目录加载，等于给了一个 DLL 劫持的入口。
//
// 判定规则：目录**不在**任何可写环境变量指向的路径之下。
func HelperLoadingDirIsProtected(workingDir string) (bool, string) {
	if workingDir == "" {
		return false, "工作目录为空"
	}
	normalized := normalizePath(workingDir)

	for _, key := range WritableEnvKeys {
		base := strings.TrimSpace(os.Getenv(key))
		if base == "" {
			continue
		}
		// 盘符形式（"C:"）不能当可写前缀：它会把整个盘都判定为可写，
		// 连 C:\Windows\System32 也算进去。HOMEDRIVE 就是这种值，
		// 要配合 HOMEPATH 才有意义。
		if isDriveOnly(base) {
			continue
		}
		if strings.HasPrefix(normalized, normalizePath(base)) {
			return false, fmt.Sprintf("工作目录位于可写区 %s 之下（%s）", key, base)
		}
	}
	return true, ""
}

// normalizePath 把路径统一成小写、正斜杠、无尾斜杠的形式便于前缀比较。
func normalizePath(path string) string {
	normalized := strings.ReplaceAll(path, "\\", "/")
	normalized = strings.TrimRight(normalized, "/")
	return strings.ToLower(normalized)
}

// WaitReady 轮询等待助手就绪。
//
// 对应 wait_ready。助手是被 UAC 拉起来的，从启动到监听端口有几百毫秒的窗口，
// 上层必须等而不是立刻重试——立刻重试会因为端口文件还没写而失败。
func (c *HelperClient) WaitReady(ctx context.Context, timeout time.Duration) HelperAvailable {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	deadline := c.now().Add(timeout)

	var last HelperAvailable
	for {
		last = c.AvailableWith(ctx, true)
		if last.Available {
			return last
		}
		if c.now().After(deadline) {
			if last.Reason == "" {
				last.Reason = "等待助手就绪超时"
			}
			return last
		}
		select {
		case <-ctx.Done():
			last.Reason = "等待助手就绪被取消"
			return last
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// ErrHelperUnavailable 是「助手不可用」的统一错误。
var ErrHelperUnavailable = errors.New("isolation: 提权助手不可用")

// RequireHelper 确保助手可用，否则返回带原因的错误。
func (c *HelperClient) RequireHelper(ctx context.Context) error {
	result := c.Available(ctx)
	if result.Available {
		return nil
	}
	reason := result.Reason
	if reason == "" {
		reason = "未知原因"
	}
	return fmt.Errorf("%w: %s", ErrHelperUnavailable, reason)
}

// isDriveOnly 判断路径是否只是盘符（"C:" 或 "C:\"）。
//
// 这类值不能当可写前缀用：它的范围是整个盘。
func isDriveOnly(path string) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(path), `\/`)
	return len(trimmed) == 2 && trimmed[1] == ':'
}
