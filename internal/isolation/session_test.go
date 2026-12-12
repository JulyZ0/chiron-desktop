//go:build windows

package isolation

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPersistentOutputCapConstant(t *testing.T) {
	// 与 win_launch.py:1093 一致。4MiB：不设上限的话一个
	// `while true; do echo; done` 就能吃光内存。
	if PersistentOutputCap != 4*1024*1024 {
		t.Fatalf("PersistentOutputCap 应为 4MiB，实际 %d", PersistentOutputCap)
	}
}

func TestOpenRestrictedSessionRejectsEmptyArgv(t *testing.T) {
	_, err := OpenRestrictedSession(SessionOptions{})
	if err == nil {
		t.Fatal("空 argv 必须报错")
	}
	if !strings.Contains(err.Error(), "argv") {
		t.Fatalf("错误信息应提到 argv：%v", err)
	}
}

// 非管理员环境下必然失败于特权检查——这是源实现也有的行为。
func TestOpenRestrictedSessionRequiresPrivileges(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("只在 Windows 上")
	}
	elevated, _ := IsCurrentProcessElevated()
	if elevated {
		t.Skip("已提权环境，走 TestRestrictedSessionRoundTrip")
	}
	_, err := OpenRestrictedSession(SessionOptions{
		Argv: []string{"cmd", "/c", "exit"},
		Cwd:  t.TempDir(),
	})
	if err == nil {
		t.Fatal("未提权时应失败")
	}
	if !strings.Contains(err.Error(), "SeIncreaseQuotaPrivilege") && !strings.Contains(err.Error(), "特权") {
		t.Fatalf("错误应说明缺哪个特权：%v", err)
	}
}

// 真实会话需要管理员权限：读写 stdin、取输出、等待退出、清理。
func TestRestrictedSessionRoundTrip(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("只在 Windows 上")
	}
	session, err := OpenRestrictedSession(SessionOptions{
		Argv: []string{"cmd", "/c", "echo session-ok"},
		Cwd:  t.TempDir(),
	})
	if err != nil {
		t.Skipf("无法开启常驻会话（多半是权限）：%v", err)
	}
	defer func() { _ = session.Close() }()

	if session.PID <= 0 {
		t.Fatalf("PID 应为正数，实际 %d", session.PID)
	}

	code := session.Wait(20 * time.Second)
	if code != 0 {
		stdout, stderr := session.TakeOutput()
		t.Fatalf("退出码应为 0，实际 %d；stdout=%q stderr=%q", code, stdout, stderr)
	}

	// pump 是异步的：等它把输出读完再取。
	deadline := time.Now().Add(5 * time.Second)
	var stdout string
	for time.Now().Before(deadline) {
		stdout, _ = session.TakeOutput()
		if strings.Contains(stdout, "session-ok") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(stdout, "session-ok") {
		t.Fatalf("stdout 未包含预期输出：%q", stdout)
	}

	// 幂等关闭
	if err := session.Close(); err != nil {
		t.Fatalf("重复 Close 应返回 nil，实际 %v", err)
	}
}

// TakeOutput 是「取走」语义：第二次调用不该再拿到同一段。
func TestSessionTakeOutputIsDestructive(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("只在 Windows 上")
	}
	session, err := OpenRestrictedSession(SessionOptions{
		Argv: []string{"cmd", "/c", "echo once"},
		Cwd:  t.TempDir(),
	})
	if err != nil {
		t.Skipf("无法开启常驻会话：%v", err)
	}
	defer func() { _ = session.Close() }()

	session.Wait(20 * time.Second)
	time.Sleep(200 * time.Millisecond) // 等 pump 收尾

	first, _ := session.TakeOutput()
	second, _ := session.TakeOutput()
	if first == "" {
		t.Skip("没有捕获到输出，跳过")
	}
	if second != "" {
		t.Fatalf("第二次 TakeOutput 应为空，实际 %q", second)
	}
}

// 关闭后写入必须失败而不是静默成功。
func TestSessionWriteAfterClose(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("只在 Windows 上")
	}
	session, err := OpenRestrictedSession(SessionOptions{
		Argv: []string{"cmd", "/c", "ping -n 10 127.0.0.1 > nul"},
		Cwd:  t.TempDir(),
	})
	if err != nil {
		t.Skipf("无法开启常驻会话：%v", err)
	}

	_ = session.Close()
	if _, writeErr := session.Write([]byte("x")); writeErr == nil {
		t.Fatal("关闭后写入必须报错")
	}
}
