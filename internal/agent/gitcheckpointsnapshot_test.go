package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = dir
	out, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v 失败：%v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestCreateGitSnapshotBasic(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("没有 git")
	}
	repo := initGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", "--", "a.txt")
	gitRun(t, repo, "commit", "-q", "-m", "init", "--", "a.txt")
	// 再改一个文件，制造"工作树有未提交改动"的场景。
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("hello v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "b.txt"), []byte("new file"), 0o644); err != nil {
		t.Fatal(err)
	}

	stateDir := t.TempDir()
	snapshot, err := CreateGitSnapshot(repo, stateDir, "sess-1")
	if err != nil {
		t.Fatalf("快照失败：%v", err)
	}
	if snapshot.TreeSHA == "" || snapshot.CommitSHA == "" {
		t.Fatalf("tree/commit 不该为空：%+v", snapshot)
	}
	if snapshot.HeadSHA == "" {
		t.Fatal("有提交的仓库应当记录 HEAD")
	}
	if snapshot.FileCount != 2 {
		t.Fatalf("应当 2 个文件：%d", snapshot.FileCount)
	}
	if snapshot.ByteSize != int64(len("hello v2")+len("new file")) {
		t.Fatalf("字节数不对：%d", snapshot.ByteSize)
	}

	// **关键**：用户的真实索引不能被改动。
	staged := gitRun(t, repo, "diff", "--cached", "--name-only")
	if staged != "" {
		t.Fatalf("用户索引不该被改动，实际有暂存内容：%s", staged)
	}
	// HEAD 也不能动。
	if head := gitRun(t, repo, "rev-parse", "HEAD"); head != snapshot.HeadSHA {
		t.Fatalf("HEAD 不该被移动：%s vs %s", head, snapshot.HeadSHA)
	}
}

func TestCreateGitSnapshotRefusesTrackedSecrets(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("没有 git")
	}
	repo := initGitRepo(t)
	// `.env` 被**跟踪**：这是必须拒绝的情况（密钥会进检查点）。
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("SECRET=1"), 0o644); err != nil {
		t.Fatal(err)
	}
	forced := exec.Command("git", "add", "-f", "--", ".env")
	forced.Dir = repo
	if out, err := forced.CombinedOutput(); err != nil {
		t.Fatalf("git add -f 失败：%v %s", err, out)
	}
	gitRun(t, repo, "commit", "-q", "-m", "secret")

	_, err := CreateGitSnapshot(repo, t.TempDir(), "sess-2")
	if err == nil {
		t.Fatal("跟踪了 .env 时应当拒绝")
	}
	if !strings.Contains(err.Error(), "protected patterns") {
		t.Fatalf("错误应当说明原因：%v", err)
	}
}

func TestCreateGitSnapshotUntrackedSecretIsIgnored(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("没有 git")
	}
	repo := initGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "ok.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 未跟踪的 .env：通常在 .gitignore 里，不该进快照，也不该触发拒绝。
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("SECRET=1"), 0o644); err != nil {
		t.Fatal(err)
	}

	snapshot, err := CreateGitSnapshot(repo, t.TempDir(), "sess-3")
	if err != nil {
		t.Fatalf("未跟踪的 .env 不该拒绝：%v", err)
	}
	if len(snapshot.TrackedBlacklisted) != 0 {
		t.Fatalf("不该列进黑名单：%v", snapshot.TrackedBlacklisted)
	}
}

func TestCreateGitSnapshotRejectsNonRepo(t *testing.T) {
	if _, err := CreateGitSnapshot(t.TempDir(), t.TempDir(), "s"); err == nil {
		t.Fatal("非 git 目录应当报错")
	}
	if _, err := CreateGitSnapshot("", t.TempDir(), "s"); err == nil {
		t.Fatal("空根应当报错")
	}
}

func TestShadowIndexPath(t *testing.T) {
	path := shadowIndexPath("/state", "sess/../evil")
	if strings.Contains(path, "..") {
		t.Fatalf("索引路径不该含 ..：%s", path)
	}
	if !strings.HasPrefix(path, filepath.Join("/state", "shadow-index")) {
		t.Fatalf("应当在 shadow-index 下：%s", path)
	}
	// 空 session 要有兜底。
	if got := shadowIndexPath("/state", "  "); !strings.Contains(got, "manual") {
		t.Fatalf("空 session 应当 manual：%s", got)
	}
}

func TestPreviewPaths(t *testing.T) {
	if got := previewPaths([]string{"a", "b"}, 5); len(got) != 2 {
		t.Fatalf("少于阈值应当原样返回：%v", got)
	}
	got := previewPaths([]string{"a", "b", "c", "d", "e", "f"}, 3)
	if len(got) != 4 || got[3] != "..." {
		t.Fatalf("超阈值应当截断并加省略：%v", got)
	}
}
