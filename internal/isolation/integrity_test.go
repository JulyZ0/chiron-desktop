package isolation

import (
	"runtime"
	"testing"
)

func TestIntegrityConstantsMatchSource(t *testing.T) {
	// 与 win.py:32-33 逐字一致。改动这两个值等于改沙箱语义。
	if IntegrityLow != "S-1-16-4096" {
		t.Fatalf("IntegrityLow 应为 S-1-16-4096，实际 %q", IntegrityLow)
	}
	if IntegrityMedium != "S-1-16-8192" {
		t.Fatalf("IntegrityMedium 应为 S-1-16-8192，实际 %q", IntegrityMedium)
	}
}

func TestSetIntegrityLevelRejectsBadSID(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("完整性级别只在 Windows 上存在")
	}
	if err := SetIntegrityLevel("definitely-not-a-sid"); err == nil {
		t.Fatal("非法 SID 必须报错")
	}
}

// SetIntegrityLevel 的成功路径**故意不测**：它改的是当前进程的完整性级别，
// 一旦降到 Low，测试进程后续的临时文件读写会被系统拒绝（这本身是对的，
// 但会让测试框架自己崩在收尾阶段）。成功路径由端到端沙箱演练验证，
// 单元测试只覆盖「参数校验 + 错误传播」这一段。
func TestSetIntegrityLevelDoesNotPanicOnEmpty(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("完整性级别只在 Windows 上存在")
	}
	if err := SetIntegrityLevel(""); err == nil {
		t.Fatal("空 SID 必须报错")
	}
}
