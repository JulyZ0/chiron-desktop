package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGrepFilesBasic(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "src/needle.go", "package x\n// TODO fix\nvar a = 1\n")

	result, err := exec.Execute("grep_files", map[string]any{"query": "TODO"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["total"] != 1 {
		t.Fatalf("应当命中 1 条：%+v", result)
	}
	matches := result["matches"].([]map[string]any)
	if matches[0]["path"] != "src/needle.go" || matches[0]["line"] != 2 {
		t.Fatalf("命中位置不对：%+v", matches[0])
	}
	if !strings.Contains(matches[0]["text"].(string), "TODO fix") {
		t.Fatalf("命中文本不对：%+v", matches[0])
	}
	if result["eof"] != true {
		t.Fatalf("全部返回后应当 eof：%+v", result["eof"])
	}
}

func TestGrepFilesInvalidPattern(t *testing.T) {
	exec := newTestWorkspace(t)
	result, err := exec.Execute("grep_files", map[string]any{"query": "([a-"})
	if err != nil {
		t.Fatalf("非法正则不该抛 Go 错误：%v", err)
	}
	if result["error"] == nil {
		t.Fatalf("应当返回 error 字段：%+v", result)
	}
	// 失败形状九个字段齐全（与 Python 的 _grep_failure 一致）。
	for _, key := range []string{"count", "matches", "offset", "next_offset", "eof", "total"} {
		if _, ok := result[key]; !ok {
			t.Fatalf("失败形状缺字段 %s：%+v", key, result)
		}
	}
}

func TestGrepFilesPaging(t *testing.T) {
	exec := newTestWorkspace(t)
	var b strings.Builder
	for i := 0; i < 10; i++ {
		b.WriteString("hit line\n")
	}
	writeWorkspaceFile(t, exec, "hits.txt", b.String())

	first, err := exec.Execute("grep_files", map[string]any{"query": "hit", "max_results": 4})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if first["count"] != 4 || first["total"] != 10 {
		t.Fatalf("第一页不对：count=%v total=%v", first["count"], first["total"])
	}
	if first["eof"] != false {
		t.Fatalf("还有后续不该 eof：%+v", first["eof"])
	}
	nextOffset, _ := first["next_offset"].(int)
	if nextOffset != 4 {
		t.Fatalf("next_offset 应当是 4：%v", first["next_offset"])
	}

	second, err := exec.Execute("grep_files", map[string]any{"query": "hit", "max_results": 4, "offset": float64(nextOffset)})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if second["count"] != 4 {
		t.Fatalf("第二页应当 4 条：%v", second["count"])
	}
	last, err := exec.Execute("grep_files", map[string]any{"query": "hit", "max_results": 4, "offset": float64(8)})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if last["count"] != 2 || last["eof"] != true {
		t.Fatalf("末页不对：%+v", last)
	}
}

func TestGrepFilesGlobFilter(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "a.go", "needle\n")
	writeWorkspaceFile(t, exec, "b.md", "needle\n")

	all, err := exec.Execute("grep_files", map[string]any{"query": "needle"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if all["total"] != 2 {
		t.Fatalf("不过滤应当 2 条：%v", all["total"])
	}
	onlyGo, err := exec.Execute("grep_files", map[string]any{"query": "needle", "glob": "*.go"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if onlyGo["total"] != 1 {
		t.Fatalf("glob 过滤后应当 1 条：%+v", onlyGo["matches"])
	}
	match := onlyGo["matches"].([]map[string]any)[0]
	if !strings.HasSuffix(match["path"].(string), "a.go") {
		t.Fatalf("过滤结果不对：%+v", match)
	}
}

func TestGrepFilesSkipsBinaryAndJunkDirs(t *testing.T) {
	exec := newTestWorkspace(t)
	writeWorkspaceFile(t, exec, "bin.dat", "needle\x00binary")
	writeWorkspaceFile(t, exec, "node_modules/x.js", "needle\n")
	writeWorkspaceFile(t, exec, "src/real.txt", "needle\n")

	result, err := exec.Execute("grep_files", map[string]any{"query": "needle"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["total"] != 1 {
		t.Fatalf("应当只命中真实文本文件：%+v", result["matches"])
	}
}

func TestGrepFilesClipsLongLine(t *testing.T) {
	exec := newTestWorkspace(t)
	long := "needle " + strings.Repeat("x", GrepMaxLineChars+100)
	writeWorkspaceFile(t, exec, "long.txt", long+"\n")

	result, err := exec.Execute("grep_files", map[string]any{"query": "needle"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	matches := result["matches"].([]map[string]any)
	text := matches[0]["text"].(string)
	if runes := []rune(text); len(runes) <= GrepMaxLineChars {
		t.Fatalf("长行应当被裁剪到 %d 字符以内：%d", GrepMaxLineChars, len(runes))
	}
	if !strings.Contains(text, "truncated") {
		t.Fatalf("裁剪标记缺失：%q", text[len(text)-40:])
	}
}

func TestGrepFilesEscapeAndMissingQuery(t *testing.T) {
	exec := newTestWorkspace(t)
	result, err := exec.Execute("grep_files", map[string]any{"query": "x", "root": "../"})
	if err != nil {
		t.Fatalf("逃逸不该抛 Go 错误：%v", err)
	}
	if result["error"] != "path escapes sandbox" {
		t.Fatalf("逃逸应当进失败形状：%+v", result)
	}
	if _, err := exec.Execute("grep_files", map[string]any{}); err == nil {
		t.Fatal("缺 query 应当报错")
	}
}

func TestGrepFilesInvalidPolicyFails(t *testing.T) {
	exec := newTestWorkspace(t)
	t.Setenv(GrepOverCapEnv, "bogus")
	result, err := exec.Execute("grep_files", map[string]any{"query": "x"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["error"] == nil || !strings.Contains(result["error"].(string), "invalid grep over-cap policy") {
		t.Fatalf("非法策略应当报错：%+v", result)
	}
}

func TestLooksBinaryAndSkipDir(t *testing.T) {
	if !looksBinary([]byte("ab\x00cd")) {
		t.Fatal("含 NUL 应当判为二进制")
	}
	if looksBinary([]byte("plain text")) {
		t.Fatal("纯文本不该判为二进制")
	}
	for _, name := range []string{".git", "node_modules", "__pycache__", ".venv"} {
		if !shouldSkipDir(name) {
			t.Fatalf("%s 应当跳过", name)
		}
	}
	if shouldSkipDir("src") {
		t.Fatal("src 不该跳过")
	}
}

func TestGrepFilesRespectsSourceDir(t *testing.T) {
	exec := newTestWorkspace(t)
	if err := os.MkdirAll(filepath.Join(exec.Root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeWorkspaceFile(t, exec, "docs/guide.md", "needle\n")
	result, err := exec.Execute("grep_files", map[string]any{"query": "needle", "root": "docs"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["total"] != 1 {
		t.Fatalf("限定 root 后应当 1 条：%+v", result)
	}
	match := result["matches"].([]map[string]any)[0]
	if !strings.HasPrefix(match["path"].(string), "docs/") {
		t.Fatalf("路径应当带 root 前缀：%+v", match)
	}
}
