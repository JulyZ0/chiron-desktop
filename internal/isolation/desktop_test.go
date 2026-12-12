//go:build windows

package isolation

import (
	"runtime"
	"strings"
	"testing"
)

func TestDesktopNameConstant(t *testing.T) {
	// 与 win_token.py:56 一致。改名等于让旧进程残留的桌面变成"另一个桌面"。
	if DesktopName != "ChironSandbox" {
		t.Fatalf("DesktopName 应为 ChironSandbox，实际 %q", DesktopName)
	}
}

func TestDesktopSDDLContainsRequiredSIDs(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("桌面只在 Windows 上")
	}
	sddl, err := desktopSDDL("")
	if err != nil {
		t.Skipf("取当前用户 SID 失败：%v", err)
	}
	// 四项缺一不可：当前用户、合成 SID、SYSTEM、Administrators。
	for _, marker := range []string{"(A;;GA;;;S-1-0-0)", "(A;;GA;;;SY)", "(A;;GA;;;BA)", "D:(A;;GA;;;"} {
		if !strings.Contains(sddl, marker) {
			t.Fatalf("SDDL 缺少 %q：%s", marker, sddl)
		}
	}
	// 当前用户的 SID 也必须在里面，否则自己都进不去。
	own, err := CurrentUserSID()
	if err != nil {
		t.Skipf("取当前 SID 失败：%v", err)
	}
	if !strings.Contains(sddl, own) {
		t.Fatalf("SDDL 不含当前用户 SID %q：%s", own, sddl)
	}
}

func TestDesktopSDDLExtraUser(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("桌面只在 Windows 上")
	}
	// 额外身份必须进 DACL：沙箱以调用方身份运行时靠它打开桌面。
	extra := "S-1-5-21-111-222-333-1001"
	sddl, err := desktopSDDL(extra)
	if err != nil {
		t.Skipf("取当前用户 SID 失败：%v", err)
	}
	if !strings.Contains(sddl, "(A;;GA;;;"+extra+")") {
		t.Fatalf("SDDL 未包含额外身份 %q：%s", extra, sddl)
	}

	// 与当前用户相同时不该重复添加。
	own, err := CurrentUserSID()
	if err != nil {
		t.Skipf("取当前 SID 失败：%v", err)
	}
	same, err := desktopSDDL(own)
	if err != nil {
		t.Fatalf("同身份生成 SDDL 失败：%v", err)
	}
	if strings.Count(same, own) != 1 {
		t.Fatalf("当前用户 SID 应只出现一次：%s", same)
	}
}

func TestEnsureDesktopIdempotent(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("桌面只在 Windows 上")
	}
	ResetDesktopForTest()
	if err := EnsureDesktop(""); err != nil {
		t.Skipf("本机无法创建独立桌面：%v", err)
	}
	name := CurrentDesktopName()
	if name == "" {
		t.Fatal("桌面名不应为空")
	}
	// 再调一次：不应重建、名字不变。
	if err := EnsureDesktop(""); err != nil {
		t.Fatalf("重复 EnsureDesktop 失败：%v", err)
	}
	if again := CurrentDesktopName(); again != name {
		t.Fatalf("重复调用不应换桌面：%q vs %q", name, again)
	}
}

// ResetDesktopForTest 之后必须能重建：沙箱重启要能恢复。
func TestResetDesktopAllowsRebuild(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("桌面只在 Windows 上")
	}
	ResetDesktopForTest()
	if err := EnsureDesktop(""); err != nil {
		t.Skipf("本机无法创建独立桌面：%v", err)
	}
	ResetDesktopForTest()
	if CurrentDesktopName() != DesktopName {
		t.Fatalf("Reset 后名字应回到基名，实际 %q", CurrentDesktopName())
	}
	if err := EnsureDesktop(""); err != nil {
		t.Fatalf("Reset 后重建失败：%v", err)
	}
}

// DesktopIsolationReady 现在接的是真实桌面判据，不再是硬编码 false。
func TestDesktopIsolationReadyUsesRealDesktop(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("只在 Windows 上")
	}
	ResetDesktopForTest()
	ready := DesktopIsolationReady()
	desktopOK := DesktopReady()
	if ready != desktopOK {
		t.Fatalf("DesktopIsolationReady 应与 DesktopReady 一致：%v vs %v", ready, desktopOK)
	}
}
