package stack

import (
	"net"
	"testing"
	"time"
)

// probeFreePort 取一个刚释放的端口号作为"首选端口"。
//
// 测试**不能**假设 18600 空闲：本机可能正跑着已安装的应用，它占的就是首选端口。
// 断言"拿到了 18600"会变成环境相关的假失败。
func probeFreePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", DefaultHost+":0")
	if err != nil {
		t.Fatalf("探测空闲端口失败：%v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("释放探测端口失败：%v", err)
	}
	return port
}

// 首选端口可用时就应当拿到它，且**真的在监听**。
//
// 这条断言正是早先缺的：state 里写了端口但没人听，所以分享链接永远被拒。
func TestReserveListenerHoldsPreferredPort(t *testing.T) {
	preferred := probeFreePort(t)

	listener, port, err := ReserveListener(preferred, 20)
	if err != nil {
		t.Fatalf("预留失败：%v", err)
	}
	defer func() { _ = listener.Close() }()

	if port != preferred {
		t.Fatalf("端口 = %d，期望首选 %d", port, preferred)
	}

	conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatalf("预留端口不可连接：%v", err)
	}
	_ = conn.Close()
}

// 首选端口被占用时顺序顺延，且不产生重复监听。
func TestReserveListenerFallsBackWhenPortBusy(t *testing.T) {
	preferred := probeFreePort(t)

	first, firstPort, err := ReserveListener(preferred, 20)
	if err != nil {
		t.Fatalf("第一次预留失败：%v", err)
	}
	defer func() { _ = first.Close() }()

	second, secondPort, err := ReserveListener(preferred, 20)
	if err != nil {
		t.Fatalf("第二次预留失败：%v", err)
	}
	defer func() { _ = second.Close() }()

	if secondPort == firstPort {
		t.Fatalf("两次拿到同一个端口 %d", firstPort)
	}
	// 顺延是"在跨度内向后找第一个可用"，不是"恰好 +1"：
	// +1 可能被别的进程占用（本机真出现过 52847 被占、直接落到 52848）。
	if secondPort <= firstPort {
		t.Fatalf("应向后顺延，实际 first=%d second=%d", firstPort, secondPort)
	}
	if secondPort > firstPort+20 {
		t.Fatalf("顺延超出跨度：first=%d second=%d", firstPort, secondPort)
	}
}

// 首选端口被占用且顺延也被占用时，仍必须给出可用的监听器。
func TestReserveListenerAlwaysGivesListener(t *testing.T) {
	preferred := probeFreePort(t)

	busy, busyPort, err := ReserveListener(preferred, 20)
	if err != nil {
		t.Fatalf("预留失败：%v", err)
	}
	defer func() { _ = busy.Close() }()

	listener, port, err := ReserveListener(busyPort, 20)
	if err != nil {
		t.Fatalf("顺延失败：%v", err)
	}
	defer func() { _ = listener.Close() }()

	if port == busyPort {
		t.Fatalf("端口 %d 已被占用，不该重复返回", port)
	}
	if port <= 0 || port > 65535 {
		t.Fatalf("端口号不合法：%d", port)
	}
}
