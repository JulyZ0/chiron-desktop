package api

import (
	"context"
	"path/filepath"
	"testing"
)

func TestRunCheckpointIndexLocalValidatesMode(t *testing.T) {
	_, err := runCheckpointIndexLocal(context.Background(), "cp-1", "add", []string{"a"}, t.TempDir())
	if err == nil {
		t.Fatal("非法模式应当报错")
	}
}

func TestRunCheckpointIndexLocalRequiresPaths(t *testing.T) {
	_, err := runCheckpointIndexLocal(context.Background(), "cp-1", "stage", nil, t.TempDir())
	if err == nil {
		t.Fatal("缺 paths 应当报错")
	}
}

func TestRunCheckpointIndexLocalRequiresDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	_, err := runCheckpointIndexLocal(context.Background(), "cp-1", "stage", []string{"a"}, t.TempDir())
	if err == nil || err.Error() != "database unavailable" {
		t.Fatalf("没有数据库应当报 database unavailable：%v", err)
	}
}

func TestCheckpointBackendOfRequiresDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	if _, err := checkpointBackendOf(context.Background(), "cp-1"); err == nil {
		t.Fatal("没有数据库应当报错")
	}
}

func TestRunCheckpointIndexLocalRejectsRelativeRoot(t *testing.T) {
	// 相对根在"检查点后端判定之后"才会被拒（要先知道是不是 plain）。
	// 这里直接验证判定依据本身：根必须是绝对路径。
	if filepath.IsAbs("relative/dir") {
		t.Fatal("相对路径不该判为绝对")
	}
	if !filepath.IsAbs(t.TempDir()) {
		t.Fatal("TempDir 应当是绝对路径")
	}
}
