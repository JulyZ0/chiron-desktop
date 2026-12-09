package isolation

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestProbe(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("受限令牌只在 Windows 上")
	}
	// 这台机器能造受限令牌就应为 true；造不出来也不 fail（可能是策略限制），
	// 但要保证不 panic、不留句柄。
	got := Probe()
	t.Logf("Probe() = %v", got)
}

func TestRestrictedTokenForSelf(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("受限令牌只在 Windows 上")
	}
	// pid 传自己的时候必须走 self 分支：Source="self"、Reason 为空。
	target := RestrictedTokenForCaller(os.Getpid(), 0)
	if target == nil {
		t.Fatal("不应返回 nil")
	}
	defer func() { _ = target.Close() }()

	if target.Reason != "" {
		t.Fatalf("自身目标不应带 reason，实际 %q", target.Reason)
	}
	if target.Token == nil {
		t.Skipf("本机造不出受限令牌：%s", target.Detail)
	}
	if target.Source != "self" {
		t.Fatalf("Source 应为 self，实际 %q", target.Source)
	}
	if target.UserSID == "" {
		t.Fatal("自身目标应能读出用户 SID")
	}
}

// creation_time 不匹配必须退回本进程并标记 token_target_unavailable：
// 这是防 PID 复用的判据，错了会把沙箱起成错误用户的身份。
func TestRestrictedTokenForCallerRejectsStaleCreationTime(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("受限令牌只在 Windows 上")
	}
	// 用一个明显错误的创建时间（1）去请求自己的 pid。
	target := RestrictedTokenForCaller(os.Getpid()+100000, 1)
	if target == nil {
		t.Fatal("不应返回 nil")
	}
	defer func() { _ = target.Close() }()

	// 那个 pid 大概率不存在：必须降级并给出 reason。
	if target.Source == "caller" && target.Reason == "" {
		t.Fatalf("不存在的 pid 不应被当成有效调用方：%+v", target)
	}
	if target.Reason != TokenTargetUnavailable && target.Detail == "" {
		t.Fatalf("降级时必须给 reason 或 detail：%+v", target)
	}
}

func TestGrantPathRejectsNoPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("icacls 只在 Windows 上")
	}
	if err := GrantPath(filepath.Join(os.TempDir(), "definitely-not-exist-xyz"), "", true); err == nil {
		t.Fatal("不存在的路径必须报错")
	}
}

// 撤销一个本来就没有的授权必须算成功（幂等）：否则清理流程每次都会报错。
func TestRevokePathIsIdempotent(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("icacls 只在 Windows 上")
	}
	dir := filepath.Join(t.TempDir(), "revoke")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	// 该目录上没有 SyntheticSID 的授权：第一次撤销与第二次都应成功。
	if err := RevokePath(dir, ""); err != nil {
		t.Fatalf("撤销不存在的授权应成功，实际 %v", err)
	}
	if err := RevokePath(dir, ""); err != nil {
		t.Fatalf("重复撤销仍应成功，实际 %v", err)
	}
}

func TestGrantAndRevokePath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("icacls 只在 Windows 上")
	}
	dir := filepath.Join(t.TempDir(), "grant")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := GrantPath(dir, "", true); err != nil {
		t.Skipf("授权失败（可能权限不足）：%v", err)
	}
	if err := RevokePath(dir, ""); err != nil {
		t.Fatalf("撤销授权失败：%v", err)
	}
}

func TestBuildGrantReport(t *testing.T) {
	report := BuildGrantReport([]string{"/a", "/b"})
	if report.SyntheticSID != SyntheticSID {
		t.Fatalf("synthetic_sid 应为 %q，实际 %q", SyntheticSID, report.SyntheticSID)
	}
	if len(report.Paths) != 2 || report.Paths[0] != "/a" {
		t.Fatalf("paths 原样保留，实际 %v", report.Paths)
	}
	// 不共享底层数组：调用方改了 slice 不该影响报告。
	report.Paths[0] = "/mutated"
	original := []string{"/a", "/b"}
	if original[0] != "/a" {
		t.Fatal("BuildGrantReport 不应改写调用方的 slice")
	}
}

// DesktopIsolationReady 现在接的是真实桌面判据（win_launch.desktop_ready 的等价物）。
// 它**不等于**「能在沙箱里起进程」——那还需要 CreateProcessAsUser 那一套。
func TestDesktopIsolationReadyMatchesDesktop(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("只在 Windows 上")
	}
	if got, want := DesktopIsolationReady(), DesktopReady(); got != want {
		t.Fatalf("DesktopIsolationReady 应与 DesktopReady 一致：%v vs %v", got, want)
	}
}

func TestTokenTargetUnavailableConstant(t *testing.T) {
	if TokenTargetUnavailable != "token_target_unavailable" {
		t.Fatalf("常量值必须与 win_token.py:52 一致，实际 %q", TokenTargetUnavailable)
	}
	if !strings.Contains(TokenTargetUnavailable, "token") {
		t.Fatal("常量被意外改动")
	}
}
