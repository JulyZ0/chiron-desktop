package capabilities

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// List 必须能把内嵌清单的每一项都报出来（UI 靠它渲染设置页/引导页）。
func TestServiceListReportsEveryCapability(t *testing.T) {
	service := NewService(t.TempDir(), "")
	result := service.List()
	if ok, _ := result["ok"].(bool); !ok {
		t.Fatalf("List 失败：%v", result)
	}
	states, _ := result["capabilities"].([]State)
	if len(states) < 4 {
		t.Fatalf("能力数量 = %d，期望至少 4", len(states))
	}
	byName := make(map[string]State, len(states))
	for _, state := range states {
		byName[state.Name] = state
	}
	for _, name := range []string{"ripgrep", "chromium", "pageindex-service", "cua-driver"} {
		if _, ok := byName[name]; !ok {
			t.Fatalf("List 缺少 %s", name)
		}
	}
	// 内置项应当报告为 bundled，且默认未安装（随包件由安装包提供，不走这条路径）。
	if !byName["ripgrep"].Bundled {
		t.Fatal("ripgrep 应标记为内置")
	}
	// 未给下载源但配了 release 源的项应当是"可安装"——地址在安装时才解析。
	if !byName["chromium"].Installable {
		t.Fatal("配了 release 源时应报告为可安装")
	}
}

// 离线导入必须真的落盘并被 State 认到。
func TestServiceImportOfflineInstalls(t *testing.T) {
	root := t.TempDir()
	payload := filepath.Join(t.TempDir(), "chromium-payload.bin")
	if err := os.WriteFile(payload, []byte("offline-payload"), 0o600); err != nil {
		t.Fatal(err)
	}

	service := NewService(root, "")
	result := service.ImportOffline("chromium", payload)
	if ok, _ := result["ok"].(bool); !ok {
		t.Fatalf("离线导入失败：%v", result)
	}

	states, _ := service.List()["capabilities"].([]State)
	found := false
	for _, state := range states {
		if state.Name == "chromium" {
			found = state.Installed
		}
	}
	if !found {
		t.Fatal("离线导入后 chromium 仍报告未安装")
	}
}

// 内置能力不接受离线导入。
func TestServiceImportOfflineRejectsBundled(t *testing.T) {
	service := NewService(t.TempDir(), "")
	result := service.ImportOffline("ripgrep", filepath.Join(t.TempDir(), "x.bin"))
	if ok, _ := result["ok"].(bool); ok {
		t.Fatalf("内置能力不该允许导入：%v", result)
	}
	if result["reason"] != "bundled" {
		t.Fatalf("reason = %v，期望 bundled", result["reason"])
	}
}

// 没有下载源时，后台安装应当以失败收尾并给出可读原因，而不是一直停在 resolve。
func TestServiceInstallWithoutURLsFailsReadably(t *testing.T) {
	service := NewService(t.TempDir(), "")
	if ok, _ := service.Install("chromium")["ok"].(bool); !ok {
		t.Fatal("Install 应当接受请求（异步）")
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		progress := service.Progress("chromium")
		if progress.Phase == PhaseFailed {
			if progress.Error == "" {
				t.Fatal("失败但没给出原因")
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("安装未在时限内收尾，当前阶段 %q", service.Progress("chromium").Phase)
}
