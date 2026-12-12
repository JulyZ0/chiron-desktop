//go:build windows

package isolation

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestMakeAttributeListRejectsBadSID(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("属性列表只在 Windows 上")
	}
	if _, err := makeAttributeList("not-a-sid"); err == nil {
		t.Fatal("非法 SID 必须报错")
	}
}

// 真实构造一条属性列表并释放。失败时 skip（环境可能不允许建 AppContainer）。
func TestMakeAttributeListRoundTrip(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("属性列表只在 Windows 上")
	}
	name := AppContainerName("attrlist-test")
	sid, err := EnsureAppContainer(name)
	if err != nil {
		t.Skipf("创建 AppContainer 失败（环境）：%v", err)
	}
	defer func() { _ = DeleteAppContainer(name) }()

	list, err := makeAttributeList(sid)
	if err != nil {
		t.Fatalf("构造属性列表失败：%v", err)
	}
	if list.list() == nil {
		t.Fatal("属性列表指针不应为 nil")
	}
	if list.container == nil {
		t.Fatal("container 不应为 nil")
	}
	// 释放两次不该 panic
	list.close()
	list.close()
}

// nil 接收者必须安全：调用方常在 defer 里关。
func TestAttributeListNilSafe(t *testing.T) {
	var list *attributeList
	if got := list.list(); got != nil {
		t.Fatalf("nil 的 list() 应返回 nil，实际 %v", got)
	}
	list.close() // 不该 panic
}

func TestLaunchAppContainerRejectsEmptyArgv(t *testing.T) {
	result := LaunchAppContainer(AppContainerLaunchOptions{})
	if result.Started() {
		t.Fatal("空 argv 不应启动成功")
	}
	if result.SpawnError == "" {
		t.Fatal("失败必须给原因")
	}
	if !strings.Contains(result.SpawnError, "argv") {
		t.Fatalf("错误信息应提到 argv：%s", result.SpawnError)
	}
}

// 真正在 AppContainer 里起进程。没有相应权限时 skip 而不是 fail。
func TestLaunchAppContainerRunsCommand(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("AppContainer 只在 Windows 上")
	}
	dir := t.TempDir()
	result := LaunchAppContainer(AppContainerLaunchOptions{
		Argv: []string{"cmd", "/c", "echo container-ok"},
		Cwd:  dir,
		Env: map[string]string{
			"PATH":       os.Getenv("PATH"),
			"SystemRoot": os.Getenv("SystemRoot"),
		},
	})
	if !result.Started() {
		t.Skipf("无法在 AppContainer 中启动进程（多半是权限）：%s", result.SpawnError)
	}
	if result.ExitCode == nil {
		t.Fatal("启动成功时必须给退出码")
	}
	t.Logf("exit=%d stdout=%q stderr=%q", *result.ExitCode, result.Stdout, result.Stderr)
	if !strings.Contains(result.Stdout, "container-ok") {
		t.Fatalf("stdout 未包含预期输出：%q", result.Stdout)
	}
}

// AppContainer 的关键承诺：容器内看不到调用方的环境变量。
func TestLaunchAppContainerDoesNotLeakEnv(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("AppContainer 只在 Windows 上")
	}
	const secret = "CHIRON_CONTAINER_SECRET_SHOULD_NOT_LEAK"
	t.Setenv(secret, "leaked")

	dir := t.TempDir()
	result := LaunchAppContainer(AppContainerLaunchOptions{
		Argv: []string{"cmd", "/c", "echo %" + secret + "%"},
		Cwd:  dir,
		Env: map[string]string{
			"PATH":       os.Getenv("PATH"),
			"SystemRoot": os.Getenv("SystemRoot"),
		},
	})
	if !result.Started() {
		t.Skipf("无法在 AppContainer 中启动进程：%s", result.SpawnError)
	}
	if strings.Contains(result.Stdout, "leaked") {
		t.Fatalf("子进程读到了未传入的环境变量：%q", result.Stdout)
	}
}
