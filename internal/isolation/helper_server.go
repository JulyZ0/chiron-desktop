package isolation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 助手服务端的限制。对应 elevated_helper.py:16-23。
const (
	// HelperBindAddress 只绑回环：助手是提权进程，绝不能对外暴露。
	HelperBindAddress = "127.0.0.1"
	// HelperMaxTimeout 是单次执行的超时上限。
	HelperMaxTimeout = 300 * time.Second
	// HelperDefaultTimeout 是未指定时的超时。
	HelperDefaultTimeout = 60 * time.Second
	// HelperMaxOutputBytes 是单次执行的输出上限。
	HelperMaxOutputBytes = 1_000_000
	// HelperParentPollInterval 是父进程存活检查的间隔。
	HelperParentPollInterval = 2 * time.Second
)

// CallerIdentity 是调用方的身份。
//
// 对应 CallerIdentity。受限进程要以**调用方**的身份运行，而不是助手自己的——
// 助手是提权的，直接继承它的令牌等于把所有隔离都取消掉。
type CallerIdentity struct {
	PID          int
	UserSID      string
	Elevated     bool
	CreationTime int64
}

// AsDict 返回给客户端看的字段（不含 CreationTime：那是内部校验用的）。
func (c CallerIdentity) AsDict() map[string]any {
	return map[string]any{
		"pid":      c.PID,
		"user_sid": c.UserSID,
		"elevated": c.Elevated,
	}
}

// ExecRequest 是 /v1/exec 的请求体。
type ExecRequest struct {
	Protocol  any               `json:"protocol"`
	Argv      []string          `json:"argv"`
	Cwd       string            `json:"cwd"`
	Env       map[string]string `json:"env"`
	Timeout   float64           `json:"timeout"`
	MaxOutput int               `json:"max_output"`
	CallerPID *int              `json:"caller_pid"`
}

// ExecResponse 是 /v1/exec 的响应体。
type ExecResponse struct {
	Started       bool   `json:"started"`
	SpawnError    string `json:"spawn_error"`
	ExitCode      *int   `json:"exit_code"`
	Stdout        string `json:"stdout"`
	Stderr        string `json:"stderr"`
	Protocol      int    `json:"protocol"`
	TokenTarget   string `json:"token_target"`
	TokenUserSID  string `json:"token_user_sid"`
	TokenElevated bool   `json:"token_elevated"`
	DegradeReason string `json:"degrade_reason"`
	CallerUserSID string `json:"caller_user_sid"`
}

// BadRequestError 表示请求参数不合法。
//
// 对应 _BadRequestError。单独一个类型是为了让处理器能区分「调用方写错了」
// （400）与「助手内部出错」（500）——把后者当 400 会掩盖真正的故障。
type BadRequestError struct{ Reason string }

func (e *BadRequestError) Error() string { return e.Reason }

func badRequest(format string, args ...any) *BadRequestError {
	return &BadRequestError{Reason: fmt.Sprintf(format, args...)}
}

// ValidateExecRequest 校验执行请求，返回规范化后的参数。
//
// 对应 _handle_exec 的校验部分。**这是提权进程的输入边界**，
// 每一项都必须严格检查：
//   - argv 非空且每项非空字符串（空串会被当成"继承父进程"之类的东西）
//   - cwd 必须是**绝对路径**且真实存在的目录（相对路径会以助手的工作目录为基准，
//     而那是 System32）
//   - env 只能是字符串到字符串
//   - timeout 与 max_output 都要夹到上限
func ValidateExecRequest(request ExecRequest) (argv []string, cwd string, env map[string]string, timeout time.Duration, maxOutput int, err error) {
	// 协议版本：不兼容直接拒，不尝试兼容执行
	if request.Protocol != nil && !Compatible(request.Protocol) {
		return nil, "", nil, 0, 0, badRequest("%s", IncompatibleReason(request.Protocol))
	}

	if len(request.Argv) == 0 {
		return nil, "", nil, 0, 0, badRequest("argv 必须是非空列表")
	}
	for i, item := range request.Argv {
		if strings.TrimSpace(item) == "" {
			return nil, "", nil, 0, 0, badRequest("argv 的第 %d 项必须是非空字符串", i)
		}
	}

	if request.Cwd == "" {
		return nil, "", nil, 0, 0, badRequest("cwd 必须是非空字符串")
	}
	if !filepath.IsAbs(request.Cwd) {
		return nil, "", nil, 0, 0, badRequest("cwd 必须是绝对路径")
	}
	info, statErr := os.Stat(request.Cwd)
	if statErr != nil {
		return nil, "", nil, 0, 0, badRequest("cwd 不存在或不可访问: %s", request.Cwd)
	}
	if !info.IsDir() {
		return nil, "", nil, 0, 0, badRequest("cwd 不是目录: %s", request.Cwd)
	}

	env = request.Env
	if env == nil {
		env = map[string]string{}
	}

	timeout = HelperDefaultTimeout
	if request.Timeout != 0 {
		if request.Timeout < 0 {
			return nil, "", nil, 0, 0, badRequest("timeout 必须为正")
		}
		timeout = time.Duration(request.Timeout * float64(time.Second))
	}
	if timeout > HelperMaxTimeout {
		// 夹到上限而不是拒绝：调用方要更长的时间是个合理诉求，
		// 只是不能无限长。
		timeout = HelperMaxTimeout
	}

	maxOutput = request.MaxOutput
	if maxOutput <= 0 {
		maxOutput = HelperMaxOutputBytes
	}
	if maxOutput > HelperMaxOutputBytes {
		maxOutput = HelperMaxOutputBytes
	}

	return request.Argv, request.Cwd, env, timeout, maxOutput, nil
}

// HelperServer 是提权助手的服务端。
//
// 对应 elevated_helper.py 的 _Handler 与 serve。与客户端的区别：
// 这里是**被调用**的一方，所以要做签名验证与参数校验。
type HelperServer struct {
	// Key 是 HMAC 共享密钥。
	Key []byte
	// Caller 是记录下来的调用方身份，可为 nil。
	Caller *CallerIdentity
	// ParentPID 非 0 时监控它，父进程退出后自行关停。
	ParentPID int
	// Launch 是可注入的执行函数，默认用 LaunchRestricted。
	Launch func(argv []string, cwd string, env map[string]string, timeout time.Duration, maxOutput int) LaunchResult
	// Now 覆盖时钟，测试用。
	Now func() time.Time

	mu       sync.Mutex
	server   *http.Server
	listener net.Listener
	stopping chan struct{}
}

// NewHelperServer 返回助手服务端。
func NewHelperServer(key []byte) *HelperServer {
	return &HelperServer{Key: key, stopping: make(chan struct{})}
}

func (s *HelperServer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// authorized 校验签名。
func (s *HelperServer) authorized(header http.Header, body []byte) bool {
	provided := header.Get(SignatureHeader)
	if Verify(s.Key, body, provided) {
		return true
	}
	slog.Warn("拒绝未签名的 helper 请求",
		"signature_present", provided != "", "body_len", len(body))
	return false
}

// Handler 返回 HTTP 处理器。
func (s *HelperServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/ping", s.handlePing)
	mux.HandleFunc("/v1/exec", s.handleExec)
	mux.HandleFunc("/v1/shutdown", s.handleShutdown)
	return mux
}

func (s *HelperServer) handlePing(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	// ping 的签名针对空 body。
	if !s.authorized(r.Header, nil) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}

	payload := map[string]any{
		"ok":       true,
		"protocol": ProtocolVersion,
		"elevated": s.isElevated(),
	}
	if s.Caller != nil {
		payload["caller"] = s.Caller.AsDict()
	} else {
		payload["caller"] = nil
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *HelperServer) handleExec(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}

	// 先读长度再读内容：不设限的话一个超大 body 就能把提权进程的内存吃光。
	length := r.ContentLength
	if length <= 0 || length > MaxFrameBytes {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad content length"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxFrameBytes))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "read body failed"})
		return
	}

	// 签名验证必须在解析之前：未签名的输入连解析都不该做。
	if !s.authorized(r.Header, body) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}

	var request ExecRequest
	if err := json.Unmarshal(body, &request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}

	response, err := s.Execute(request)
	if err != nil {
		var bad *BadRequestError
		if errors.As(err, &bad) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": bad.Reason})
			return
		}
		// 内部异常要如实回传，但用 500 区分于参数错误。
		slog.Error("helper 执行异常", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error": err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *HelperServer) handleShutdown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if !s.authorized(r.Header, nil) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stopping": true})

	// 异步关停：先让响应写完，否则客户端会看到连接被重置。
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = s.Stop()
	}()
}

// Execute 校验并执行一次请求。
//
// 对应 _handle_exec。分两段：校验（可能返回 BadRequestError）与执行。
func (s *HelperServer) Execute(request ExecRequest) (ExecResponse, error) {
	argv, cwd, env, timeout, maxOutput, err := ValidateExecRequest(request)
	if err != nil {
		return ExecResponse{}, err
	}

	// caller_pid 只用于日志对照，不用于身份判定：
	// 真正可信的是助手启动时记录的 Caller。请求体里的值是调用方自报的，
	// 提权进程不该相信它。
	if s.Caller != nil && request.CallerPID != nil && *request.CallerPID != s.Caller.PID {
		slog.Info("请求声明的 caller_pid 与记录的调用方不一致，身份仍按记录值",
			"requested", *request.CallerPID, "recorded", s.Caller.PID)
	}
	if s.Caller == nil && request.CallerPID != nil {
		slog.Warn("未记录调用方身份，本次请求的 caller_pid 不被采信",
			"requested", *request.CallerPID, "reason", TokenTargetUnavailable)
	}

	// 身份相关的参数单独取出：克隆令牌时需要用它们校验目标进程
	// 在两次查询之间没有被替换（PID 复用）。
	var callerPID int
	var callerCreation uint64
	if s.Caller != nil {
		callerPID = s.Caller.PID
		callerCreation = uint64(s.Caller.CreationTime)
	}

	launch := s.Launch
	if launch == nil {
		launch = func(argv []string, cwd string, env map[string]string, timeout time.Duration, maxOutput int) LaunchResult {
			return LaunchRestricted(LaunchOptions{
				Argv:               argv,
				Cwd:                cwd,
				Env:                env,
				TimeoutSeconds:     timeout.Seconds(),
				MaxOutput:          maxOutput,
				TargetPID:          callerPID,
				ExpectCreationTime: callerCreation,
			})
		}
	}

	result := launch(argv, cwd, env, timeout, maxOutput)

	response := ExecResponse{
		Started:    result.Started(),
		SpawnError: result.SpawnError,
		ExitCode:   result.ExitCode,
		Stdout:     result.Stdout,
		Stderr:     result.Stderr,
		Protocol:   ProtocolVersion,
	}
	if s.Caller != nil {
		response.CallerUserSID = s.Caller.UserSID
	}
	return response, nil
}

func (s *HelperServer) isElevated() bool {
	elevated, err := IsCurrentProcessElevated()
	return err == nil && elevated
}

// Serve 开始在回环端口上监听，返回实际端口。
//
// 对应 serve 的启动部分。绑定端口 0 让内核分配：助手不关心固定端口，
// 端口通过文件通知引擎。
func (s *HelperServer) Serve() (int, error) {
	if len(s.Key) < KeyBytes {
		return 0, fmt.Errorf("isolation: 共享密钥不足 %d 字节", KeyBytes)
	}

	listener, err := net.Listen("tcp", HelperBindAddress+":0")
	if err != nil {
		return 0, fmt.Errorf("isolation: 监听失败: %w", err)
	}

	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		_ = listener.Close()
		return 0, errors.New("isolation: 无法确定监听端口")
	}

	server := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	s.mu.Lock()
	s.listener = listener
	s.server = server
	s.mu.Unlock()

	go func() {
		if serveErr := server.Serve(listener); serveErr != nil && serveErr != http.ErrServerClosed {
			slog.Error("helper 服务异常退出", "err", serveErr)
		}
	}()

	// 启动父进程监控：引擎崩溃后提权助手必须自行退出，
	// 否则会留下一个没人管的提权进程。
	if s.ParentPID > 0 {
		go s.watchParent(s.ParentPID)
	}

	return address.Port, nil
}

// Stop 关闭服务端。
func (s *HelperServer) Stop() error {
	s.mu.Lock()
	server := s.server
	s.mu.Unlock()

	if server == nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return server.Shutdown(ctx)
}

// watchParent 轮询父进程，退出后自行关停。
//
// 对应 _watch_parent。间隔 2 秒：太密浪费 CPU，太疏会让孤儿进程留得更久。
func (s *HelperServer) watchParent(pid int) {
	ticker := time.NewTicker(HelperParentPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopping:
			return
		case <-ticker.C:
			if !processAlive(pid) {
				slog.Info("父进程已退出，helper 自行关停", "parent_pid", pid)
				_ = s.Stop()
				return
			}
		}
	}
}

// Close 关闭 stopping 信号，让监控停止。
func (s *HelperServer) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.stopping:
		return
	default:
		close(s.stopping)
	}
}

// WritePortFile 把监听端口写到文件，供引擎读取。
//
// 对应 serve 里的 port_path().write_text。写完引擎才能连上来，
// 所以这一步失败要如实返回错误而不是继续跑。
func WritePortFile(port int, path string) error {
	if path == "" {
		path = PortPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("isolation: 创建端口文件目录: %w", err)
	}
	if err := os.WriteFile(path, []byte(strconv.Itoa(port)), 0o600); err != nil {
		return fmt.Errorf("isolation: 写端口文件: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
