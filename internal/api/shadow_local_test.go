package api

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// runShadowGit 在目录里执行一条 git 命令，失败即终止测试。
func runShadowGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = dir
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func TestShadowLocalConfigCheckRejectsProjectRoot(t *testing.T) {
	projectRoot := t.TempDir()
	inside := filepath.Join(projectRoot, "shadows")

	out := shadowLocalConfigCheck(inside, projectRoot)
	if out["ok"] != false {
		t.Fatalf("项目根内的影子根必须被拒：%v", out)
	}
	if out["error"] == "" {
		t.Fatalf("拒绝时必须给出原因：%v", out)
	}
}

func TestShadowLocalConfigCheckAcceptsSeparateRoot(t *testing.T) {
	projectRoot := t.TempDir()
	outside := filepath.Join(t.TempDir(), "shadows")

	out := shadowLocalConfigCheck(outside, projectRoot)
	if out["ok"] != true {
		t.Fatalf("独立目录应通过：%v", out)
	}
	if out["volume"] == nil {
		t.Fatalf("通过时必须带卷信息：%v", out)
	}
}

func TestShadowLocalConfigCheckEmptyRoot(t *testing.T) {
	out := shadowLocalConfigCheck("", "")
	if out["ok"] != true || out["shadow_root"] != "" {
		t.Fatalf("空影子根应视为未配置：%v", out)
	}
}

func TestShadowLocalUsageAndSweepWithoutRoot(t *testing.T) {
	if cfg := loadGlobalIsolation(context.Background()); cfg.ShadowRoot != "" {
		t.Skipf("测试环境已配置影子根：%s", cfg.ShadowRoot)
	}
	usage := shadowLocalUsage(context.Background())
	items, ok := usage["items"].([]any)
	if !ok {
		t.Fatalf("items 必须是数组：%v", usage)
	}
	if len(items) != 0 {
		t.Fatalf("没有影子根时列表应为空：%v", items)
	}
	if usage["quota_bytes"] != int64(0) && usage["quota_bytes"] == nil {
		t.Fatalf("配额字段缺失：%v", usage)
	}

	sweep := shadowLocalSweep(context.Background())
	removed, ok := sweep["removed"].([]any)
	if !ok {
		t.Fatalf("removed 必须是数组：%v", sweep)
	}
	if len(removed) != 0 {
		t.Fatalf("没有影子根时不应回收：%v", removed)
	}
}

func TestShadowLocalChangesScansWorktree(t *testing.T) {
	repo := t.TempDir()
	runShadowGit(t, repo, "init")
	runShadowGit(t, repo, "config", "user.email", "shadow@example.test")
	runShadowGit(t, repo, "config", "user.name", "shadow test")

	tracked := filepath.Join(repo, "tracked.txt")
	if err := os.WriteFile(tracked, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runShadowGit(t, repo, "add", "tracked.txt")
	runShadowGit(t, repo, "commit", "-m", "init")

	if err := os.WriteFile(tracked, []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "added.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	changes := shadowLocalChanges(context.Background(), repo)
	kinds := make(map[string]string, len(changes))
	for _, change := range changes {
		kinds[change.Path] = change.Kind
	}
	if kinds["tracked.txt"] != "modified" {
		t.Fatalf("tracked.txt 应为 modified：%v", kinds)
	}
	if kinds["added.txt"] != "added" {
		t.Fatalf("added.txt 应为 added：%v", kinds)
	}
}

func TestShadowLocalRebuildCreatesWorktree(t *testing.T) {
	repo := t.TempDir()
	runShadowGit(t, repo, "init")
	runShadowGit(t, repo, "config", "user.email", "shadow@example.test")
	runShadowGit(t, repo, "config", "user.name", "shadow test")
	if err := os.WriteFile(filepath.Join(repo, "seed.txt"), []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runShadowGit(t, repo, "add", "seed.txt")
	runShadowGit(t, repo, "commit", "-m", "init")

	shadowRoot := filepath.Join(t.TempDir(), "shadows")
	loc := projectLocator{ID: "proj-rebuild", RootPath: repo}
	out, err := shadowLocalRebuild(context.Background(), loc, shadowRoot)
	if err != nil {
		t.Fatalf("首次重建失败：%v", err)
	}
	worktree, _ := out["worktree"].(string)
	if worktree == "" {
		t.Fatalf("缺少 worktree：%v", out)
	}
	if _, err := os.Stat(filepath.Join(worktree, "seed.txt")); err != nil {
		t.Fatalf("worktree 没有检出基线文件：%v", err)
	}
	metaPath := filepath.Join(ShadowProjectDir(shadowRoot, loc.ID), shadowMetaFileName)
	if _, err := os.Stat(metaPath); err != nil {
		t.Fatalf("缺少 meta.json：%v", err)
	}

	// 第二次必须在旧 worktree 已注册的情况下仍然成功。
	if _, err := shadowLocalRebuild(context.Background(), loc, shadowRoot); err != nil {
		t.Fatalf("重复重建失败：%v", err)
	}
}

func newShadowApplyFixture(t *testing.T, projectID string) (string, projectLocator, string, string) {
	t.Helper()
	repo := t.TempDir()
	runShadowGit(t, repo, "init")
	runShadowGit(t, repo, "config", "user.email", "shadow@example.test")
	runShadowGit(t, repo, "config", "user.name", "shadow test")
	if err := os.WriteFile(filepath.Join(repo, "seed.txt"), []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "keep.txt"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runShadowGit(t, repo, "add", ".")
	runShadowGit(t, repo, "commit", "-m", "init")

	shadowRoot := filepath.Join(t.TempDir(), "shadows")
	loc := projectLocator{ID: projectID, RootPath: repo}
	out, err := shadowLocalRebuild(context.Background(), loc, shadowRoot)
	if err != nil {
		t.Fatalf("创建影子失败：%v", err)
	}
	worktree, _ := out["worktree"].(string)
	if worktree == "" {
		t.Fatalf("缺少 worktree：%v", out)
	}
	return repo, loc, worktree, shadowRoot
}

func TestShadowLocalApplyWritesChanges(t *testing.T) {
	repo, loc, worktree, shadowRoot := newShadowApplyFixture(t, "proj-apply")
	if err := os.WriteFile(filepath.Join(worktree, "seed.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktree, "new.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := shadowLocalApply(context.Background(), loc, shadowRoot, shadowApplyRequest{})
	if err != nil {
		t.Fatalf("应用失败：%v", err)
	}
	if out["ok"] != true {
		t.Fatalf("应用应成功：%v", out)
	}
	raw, err := os.ReadFile(filepath.Join(repo, "seed.txt"))
	if err != nil || string(raw) != "changed\n" {
		t.Fatalf("seed.txt 未更新：%q %v", raw, err)
	}
	raw, err = os.ReadFile(filepath.Join(repo, "new.txt"))
	if err != nil || string(raw) != "new\n" {
		t.Fatalf("new.txt 未写入：%q %v", raw, err)
	}
}

func TestShadowLocalApplyHonorsAllowDelete(t *testing.T) {
	repo, loc, worktree, shadowRoot := newShadowApplyFixture(t, "proj-delete")
	if err := os.Remove(filepath.Join(worktree, "keep.txt")); err != nil {
		t.Fatal(err)
	}

	out, err := shadowLocalApply(context.Background(), loc, shadowRoot, shadowApplyRequest{})
	if err != nil {
		t.Fatalf("应用失败：%v", err)
	}
	if lenStringSlice(out["skipped_delete"]) != 1 {
		t.Fatalf("未允许删除时应跳过：%v", out)
	}
	if _, err := os.Stat(filepath.Join(repo, "keep.txt")); err != nil {
		t.Fatalf("未允许删除时真实文件不应消失：%v", err)
	}

	out, err = shadowLocalApply(context.Background(), loc, shadowRoot,
		shadowApplyRequest{AllowDelete: true})
	if err != nil {
		t.Fatalf("允许删除后应用失败：%v", err)
	}
	if out["ok"] != true {
		t.Fatalf("允许删除后应成功：%v", out)
	}
	if _, err := os.Stat(filepath.Join(repo, "keep.txt")); !os.IsNotExist(err) {
		t.Fatalf("真实文件应已删除：%v", err)
	}
}

func TestShadowLocalApplyReportsConflicts(t *testing.T) {
	repo, loc, worktree, shadowRoot := newShadowApplyFixture(t, "proj-conflict")
	if err := os.WriteFile(filepath.Join(worktree, "seed.txt"), []byte("shadow\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "seed.txt"), []byte("real\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := shadowLocalApply(context.Background(), loc, shadowRoot, shadowApplyRequest{})
	if err != nil {
		t.Fatalf("应用失败：%v", err)
	}
	if out["ok"] != false {
		t.Fatalf("真实文件被改过时必须报冲突：%v", out)
	}
	if lenStringSlice(out["conflicts"]) != 1 {
		t.Fatalf("冲突路径不对：%v", out)
	}
	raw, _ := os.ReadFile(filepath.Join(repo, "seed.txt"))
	if string(raw) != "real\n" {
		t.Fatalf("冲突时不应写真实根：%q", raw)
	}
}
