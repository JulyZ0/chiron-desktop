package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 进程内请求合并 + 跨进程租约锁。
//
// 为什么两套都要：
//
//	进程内  —— 多人/多任务同时要同一运行时，只该下载一次（singleflight）
//	跨进程  —— 团队模式下同一台机器可能跑两个 Chiron 实例（或桌面端 + 服务端），
//	          它们各自有独立的进程内合并，必须靠文件租约互斥
//
// 不引 `golang.org/x/sync/singleflight`：这里只需"同 key 合并 + 共享结果"，
// 自己写 40 行比把间接依赖提成直接依赖更干净。

// flightGroup 合并同一 key 的并发调用。
type flightGroup struct {
	mu    sync.Mutex
	calls map[string]*flightCall
}

type flightCall struct {
	done chan struct{}
	val  InstallResult
	err  error
}

func newFlightGroup() *flightGroup {
	return &flightGroup{calls: map[string]*flightCall{}}
}

// Do 执行 fn；同 key 的并发调用会等待第一个结果。
func (g *flightGroup) Do(key string, fn func() (InstallResult, error)) (InstallResult, error) {
	g.mu.Lock()
	if call, ok := g.calls[key]; ok {
		g.mu.Unlock()
		<-call.done
		return call.val, call.err
	}
	call := &flightCall{done: make(chan struct{})}
	g.calls[key] = call
	g.mu.Unlock()

	func() {
		defer close(call.done)
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					call.err = fmt.Errorf("安装过程中 panic：%v", recovered)
				}
			}()
			call.val, call.err = fn()
		}()
	}()

	g.mu.Lock()
	delete(g.calls, key)
	g.mu.Unlock()
	return call.val, call.err
}

// ErrRuntimeInUse 表示运行时正被别处使用/安装（Windows 下无法删除/改名）。
var ErrRuntimeInUse = errors.New("runtime is in use by another process")

// acquireLock 用 O_EXCL 建租约文件实现跨进程互斥。
//
// 为什么不用 `flock`：Windows 没有 POSIX flock，而 O_EXCL 的语义
// 在所有平台上一致（存在即失败）。代价是要自己处理"陈旧租约"——
// 持有者崩溃后文件会残留，所以超过 staleAfter 就允许抢占。
func acquireLock(path string, staleAfter, waitFor time.Duration, now func() time.Time) (release func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("建锁目录失败：%w", err)
	}
	if waitFor <= 0 {
		waitFor = staleAfter
	}
	deadline := now().Add(waitFor)
	for attempt := 0; ; attempt++ {
		handle, openErr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if openErr == nil {
			_, _ = handle.WriteString(fmt.Sprintf("pid=%d at=%s\n",
				os.Getpid(), now().UTC().Format(time.RFC3339)))
			_ = handle.Close()
			return func() { _ = os.Remove(path) }, nil
		}
		if !os.IsExist(openErr) {
			return nil, fmt.Errorf("建锁失败：%w", openErr)
		}
		// 租约存在：看是否陈旧
		info, statErr := os.Stat(path)
		if statErr == nil && now().Sub(info.ModTime()) > staleAfter {
			// 陈旧租约：直接删掉再抢。
			// 两个进程同时发现陈旧时，谁先删谁先建，另一个会在下一轮看到新租约。
			_ = os.Remove(path)
			continue
		}
		if now().After(deadline) {
			return nil, fmt.Errorf("%w（锁文件 %s 被占用，已等待 %s）：%s",
				ErrRuntimeInUse, path, waitFor, describeLock(path))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// lockPath 返回某个 kind+version 的锁文件路径。
func lockPath(layout Layout, kind Kind, version string) string {
	return filepath.Join(layout.Root(), ".locks", string(kind)+"-"+SanitizeComponent(version)+".lock")
}

// withTimeout 把 ctx 的超时转成"最多等多久拿锁"。
func withTimeout(ctx context.Context, fallback time.Duration) time.Duration {
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining > 0 {
			return remaining
		}
		return time.Millisecond
	}
	if fallback > 0 {
		return fallback
	}
	return 10 * time.Minute
}

// describeLock 便于把持锁信息写进错误。
func describeLock(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return strings.TrimSpace(path)
	}
	return strings.TrimSpace(string(raw))
}
