package stack

// proc.go：子进程记录与输出尾巴，对应 local-stack.cjs 的 spawnTracked / tailOf /
// createLineReader 与 proc-tree.cjs 的 child.kill 语义。
//
// 这里刻意不做「node 式进程树框架」：只用 os/exec + exec.CommandContext，
// 树杀交给平台的 taskkill / 进程组（proctree_windows.go、proctree_other.go）。

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// stderrTailLimit 与 local-stack.cjs 的 tailOf(..., 8192) 一致。
const stderrTailLimit = 8192

// lineBufferLimit / lineBufferKeep 复刻 createLineReader 的兜底截断
// （local-stack.cjs:173：缓冲超过 64KB 只留最后 4KB）。
const (
	lineBufferLimit = 64 * 1024
	lineBufferKeep  = 4096
)

func tailOf(text string, max int) string {
	if len(text) <= max {
		return text
	}
	return text[len(text)-max:]
}

// lineBuffer 是按行切分的 io.Writer，行为对齐 local-stack.cjs:162-175：
// 去掉行尾 \r、跳过空行、超长缓冲截断。
type lineBuffer struct {
	mu     sync.Mutex
	buf    string
	onLine func(string)
}

func (l *lineBuffer) Write(p []byte) (int, error) {
	var lines []string
	l.mu.Lock()
	l.buf += string(p)
	for {
		idx := strings.IndexByte(l.buf, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimSuffix(l.buf[:idx], "\r")
		l.buf = l.buf[idx+1:]
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	if len(l.buf) > lineBufferLimit {
		l.buf = l.buf[len(l.buf)-lineBufferKeep:]
	}
	l.mu.Unlock()

	for _, line := range lines {
		l.onLine(line)
	}
	return len(p), nil
}

// process 是 local-stack.cjs 里 record 的 Go 对等物：一个被托管的子进程。
type process struct {
	cmd     *exec.Cmd
	port    int
	address string
	baseURL string

	mu         sync.Mutex
	stdoutTail string
	stderrTail string
	exited     bool
	exitCode   int
	spawnErr   string
	stopping   bool
	ready      bool

	done  chan struct{}
	stdin io.Closer
}

func (p *process) appendTail(chunk string, toStderr bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if toStderr {
		p.stderrTail = tailOf(p.stderrTail+chunk, stderrTailLimit)
	} else {
		p.stdoutTail = tailOf(p.stdoutTail+chunk, stderrTailLimit)
	}
}

func (p *process) tail(toStderr bool) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if toStderr {
		return p.stderrTail
	}
	return p.stdoutTail
}

func (p *process) stdout() string { return p.tail(false) }
func (p *process) stderr() string { return p.tail(true) }

func (p *process) hasExited() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exited
}

func (p *process) exitStatus() (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exitCode, p.exited
}

func (p *process) pid() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

func (p *process) markStopping() {
	p.mu.Lock()
	p.stopping = true
	p.mu.Unlock()
}

func (p *process) isStopping() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopping
}

func (p *process) setReady(ready bool) {
	p.mu.Lock()
	p.ready = ready
	p.mu.Unlock()
}

func (p *process) isReady() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ready
}

// closeStdin 对应 stopLauncher 里的 `child.stdin.end()`。
func (p *process) closeStdin() {
	if p == nil || p.stdin == nil {
		return
	}
	_ = p.stdin.Close()
}

// waitExit 对应 local-stack.cjs:429 的 waitExit：超时返回 false，退出返回 true。
func (p *process) waitExit(timeout time.Duration) bool {
	if p == nil {
		return true
	}
	select {
	case <-p.done:
		return true
	case <-time.After(timeout):
		return false
	}
}

type tailWriter struct {
	p        *process
	toStderr bool
}

func (w tailWriter) Write(buf []byte) (int, error) {
	w.p.appendTail(string(buf), w.toStderr)
	return len(buf), nil
}

// spawnSpec 描述一次启动。StdinLine/OnLine 都是可选能力。
type spawnSpec struct {
	Command string
	Args    []string
	Dir     string
	Env     []string
	// WantStdin 为真时给子进程一个可关闭的 stdin（引导器靠 EOF 收尾）。
	WantStdin bool
	// OnLine 非空时 stdout 走行缓冲回调，否则进尾巴。
	OnLine func(string)
}

func spawnProcess(ctx context.Context, spec spawnSpec) (*process, error) {
	cmd := exec.CommandContext(ctx, spec.Command, spec.Args...)
	cmd.Dir = spec.Dir
	if spec.Env != nil {
		cmd.Env = spec.Env
	}
	hideWindow(cmd)

	p := &process{cmd: cmd, done: make(chan struct{})}
	var stdinRead *os.File
	if spec.WantStdin {
		// 用真正的 os.Pipe：*os.File 会直接被 exec 继承，不会留下「从 io.Pipe 拷到子进程」
		// 的 goroutine —— 那个 goroutine 会卡住 cmd.Wait，让「引导器退了」这件事收不到。
		pr, pw, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		stdinRead = pr
		cmd.Stdin = pr
		p.stdin = pw
	}
	if spec.OnLine != nil {
		cmd.Stdout = &lineBuffer{onLine: spec.OnLine}
	} else {
		cmd.Stdout = tailWriter{p: p}
	}
	cmd.Stderr = tailWriter{p: p, toStderr: true}

	if err := cmd.Start(); err != nil {
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		if stdinRead != nil {
			_ = stdinRead.Close()
		}
		return nil, err
	}
	// 子进程已经拿到句柄，父进程这份读端要关掉，否则永远不会出现 EOF。
	if stdinRead != nil {
		_ = stdinRead.Close()
	}
	go p.collect()
	return p, nil
}

// collect 等子进程退出并留痕。exec.Cmd.Wait 会在 stdio copy goroutine 结束后返回，
// 所以这里拿到的尾巴是完整的。
func (p *process) collect() {
	err := p.cmd.Wait()
	p.mu.Lock()
	p.exited = true
	if err == nil {
		p.exitCode = 0
	} else {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			p.exitCode = exitErr.ExitCode()
		} else {
			p.spawnErr = err.Error()
			p.exitCode = -1
		}
	}
	p.mu.Unlock()
	close(p.done)
}
