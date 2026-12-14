package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// cua-driver 是可选的外部桌面自动化驱动。Chiron 不内置它的协议实现：
// 启动前先探测版本，协议不匹配时由上层回退到内置能力。
const (
	// CuaDriverEnv 覆盖 cua-driver 可执行文件路径。
	CuaDriverEnv = "CHIRON_CUA_DRIVER"
	// CuaProtocolVersion 是初始化握手使用的 MCP 协议版本。
	CuaProtocolVersion = "2025-06-18"
	// CuaDefaultIdleTimeout 是空闲多久后回收驱动进程。
	//
	// 5 分钟：驱动常驻会占住桌面输入通道，但频繁冷启动又要重新加载
	// 无障碍树。5 分钟是「一轮任务结束」和「用户切走」之间的经验值。
	CuaDefaultIdleTimeout = 5 * time.Minute
	// CuaDefaultRequestTimeout 是单次 tools/call 的上限。
	CuaDefaultRequestTimeout = 20 * time.Second
	cuaMaxLineBytes          = 32 << 20
)

var cuaVersionPattern = regexp.MustCompile(`\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?`)

// CuaTool 是驱动 tools/list 返回的工具描述。
type CuaTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

// CuaContent 是 MCP 工具结果里的一段内容。
type CuaContent struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	Data string `json:"data,omitempty"`
	MIME string `json:"mimeType,omitempty"`
}

// CuaResult 是 tools/call 的结果信封。
type CuaResult struct {
	Content    []CuaContent    `json:"content,omitempty"`
	Structured json.RawMessage `json:"structuredContent,omitempty"`
	IsError    bool            `json:"isError,omitempty"`
}

// CuaDriverOptions 是驱动生命周期参数。
type CuaDriverOptions struct {
	Path           string
	IdleTimeout    time.Duration
	RequestTimeout time.Duration
	Env            []string
}

// CuaDriver 拥有一个私有的 cua-driver MCP 进程。
//
// 进程级单实例：桌面输入通道不能有两个驱动同时抢。请求串行执行，
// 超时或连接断开时直接回收进程，绝不重放一次可能已经生效的操作。
type CuaDriver struct {
	mu             sync.Mutex
	opts           CuaDriverOptions
	proc           *cuaProcess
	version        string
	tools          []CuaTool
	lastUsed       time.Time
	idleStarted    bool
	idleStop       chan struct{}
	idleStopClosed bool
	closed         bool
	generation     uint64
}

type cuaProcess struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	replies chan []byte
	done    chan struct{}
	exited  chan struct{}
	job     uintptr
	next    int64
}

// NewCuaDriver 构造驱动；Path 为空时自动探测。
func NewCuaDriver(opts CuaDriverOptions) *CuaDriver {
	if strings.TrimSpace(opts.Path) == "" {
		opts.Path = DiscoverCuaDriver()
	}
	if opts.IdleTimeout <= 0 {
		opts.IdleTimeout = CuaDefaultIdleTimeout
	}
	if opts.RequestTimeout <= 0 {
		opts.RequestTimeout = CuaDefaultRequestTimeout
	}
	return &CuaDriver{opts: opts, idleStop: make(chan struct{})}
}

// DiscoverCuaDriver 按「环境变量 → 随包 resources/bin → PATH」查找驱动。
func DiscoverCuaDriver() string {
	if p := strings.TrimSpace(os.Getenv(CuaDriverEnv)); p != "" {
		return p
	}
	names := []string{"cua-driver.exe", "cua-driver"}
	roots := make([]string, 0, 2)
	if exe, err := os.Executable(); err == nil {
		roots = append(roots, filepath.Dir(exe))
	}
	if wd, err := os.Getwd(); err == nil {
		roots = append(roots, wd)
	}
	for _, root := range roots {
		for _, name := range names {
			candidate := filepath.Join(root, "resources", "bin", name)
			if cuaFileExists(candidate) {
				return candidate
			}
		}
	}
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// ProbeCuaDriver 读取驱动版本，不启动 MCP 会话。
//
// 先试 --version，再试 version：不同发行版的参数约定不一致，
// 但都只需要第一行里的语义版本号。
func ProbeCuaDriver(ctx context.Context, path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("cua-driver 路径为空")
	}
	var lastErr error
	for _, args := range [][]string{{"--version"}, {"version"}} {
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		cmd := exec.CommandContext(probeCtx, path, args...)
		hideCuaWindow(cmd)
		out, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			lastErr = err
			continue
		}
		if version := cuaVersionPattern.FindString(string(out)); version != "" {
			return version, nil
		}
	}
	if lastErr == nil {
		lastErr = errors.New("输出里没有版本号")
	}
	return "", fmt.Errorf("无法探测 cua-driver: %w", lastErr)
}

// Available 表示是否找到了可执行文件；不代表已通过版本探测。
func (d *CuaDriver) Available() bool {
	return strings.TrimSpace(d.opts.Path) != ""
}

// Start 启动并初始化驱动。重复调用是幂等的。
func (d *CuaDriver) Start(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errors.New("CUA 驱动已关闭")
	}
	return d.startLocked(ctx)
}

func (d *CuaDriver) startLocked(ctx context.Context) error {
	if d.proc != nil {
		return nil
	}
	if !d.Available() {
		return errors.New("未找到 cua-driver 可执行文件")
	}
	if !acquireCuaSingleInstance() {
		return errors.New("已有另一个 Chiron 实例占用 cua-driver")
	}
	cmd := exec.Command(d.opts.Path, "mcp")
	cmd.Env = cuaProcessEnv(d.opts.Env)
	hideCuaWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("cua-driver stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("cua-driver stdout: %w", err)
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 cua-driver: %w", err)
	}
	p := &cuaProcess{
		cmd:     cmd,
		stdin:   stdin,
		stdout:  stdout,
		replies: make(chan []byte, 8),
		done:    make(chan struct{}),
		exited:  make(chan struct{}),
	}
	p.job = assignCuaJobObject(cmd)
	d.proc = p
	d.generation++
	d.lastUsed = time.Now()
	go d.readLoop(p)

	var initialized struct {
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if err := d.rpcLocked(ctx, p, "initialize", map[string]any{
		"protocolVersion": CuaProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "chiron", "version": "1"},
	}, &initialized); err != nil {
		d.closeLocked()
		return err
	}
	d.version = strings.TrimSpace(initialized.ServerInfo.Version)
	if _, err := p.stdin.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n")); err != nil {
		d.closeLocked()
		return fmt.Errorf("cua-driver 初始化通知: %w", err)
	}
	var listed struct {
		Tools []CuaTool `json:"tools"`
	}
	if err := d.rpcLocked(ctx, p, "tools/list", map[string]any{}, &listed); err != nil {
		d.closeLocked()
		return err
	}
	d.tools = listed.Tools
	if !d.idleStarted {
		d.idleStarted = true
		go d.idleLoop()
	}
	return nil
}

// InputSchema 返回驱动为某个工具声明的参数名集合。
//
// 调用前会确保驱动已启动（`tools/list` 的结果在 startLocked 里缓存）。
// 驱动没声明该工具、或 schema 解析不出 properties 时返回 nil——
// 调用方据此退回「原样透传」，不要因为拿不到 schema 就悄悄丢参数。
func (d *CuaDriver) InputSchema(ctx context.Context, tool string) map[string]bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	if err := d.startLocked(ctx); err != nil {
		return nil
	}
	for _, item := range d.tools {
		if item.Name != tool {
			continue
		}
		return schemaPropertyNames(item.InputSchema)
	}
	return nil
}

// Call 执行一次 tools/call。超时会回收进程，避免响应错位。
func (d *CuaDriver) Call(ctx context.Context, name string, params map[string]any) (*CuaResult, error) {
	if strings.TrimSpace(name) == "" {
		return nil, errors.New("CUA 工具名为空")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, errors.New("CUA 驱动已关闭")
	}
	if err := d.startLocked(ctx); err != nil {
		return nil, err
	}
	d.lastUsed = time.Now()
	callCtx, cancel := context.WithTimeout(ctx, d.opts.RequestTimeout)
	defer cancel()
	var result CuaResult
	if err := d.rpcLocked(callCtx, d.proc, "tools/call", map[string]any{
		"name":      name,
		"arguments": params,
	}, &result); err != nil {
		d.closeLocked()
		return nil, err
	}
	if result.IsError {
		return &result, cuaResultError(result)
	}
	return &result, nil
}

func (d *CuaDriver) rpcLocked(ctx context.Context, p *cuaProcess, method string, params, out any) error {
	p.next++
	id := p.next
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		return err
	}
	if _, err := p.stdin.Write(append(payload, '\n')); err != nil {
		return fmt.Errorf("CUA 连接已关闭: %w", err)
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.done:
			return errors.New("CUA 连接已关闭")
		case line, ok := <-p.replies:
			if !ok {
				return errors.New("CUA 连接已关闭")
			}
			var reply struct {
				ID     int64           `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  *struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(line, &reply); err != nil {
				return fmt.Errorf("CUA 响应不是合法 JSON: %w", err)
			}
			if reply.ID == 0 {
				continue
			}
			if reply.ID != id {
				return fmt.Errorf("CUA 响应 id 不匹配：收到 %d，期望 %d", reply.ID, id)
			}
			if reply.Error != nil {
				return fmt.Errorf("CUA RPC %d: %s", reply.Error.Code, reply.Error.Message)
			}
			if out != nil && len(reply.Result) > 0 {
				if err := json.Unmarshal(reply.Result, out); err != nil {
					return fmt.Errorf("CUA 响应解码失败: %w", err)
				}
			}
			return nil
		}
	}
}

func (d *CuaDriver) readLoop(p *cuaProcess) {
	defer func() {
		close(p.replies)
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		_ = p.cmd.Wait()
		close(p.exited)
	}()
	scanner := bufio.NewScanner(p.stdout)
	scanner.Buffer(make([]byte, 64<<10), cuaMaxLineBytes)
	for scanner.Scan() {
		line := append([]byte(nil), scanner.Bytes()...)
		select {
		case p.replies <- line:
		case <-p.done:
			return
		}
	}
}

func (d *CuaDriver) idleLoop() {
	interval := d.opts.IdleTimeout / 4
	if interval < 200*time.Millisecond {
		interval = 200 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-d.idleStop:
			return
		case now := <-ticker.C:
			d.mu.Lock()
			if d.proc != nil && !d.closed && now.Sub(d.lastUsed) >= d.opts.IdleTimeout {
				d.closeLocked()
			}
			d.mu.Unlock()
		}
	}
}

// Close 回收驱动进程及其进程树。
func (d *CuaDriver) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	d.closed = true
	if d.idleStarted && !d.idleStopClosed {
		d.idleStopClosed = true
		close(d.idleStop)
	}
	d.closeLocked()
}

func (d *CuaDriver) closeLocked() {
	p := d.proc
	d.proc = nil
	d.tools = nil
	if p == nil {
		return
	}
	close(p.done)
	_ = p.stdin.Close()
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	<-p.exited
	closeCuaJobObject(p.job)
	d.generation++
}

// Alive 表示当前是否有存活的驱动进程。
func (d *CuaDriver) Alive() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.proc != nil
}

// Version 返回握手时驱动自报的版本。
func (d *CuaDriver) Version() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.version
}

// Tools 返回 tools/list 的结果副本。
func (d *CuaDriver) Tools() []CuaTool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]CuaTool(nil), d.tools...)
}

// Generation 在每次重连/回收后递增，用于让旧的元素引用失效。
func (d *CuaDriver) Generation() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.generation
}

func cuaResultError(result CuaResult) error {
	parts := make([]string, 0, len(result.Content))
	for _, item := range result.Content {
		if item.Text != "" {
			parts = append(parts, item.Text)
		}
	}
	if len(parts) == 0 {
		return errors.New("CUA 操作失败")
	}
	return errors.New(strings.Join(parts, "\n"))
}

func cuaFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func cuaProcessEnv(extra []string) []string {
	overridden := map[string]bool{
		"CUA_DRIVER_RS_TELEMETRY_ENABLED": true,
		"DO_NOT_TRACK":                    true,
	}
	for _, entry := range extra {
		if name, _, ok := strings.Cut(entry, "="); ok {
			overridden[strings.ToUpper(name)] = true
		}
	}
	out := make([]string, 0, len(os.Environ())+2+len(extra))
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if overridden[strings.ToUpper(name)] {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, "CUA_DRIVER_RS_TELEMETRY_ENABLED=false", "DO_NOT_TRACK=1")
	out = append(out, extra...)
	return out
}
