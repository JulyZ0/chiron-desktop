package scoop

import (
	"context"
	"strings"
	"sync"
	"time"
)

// LogStream 是日志行的来源通道。
const (
	LogStdout = "stdout"
	LogStderr = "stderr"
	// LogEvent 是任务自己产生的事件行（例如"开始解包"），不是子进程输出。
	LogEvent = "event"
)

// LogLine 是任务日志的一行。
type LogLine struct {
	Seq    int64     `json:"seq"`
	Stream string    `json:"stream"`
	Text   string    `json:"text"`
	At     time.Time `json:"at"`
}

// defaultLogLines 是每个任务保留的日志行数。
//
// 安装输出可能成千上万行，全留会吃内存；2048 行足够回答"卡在哪一步"，
// 超出的按行淘汰并在读取时告知 dropped，不静默丢。
const defaultLogLines = 2048

// LogBuffer 是单个任务的日志环形缓冲，支持增量读取与等待新行。
//
// 契约：Append/Close 可以并发调用；Wait 在 Close 后立即返回，不会永久阻塞。
type LogBuffer struct {
	mu      sync.Mutex
	lines   []LogLine
	nextSeq int64
	limit   int
	dropped int64
	closed  bool
	// changed 是"有新行/已关闭"的广播信号，容量 1：只做唤醒，不做携带。
	changed chan struct{}
}

// NewLogBuffer 构造日志缓冲；limit<=0 时用 defaultLogLines。
func NewLogBuffer(limit int) *LogBuffer {
	if limit <= 0 {
		limit = defaultLogLines
	}
	return &LogBuffer{limit: limit, changed: make(chan struct{}, 1)}
}

// TapFunc 是执行器的输出回调。stream 取 LogStdout / LogStderr。
type TapFunc func(stream, chunk string)

// Append 追加一行；text 里的换行会被拆成多行，保持一行一条的记录。
func (b *LogBuffer) Append(stream, text string) {
	if b == nil {
		return
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return
	}

	b.mu.Lock()
	for _, line := range lines {
		b.nextSeq++
		b.lines = append(b.lines, LogLine{
			Seq:    b.nextSeq,
			Stream: stream,
			Text:   line,
			At:     time.Now(),
		})
	}
	if overflow := len(b.lines) - b.limit; overflow > 0 {
		b.lines = append([]LogLine(nil), b.lines[overflow:]...)
		b.dropped += int64(overflow)
	}
	b.mu.Unlock()
	b.signal()
}

// Close 标记任务结束，唤醒所有等待者。
func (b *LogBuffer) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	b.signal()
}

func (b *LogBuffer) signal() {
	select {
	case b.changed <- struct{}{}:
	default: // 已经有未消费的唤醒信号，不需要再塞
	}
}

// LogPage 是一次增量读取的结果。
type LogPage struct {
	Lines []LogLine `json:"lines"`
	// Dropped 是因缓冲上限被淘汰的早期行数（调用方应提示"日志不完整"）。
	Dropped int64 `json:"dropped"`
	// Closed 表示任务已结束，读完后不会再有新行。
	Closed bool `json:"closed"`
	// NextSeq 是下次读取应传的 after 值。
	NextSeq int64 `json:"next_seq"`
}

// Snapshot 返回 seq > after 的行。
func (b *LogBuffer) Snapshot(after int64) LogPage {
	if b == nil {
		return LogPage{Closed: true}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	page := LogPage{Dropped: b.dropped, Closed: b.closed, NextSeq: b.nextSeq}
	for _, line := range b.lines {
		if line.Seq > after {
			page.Lines = append(page.Lines, line)
		}
	}
	return page
}

// Wait 阻塞到有新行或任务结束，然后返回增量。
//
// 返回的 closed=true 表示不会再有新内容。ctx 取消时按 closed 处理，
// 调用方据此结束流。
func (b *LogBuffer) Wait(ctx context.Context, after int64) LogPage {
	if b == nil {
		return LogPage{Closed: true}
	}
	for {
		page := b.Snapshot(after)
		if len(page.Lines) > 0 || page.Closed {
			return page
		}
		select {
		case <-b.changed:
			// 唤醒后再读一次，避免丢失竞态窗口里的新行。
		case <-ctx.Done():
			return page
		}
	}
}

// Len 返回当前保留的行数。
func (b *LogBuffer) Len() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.lines)
}

// tapWriter 把 io.Writer 的写入转成 TapFunc 回调。
//
// 子进程按 32KB 块写，这里原样透传：拆分与合并由 LogBuffer.Append 负责。
type tapWriter struct {
	tap    TapFunc
	stream string
}

func (w tapWriter) Write(p []byte) (int, error) {
	if len(p) > 0 && w.tap != nil {
		w.tap(w.stream, string(p))
	}
	return len(p), nil
}
