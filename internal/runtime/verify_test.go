package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 本文件覆盖"状态机必须反映真实安装结果"这条契约：
// 产物齐全 → ready；关键文件缺失 → broken 且原因指名该文件；
// 重新校验（幂等）→ 能回到 ready。

func TestRecheckReadyWhenArtifactsPresent(t *testing.T) {
	service, store, install := installTestRuntime(t)
	verdict, err := service.Recheck(context.Background(), install.ID)
	if err != nil {
		t.Fatalf("Recheck: %v", err)
	}
	if verdict.Status != VerdictReady {
		t.Fatalf("status=%s reason=%s", verdict.Status, verdict.Reason)
	}
	if verdict.Reason != "" {
		t.Fatalf("ready 时不应带原因：%q", verdict.Reason)
	}
	if got := store.installs[install.ID].Status; got != "verified" {
		t.Fatalf("落库状态 = %q，期望 verified", got)
	}
	if got := store.installs[install.ID].Error; got != "" {
		t.Fatalf("落库 error = %q，期望空", got)
	}
	if verdict.Install.Status != "verified" {
		t.Fatalf("verdict.Install.Status = %q", verdict.Install.Status)
	}
}

func TestRecheckBrokenNamesMissingFile(t *testing.T) {
	service, store, install := installTestRuntime(t)
	if err := os.Remove(install.EntryPath); err != nil {
		t.Fatal(err)
	}
	verdict, err := service.Recheck(context.Background(), install.ID)
	if err != nil {
		t.Fatalf("Recheck: %v", err)
	}
	if verdict.Status != VerdictBroken {
		t.Fatalf("status=%s，期望 broken", verdict.Status)
	}
	if verdict.Code != CodeEntryMissing {
		t.Fatalf("code=%q，期望 %q", verdict.Code, CodeEntryMissing)
	}
	if !strings.Contains(verdict.Reason, "tool.exe") {
		t.Fatalf("原因里必须指名缺失文件：%q", verdict.Reason)
	}
	if !strings.Contains(verdict.Reason, install.EntryPath) {
		t.Fatalf("原因里必须带绝对路径：%q", verdict.Reason)
	}
	if len(verdict.Missing) != 1 || verdict.Missing[0] != install.EntryPath {
		t.Fatalf("missing=%v，期望 [%s]", verdict.Missing, install.EntryPath)
	}
	row := store.installs[install.ID]
	if row.Status != "broken" || row.Error != verdict.Reason {
		t.Fatalf("落库状态/原因 = %q / %q", row.Status, row.Error)
	}
}

func TestRecheckRepairsBackToReady(t *testing.T) {
	service, store, install := installTestRuntime(t)
	entry := install.EntryPath
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Recheck(context.Background(), install.ID); err != nil {
		t.Fatalf("Recheck(broken): %v", err)
	}
	if got := store.installs[install.ID].Status; got != "broken" {
		t.Fatalf("第一次校验后状态 = %q", got)
	}

	// 模拟"用户重新装回了那个文件"：把关键产物放回去。
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	verdict, err := service.Recheck(context.Background(), install.ID)
	if err != nil {
		t.Fatalf("Recheck(repair): %v", err)
	}
	if verdict.Status != VerdictReady {
		t.Fatalf("修复后 status=%s reason=%s", verdict.Status, verdict.Reason)
	}
	row := store.installs[install.ID]
	if row.Status != "verified" || row.Error != "" {
		t.Fatalf("修复后落库 = %q / %q", row.Status, row.Error)
	}
	if row.VerifiedAt == nil {
		t.Fatal("修复后应写 verified_at")
	}

	// 幂等：再跑一次结论不变，也不报错。
	again, err := service.Recheck(context.Background(), install.ID)
	if err != nil || again.Status != VerdictReady {
		t.Fatalf("再次校验 = %+v, %v", again, err)
	}
}

// 清单升级后 root/entry 变了：DB 里的旧绝对路径必须被对齐，否则永远 broken。
func TestRecheckRepairsStalePaths(t *testing.T) {
	service, store, install := installTestRuntime(t)
	stale := store.installs[install.ID]
	stale.EntryPath = filepath.Join(t.TempDir(), "old-layout", "tool.exe")
	stale.RootPath = filepath.Join(t.TempDir(), "old-layout")
	store.installs[install.ID] = stale

	verdict, err := service.Recheck(context.Background(), install.ID)
	if err != nil {
		t.Fatalf("Recheck: %v", err)
	}
	if !verdict.Repaired {
		t.Fatalf("陈旧路径应被修复：%+v", verdict)
	}
	if verdict.Status != VerdictReady {
		t.Fatalf("修路径后 status=%s reason=%s", verdict.Status, verdict.Reason)
	}
	row := store.installs[install.ID]
	if row.EntryPath != install.EntryPath {
		t.Fatalf("entry_path = %q，期望 %q", row.EntryPath, install.EntryPath)
	}
	if row.Status != "verified" {
		t.Fatalf("状态 = %q", row.Status)
	}
}

// scoop 应用的 manifest 只有 bin、没有 entry：entry_path 为空是正常的，
// 旧实现 os.Stat("") 会把这类应用永久钉成 broken。
func TestRecheckScoopAppWithoutEntryIsReady(t *testing.T) {
	store := newMemStore()
	root := filepath.Join(t.TempDir(), "apps", "ripgrep", "14.1.1")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "manifest.json"), []byte(`{"version":"14.1.1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	install := Install{
		ID: "scoop-1", Kind: "ripgrep", Version: "14.1.1", Platform: DefaultPlatform,
		RootPath: root, EntryPath: "", Status: "installed", Backend: "scoop",
	}
	store.installs[install.ID] = install
	service := NewService(store, Index{}, t.TempDir())

	verdict, err := service.Recheck(context.Background(), install.ID)
	if err != nil {
		t.Fatalf("Recheck: %v", err)
	}
	if verdict.Status != VerdictReady {
		t.Fatalf("scoop 应用 entry 为空应判 ready：status=%s reason=%s", verdict.Status, verdict.Reason)
	}

	// 删掉 scoop 的安装标记 → broken，且原因指名 manifest.json。
	manifest := filepath.Join(root, "manifest.json")
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	verdict, err = service.Recheck(context.Background(), install.ID)
	if err != nil {
		t.Fatalf("Recheck(missing manifest): %v", err)
	}
	if verdict.Status != VerdictBroken {
		t.Fatalf("缺 manifest 应判 broken：%s", verdict.Status)
	}
	if !strings.Contains(verdict.Reason, "manifest.json") {
		t.Fatalf("原因必须指名文件：%q", verdict.Reason)
	}
}

func TestRecheckUnknownInstall(t *testing.T) {
	service, _, _ := installTestRuntime(t)
	if _, err := service.Recheck(context.Background(), "nope"); err == nil {
		t.Fatal("未知 id 必须返回错误")
	}
}

func TestVerifyReturnsReasonInError(t *testing.T) {
	service, _, install := installTestRuntime(t)
	if err := os.Remove(install.EntryPath); err != nil {
		t.Fatal(err)
	}
	_, err := service.Verify(context.Background(), install.ID)
	if err == nil {
		t.Fatal("缺文件时 Verify 必须报错")
	}
	if !strings.Contains(err.Error(), install.EntryPath) {
		t.Fatalf("错误文本必须带缺失路径：%v", err)
	}
}

func TestRecheckAllSummarizes(t *testing.T) {
	service, _, _ := installTestRuntime(t)
	verdicts, err := service.RecheckAll(context.Background())
	if err != nil {
		t.Fatalf("RecheckAll: %v", err)
	}
	if len(verdicts) != 1 {
		t.Fatalf("verdicts=%+v", verdicts)
	}
	if verdicts[0].Status != VerdictReady {
		t.Fatalf("status=%s reason=%s", verdicts[0].Status, verdicts[0].Reason)
	}
}
