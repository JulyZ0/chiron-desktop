package knowledge

// localservice_test.go：本地知识库服务的启停流程测试。
//
// 做法：测试自己生成一个「假的 python 可执行文件」——把当前测试二进制复制成
// python(.exe)，用环境变量让它在子进程里走 TestMain 的桩分支：
// 打印一行就绪标记、绑定 PAGEINDEX_PORT、然后长眠，等着被 kill。
//
// 为什么不用 .bat/.ps1：Windows 的 CreateProcess 只接受 PE 可执行文件，
// 而管理器调用的是 `<python> -m uvicorn …`，解释器必须真的是可执行文件。
// 复制测试二进制同时满足「真的可执行」和「行为可控」两点。

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	// stubEnv 标记「这次是被当成假 python 拉起来的」。
	stubEnv = "CHIRON_TEST_LOCAL_SERVICE_STUB"
	// stubModeEnv 控制假 python 的行为。
	stubModeEnv = "CHIRON_TEST_LOCAL_SERVICE_STUB_MODE"
	// stubModeMissingDeps 模拟依赖没装。
	stubModeMissingDeps = "missing-deps"
)

func TestMain(m *testing.M) {
	if os.Getenv(stubEnv) == "1" {
		runLocalServiceStub()
		return
	}
	os.Exit(m.Run())
}

// runLocalServiceStub 是假 python 的全部行为。
func runLocalServiceStub() {
	port := os.Getenv("PAGEINDEX_PORT")

	if os.Getenv(stubModeEnv) == stubModeMissingDeps {
		fmt.Fprintln(os.Stderr, "Traceback (most recent call last):")
		fmt.Fprintln(os.Stderr, "ModuleNotFoundError: No module named 'uvicorn'")
		os.Exit(1)
	}

	fmt.Printf("INFO:     Uvicorn running on http://127.0.0.1:%s (Press CTRL+C to quit)\n", port)
	fmt.Printf("pageindex_ready http://127.0.0.1:%s\n", port)

	// 绑定端口：让测试能从外部确认进程真的活着/真的死了。
	var listener net.Listener
	for attempt := 0; attempt < 100; attempt++ {
		ln, err := net.Listen("tcp", "127.0.0.1:"+port)
		if err == nil {
			listener = ln
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if listener != nil {
		go func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				_ = conn.Close()
			}
		}()
	}
	// 长眠，直到被 kill。
	select {}
}

// fakePython 生成一个可执行的假 python，内容就是本测试二进制。
func fakePython(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("取测试可执行文件失败：%v", err)
	}
	raw, err := os.ReadFile(self)
	if err != nil {
		t.Fatalf("读测试可执行文件失败：%v", err)
	}
	name := "python"
	if runtime.GOOS == "windows" {
		name = "python.exe"
	}
	target := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(target, raw, 0o755); err != nil {
		t.Fatalf("写假 python 失败：%v", err)
	}
	return target
}

// writeServiceSource 造一个最小的 pageindex-service 目录。
func writeServiceSource(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	entry := filepath.Join(dir, "app", "search_api.py")
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		t.Fatalf("建 app 目录失败：%v", err)
	}
	if err := os.WriteFile(entry, []byte("app = None\n"), 0o644); err != nil {
		t.Fatalf("写 search_api.py 失败：%v", err)
	}
	return dir
}

func waitPortOpen(t *testing.T, addr string, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if localServicePortOpen(addr, 200*time.Millisecond) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func waitPortClosed(t *testing.T, addr string, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !localServicePortOpen(addr, 200*time.Millisecond) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

// TestLocalServiceStartStatusStop 覆盖 start → status → stop 全流程与幂等性。
func TestLocalServiceStartStatusStop(t *testing.T) {
	python := fakePython(t)
	service := writeServiceSource(t)
	svc := NewLocalService(LocalServiceOptions{
		DataDir:      t.TempDir(),
		ServiceDir:   service,
		PythonPath:   python,
		Env:          map[string]string{stubEnv: "1"},
		ReadyTimeout: 20 * time.Second,
	})
	t.Cleanup(svc.Shutdown)

	if st := svc.Status(); st.State != LocalServiceStopped || st.Running {
		t.Fatalf("刚构造出来的状态应当是 stopped，得到 %+v", st)
	}

	started, err := svc.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 不该失败：%v（status=%+v）", err, svc.Status())
	}
	if started.State != LocalServiceRunning || !started.Running {
		t.Fatalf("Start 之后应当是 running，得到 %+v", started)
	}
	if !strings.HasPrefix(started.BaseURL, "http://127.0.0.1:") {
		t.Fatalf("base_url 应当绑定在回环地址上：%q", started.BaseURL)
	}
	if started.Port <= 0 || started.PID <= 0 {
		t.Fatalf("端口与 pid 必须有值：%+v", started)
	}
	if started.Interpreter != python || started.InterpreterSource != "configured" {
		t.Fatalf("应当报出显式解释器来源：%+v", started)
	}
	if started.ServiceDir != service || started.ServiceSource != "configured" {
		t.Fatalf("应当报出显式服务目录来源：%+v", started)
	}
	if started.StartedAt == "" {
		t.Fatal("运行中应当带 started_at")
	}
	if started.Reason != "" {
		t.Fatalf("成功时不该有 reason：%q", started.Reason)
	}

	addr := fmt.Sprintf("127.0.0.1:%d", started.Port)
	if !waitPortOpen(t, addr, 5*time.Second) {
		t.Fatalf("就绪后端口 %s 应当可连", addr)
	}

	// status 与 start 的返回必须一致。
	status := svc.Status()
	if status.State != LocalServiceRunning || status.BaseURL != started.BaseURL ||
		status.PID != started.PID {
		t.Fatalf("status 与 start 不一致：start=%+v status=%+v", started, status)
	}

	// 二次 start 是幂等的：复用同一个进程，不重复拉起。
	again, againErr := svc.Start(context.Background())
	if againErr != nil {
		t.Fatalf("重复 Start 不该失败：%v", againErr)
	}
	if again.PID != started.PID || again.BaseURL != started.BaseURL {
		t.Fatalf("重复 Start 不该换进程：first=%+v again=%+v", started, again)
	}

	stopped := svc.Stop(context.Background())
	if stopped.State != LocalServiceStopped || stopped.Running {
		t.Fatalf("Stop 之后应当是 stopped：%+v", stopped)
	}
	if stopped.BaseURL != "" || stopped.PID != 0 || stopped.Port != 0 {
		t.Fatalf("Stop 之后应当清空运行态字段：%+v", stopped)
	}
	if !waitPortClosed(t, addr, 5*time.Second) {
		t.Fatalf("Stop 之后端口 %s 应当关闭（子进程被真的杀掉）", addr)
	}

	// 幂等：再停一次仍是 stopped，不报错。
	stoppedAgain := svc.Stop(context.Background())
	if stoppedAgain.State != LocalServiceStopped {
		t.Fatalf("重复 Stop 应当幂等：%+v", stoppedAgain)
	}
}

// TestLocalServiceStopWithoutStart 覆盖「没启动就停止」。
func TestLocalServiceStopWithoutStart(t *testing.T) {
	svc := NewLocalService(LocalServiceOptions{})
	st := svc.Stop(context.Background())
	if st.State != LocalServiceStopped {
		t.Fatalf("未启动时 Stop 应当是 stopped：%+v", st)
	}
}

// TestLocalServiceStartMissingInterpreter 断言「找不到解释器」的文案。
func TestLocalServiceStartMissingInterpreter(t *testing.T) {
	service := writeServiceSource(t)
	missing := filepath.Join(t.TempDir(), "no-such-python.exe")
	svc := NewLocalService(LocalServiceOptions{
		ServiceDir:   service,
		PythonPath:   missing,
		ReadyTimeout: 5 * time.Second,
	})
	t.Cleanup(svc.Shutdown)

	st, err := svc.Start(context.Background())
	if err == nil {
		t.Fatalf("解释器不存在时必须报错，得到 %+v", st)
	}
	if st.State != LocalServiceNotInstalled {
		t.Fatalf("前置缺失应当是 not_installed，得到 %q", st.State)
	}
	for _, want := range []string{"Python 解释器", missing, LocalServicePythonEnv} {
		if !strings.Contains(st.Reason, want) {
			t.Fatalf("原因里应当包含 %q：%q", want, st.Reason)
		}
	}
	if st.Running || st.BaseURL != "" {
		t.Fatalf("失败时不该报运行态：%+v", st)
	}
}

// TestLocalServiceStartMissingServiceSource 断言「找不到 pageindex-service 源码」的文案。
func TestLocalServiceStartMissingServiceSource(t *testing.T) {
	python := fakePython(t)
	svc := NewLocalService(LocalServiceOptions{
		ServiceDir:   filepath.Join(t.TempDir(), "no-such-service"),
		PythonPath:   python,
		ReadyTimeout: 5 * time.Second,
	})
	t.Cleanup(svc.Shutdown)

	st, err := svc.Start(context.Background())
	if err == nil {
		t.Fatalf("源码目录不存在时必须报错，得到 %+v", st)
	}
	if st.State != LocalServiceNotInstalled {
		t.Fatalf("前置缺失应当是 not_installed，得到 %q", st.State)
	}
	for _, want := range []string{"pageindex-service", LocalServiceEntryRelPath, LocalServiceDirEnv} {
		if !strings.Contains(st.Reason, want) {
			t.Fatalf("原因里应当包含 %q：%q", want, st.Reason)
		}
	}
}

// TestLocalServiceStartMissingDependencies 断言「缺依赖」的文案来自 stderr。
func TestLocalServiceStartMissingDependencies(t *testing.T) {
	python := fakePython(t)
	service := writeServiceSource(t)
	svc := NewLocalService(LocalServiceOptions{
		ServiceDir:   service,
		PythonPath:   python,
		Env:          map[string]string{stubEnv: "1", stubModeEnv: stubModeMissingDeps},
		ReadyTimeout: 10 * time.Second,
	})
	t.Cleanup(svc.Shutdown)

	st, err := svc.Start(context.Background())
	if err == nil {
		t.Fatalf("依赖缺失时必须报错，得到 %+v", st)
	}
	if st.State != LocalServiceFailed {
		t.Fatalf("依赖缺失应当是 failed（解释器与源码都在），得到 %q", st.State)
	}
	for _, want := range []string{"缺少 Python 依赖", "uvicorn", "requirements.txt"} {
		if !strings.Contains(st.Reason, want) {
			t.Fatalf("原因里应当包含 %q：%q", want, st.Reason)
		}
	}
	if st.Running || st.BaseURL != "" {
		t.Fatalf("失败时不该报运行态：%+v", st)
	}
}

// TestLocalServiceReadyMarker 单独盯一下就绪标记的识别。
func TestLocalServiceReadyMarker(t *testing.T) {
	ready := []string{
		"INFO:     Uvicorn running on http://127.0.0.1:51234 (Press CTRL+C to quit)",
		"INFO:     Application startup complete.",
		"pageindex_ready http://127.0.0.1:1",
	}
	for _, chunk := range ready {
		if !localServiceReadyText(chunk) {
			t.Fatalf("应当识别为就绪：%q", chunk)
		}
	}
	if localServiceReadyText("INFO:     Waiting for application startup.") {
		t.Fatal("只打印「waiting」不算就绪")
	}
}

// TestLocalServiceStartReportsStarting 确认启动期状态是 starting，
// 并让重复 Start 看到 ErrLocalServiceStarting 而不是第二个进程。
func TestLocalServiceStartReportsStarting(t *testing.T) {
	if runtime.GOOS == "windows" && testing.Short() {
		t.Skip("short 模式跳过子进程用例")
	}
	python := fakePython(t)
	service := writeServiceSource(t)
	svc := NewLocalService(LocalServiceOptions{
		ServiceDir:   service,
		PythonPath:   python,
		Env:          map[string]string{stubEnv: "1"},
		ReadyTimeout: 20 * time.Second,
	})
	t.Cleanup(svc.Shutdown)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = svc.Start(context.Background())
	}()

	// 轮询等它进 starting（假 python 就绪很快，所以这里可能直接看到 running）。
	sawStarting := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st := svc.Status(); st.State == LocalServiceStarting {
			sawStarting = true
			// 启动中重复 Start 必须被挡住。
			if _, err := svc.Start(context.Background()); !errors.Is(err, ErrLocalServiceStarting) {
				t.Fatalf("启动中重复 Start 应当返回 ErrLocalServiceStarting，得到 %v", err)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	<-done
	if !sawStarting {
		t.Skip("假 python 就绪太快，没观测到 starting 窗口（不影响主流程用例）")
	}
}
