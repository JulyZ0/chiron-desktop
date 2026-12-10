package tools

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWriteFileCreatesFile(t *testing.T) {
	exec := newTestWorkspace(t)
	result, err := exec.Execute("write_file", map[string]any{
		"path": "out/new.txt", "content": "hello",
	})
	if err != nil {
		t.Fatalf("写入失败：%v", err)
	}
	if result["path"] != "out/new.txt" {
		t.Fatalf("path 不对：%v", result["path"])
	}
	if result["bytes"] != 5 {
		t.Fatalf("bytes 应当是 5：%v", result["bytes"])
	}
	if _, ok := result["appended"]; ok {
		t.Fatalf("非追加模式不该出现 appended：%+v", result)
	}
	body, readErr := os.ReadFile(filepath.Join(exec.Root, "out", "new.txt"))
	if readErr != nil || string(body) != "hello" {
		t.Fatalf("落盘内容不对：%v %q", readErr, string(body))
	}
}

func TestWriteFileAppend(t *testing.T) {
	exec := newTestWorkspace(t)
	if _, err := exec.Execute("write_file", map[string]any{"path": "log.txt", "content": "a"}); err != nil {
		t.Fatalf("首次写入失败：%v", err)
	}
	result, err := exec.Execute("write_file", map[string]any{
		"path": "log.txt", "content": "b", "append": true,
	})
	if err != nil {
		t.Fatalf("追加失败：%v", err)
	}
	if result["appended"] != true {
		t.Fatalf("应当标记 appended：%+v", result)
	}
	body, _ := os.ReadFile(filepath.Join(exec.Root, "log.txt"))
	if string(body) != "ab" {
		t.Fatalf("追加结果不对：%q", string(body))
	}

	// mode:"append" 也要认。
	if _, err := exec.Execute("write_file", map[string]any{
		"path": "log.txt", "content": "c", "mode": "append",
	}); err != nil {
		t.Fatalf("mode=append 失败：%v", err)
	}
	body, _ = os.ReadFile(filepath.Join(exec.Root, "log.txt"))
	if string(body) != "abc" {
		t.Fatalf("mode=append 结果不对：%q", string(body))
	}
}

func TestWriteFileConflictAfterExternalChange(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "conflict.txt", "v1")

	// 先读：记录指纹。
	if _, err := exec.Execute("read_file", map[string]any{"path": "conflict.txt"}); err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	// 外部改文件（模拟另一个进程写它）。
	full := filepath.Join(exec.Root, "conflict.txt")
	if err := os.WriteFile(full, []byte("v2-external"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 时间戳精度：确保 mtime 变化可见。
	time.Sleep(10 * time.Millisecond)

	result, err := exec.Execute("write_file", map[string]any{"path": "conflict.txt", "content": "mine"})
	if err != nil {
		t.Fatalf("冲突不该抛 Go 错误：%v", err)
	}
	if result["error"] == nil {
		t.Fatalf("外部改动后写入应当被拒：%+v", result)
	}
	body, _ := os.ReadFile(full)
	if string(body) != "v2-external" {
		t.Fatalf("被拒后不该覆盖文件：%q", string(body))
	}
}

func TestWriteFileAfterReadAllowed(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "ok.txt", "v1")
	if _, err := exec.Execute("read_file", map[string]any{"path": "ok.txt"}); err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	result, err := exec.Execute("write_file", map[string]any{"path": "ok.txt", "content": "v2"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["error"] != nil {
		t.Fatalf("读过且未变化应当允许写入：%+v", result)
	}
	body, _ := os.ReadFile(filepath.Join(exec.Root, "ok.txt"))
	if string(body) != "v2" {
		t.Fatalf("内容不对：%q", string(body))
	}
}

func TestWriteFileEscapeAndMissingArgs(t *testing.T) {
	exec := newTestWorkspace(t)
	result, err := exec.Execute("write_file", map[string]any{"path": "../escape.txt", "content": "x"})
	if err != nil {
		t.Fatalf("逃逸不该抛 Go 错误：%v", err)
	}
	if result["error"] != "path escapes sandbox" {
		t.Fatalf("逃逸文案不对：%v", result["error"])
	}
	if _, err := exec.Execute("write_file", map[string]any{"content": "x"}); err == nil {
		t.Fatal("缺 path 应当报错")
	}
}

func TestReadFileObservesForGuard(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "obs.txt", "x")
	if exec.guard.ObservedCount() != 0 {
		t.Fatalf("初始不该有观察记录：%d", exec.guard.ObservedCount())
	}
	if _, err := exec.Execute("read_file", map[string]any{"path": "obs.txt"}); err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	if exec.guard.ObservedCount() != 1 {
		t.Fatalf("读取后应当有 1 条观察记录：%d", exec.guard.ObservedCount())
	}
}
