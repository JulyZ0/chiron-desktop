package stack

import (
	"context"
	"net"
	"testing"
	"time"
)

// 已经可连时立刻返回。
func TestWaitTCPReadyOrExitImmediate(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()

	if err := WaitTCPReadyOrExit(context.Background(), listener.Addr().String(), nil, time.Second); err != nil {
		t.Fatalf("已就绪的端口不该报错：%v", err)
	}
}

// 子进程已退出时必须**立刻**失败，而不是等满 60 秒。
//
// 这条断言守的是"启动慢却最后超时"的现象：端口被抢占时 postgres 会直接退出。
func TestWaitTCPReadyOrExitFailsFastWhenChildExits(t *testing.T) {
	// 取一个没人监听的端口。
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()

	proc := &managedProc{name: "postgres", done: make(chan struct{})}
	close(proc.done) // 模拟"进程已经退出"

	started := time.Now()
	err = WaitTCPReadyOrExit(context.Background(), addr, proc, 30*time.Second)
	elapsed := time.Since(started)

	if err == nil {
		t.Fatal("子进程已退出时必须报错")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("应当立刻失败，实际等了 %s", elapsed)
	}
}

// 没有子进程句柄时退回纯超时判定。
func TestWaitTCPReadyOrExitTimesOutWithoutChild(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()

	if err := WaitTCPReadyOrExit(context.Background(), addr, nil, 300*time.Millisecond); err == nil {
		t.Fatal("不可连接的端口必须超时报错")
	}
}

// pickAndStart：第一次端口被抢（start 报错或就绪失败）后必须换端口重试成功。
func TestPickAndStartRetriesAfterFailure(t *testing.T) {
	var picked []int
	next := 40000

	port, proc, err := pickAndStart(context.Background(), 3,
		func() (int, error) {
			next++
			picked = append(picked, next)
			return next, nil
		},
		func(port int) (*managedProc, error) {
			return &managedProc{name: "postgres", done: make(chan struct{})}, nil
		},
		func(port int, _ *managedProc) error {
			if len(picked) < 3 {
				return context.DeadlineExceeded
			}
			return nil
		},
	)

	if err != nil {
		t.Fatalf("重试后应当成功：%v", err)
	}
	if len(picked) != 3 {
		t.Fatalf("应重试到第 3 次，实际尝试 %d 次：%v", len(picked), picked)
	}
	if port != picked[2] {
		t.Fatalf("返回端口 %d，期望最后一次的 %d", port, picked[2])
	}
	if proc == nil {
		t.Fatal("应返回进程句柄")
	}
}

// 全部尝试都失败时必须把错误抛出去，而不是假装成功。
func TestPickAndStartGivesUpAfterAttempts(t *testing.T) {
	_, _, err := pickAndStart(context.Background(), 2,
		func() (int, error) { return 40000, nil },
		func(port int) (*managedProc, error) { return &managedProc{name: "pg", done: make(chan struct{})}, nil },
		func(port int, _ *managedProc) error { return context.DeadlineExceeded },
	)
	if err == nil {
		t.Fatal("全部尝试失败时必须报错")
	}
}
