package stack

import (
	"context"
	"fmt"
	"net"
	"time"
)

// WaitTCPReadyOrExit 等端口可连接；**子进程提前退出时立刻返回错误**。
//
// 为什么需要它：LocalPGReadyTimeout 是 60 秒，只在"进程还活着、只是还没开始监听"
// 时才有意义。端口被抢占时 postgres 会直接退出，此时干等 60 秒既慢又会让日志
// 看起来像卡死（历史现象：启动慢、最后报 wait-postgres-tcp 超时）。
// 一旦进程没了，就应立刻失败，由调用方换端口重试。
func WaitTCPReadyOrExit(ctx context.Context, addr string, proc *managedProc,
	timeout time.Duration) error {

	deadline := time.Now().Add(timeout)
	for {
		dialer := net.Dialer{Timeout: time.Second}
		if conn, err := dialer.DialContext(ctx, "tcp", addr); err == nil {
			_ = conn.Close()
			return nil
		}

		if proc != nil {
			select {
			case <-proc.done:
				// 进程已退出：端口被占用、参数不对、数据目录损坏等都会走到这里。
				// 不读 waitErr，避免与启动 goroutine 的写入产生数据竞争。
				return fmt.Errorf("子进程已退出，%s 不可连接（端口可能被占用）", addr)
			default:
			}
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("等待 %s 超时（%s）", addr, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// pickAndStart 用"选端口 → 启动 → 等就绪"的循环把 TOCTOU 窗口兜住。
//
// 子进程必须自己 bind 端口，所以无法像网关那样"先持有监听器再交出去"；
// 唯一稳妥的做法是：就绪失败（尤其是子进程已退出）时换一个端口重试。
// 3 次足够——连续 3 次都被抢占说明环境有问题，重试更多只是拖慢失败。
func pickAndStart(ctx context.Context, attempts int,
	pick func() (int, error),
	start func(port int) (*managedProc, error),
	wait func(port int, proc *managedProc) error,
) (int, *managedProc, error) {

	if attempts <= 0 {
		attempts = 3
	}
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		port, err := pick()
		if err != nil {
			lastErr = err
			continue
		}
		proc, err := start(port)
		if err != nil {
			lastErr = err
			continue
		}
		if err := wait(port, proc); err != nil {
			lastErr = err
			if stopper, ok := any(proc).(interface{ Stop(time.Duration) }); ok {
				stopper.Stop(5 * time.Second)
			}
			continue
		}
		return port, proc, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("端口分配失败")
	}
	return 0, nil, lastErr
}
