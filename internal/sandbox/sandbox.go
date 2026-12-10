package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
)

// 执行语义（对齐 `python-engine/app/tools/sandbox.py` 的本地后端）：
//
//	命令交给平台 shell 执行：Windows `cmd /c`，其它 `sh -c`
//	stdout / stderr 分开收集，各自按 512 KiB 截断（保留头尾，中间打标记）
//	超时杀掉整个进程树
//
// **这里不做隔离**：容器/受限令牌那套在 `internal/isolation`，
// 由调用方决定用哪个执行器。本包只保证「接口形状 + 资源上限」一致，
// 这样 Python 侧停止服务后，网关的调用契约不变。

const (
	// MaxOutputBytes 是单路输出上限（与 Python 侧一致）。
	MaxOutputBytes = 512 * 1024
	// DefaultTimeout 是默认执行超时。
	DefaultTimeout = 120 * time.Second
	// MaxTimeout 是允许的最大超时。
	MaxTimeout = 120 * time.Second
)

// ExecRequest 是一次执行请求（对应 RunRequest）。
type ExecRequest struct {
	Command        string
	TenantID       string
	UserID         string
	SessionID      string
	TimeoutSeconds int
}

// ExecResult 是执行结果（对应 to_client_shape 的输出）。
type ExecResult struct {
	Stdout    string
	Stderr    string
	ExitCode  int
	Truncated bool
}

// TruncateOutput 按上限截断一路输出，保留头尾。
//
// 与 Python 的 `truncate_execute_output` 同形：超限时插入
// `... [N bytes truncated] ...`，并把 truncated 置真。
func TruncateOutput(text string) (string, bool) {
	raw := []byte(text)
	if len(raw) <= MaxOutputBytes {
		return text, false
	}
	// 头尾各留一半，中间标注省略了多少字节。
	head := raw[:MaxOutputBytes/2]
	tail := raw[len(raw)-MaxOutputBytes/2:]
	omitted := len(raw) - len(head) - len(tail)
	return string(head) + fmt.Sprintf("\n... [%d bytes truncated] ...\n", omitted) + string(tail), true
}

// shellCommand 返回平台 shell 的调用方式。
func shellCommand(command string) (string, []string) {
	if runtime.GOOS == "windows" {
		return "cmd", []string{"/c", command}
	}
	return "sh", []string{"-c", command}
}

// Runner 是执行器抽象；测试注入假实现，生产用 LocalRunner。
type Runner interface {
	Run(ctx context.Context, req ExecRequest) ExecResult
}

// LocalRunner 在本机执行命令。
type LocalRunner struct {
	// Dir 是工作目录；空则继承当前进程。
	Dir string
	// Env 是附加环境变量（nil 表示继承）。
	Env []string
}

// Run 执行一条命令并收集输出。
func (r LocalRunner) Run(ctx context.Context, req ExecRequest) ExecResult {
	timeout := req.TimeoutSeconds
	if timeout <= 0 {
		timeout = int(DefaultTimeout.Seconds())
	}
	if time.Duration(timeout)*time.Second > MaxTimeout {
		timeout = int(MaxTimeout.Seconds())
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()

	name, args := shellCommand(req.Command)
	cmd := exec.CommandContext(runCtx, name, args...)
	cmd.Dir = r.Dir
	if r.Env != nil {
		cmd.Env = r.Env
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second

	err := cmd.Run()
	exitCode := 0
	switch {
	case err == nil:
		exitCode = 0
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return ExecResult{
			Stderr:   fmt.Sprintf("timed out after %ds", timeout),
			ExitCode: -1,
		}
	default:
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return ExecResult{Stderr: fmt.Sprintf("failed to start command: %v", err), ExitCode: -1}
		}
	}

	outText, outTrunc := TruncateOutput(stdout.String())
	errText, errTrunc := TruncateOutput(stderr.String())
	return ExecResult{
		Stdout:    outText,
		Stderr:    errText,
		ExitCode:  exitCode,
		Truncated: outTrunc || errTrunc,
	}
}

// Stats 是服务统计（对应 /stats 的字段）。
type Stats struct {
	MaxInflight   int
	QueueTimeout  time.Duration
	Inflight      int64
	Queued        int64
	ExecutedTotal int64
	RejectedTotal int64
}

// Service 是沙箱执行服务。
type Service struct {
	runner       Runner
	token        string
	maxInflight  int
	queueTimeout time.Duration

	slots chan struct{}

	inflight atomic.Int64
	queued   atomic.Int64
	executed atomic.Int64
	rejected atomic.Int64
}

// Options 是构造参数。
type Options struct {
	Runner       Runner
	Token        string
	MaxInflight  int
	QueueTimeout time.Duration
}

// New 构造服务。maxInflight <= 0 时取 8；QueueTimeout <= 0 时取 30s。
func New(opt Options) *Service {
	runner := opt.Runner
	if runner == nil {
		runner = LocalRunner{}
	}
	limit := opt.MaxInflight
	if limit <= 0 {
		limit = 8
	}
	queue := opt.QueueTimeout
	if queue <= 0 {
		queue = 30 * time.Second
	}
	return &Service{
		runner:       runner,
		token:        opt.Token,
		maxInflight:  limit,
		queueTimeout: queue,
		slots:        make(chan struct{}, limit),
	}
}

// Execute 按名额与排队上限执行一次。
//
// 排队超时与执行失败都**返回结果而不是错误**：网关侧只认
// `{stdout, stderr, exit_code, truncated}` 这一个形状，
// 把它变成 HTTP 错误会让调用方多一层错误翻译。
func (s *Service) Execute(ctx context.Context, req ExecRequest) ExecResult {
	s.queued.Add(1)
	queueCtx, cancel := context.WithTimeout(ctx, s.queueTimeout)
	defer cancel()

	select {
	case s.slots <- struct{}{}:
	case <-queueCtx.Done():
		s.queued.Add(-1)
		s.rejected.Add(1)
		return ExecResult{
			Stderr: fmt.Sprintf("queue timeout after %gs (max_inflight=%d) — 沙箱执行容量已满，请扩容或降低并发",
				s.queueTimeout.Seconds(), s.maxInflight),
			ExitCode: -1,
		}
	}
	s.queued.Add(-1)
	s.inflight.Add(1)
	defer func() {
		s.inflight.Add(-1)
		<-s.slots
	}()

	result := s.runner.Run(ctx, req)
	s.executed.Add(1)
	return result
}

// Stats 返回当前统计。
func (s *Service) Stats() Stats {
	return Stats{
		MaxInflight:   s.maxInflight,
		QueueTimeout:  s.queueTimeout,
		Inflight:      s.inflight.Load(),
		Queued:        s.queued.Load(),
		ExecutedTotal: s.executed.Load(),
		RejectedTotal: s.rejected.Load(),
	}
}

// TokenOK 校验内部令牌（常量时间比较）。
func (s *Service) TokenOK(provided string) (ok bool, status int, message string) {
	expected := strings.TrimSpace(s.token)
	if expected == "" {
		return false, 503, "INTERNAL_TOKEN is not configured"
	}
	if provided == "" || !constantTimeEqual(provided, expected) {
		return false, 401, "invalid internal token"
	}
	return true, 200, ""
}

// constantTimeEqual 是定长时间比较，避免按字节提前返回泄露前缀。
func constantTimeEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := 0; i < len(a); i++ {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}
