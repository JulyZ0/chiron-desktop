package scoop

import (
	"context"
	"strings"
	"testing"
	"time"
)

// 一行一条记录，seq 单调递增；换行按行拆分，不把整段输出塞成一条。
func TestLogBufferSplitsAndSequences(t *testing.T) {
	buffer := NewLogBuffer(0)
	buffer.Append(LogStdout, "a\nb\n")
	buffer.Append(LogStderr, "c")

	page := buffer.Snapshot(0)
	if len(page.Lines) != 3 {
		t.Fatalf("应拆成 3 行，实际 %d：%+v", len(page.Lines), page.Lines)
	}
	for i, line := range page.Lines {
		want := int64(i + 1)
		if line.Seq != want {
			t.Fatalf("第 %d 行 seq=%d，期望 %d", i, line.Seq, want)
		}
	}
	if page.Lines[2].Stream != LogStderr {
		t.Fatalf("stream 应保留 stderr，实际 %q", page.Lines[2].Stream)
	}
	if page.NextSeq != 3 {
		t.Fatalf("NextSeq=%d，期望 3", page.NextSeq)
	}
	// 空片段不该产生空行。
	buffer.Append(LogStdout, "")
	if got := buffer.Len(); got != 3 {
		t.Fatalf("空片段不该新增行，实际 %d", got)
	}
}

// 超出上限时淘汰最早的，并如实上报 dropped。
func TestLogBufferDropsOldestAndReportsDropped(t *testing.T) {
	buffer := NewLogBuffer(3)
	buffer.Append(LogStdout, "1\n2\n3\n4\n5")

	page := buffer.Snapshot(0)
	if len(page.Lines) != 3 {
		t.Fatalf("缓冲上限 3，实际保留 %d", len(page.Lines))
	}
	if page.Dropped != 2 {
		t.Fatalf("应报告淘汰 2 行，实际 %d", page.Dropped)
	}
	// 保留的必须是最新的三行，且 seq 不重置。
	if page.Lines[0].Text != "3" || page.Lines[2].Text != "5" {
		t.Fatalf("淘汰的不是最早的：%+v", page.Lines)
	}
	if page.Lines[2].Seq != 5 {
		t.Fatalf("seq 不应因淘汰而回退，实际 %d", page.Lines[2].Seq)
	}
}

// after 语义：只返回 seq 更大的行（断线续传靠它）。
func TestLogBufferSnapshotAfterSeq(t *testing.T) {
	buffer := NewLogBuffer(0)
	buffer.Append(LogStdout, "a\nb\nc")

	page := buffer.Snapshot(1)
	if len(page.Lines) != 2 || page.Lines[0].Seq != 2 {
		t.Fatalf("after=1 应返回 seq 2,3，实际 %+v", page.Lines)
	}
	if got := buffer.Snapshot(3); len(got.Lines) != 0 {
		t.Fatalf("after=3 应无新行，实际 %+v", got.Lines)
	}
}

// 任务结束后 Wait 必须立刻返回，不能挂着等超时。
func TestLogBufferWaitReturnsWhenClosed(t *testing.T) {
	buffer := NewLogBuffer(0)
	buffer.Append(LogStdout, "done")
	buffer.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	start := time.Now()
	page := buffer.Wait(ctx, 0)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Close 后 Wait 应立即返回，实际等了 %s", elapsed)
	}
	if !page.Closed {
		t.Fatal("应标记 Closed")
	}
	if len(page.Lines) != 1 {
		t.Fatalf("应带回已有行，实际 %d", len(page.Lines))
	}
}

// 有后续输出时 Wait 应被唤醒而不是空等。
func TestLogBufferWaitWakesOnAppend(t *testing.T) {
	buffer := NewLogBuffer(0)
	go func() {
		time.Sleep(20 * time.Millisecond)
		buffer.Append(LogStdout, "later")
		buffer.Close()
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	page := buffer.Wait(ctx, 0)
	if len(page.Lines) == 0 {
		t.Fatal("Wait 应被 Append 唤醒并带回新行")
	}
	if !page.Closed {
		t.Log("唤醒时尚未 Close，可接受（调用方会再读一次）")
	}
}

// ctx 取消时必须返回，不能永久阻塞。
func TestLogBufferWaitHonorsContext(t *testing.T) {
	buffer := NewLogBuffer(0)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	done := make(chan struct{})
	go func() {
		buffer.Wait(ctx, 0)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ctx 取消后 Wait 仍在阻塞")
	}
}

// tapWriter 是 io.Writer 到 TapFunc 的桥；分片写入要原样透传。
func TestTapWriterForwardsChunks(t *testing.T) {
	var got []string
	writer := tapWriter{tap: func(stream, chunk string) {
		got = append(got, stream+":"+strings.TrimSpace(chunk))
	}, stream: LogStdout}

	if _, err := writer.Write([]byte("hello\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if _, err := writer.Write(nil); err != nil {
		t.Fatalf("空写入不该报错：%v", err)
	}
	if len(got) != 1 || got[0] != "stdout:hello" {
		t.Fatalf("回调不对：%v", got)
	}
}

// nil 缓冲是合法值：任务没用日志时不应 panic。
func TestLogBufferNilSafe(t *testing.T) {
	var buffer *LogBuffer
	buffer.Append(LogStdout, "x")
	buffer.Close()
	if got := buffer.Len(); got != 0 {
		t.Fatalf("nil 缓冲 Len 应为 0，实际 %d", got)
	}
	if page := buffer.Snapshot(0); !page.Closed {
		t.Fatal("nil 缓冲应视为已关闭")
	}
}
