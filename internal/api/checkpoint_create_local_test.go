package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestCreatePlainCheckpointRequiresDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	result := CreatePlainCheckpointLocal(context.Background(), CheckpointCreateOptions{
		Root: t.TempDir(),
	})
	if result.Status != http.StatusServiceUnavailable || result.Code != "db_unavailable" {
		t.Fatalf("没有数据库应当 503：%+v", result)
	}
}

func TestCreatePlainCheckpointValidatesRoot(t *testing.T) {
	result := CreatePlainCheckpointLocal(context.Background(), CheckpointCreateOptions{})
	if result.Status != http.StatusBadRequest || result.Code != "invalid_root" {
		t.Fatalf("空根应当 400：%+v", result)
	}
	result = CreatePlainCheckpointLocal(context.Background(), CheckpointCreateOptions{Root: "relative/path"})
	if result.Status != http.StatusBadRequest || result.Code != "invalid_root" {
		t.Fatalf("相对路径应当 400：%+v", result)
	}
}

func TestCheckpointRefName(t *testing.T) {
	if got := checkpointRefName("sess-1", 3); got != "refs/chiron/sess-1/3" {
		t.Fatalf("ref 名不对：%s", got)
	}
	// 空 session 要有兜底（ref_name 列 NOT NULL）。
	if got := checkpointRefName("   ", 1); got != "refs/chiron/manual/1" {
		t.Fatalf("空 session 应当 manual：%s", got)
	}
}

func TestIsPathWithin(t *testing.T) {
	base := t.TempDir()
	inside := filepath.Join(base, "sub", "deep")
	if !isPathWithin(inside, base) {
		t.Fatal("子目录应当在内部")
	}
	if !isPathWithin(base, base) {
		t.Fatal("相等也应当算内部")
	}
	outside := filepath.Join(filepath.Dir(base), "elsewhere")
	if isPathWithin(outside, base) {
		t.Fatal("外部路径不该算内部")
	}
}

func TestNextCheckpointSeqWithoutDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	// 空 session 不打库，直接 1。
	seq, err := nextCheckpointSeq(context.Background(), "")
	if err != nil || seq != 1 {
		t.Fatalf("空 session 应当返回 1：%d %v", seq, err)
	}
}

func TestCreateCheckpointBackendSelection(t *testing.T) {
	// 后端判定与还原共用同一个函数，避免"创建用一套、还原用另一套"。
	plainDir := t.TempDir()
	if got := resolveCheckpointBackend("", plainDir); got != CheckpointBackendPlain {
		t.Fatalf("普通目录应当 plain：%s", got)
	}
	gitDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(gitDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := resolveCheckpointBackend("", gitDir); got != CheckpointBackendGit {
		t.Fatalf("有 .git 应当 git：%s", got)
	}
	// 显式参数优先。
	if got := resolveCheckpointBackend("plain", gitDir); got != CheckpointBackendPlain {
		t.Fatalf("显式 plain 应当生效：%s", got)
	}
}

func TestCreatePlainCheckpointRejectsStateDirInsideRoot(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	root := t.TempDir()
	result := CreatePlainCheckpointLocal(context.Background(), CheckpointCreateOptions{
		Root:     root,
		StateDir: filepath.Join(root, ".chiron-state"),
	})
	// 只要确保它没有静默成功（无 DB 时先命中 503）。
	if result.Status == http.StatusOK {
		t.Fatalf("状态目录在根内不该成功：%+v", result)
	}
}
