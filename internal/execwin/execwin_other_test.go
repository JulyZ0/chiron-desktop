//go:build !windows

package execwin

import (
	"os/exec"
	"testing"
)

// TestHideIsNoopOnOtherPlatforms 断言非 Windows 平台 Hide 不改动 cmd，
// 且 Hidden 恒为 true（没有窗口可弹）。
func TestHideIsNoopOnOtherPlatforms(t *testing.T) {
	cmd := exec.Command("git", "status")
	if got := Hide(cmd); got != cmd {
		t.Fatal("Hide 应当返回同一个 cmd")
	}
	if cmd.SysProcAttr != nil {
		t.Fatalf("非 Windows 平台不该设置 SysProcAttr：%#v", cmd.SysProcAttr)
	}
	if !Hidden(cmd) {
		t.Fatal("非 Windows 平台 Hidden 应当为 true")
	}
}
