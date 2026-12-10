package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestRestoreCheckpointLocalWithoutDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	result := RestoreCheckpointLocal(context.Background(), RestoreLocalOptions{CheckpointID: "cp-1"})
	if result.Status != http.StatusServiceUnavailable || result.Code != "db_unavailable" {
		t.Fatalf("没有数据库应当 503：%+v", result)
	}
}

func TestRestoreCheckpointLocalRequiresID(t *testing.T) {
	// 空 id 会走 DB 查询；无 DB 时先命中 503，这里只钉住"不会 panic"。
	result := RestoreCheckpointLocal(context.Background(), RestoreLocalOptions{})
	if result.Status == http.StatusOK {
		t.Fatalf("空 id 不该成功：%+v", result)
	}
}

func TestLoadCheckpointManifestWithoutDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	manifest, err := loadCheckpointManifest(context.Background(), "cp-1")
	if err != nil {
		t.Fatalf("没有数据库时应当返回空清单而不是错误：%v", err)
	}
	if manifest != nil {
		t.Fatalf("应当是 nil：%v", manifest)
	}
}

func TestBoolValueOfAndRestorePathList(t *testing.T) {
	if !boolValueOf(true) {
		t.Fatal("true 应当为 true")
	}
	for _, value := range []any{nil, false, "true", 1} {
		if boolValueOf(value) {
			t.Fatalf("%v 不该被当成 true", value)
		}
	}

	paths := restorePathList([]any{"a.txt", "", "  ", "b/c.txt"})
	if len(paths) != 2 || paths[0] != "a.txt" || paths[1] != "b/c.txt" {
		t.Fatalf("应当过滤空串：%v", paths)
	}
	if got := restorePathList([]string{"x"}); len(got) != 1 || got[0] != "x" {
		t.Fatalf("[]string 形态没处理：%v", got)
	}
	if got := restorePathList(nil); got != nil {
		t.Fatalf("nil 应当返回 nil：%v", got)
	}
}

func TestCheckpointBackendConstants(t *testing.T) {
	if CheckpointBackendPlain != "plain" || CheckpointBackendGit != "git" {
		t.Fatal("后端取值必须与库里的字符串一致")
	}
}

func TestResolveCheckpointBackendExplicitWins(t *testing.T) {
	dir := t.TempDir()
	// 目录里没有 .git → 自动判定为 plain。
	if got := resolveCheckpointBackend("", dir); got != CheckpointBackendPlain {
		t.Fatalf("无 .git 应当 plain：%s", got)
	}
	// 显式 git 必须覆盖自动判定。
	if got := resolveCheckpointBackend("git", dir); got != CheckpointBackendGit {
		t.Fatalf("显式 git 应当生效：%s", got)
	}
	// 大小写与空白要容忍。
	if got := resolveCheckpointBackend("  GIT  ", dir); got != CheckpointBackendGit {
		t.Fatalf("应当 trim + 小写：%s", got)
	}
}

func TestResolveCheckpointBackendDetectsGitDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := resolveCheckpointBackend("", dir); got != CheckpointBackendGit {
		t.Fatalf("有 .git 应当判 git：%s", got)
	}
	// 显式 plain 覆盖自动判定（用户删了 .git 的场景）。
	if got := resolveCheckpointBackend("plain", dir); got != CheckpointBackendPlain {
		t.Fatalf("显式 plain 应当生效：%s", got)
	}
}

func TestWorkspaceRootPathWithoutDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	if got := workspaceRootPath(context.Background(), "ws-1"); got != "" {
		t.Fatalf("没有数据库应当空串：%q", got)
	}
	if got := workspaceRootPath(context.Background(), ""); got != "" {
		t.Fatalf("空 id 应当空串：%q", got)
	}
}

func TestShouldBackupBeforeRestore(t *testing.T) {
	base := RestoreLocalOptions{WorkspaceID: "ws-1"}

	if !ShouldBackupBeforeRestore(base) {
		t.Fatal("整体还原应当备份")
	}
	// 部分还原：调用方在做精细操作，不自动备份。
	partial := base
	partial.Paths = []string{"a.txt"}
	if ShouldBackupBeforeRestore(partial) {
		t.Fatal("部分还原不该自动备份")
	}
	// 会删文件的还原同样不自动备份（避免堆无意义检查点）。
	deleting := base
	deleting.AllowDelete = true
	if ShouldBackupBeforeRestore(deleting) {
		t.Fatal("allow_delete 不该自动备份")
	}
	// 显式跳过。
	skipped := base
	skipped.SkipBackup = true
	if ShouldBackupBeforeRestore(skipped) {
		t.Fatal("skip_backup 应当生效")
	}
	// 没有工作区信息就无法写检查点行 → 不备份。
	noWorkspace := RestoreLocalOptions{}
	if ShouldBackupBeforeRestore(noWorkspace) {
		t.Fatal("没有 workspace 不该备份")
	}
}
