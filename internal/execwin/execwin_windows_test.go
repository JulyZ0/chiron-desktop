//go:build windows

package execwin

import (
	"os/exec"
	"syscall"
	"testing"
)

// TestHideSetsHiddenWindow 断言 Hide 之后子进程带的是「不显示窗口」标志：
// STARTF_USESHOWWINDOW(SW_HIDE) + CREATE_NO_WINDOW，且没有 CREATE_NEW_CONSOLE。
func TestHideSetsHiddenWindow(t *testing.T) {
	if Hidden(nil) {
		t.Fatal("nil cmd 不该算已隐藏")
	}

	plain := exec.Command("git", "status")
	if Hidden(plain) {
		t.Fatal("刚构造的 cmd 不该算已隐藏")
	}

	cmd := Hide(plain)
	if cmd != plain {
		t.Fatal("Hide 应当返回同一个 cmd")
	}
	if !Hidden(cmd) {
		t.Fatal("Hide 之后应当算已隐藏")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Fatal("SysProcAttr.HideWindow 必须是 true")
	}
	if cmd.SysProcAttr.CreationFlags&createNoWindow == 0 {
		t.Fatalf("CreationFlags 缺少 CREATE_NO_WINDOW，实际 %#x", cmd.SysProcAttr.CreationFlags)
	}
	const createNewConsole = 0x00000010
	if cmd.SysProcAttr.CreationFlags&createNewConsole != 0 {
		t.Fatalf("不该带 CREATE_NEW_CONSOLE，实际 %#x", cmd.SysProcAttr.CreationFlags)
	}
}

// TestHideKeepsExistingCreationFlags 断言 Hide 不清空调用方已有的 CreationFlags。
func TestHideKeepsExistingCreationFlags(t *testing.T) {
	const detachedProcess = 0x00000008
	cmd := exec.Command("git", "status")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess}
	Hide(cmd)
	if cmd.SysProcAttr.CreationFlags&detachedProcess == 0 {
		t.Fatalf("原有 CreationFlags 被覆盖：%#x", cmd.SysProcAttr.CreationFlags)
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Fatal("HideWindow 未设置")
	}
}

// TestHideTwiceIsIdempotent 断言重复 Hide 不改变结果（多处封装可能叠加调用）。
func TestHideTwiceIsIdempotent(t *testing.T) {
	cmd := exec.Command("git", "status")
	Hide(Hide(cmd))
	want := cmd.SysProcAttr.CreationFlags
	Hide(cmd)
	if cmd.SysProcAttr.CreationFlags != want {
		t.Fatalf("CreationFlags 变了：%#x -> %#x", want, cmd.SysProcAttr.CreationFlags)
	}
}
