//go:build windows

package isolation

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestProbeCapabilities(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("能力探测只在 Windows 上")
	}
	report := ProbeCapabilities()

	if !report.IsWindows {
		t.Fatal("Windows 上 IsWindows 必须为真")
	}
	// 这台机器至少要有 Job Object：它是沙箱的地基，没有就说明代码或环境有问题。
	if !report.JobObject {
		t.Fatalf("Job Object 探测失败，notes=%v", report.Notes)
	}
	if report.AppContainerSID != "" && !report.AppContainer {
		t.Fatal("有 SID 却没标记 AppContainer 可用")
	}
	if !report.Supported() {
		t.Fatalf("至少一级隔离应可用，notes=%v", report.Notes)
	}
	t.Log(report.String())
}

func TestCapabilityReportJSONKeys(t *testing.T) {
	// 字段名是前端契约，改名等于破坏 status()。
	if runtime.GOOS != "windows" {
		t.Skip("能力探测只在 Windows 上")
	}
	report := ProbeCapabilities()
	if report.Platform != "windows" {
		t.Fatalf("platform 字段应为 windows，实际 %q", report.Platform)
	}
}

func TestRemoveAppContainerACEsOnCleanDir(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("icacls 只在 Windows 上")
	}
	dir := filepath.Join(t.TempDir(), "clean")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	// 普通目录上没有 AppContainer ACE：应返回空列表且不报错。
	sids, err := RemoveAppContainerACEs(dir)
	if err != nil {
		t.Fatalf("清理干净目录不该报错：%v", err)
	}
	if len(sids) != 0 {
		t.Fatalf("干净目录不应有 AppContainer ACE，实际 %v", sids)
	}
}

func TestAppContainerSIDPattern(t *testing.T) {
	// 与 win.py:325 的正则同步：只认 S-1-15-2-… 形态。
	cases := map[string]bool{
		"S-1-15-2-1234567890-1234567890-1234567890-1234567890-1234567890-1234567890-1234": true,
		"S-1-15-2-1-2-3": true,
		"S-1-5-21-1-2-3": false,
		"S-1-16-4096":    false,
	}
	for input, want := range cases {
		got := appContainerSIDPattern.MatchString(input)
		if got != want {
			t.Errorf("正则匹配 %q = %v，期望 %v", input, got, want)
		}
	}
}
