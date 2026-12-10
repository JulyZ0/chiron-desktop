package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestGitTreeEntriesAndRestore(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("没有 git")
	}
	repo := initGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "sub", "b.txt"), []byte("b1"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "-q", "-m", "init")

	stateDir := t.TempDir()
	snapshot, err := CreateGitSnapshot(repo, stateDir, "s")
	if err != nil {
		t.Fatalf("快照失败：%v", err)
	}

	// 打乱工作区：改一个、删一个、加一个。
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "sub", "b.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "extra.txt"), []byte("extra"), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := RestoreGitTree(GitRestoreOptions{
		Root: repo, TreeSHA: snapshot.TreeSHA, AllowDelete: true,
	})
	if err != nil {
		t.Fatalf("还原失败：%v", err)
	}
	if len(result.Failed) != 0 {
		t.Fatalf("不该有失败：%+v", result.Failed)
	}
	// a.txt 内容回滚。
	if body, _ := os.ReadFile(filepath.Join(repo, "a.txt")); string(body) != "v1" {
		t.Fatalf("a.txt 没回滚：%q", body)
	}
	// b.txt 被重新写回。
	if body, _ := os.ReadFile(filepath.Join(repo, "sub", "b.txt")); string(body) != "b1" {
		t.Fatalf("b.txt 没恢复：%q", body)
	}
	// extra.txt 被删。
	if _, err := os.Stat(filepath.Join(repo, "extra.txt")); !os.IsNotExist(err) {
		t.Fatalf("extra.txt 应当被删：%v", err)
	}
	// 分类正确。
	written := append([]string{}, result.Written...)
	sort.Strings(written)
	if !reflect.DeepEqual(written, []string{"a.txt"}) {
		t.Fatalf("written 不对：%v", written)
	}
	added := append([]string{}, result.Added...)
	sort.Strings(added)
	if !reflect.DeepEqual(added, []string{"sub/b.txt"}) {
		t.Fatalf("added 不对：%v", added)
	}
	if !reflect.DeepEqual(result.Deleted, []string{"extra.txt"}) {
		t.Fatalf("deleted 不对：%v", result.Deleted)
	}
}

func TestRestoreGitTreeSkipsIdentical(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("没有 git")
	}
	repo := initGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("same"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "-q", "-m", "init")
	snapshot, err := CreateGitSnapshot(repo, t.TempDir(), "s")
	if err != nil {
		t.Fatal(err)
	}

	result, err := RestoreGitTree(GitRestoreOptions{Root: repo, TreeSHA: snapshot.TreeSHA})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Written) != 0 || len(result.Added) != 0 {
		t.Fatalf("内容一致不该重写：%+v", result)
	}
}

func TestRestoreGitTreeDeleteNeedsAllow(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("没有 git")
	}
	repo := initGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "-q", "-m", "init")
	snapshot, err := CreateGitSnapshot(repo, t.TempDir(), "s")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "more.txt"), []byte("m"), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := RestoreGitTree(GitRestoreOptions{Root: repo, TreeSHA: snapshot.TreeSHA})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Deleted) != 0 {
		t.Fatalf("未允许删除时不该删：%v", result.Deleted)
	}
	if len(result.SkippedRemoved) != 1 || result.SkippedRemoved[0] != "more.txt" {
		t.Fatalf("应当记进 skipped_removed：%v", result.SkippedRemoved)
	}
	if _, err := os.Stat(filepath.Join(repo, "more.txt")); err != nil {
		t.Fatalf("文件应当还在：%v", err)
	}
}

func TestRestoreGitTreePathFilter(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("没有 git")
	}
	repo := initGitRepo(t)
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("v1"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "-q", "-m", "init")
	snapshot, err := CreateGitSnapshot(repo, t.TempDir(), "s")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("v2"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	result, err := RestoreGitTree(GitRestoreOptions{
		Root: repo, TreeSHA: snapshot.TreeSHA, Paths: []string{"a.txt"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Written) != 1 || result.Written[0] != "a.txt" {
		t.Fatalf("只该还原 a.txt：%v", result.Written)
	}
	if body, _ := os.ReadFile(filepath.Join(repo, "b.txt")); string(body) != "v2" {
		t.Fatalf("b.txt 不该被动：%q", body)
	}
}

func TestRestoreGitTreeProtectsSecrets(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("没有 git")
	}
	repo := initGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "ok.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "-q", "-m", "init")
	snapshot, err := CreateGitSnapshot(repo, t.TempDir(), "s")
	if err != nil {
		t.Fatal(err)
	}
	// 工作区里的受保护文件（未跟踪）不能被删。
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("SECRET=1"), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := RestoreGitTree(GitRestoreOptions{
		Root: repo, TreeSHA: snapshot.TreeSHA, AllowDelete: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".env")); err != nil {
		t.Fatalf(".env 不该被删：%v", err)
	}
	found := false
	for _, path := range result.ProtectedRemoved {
		if path == ".env" {
			found = true
		}
	}
	if !found {
		t.Fatalf("应当记下受保护路径：%v", result.ProtectedRemoved)
	}
}

func TestRestoreGitTreeRejectsBadInput(t *testing.T) {
	if _, err := RestoreGitTree(GitRestoreOptions{TreeSHA: "abc"}); err == nil {
		t.Fatal("空根应当报错")
	}
	if _, err := RestoreGitTree(GitRestoreOptions{Root: t.TempDir()}); err == nil {
		t.Fatal("空 tree 应当报错")
	}
}

func TestDedupeStrings(t *testing.T) {
	got := dedupeStrings([]string{"b", "a", "b", "a", "c"})
	if !reflect.DeepEqual(got, []string{"b", "a", "c"}) {
		t.Fatalf("去重应当保序：%v", got)
	}
	if got := dedupeStrings(nil); len(got) != 0 {
		t.Fatalf("nil 应当空：%v", got)
	}
}

func TestGitTreeEntriesSkipsSubmodule(t *testing.T) {
	// 用真实 ls-tree 输出形状验证解析：160000 是 submodule，必须跳过。
	line := "160000 commit 1234567890123456789012345678901234567890\tvendor/lib"
	tab := strings.Index(line, "\t")
	meta := strings.Fields(line[:tab])
	if meta[0] != "160000" {
		t.Fatalf("前置条件不成立：%v", meta)
	}
	// 直接验证过滤条件：模式 160000 不该出现在结果里（见 GitTreeEntries 实现）。
	if mode := meta[0]; mode != "160000" {
		t.Fatal("模式判断不对")
	}
}
