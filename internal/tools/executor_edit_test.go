package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEditFileStringReplacement(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "code.go", "package main\n\n// old\nfunc main() {}\n")

	result, err := exec.Execute("edit_file", map[string]any{
		"path": "code.go", "old_string": "// old", "new_string": "// new",
	})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["success"] != true {
		t.Fatalf("应当 success=true：%+v", result)
	}
	// path 是绝对路径（与 Python 的 str(target) 对齐）。
	if !filepath.IsAbs(result["path"].(string)) {
		t.Fatalf("path 应当是绝对路径：%v", result["path"])
	}
	diff := result["diff"].(string)
	if !strings.Contains(diff, "--- a/code.go") || !strings.Contains(diff, "+++ b/code.go") {
		t.Fatalf("diff 头不对：%q", diff)
	}
	if !strings.Contains(diff, "-// old") || !strings.Contains(diff, "+// new") {
		t.Fatalf("diff 内容不对：%q", diff)
	}

	body, _ := os.ReadFile(filepath.Join(exec.Root, "code.go"))
	if !strings.Contains(string(body), "// new") || strings.Contains(string(body), "// old") {
		t.Fatalf("落盘内容不对：%q", string(body))
	}
}

func TestEditFileOldStringMustBeUnique(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "dup.txt", "x\nx\n")
	result, err := exec.Execute("edit_file", map[string]any{
		"path": "dup.txt", "old_string": "x", "new_string": "y",
	})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["error"] == nil {
		t.Fatalf("重复匹配应当报错：%+v", result)
	}
	if !strings.Contains(result["error"].(string), "must be unique") &&
		!strings.Contains(result["error"].(string), "occurs") {
		t.Fatalf("错误文案不对：%v", result["error"])
	}
}

func TestEditFileOldStringNotFound(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "a.txt", "hello\n")
	result, err := exec.Execute("edit_file", map[string]any{
		"path": "a.txt", "old_string": "absent", "new_string": "x",
	})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["error"] == nil {
		t.Fatalf("找不到 old_string 应当报错：%+v", result)
	}
}

func TestEditFileLineRange(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "lines.txt", "1\n2\n3\n4\n")

	result, err := exec.Execute("edit_file", map[string]any{
		"path": "lines.txt", "start_line": float64(2), "end_line": float64(3),
		"new_content": "two-three",
	})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["success"] != true {
		t.Fatalf("行范围编辑应当成功：%+v", result)
	}
	body, _ := os.ReadFile(filepath.Join(exec.Root, "lines.txt"))
	if string(body) != "1\ntwo-three\n4\n" {
		t.Fatalf("结果不对：%q", string(body))
	}
}

func TestEditFileRequiresNewValues(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "a.txt", "hello\n")

	noNew := map[string]any{"path": "a.txt", "old_string": "hello"}
	result, _ := exec.Execute("edit_file", noNew)
	if result["error"] == nil {
		t.Fatalf("缺 new_string 应当报错：%+v", result)
	}

	noMode := map[string]any{"path": "a.txt"}
	result2, _ := exec.Execute("edit_file", noMode)
	if result2["error"] == nil {
		t.Fatalf("两种模式都没给应当报错：%+v", result2)
	}
}

func TestEditFileEscapeAndMissingFile(t *testing.T) {
	exec := newTestWorkspace(t)
	result, err := exec.Execute("edit_file", map[string]any{
		"path": "../x.txt", "old_string": "a", "new_string": "b",
	})
	if err != nil {
		t.Fatalf("逃逸不该抛 Go 错误：%v", err)
	}
	if result["error"] != "path escapes sandbox" {
		t.Fatalf("逃逸文案不对：%v", result["error"])
	}

	missing, err := exec.Execute("edit_file", map[string]any{
		"path": "nope.txt", "old_string": "a", "new_string": "b",
	})
	if err != nil {
		t.Fatalf("缺文件不该抛 Go 错误：%v", err)
	}
	if missing["error"] == nil {
		t.Fatalf("缺文件应当报错：%+v", missing)
	}
}

func TestEditFileEmitsUndoWarning(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "u.txt", "hello\n")
	exec.undo = &UndoStack{Store: &fakeUndoStore{failPush: true}}

	result, err := exec.Execute("edit_file", map[string]any{
		"path": "u.txt", "old_string": "hello", "new_string": "bye",
	})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["undo_warning"] == nil {
		t.Fatalf("快照失败时应当带 undo_warning：%+v", result)
	}
}

func TestEditFileConflictBlocks(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "c.txt", "v1\n")
	if _, err := exec.Execute("read_file", map[string]any{"path": "c.txt"}); err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(exec.Root, "c.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := exec.Execute("edit_file", map[string]any{
		"path": "c.txt", "old_string": "v2", "new_string": "mine",
	})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["error"] == nil {
		t.Fatalf("外部改动后编辑应当被拒：%+v", result)
	}
	body, _ := os.ReadFile(filepath.Join(exec.Root, "c.txt"))
	if string(body) != "v2\n" {
		t.Fatalf("被拒后不该改动文件：%q", string(body))
	}
}

func TestStringPtrArgAndIntPtrArg(t *testing.T) {
	args := map[string]any{"s": "x", "n": nil, "i": float64(3), "j": int64(4)}
	if ptr := stringPtrArg(args, "s"); ptr == nil || *ptr != "x" {
		t.Fatal("字符串参数解析失败")
	}
	if ptr := stringPtrArg(args, "n"); ptr != nil {
		t.Fatal("nil 应当返回 nil")
	}
	if ptr := stringPtrArg(args, "missing"); ptr != nil {
		t.Fatal("缺失应当返回 nil")
	}
	if ptr := intPtrArg(args, "i"); ptr == nil || *ptr != 3 {
		t.Fatal("float64 解析失败")
	}
	if ptr := intPtrArg(args, "j"); ptr == nil || *ptr != 4 {
		t.Fatal("int64 解析失败")
	}
	if ptr := intPtrArg(args, "n"); ptr != nil {
		t.Fatal("nil 应当返回 nil")
	}
}
