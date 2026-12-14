package stack

import (
	"net"
	"testing"
	"time"
)

// 首次预留应当拿到首选端口，且**真的在监听**。
//
// 这条断言正是早先缺的：state 里写了端口但没人听，所以分享链接永远被拒。
func TestReserveListenerHoldsPreferredPort(t *testing.T) {
	listener, port, err := ReserveListener(0, 0)
	if err != nil {
		t.Fatalf("预留失败：%v", err)
	}
	defer func() { _ = listener.Close() }()

	if port != DefaultPreferredBasePort {
		t.Fatalf("端口 = %d，期望首选 %d", port, DefaultPreferredBasePort)
	}

	// 真的能连上：不是"曾经空过的号"。
	conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatalf("预留端口不可连接：%v", err)
	}
	_ = conn.Close()
}

// 首选端口被占用时顺序顺延，且不产生重复监听。
func TestReserveListenerFallsBackWhenPortBusy(t *testing.T) {
	first, firstPort, err := ReserveListener(0, 0)
	if err != nil {
		t.Fatalf("第一次预留失败：%v", err)
	}
	defer func() { _ = first.Close() }()

	second, secondPort, err := ReserveListener(0, 0)
	if err != nil {
		t.Fatalf("第二次预留失败：%v", err)
	}
	defer func() { _ = second.Close() }()

	if secondPort == firstPort {
		t.Fatalf("两次拿到同一个端口 %d", firstPort)
	}
	if secondPort != firstPort+1 {
		t.Fatalf("应顺延到 %d，实际 %d", firstPort+1, secondPort)
	}
}

// 首选端口非法/被整段占用时必须仍能启动（退回临时端口）。
func TestReserveListenerAlwaysGivesListener(t *testing.T) {
	// 用一个必然不可能全部占用的 span=1 起点 + 已占用端口来模拟"该号不可用"。
	busy, busyPort, err := ReserveListener(0, 0)
	if err != nil {
		t.Fatalf("预留失败：%v", err)
	}
	defer func() { _ = busy.Close() }()

	listener, port, err := ReserveListener(busyPort, 0)
	if err != nil {
		t.Fatalf("整段顺延失败：%v", err)
	}
	defer func() { _ = listener.Close() }()

	if port == busyPort {
		t.Fatalf("端口 %d 已被占用，不该重复返回", port)
	}
	if port < DefaultPreferredBasePort {
		t.Fatalf("退回临时端口时端口号应合法，实际 %d", port)
	}
}
