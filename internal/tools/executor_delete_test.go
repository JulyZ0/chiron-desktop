package tools

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDeleteFileDeletesAndSnapshots(t *testing.T) {
	exec := newTestWorkspace(t)
	exec.undo = &UndoStack{Store: &fakeUndoStore{}}
	exec.sessionID = "s1"
	writeWorkspaceFile(t, exec, "gone.txt", "bye")

	result, err := exec.Execute("delete_file", map[string]any{"path": "gone.txt"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["deleted"] != true {
		t.Fatalf("应当 deleted=true：%+v", result)
	}
	if result["message"] != "deleted" {
		t.Fatalf("message 文案不对：%v", result["message"])
	}
	if result["path"] != "gone.txt" {
		t.Fatalf("path 不对：%v", result["path"])
	}
	if _, ok := result["undo"]; !ok {
		t.Fatalf("应当带 undo 字段（与 Python 同形）：%+v", result)
	}
	if _, statErr := os.Stat(filepath.Join(exec.Root, "gone.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("文件应当已被删除：%v", statErr)
	}
}

func TestDeleteFileMissing(t *testing.T) {
	exec := newTestWorkspace(t)
	result, err := exec.Execute("delete_file", map[string]any{"path": "nope.txt"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["deleted"] != false {
		t.Fatalf("不存在时 deleted 应为 false：%+v", result)
	}
	if result["message"] != "file did not exist" {
		t.Fatalf("message 文案不对：%v", result["message"])
	}
}

func TestDeleteFileRejectsDirectory(t *testing.T) {
	exec := newTestWorkspace(t)
	result, err := exec.Execute("delete_file", map[string]any{"path": "src"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["deleted"] != false {
		t.Fatalf("目录不该被删：%+v", result)
	}
	if result["error"] == nil {
		t.Fatalf("目录应当返回错误：%+v", result)
	}
	if _, statErr := os.Stat(filepath.Join(exec.Root, "src")); statErr != nil {
		t.Fatalf("目录应当仍存在：%v", statErr)
	}
}

func TestDeleteFileEscapeAndMissingArg(t *testing.T) {
	exec := newTestWorkspace(t)
	result, err := exec.Execute("delete_file", map[string]any{"path": "../x.txt"})
	if err != nil {
		t.Fatalf("逃逸不该抛 Go 错误：%v", err)
	}
	if result["error"] != "path escapes sandbox" || result["deleted"] != false {
		t.Fatalf("逃逸形状不对：%+v", result)
	}
	if _, err := exec.Execute("delete_file", map[string]any{}); err == nil {
		t.Fatal("缺 path 应当报错")
	}
}

func TestDeleteFileConflictBlocks(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "c.txt", "v1")
	if _, err := exec.Execute("read_file", map[string]any{"path": "c.txt"}); err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(exec.Root, "c.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := exec.Execute("delete_file", map[string]any{"path": "c.txt"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["error"] == nil || result["deleted"] != false {
		t.Fatalf("外部改动后删除应当被拒：%+v", result)
	}
	if _, statErr := os.Stat(filepath.Join(exec.Root, "c.txt")); statErr != nil {
		t.Fatalf("被拒后文件应当还在：%v", statErr)
	}
}
