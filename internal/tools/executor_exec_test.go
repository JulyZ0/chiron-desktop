package tools

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestExecuteCommandEcho(t *testing.T) {
	exec := newTestWorkspace(t)
	command := "echo hello"
	if runtime.GOOS == "windows" {
		command = "echo hello"
	}
	result, err := exec.Execute("execute_command", map[string]any{"command": command})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["exit_code"] != 0 {
		t.Fatalf("应当成功：%+v", result)
	}
	if !strings.Contains(result["stdout"].(string), "hello") {
		t.Fatalf("stdout 不对：%q", result["stdout"])
	}
	if result["truncated"] != false {
		t.Fatalf("短输出不该截断：%+v", result)
	}
}

func TestExecuteCommandNonZeroExit(t *testing.T) {
	exec := newTestWorkspace(t)
	command := "exit 3"
	if runtime.GOOS == "windows" {
		command = "exit /b 3"
	}
	result, err := exec.Execute("execute_command", map[string]any{"command": command})
	if err != nil {
		t.Fatalf("非零退出不该抛 Go 错误：%v", err)
	}
	if result["exit_code"] != 3 {
		t.Fatalf("退出码应当是 3：%+v", result["exit_code"])
	}
}

func TestExecuteCommandTimeout(t *testing.T) {
	exec := newTestWorkspace(t)
	command := "sleep 5"
	if runtime.GOOS == "windows" {
		// AppContainer 下 ICMP 被禁，ping 会立即以 1 退出；用不依赖网络的忙循环。
		command = "for /l %i in (1,1,1000000000) do @rem"
	}
	result, err := exec.Execute("execute_command", map[string]any{
		"command": command, "timeout": float64(1),
	})
	if err != nil {
		t.Fatalf("超时不该抛 Go 错误：%v", err)
	}
	if result["error"] != "timeout" {
		t.Fatalf("应当返回 timeout：%+v", result)
	}
	if result["timeout"] != 1 {
		t.Fatalf("timeout 字段应当是 1：%+v", result)
	}
}

func TestExecuteCommandTimeoutClamped(t *testing.T) {
	exec := newTestWorkspace(t)
	result, err := exec.Execute("execute_command", map[string]any{
		"command": "echo x", "timeout": float64(99999),
	})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["exit_code"] != 0 {
		t.Fatalf("应当成功：%+v", result)
	}
	// 上限被夹到 120：这里只确认没因为超大超时炸掉。
	if _, ok := result["timeout"]; ok {
		t.Fatalf("成功时不该有 timeout 字段：%+v", result)
	}
}

func TestExecuteCommandEnvIsSandboxed(t *testing.T) {
	exec := newTestWorkspace(t)
	// 把代理变量塞进当前进程，验证子进程里看不到（SandboxedEnv 会剔除）。
	t.Setenv("HTTP_PROXY", "http://should-not-leak:1")
	command := `sh -c 'echo "$HTTP_PROXY"'`
	if runtime.GOOS == "windows" {
		command = `echo %HTTP_PROXY%`
	}
	result, err := exec.Execute("execute_command", map[string]any{"command": command})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	stdout := strings.TrimSpace(result["stdout"].(string))
	if strings.Contains(stdout, "should-not-leak") {
		t.Fatalf("代理变量不该泄漏进沙箱：%q", stdout)
	}
}

func TestExecuteCommandOffloadsBigOutput(t *testing.T) {
	exec := newTestWorkspace(t)
	// Windows 用 for 循环吐大量行；其它平台用 seq。
	var command string
	if runtime.GOOS == "windows" {
		command = `for /L %i in (1,1,20000) do @echo 0123456789012345678901234567890123456789`
	} else {
		command = `seq 1 20000`
	}
	result, err := exec.Execute("execute_command", map[string]any{"command": command})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["truncated"] != true {
		t.Fatalf("大输出应当被截断：%+v", result["truncated"])
	}
	stdout := result["stdout"].(string)
	if !strings.Contains(stdout, "bytes truncated") {
		t.Fatalf("应当有截断提示：%q", stdout[:min(120, len(stdout))])
	}
	logPath, _ := result["stdout_log"].(string)
	if logPath == "" {
		t.Fatalf("应当落盘并给出相对路径：%+v", result)
	}
	if !strings.HasPrefix(logPath, ".chiron/exec/") {
		t.Fatalf("落盘路径不对：%s", logPath)
	}
	full := filepath.Join(exec.Root, filepath.FromSlash(logPath))
	if _, statErr := os.Stat(full); statErr != nil {
		t.Fatalf("落盘文件应当存在：%v", statErr)
	}
}

func TestExecuteCommandRequiresCommand(t *testing.T) {
	exec := newTestWorkspace(t)
	if _, err := exec.Execute("execute_command", map[string]any{}); err == nil {
		t.Fatal("缺 command 应当报错")
	}
	if _, err := exec.Execute("execute_command", map[string]any{"command": "   "}); err == nil {
		t.Fatal("空白 command 应当报错")
	}
}

func TestExecuteCommandHelpers(t *testing.T) {
	payload := map[string]any{"exit_code": 0, "truncated": true, "stdout_log": ".chiron/exec/a.log"}
	summary := executeCommandSummary(payload)
	if !strings.Contains(summary, "exit=0") || !strings.Contains(summary, "截断") {
		t.Fatalf("摘要不对：%s", summary)
	}
	detail := formatExecuteCommandResult(payload)
	if !strings.Contains(detail, ".chiron/exec/a.log") {
		t.Fatalf("详情应当带落盘路径：%s", detail)
	}
	failed := executeCommandSummary(map[string]any{"error": "timeout"})
	if !strings.Contains(failed, "timeout") {
		t.Fatalf("失败摘要不对：%s", failed)
	}
	if got := envMapToSlice(map[string]string{"A": "1"}); len(got) != 1 || got[0] != "A=1" {
		t.Fatalf("env 转换不对：%v", got)
	}
}

func TestExecuteCommandNetworkPolicyFailClosed(t *testing.T) {
	exec := newTestWorkspace(t)
	// 未绑定策略 → 子进程看到 offline（不是 default）。
	command := `echo $isolation_network_policy`
	if runtime.GOOS == "windows" {
		command = `echo %isolation_network_policy%`
	}
	result, err := exec.Execute("execute_command", map[string]any{"command": command})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if got := strings.TrimSpace(result["stdout"].(string)); got != NetworkOffline {
		t.Fatalf("策略未绑定时应当 offline，实际 %q", got)
	}
}

func TestExecuteCommandNetworkPolicyConfigured(t *testing.T) {
	exec := newTestWorkspace(t)
	exec.NetworkPolicy = NetworkDefault
	command := `echo $isolation_network_policy`
	if runtime.GOOS == "windows" {
		command = `echo %isolation_network_policy%`
	}
	result, err := exec.Execute("execute_command", map[string]any{"command": command})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if got := strings.TrimSpace(result["stdout"].(string)); got != NetworkDefault {
		t.Fatalf("配置的策略没生效：%q", got)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
