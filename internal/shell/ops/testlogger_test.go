package ops

// testlogger_test.go：测试用的 slog 收集器（避免用例污染 stderr，同时能断言日志）。

import (
	"bytes"
	"log/slog"
	"sync"
	"testing"
)

// logBuffer 记录日志文本，供需要断言「有没有报警」的用例使用。
type logBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *logBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(data)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// testLogger 返回写入内存缓冲的 logger。
func testLogger(t *testing.T) *slog.Logger {
	t.Helper()
	collector := &logBuffer{}
	t.Cleanup(func() {
		if t.Failed() && collector.String() != "" {
			t.Logf("测试期间日志：\n%s", collector.String())
		}
	})
	return slog.New(slog.NewTextHandler(collector, &slog.HandlerOptions{Level: slog.LevelDebug}))
}
