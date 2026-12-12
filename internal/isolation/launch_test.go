//go:build windows

package isolation

import (
	"bytes"
	"os"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestBuildEnvBlockSortedAndDeduped(t *testing.T) {
	block := BuildEnvBlock(map[string]string{
		"b": "2",
		"A": "1",
		"a": "9", // 与 A 同键（大小写不敏感），后写覆盖
	})
	// 解回字符串便于断言。
	units := make([]uint16, len(block)/2)
	for i := range units {
		units[i] = uint16(block[i*2]) | uint16(block[i*2+1])<<8
	}
	text := string(utf16.Decode(units))
	t.Logf("block=%q", text)

	// 双 null 结尾
	if !strings.HasSuffix(text, "\x00\x00") {
		t.Fatalf("环境块必须以双 null 结尾，实际 %q", text)
	}
	// 排序：A 在 b 之前
	if strings.Index(text, "A=") > strings.Index(text, "b=") {
		t.Fatalf("键必须排序，实际 %q", text)
	}
	// 去重：只剩一个 A=
	if strings.Count(strings.ToLower(text), "a=") != 1 {
		t.Fatalf("大小写重复的键必须去重，实际 %q", text)
	}
}

func TestBuildEnvBlockEmpty(t *testing.T) {
	block := BuildEnvBlock(nil)
	// 空 map 也要产生双 null（CreateProcessAsUser 需要合法块）
	if len(block) != 4 {
		t.Fatalf("空环境块应为 4 字节（两个 UTF-16 null），实际 %d", len(block))
	}
}

func TestBuildEnvBlockUTF16LE(t *testing.T) {
	block := BuildEnvBlock(map[string]string{"K": "值"})
	// '值' = U+503C，LE 下应为 3C 50
	units := make([]uint16, len(block)/2)
	for i := range units {
		units[i] = uint16(block[i*2]) | uint16(block[i*2+1])<<8
	}
	text := string(utf16.Decode(units))
	if !bytes.Contains([]byte(text), []byte("K=值")) {
		t.Fatalf("非 ASCII 值必须正确编码，实际 %q", text)
	}
}

func TestEnableLaunchPrivilegesFailsClosed(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("特权只在 Windows 上")
	}
	err := EnableLaunchPrivileges()
	// 非管理员必然失败，管理员可能成功。两种都是正确行为；
	// 关键是不能 panic，且失败时给出可读原因。
	if err != nil {
		t.Logf("特权启用失败（非管理员环境的预期结果）：%v", err)
		if !strings.Contains(err.Error(), "特权") {
			t.Fatalf("失败信息应说明是哪个特权出了问题，实际 %v", err)
		}
	}
}

// 真正把进程起在沙箱里。没有管理员权限时 EnableLaunchPrivileges 会失败，
// 这时 skip 而不是 fail——那是环境限制，不是代码问题。
func TestLaunchRestrictedRunsCommand(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("只在 Windows 上")
	}
	result := LaunchRestricted(LaunchOptions{
		Argv:           []string{"cmd", "/c", "echo isolated-ok"},
		Cwd:            os.TempDir(),
		Env:            map[string]string{"PATH": os.Getenv("PATH"), "SystemRoot": os.Getenv("SystemRoot")},
		TimeoutSeconds: 20,
		MaxOutput:      65536,
	})
	if !result.Started() {
		t.Skipf("无法在沙箱中启动进程（多半是权限）：%s", result.SpawnError)
	}
	if result.ExitCode == nil {
		t.Fatal("启动成功时必须给退出码")
	}
	if *result.ExitCode != 0 {
		t.Fatalf("退出码应为 0，实际 %d；stderr=%s", *result.ExitCode, result.Stderr)
	}
	if !strings.Contains(result.Stdout, "isolated-ok") {
		t.Fatalf("stdout 未包含预期输出：%q", result.Stdout)
	}
	t.Logf("token_target=%s user_sid=%s elevated=%v", result.TokenTarget, result.TokenUserSID, result.TokenElevated)
}

// 沙箱的核心承诺：子进程看不到调用方的环境变量泄漏，也拿不到我们的读端句柄。
func TestLaunchRestrictedDoesNotLeakEnv(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("只在 Windows 上")
	}
	const secret = "CHIRON_SANDBOX_SECRET_SHOULD_NOT_LEAK"
	t.Setenv(secret, "leaked")

	result := LaunchRestricted(LaunchOptions{
		Argv:           []string{"cmd", "/c", "echo %CHIRON_SANDBOX_SECRET_SHOULD_NOT_LEAK%"},
		Cwd:            os.TempDir(),
		Env:            map[string]string{"PATH": os.Getenv("PATH"), "SystemRoot": os.Getenv("SystemRoot")},
		TimeoutSeconds: 20,
		MaxOutput:      65536,
	})
	if !result.Started() {
		t.Skipf("无法在沙箱中启动进程：%s", result.SpawnError)
	}
	// cmd 在变量不存在时会把 %VAR% 原样输出，所以出现 "leaked" 才说明泄漏了。
	if strings.Contains(result.Stdout, "leaked") {
		t.Fatalf("子进程读到了未传入的环境变量——环境块没有隔离：%q", result.Stdout)
	}
}

func TestLaunchRestrictedRejectsEmptyArgv(t *testing.T) {
	result := LaunchRestricted(LaunchOptions{})
	if result.Started() {
		t.Fatal("空 argv 不应启动成功")
	}
	if result.SpawnError == "" {
		t.Fatal("失败必须给原因")
	}
}

// 超时必须杀掉进程并返回 124，不能挂死。
func TestLaunchRestrictedTimeout(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("只在 Windows 上")
	}
	result := LaunchRestricted(LaunchOptions{
		Argv:           []string{"cmd", "/c", "ping -n 30 127.0.0.1 > nul"},
		Cwd:            os.TempDir(),
		Env:            map[string]string{"PATH": os.Getenv("PATH"), "SystemRoot": os.Getenv("SystemRoot")},
		TimeoutSeconds: 1,
		MaxOutput:      65536,
	})
	if !result.Started() {
		t.Skipf("无法在沙箱中启动进程：%s", result.SpawnError)
	}
	if result.ExitCode == nil || *result.ExitCode != 124 {
		t.Fatalf("超时应返回 124，实际 %v", result.ExitCode)
	}
}
