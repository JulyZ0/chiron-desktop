//go:build windows

package isolation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func cmdArgv(command string) []string {
	return []string{"cmd", "/c", command}
}

func TestRunSandboxedEcho(t *testing.T) {
	res := RunSandboxed(SandboxRunOptions{
		Argv:    cmdArgv("echo sandbox-ok"),
		Cwd:     t.TempDir(),
		Level:   LevelLowIL,
		Timeout: 30 * time.Second,
	})
	if !res.Started() {
		t.Fatalf("命令没有启动：%s", res.SpawnError)
	}
	if res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("退出码不对：%+v", res)
	}
	if !strings.Contains(res.Stdout, "sandbox-ok") {
		t.Fatalf("stdout 不含标记：%q", res.Stdout)
	}
	if res.Level == "" {
		t.Fatalf("结果必须带实际级别")
	}
}

func TestRunSandboxedDeniedCwd(t *testing.T) {
	windir := os.Getenv("WINDIR")
	if windir == "" {
		t.Skip("WINDIR 未设置")
	}
	res := RunSandboxed(SandboxRunOptions{
		Argv:  cmdArgv("echo should-not-run"),
		Cwd:   windir,
		Level: LevelLowIL,
	})
	if res.Started() {
		t.Fatalf("系统目录作为 cwd 必须拒绝：%+v", res)
	}
	if !strings.HasPrefix(res.SpawnError, "sandbox.denied_cwd") {
		t.Fatalf("拒绝原因不对：%q", res.SpawnError)
	}
}

func TestRunSandboxedDeniedWrite(t *testing.T) {
	drive := os.Getenv("SystemDrive")
	if drive == "" {
		t.Skip("SystemDrive 未设置")
	}
	res := RunSandboxed(SandboxRunOptions{
		Argv:       cmdArgv("echo should-not-run"),
		Cwd:        t.TempDir(),
		Level:      LevelLowIL,
		AllowWrite: []string{drive + `\`},
	})
	if res.Started() {
		t.Fatalf("盘根作为可写目录必须拒绝：%+v", res)
	}
	if !strings.HasPrefix(res.SpawnError, "sandbox.denied_write") {
		t.Fatalf("拒绝原因不对：%q", res.SpawnError)
	}
}

func TestRunSandboxedTimeout(t *testing.T) {
	res := RunSandboxed(SandboxRunOptions{
		Argv:    cmdArgv("for /l %i in (1,1,1000000000) do @rem"),
		Cwd:     t.TempDir(),
		Level:   LevelLowIL,
		Timeout: time.Second,
	})
	if !res.Started() {
		t.Fatalf("命令没有启动：%s", res.SpawnError)
	}
	if res.ExitCode == nil || *res.ExitCode != 124 {
		t.Fatalf("超时应返回 124：%+v", res)
	}
}

func TestRunSandboxedEmptyArgv(t *testing.T) {
	res := RunSandboxed(SandboxRunOptions{})
	if res.Started() {
		t.Fatalf("空 argv 必须失败：%+v", res)
	}
	if !strings.HasPrefix(res.SpawnError, "sandbox.spawn_failed") {
		t.Fatalf("失败原因不对：%q", res.SpawnError)
	}
}

func TestRunSandboxedLowILWriteWhitelist(t *testing.T) {
	base := t.TempDir()
	allowed := filepath.Join(base, "allow")
	target := filepath.Join(allowed, "out.txt")
	res := RunSandboxed(SandboxRunOptions{
		Argv:       cmdArgv(`echo whitelist-ok > "` + target + `"`),
		Cwd:        t.TempDir(),
		Level:      LevelLowIL,
		AllowWrite: []string{allowed},
		Timeout:    30 * time.Second,
	})
	if !res.Started() {
		t.Fatalf("命令没有启动：%s", res.SpawnError)
	}
	if res.Level != LevelLowIL {
		t.Skipf("当前进程缺少 low-IL 所需特权，跳过端到端验证：%v", res.Degraded)
	}
	if res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("退出码不对：%+v stderr=%q", res, res.Stderr)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("白名单目录未写入：%v（stderr=%q）", err, res.Stderr)
	}
	if !strings.Contains(string(data), "whitelist-ok") {
		t.Fatalf("写入内容不对：%q", data)
	}
}

func TestGrantLowILWriteDirs(t *testing.T) {
	sid, err := TokenUserSID(windows.GetCurrentProcessToken())
	if err != nil {
		t.Skipf("拿不到当前用户 SID：%v", err)
	}
	dir := filepath.Join(t.TempDir(), "nested", "allow")
	if err := grantLowILWriteDirs(sid, []string{dir}); err != nil {
		t.Fatalf("授权失败：%v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("目录未创建：%v", err)
	}
	windir := os.Getenv("WINDIR")
	if windir == "" {
		t.Skip("WINDIR 未设置")
	}
	if err := grantLowILWriteDirs(sid, []string{windir}); err == nil || !strings.HasPrefix(err.Error(), "sandbox.denied_write") {
		t.Fatalf("系统目录必须拒绝：%v", err)
	}
}
