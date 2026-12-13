package mcp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
)

// Transport 是一次 MCP 连接的消息通道。
//
// **一条消息一行 JSON**：stdio 传输没有 Content-Length 头，服务端与客户端
// 都按行切分。Receive 只由会话的读循环调用；Send 由会话串行化。
type Transport interface {
	Send(payload []byte) error
	Receive() ([]byte, error)
	Close() error
}

const (
	// maxMCPMessageBytes 是单条消息上限。
	//
	// 4 MiB：正常工具结果远小于它。没有上限时，一个坏掉（或恶意）的
	// 服务端能靠一条永不换行的输出把客户端内存吃光。
	maxMCPMessageBytes = 4 << 20
	// maxMCPStderrBytes 是保留的 stderr 尾部长度（用于错误信息）。
	maxMCPStderrBytes = 8 << 10
	// stdioCloseGrace 是关闭时等待子进程自行退出的时间。
	stdioCloseGrace = 3 * time.Second
)

// StdioTransport 通过子进程的 stdin/stdout 收发消息。
type StdioTransport struct {
	name   string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	stderr *tailBuffer

	writeMu   sync.Mutex
	closeOnce sync.Once
	closed    atomic.Bool
}

// StartStdioTransport 启动一个 stdio MCP 子进程。
//
// ctx 是**会话生命周期**，不是单次请求超时：cancel 会杀掉子进程。
func StartStdioTransport(ctx context.Context, server ServerDef) (*StdioTransport, error) {
	if strings.TrimSpace(server.Command) == "" {
		return nil, fmt.Errorf("MCP server %q has no command", server.Name)
	}

	cmd := execwin.Hide(exec.CommandContext(ctx, server.Command, server.Args...))
	cmd.Env = stdioEnv(server)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("MCP server %q stdin: %w", server.Name, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("MCP server %q stdout: %w", server.Name, err)
	}
	stderr := &tailBuffer{limit: maxMCPStderrBytes}
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("MCP server %q start: %w", server.Name, err)
	}

	return &StdioTransport{
		name:   server.Name,
		cmd:    cmd,
		stdin:  stdin,
		stdout: bufio.NewReaderSize(stdout, 64<<10),
		stderr: stderr,
	}, nil
}

// Send 写一条消息。
//
// **必须先去掉换行**：一条消息一行，内嵌换行会把 JSON 拆成两行，
// 对端按行解析时两条都坏。
func (t *StdioTransport) Send(payload []byte) error {
	if t.closed.Load() {
		return errors.New("MCP transport is closed")
	}
	if bytes.ContainsAny(payload, "\r\n") {
		return errors.New("MCP message must not contain newlines")
	}

	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if _, err := t.stdin.Write(append(payload, '\n')); err != nil {
		return fmt.Errorf("MCP server %q write: %w", t.name, err)
	}
	return nil
}

// Receive 读一条消息（去掉行尾换行）。
func (t *StdioTransport) Receive() ([]byte, error) {
	return readLimitedLine(t.stdout, maxMCPMessageBytes)
}

// Close 关闭 stdin 并等待子进程退出；超时则 kill。
//
// 不把子进程的退出码当错误：关连接时被 kill 是预期行为。
func (t *StdioTransport) Close() error {
	t.closeOnce.Do(func() {
		t.closed.Store(true)
		_ = t.stdin.Close()

		done := make(chan struct{})
		go func() {
			_ = t.cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(stdioCloseGrace):
			if t.cmd.Process != nil {
				_ = t.cmd.Process.Kill()
			}
			<-done
		}
	})
	return nil
}

// StderrTail 返回子进程 stderr 的尾部（诊断用）。
func (t *StdioTransport) StderrTail() string {
	return t.stderr.String()
}

// readLimitedLine 读一行，超过 limit 直接报错。
//
// 不用 bufio.Scanner：它单条 token 的默认上限是 64 KiB，且超限后
// 直接终止读取，无法区分「消息太大」与「连接断了」。
func readLimitedLine(reader *bufio.Reader, limit int) ([]byte, error) {
	out := make([]byte, 0, 256)
	for {
		chunk, err := reader.ReadSlice('\n')
		if len(out)+len(chunk) > limit {
			return nil, fmt.Errorf("MCP message exceeds %d bytes", limit)
		}
		out = append(out, chunk...)
		if err == nil {
			out = bytes.TrimSuffix(out, []byte("\n"))
			out = bytes.TrimSuffix(out, []byte("\r"))
			return out, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return nil, err
	}
}

// stdioEnv 合并当前进程环境与服务器声明。
//
// 用 ProjectStdioEnv 而不是直接 append：后者遇到同名键时行为依赖
// 平台，且无法保证「声明的覆盖基线的」。
func stdioEnv(server ServerDef) []string {
	base := make(map[string]string, len(os.Environ()))
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			base[key] = value
		}
	}
	projected := ProjectStdioEnv(server, base)
	env := make([]string, 0, len(projected))
	for key, value := range projected {
		env = append(env, key+"="+value)
	}
	sort.Strings(env)
	return env
}

// tailBuffer 只保留最后 limit 字节的写入缓冲。
type tailBuffer struct {
	mu    sync.Mutex
	limit int
	buf   []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.limit {
		b.buf = b.buf[len(b.buf)-b.limit:]
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
