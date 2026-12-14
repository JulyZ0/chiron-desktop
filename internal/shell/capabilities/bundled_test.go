package capabilities

import (
	"os"
	"path/filepath"
	"testing"
)

// "随包内置"必须是**探测出来的事实**，不是照抄清单里的 bundled 标记。
//
// 这正是 #9 的一半：清单写 bundled=true 但安装包里没有该文件时，
// 面板会声称可用、工具却结构化失败——用户看到的是"未完整内置"。
func TestBundledCapabilityRequiresActualBinary(t *testing.T) {
	manifest := &Manifest{Capabilities: []Capability{{
		Name: "ripgrep", Version: "14.1.1", Bundled: true, Binary: "bin/rg.exe",
	}}}

	bundle := t.TempDir()
	if err := os.MkdirAll(filepath.Join(bundle, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "bin", "rg.exe"), []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}

	installer := NewInstaller(t.TempDir())
	installer.SetBundleRoot(bundle)

	state := installer.State(manifest, "ripgrep")
	if !state.Installed {
		t.Fatal("资源目录里存在内置件时应报告已安装")
	}
	if state.Binary == "" || filepath.Base(state.Binary) != "rg.exe" {
		t.Fatalf("应给出实际路径，实际 %q", state.Binary)
	}

	// 同一个清单，资源目录里没有该文件 → 必须报告未安装。
	missing := NewInstaller(t.TempDir())
	missing.SetBundleRoot(t.TempDir())
	if missing.State(manifest, "ripgrep").Installed {
		t.Fatal("内置件缺失时不该报告已安装")
	}

	// 没配置资源目录（非打包运行）时也不能凭空声称可用。
	noBundle := NewInstaller(t.TempDir())
	if noBundle.State(manifest, "ripgrep").Installed {
		t.Fatal("未配置资源目录时不该报告已安装")
	}
}
