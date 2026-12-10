package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeWorkspaceFile(t *testing.T, exec *Executor, rel, body string) {
	t.Helper()
	full := filepath.Join(exec.Root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadFileWindowAndShape(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "many.txt", "l1\nl2\nl3\nl4\nl5\n")

	result, err := exec.Execute("read_file", map[string]any{"path": "many.txt", "offset": 1, "limit": 2})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["path"] != "many.txt" {
		t.Fatalf("path 不对：%v", result["path"])
	}
	if result["total_lines"] != 5 {
		t.Fatalf("total_lines 应该是 5：%v", result["total_lines"])
	}
	if result["offset"] != 1 || result["limit"] != 2 {
		t.Fatalf("窗口参数不对：%+v", result)
	}
	if result["truncated"] != true {
		t.Fatalf("还有后续行时应当 truncated：%+v", result)
	}
	content := result["content"].(string)
	if !strings.HasPrefix(content, "l2\nl3") {
		t.Fatalf("窗口内容不对：%q", content)
	}
	if !strings.Contains(content, "pass offset=3 to continue") {
		t.Fatalf("trailer 应当给 next_offset=3：%q", content)
	}
}

func TestReadFileWholeFileNotTruncated(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "small.txt", "a\nb")
	result, err := exec.Execute("read_file", map[string]any{"path": "small.txt"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["truncated"] != false {
		t.Fatalf("读完整文件不该 truncated：%+v", result)
	}
	if result["content"] != "a\nb" {
		t.Fatalf("内容不对：%q", result["content"])
	}
	if result["limit"] != ReadFileDefaultLimit {
		t.Fatalf("默认 limit 应当是 %d：%v", ReadFileDefaultLimit, result["limit"])
	}
}

func TestReadFileClipsLongLine(t *testing.T) {
	exec := newTestWorkspace(t)
	long := strings.Repeat("字", ReadFileMaxLineChars+50)
	writeWorkspaceFile(t, exec, "long.txt", long+"\n")

	result, err := exec.Execute("read_file", map[string]any{"path": "long.txt"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	content := result["content"].(string)
	if !strings.Contains(content, "… [line truncated:") {
		t.Fatalf("长行应当带裁剪标记：%q", content[:80])
	}
	if !strings.Contains(content, "550 chars total") {
		t.Fatalf("裁剪标记应当给原始字符数：%q", content[len(content)-60:])
	}
}

func TestReadFileByteBudget(t *testing.T) {
	exec := newTestWorkspace(t)
	// 每行 100 字节，共 1000 行 = 100 KB > 64 KiB 预算。
	var b strings.Builder
	for i := 0; i < 1000; i++ {
		b.WriteString(strings.Repeat("x", 99))
		b.WriteString("\n")
	}
	writeWorkspaceFile(t, exec, "big.txt", b.String())

	result, err := exec.Execute("read_file", map[string]any{"path": "big.txt"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["truncated"] != true {
		t.Fatal("撞字节预算应当 truncated")
	}
	content := result["content"].(string)
	if !strings.Contains(content, "byte budget reached") {
		t.Fatalf("应当给出字节预算文案：%q", content[len(content)-120:])
	}
	if len(content) > ReadFileMaxBytes+512 {
		t.Fatalf("返回体超出预算太多：%d 字节", len(content))
	}
}

func TestReadFileOffsetBeyondEnd(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "three.txt", "1\n2\n3\n")
	result, err := exec.Execute("read_file", map[string]any{"path": "three.txt", "offset": 99})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["offset"] != 3 {
		t.Fatalf("offset 应当被夹到 total_lines：%v", result["offset"])
	}
	if result["content"] != "" {
		t.Fatalf("越过末尾应当空内容：%q", result["content"])
	}
	if result["truncated"] != false {
		t.Fatalf("越过末尾不该 truncated：%+v", result["truncated"])
	}
}

func TestReadFileErrors(t *testing.T) {
	exec := newTestWorkspace(t)

	missing, err := exec.Execute("read_file", map[string]any{"path": "nope.txt"})
	if err != nil {
		t.Fatalf("缺文件不该抛 Go 错误：%v", err)
	}
	if missing["error"] == nil {
		t.Fatal("缺文件应当带 error")
	}

	escape, err := exec.Execute("read_file", map[string]any{"path": "../secret.txt"})
	if err != nil {
		t.Fatalf("逃逸不该抛 Go 错误：%v", err)
	}
	if escape["error"] != "path escapes sandbox" {
		t.Fatalf("逃逸文案不对：%v", escape["error"])
	}

	if _, err := exec.Execute("read_file", map[string]any{}); err == nil {
		t.Fatal("缺 path 参数应当报错")
	}
}

func TestReadFileCRLF(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "crlf.txt", "a\r\nb\r\n")
	result, err := exec.Execute("read_file", map[string]any{"path": "crlf.txt"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["total_lines"] != 2 {
		t.Fatalf("CRLF 应当算 2 行：%v", result["total_lines"])
	}
	if strings.Contains(result["content"].(string), "\r") {
		t.Fatalf("内容里不该留 \\r：%q", result["content"])
	}
}

func TestSplitLines(t *testing.T) {
	cases := map[string]int{
		"":       0,
		"a":      1,
		"a\n":    1,
		"a\nb":   2,
		"a\nb\n": 2,
		"a\r\nb": 2,
	}
	for input, want := range cases {
		if got := len(splitLines(input)); got != want {
			t.Fatalf("%q 应当切出 %d 行，实际 %d", input, want, got)
		}
	}
}

func TestIntArg(t *testing.T) {
	args := map[string]any{"a": float64(7), "b": "9", "c": nil, "d": "x"}
	if got := intArg(args, "a", 0); got != 7 {
		t.Fatalf("float64 解析失败：%d", got)
	}
	if got := intArg(args, "b", 0); got != 9 {
		t.Fatalf("字符串解析失败：%d", got)
	}
	if got := intArg(args, "c", 5); got != 5 {
		t.Fatalf("nil 应当回落：%d", got)
	}
	if got := intArg(args, "d", 5); got != 5 {
		t.Fatalf("非法字符串应当回落：%d", got)
	}
	if got := intArg(nil, "a", 3); got != 3 {
		t.Fatalf("nil map 应当回落：%d", got)
	}
}
