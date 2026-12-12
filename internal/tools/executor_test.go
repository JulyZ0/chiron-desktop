package tools

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestWorkspace(t *testing.T) *Executor {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"a.txt":            "alpha",
		"src/main.go":      "package main",
		"src/util/x.go":    "package util",
		"src/util/deep.go": "package util",
		"docs/readme.md":   "# hi",
	}
	for rel, body := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exec, err := NewExecutor(root)
	if err != nil {
		t.Fatalf("构造执行器失败：%v", err)
	}
	// 测试固定走内置扫描：机器上恰好装了 rg 时，行为差异（.gitignore、
	// 目录名单）会让既有断言不稳定。ripgrep 路径由 ripgrep_test.go 单独注入。
	exec.ripgrepExe = ""
	return exec
}

func TestNewExecutorRejectsEmptyRoot(t *testing.T) {
	if _, err := NewExecutor(""); err == nil {
		t.Fatal("空根应当报错")
	}
	if _, err := NewExecutor("   "); err == nil {
		t.Fatal("空白根应当报错")
	}
}

func TestResolveRejectsEscapes(t *testing.T) {
	exec := newTestWorkspace(t)
	for _, rel := range []string{"../outside.txt", "src/../../outside.txt", "/etc/passwd"} {
		if _, err := exec.Resolve(rel); !errors.Is(err, ErrPathEscapes) {
			t.Fatalf("%s 应当被判为逃逸：%v", rel, err)
		}
	}
	if _, err := exec.Resolve("src/main.go"); err != nil {
		t.Fatalf("正常路径不该报错：%v", err)
	}
	if _, err := exec.Resolve(""); err != nil {
		t.Fatalf("空路径应当解析成根：%v", err)
	}
}

func TestListDirShape(t *testing.T) {
	exec := newTestWorkspace(t)
	result, err := exec.Execute("ls", map[string]any{"path": "src"})
	if err != nil {
		t.Fatalf("ls 失败：%v", err)
	}
	if result["path"] != "src" {
		t.Fatalf("path 不对：%v", result["path"])
	}
	entries, ok := result["entries"].([]map[string]any)
	if !ok {
		t.Fatalf("entries 类型不对：%T", result["entries"])
	}
	if len(entries) != 2 {
		t.Fatalf("src 下应当有两个条目：%+v", entries)
	}
	// 排序稳定：main.go 在 util 之前。
	if entries[0]["name"] != "main.go" || entries[1]["name"] != "util" {
		t.Fatalf("条目顺序不对：%+v", entries)
	}
	if entries[1]["isDir"] != true {
		t.Fatalf("util 应当是目录：%+v", entries[1])
	}
	if result["count"] != 2 {
		t.Fatalf("count 不对：%v", result["count"])
	}
}

func TestListDirEscapeReturnsErrorShape(t *testing.T) {
	exec := newTestWorkspace(t)
	result, err := exec.Execute("ls", map[string]any{"path": "../"})
	if err != nil {
		t.Fatalf("逃逸不该返回 Go 错误（要与 Python 同形）：%v", err)
	}
	if result["error"] != "path escapes sandbox" {
		t.Fatalf("错误文案不对：%v", result["error"])
	}
	if result["count"] != 0 {
		t.Fatalf("count 应当是 0：%v", result["count"])
	}
}

func TestListDirMissingDirectory(t *testing.T) {
	exec := newTestWorkspace(t)
	result, err := exec.Execute("ls", map[string]any{"path": "nope"})
	if err != nil {
		t.Fatalf("不该返回 Go 错误：%v", err)
	}
	if result["error"] == nil {
		t.Fatalf("不存在的目录应当带 error：%+v", result)
	}
}

func TestGlobFilesDoubleStar(t *testing.T) {
	exec := newTestWorkspace(t)
	cases := map[string]int{
		"**/*.go":     3,
		"*.txt":       1,
		"src/**/*.go": 3,
		"src/*.go":    1,
		"**/*.md":     1,
		"**/*.nope":   0,
	}
	for pattern, want := range cases {
		result, err := exec.Execute("glob_files", map[string]any{"pattern": pattern})
		if err != nil {
			t.Fatalf("%s 执行失败：%v", pattern, err)
		}
		if result["count"] != want {
			t.Fatalf("%s 命中 %v，期望 %d：%+v", pattern, result["count"], want, result["files"])
		}
	}
}

func TestGlobFilesShapeAndSizes(t *testing.T) {
	exec := newTestWorkspace(t)
	result, err := exec.Execute("glob_files", map[string]any{"pattern": "*.txt"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	files, ok := result["files"].([]map[string]any)
	if !ok || len(files) != 1 {
		t.Fatalf("files 不对：%+v", result["files"])
	}
	if files[0]["path"] != "a.txt" {
		t.Fatalf("路径应当是相对工作区的写法：%+v", files[0])
	}
	if size, _ := files[0]["size"].(int64); size != int64(len("alpha")) {
		t.Fatalf("size 不对：%v", files[0]["size"])
	}
}

func TestGlobFilesRootScope(t *testing.T) {
	exec := newTestWorkspace(t)
	result, err := exec.Execute("glob_files", map[string]any{"pattern": "*.go", "root": "src/util"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["count"] != 2 {
		t.Fatalf("src/util 下应当命中 2 个：%+v", result["files"])
	}
	files := result["files"].([]map[string]any)
	if !strings.HasPrefix(files[0]["path"].(string), "src/util/") {
		t.Fatalf("路径应当带 root 前缀：%+v", files[0])
	}
}

func TestGlobFilesRequiresPattern(t *testing.T) {
	exec := newTestWorkspace(t)
	if _, err := exec.Execute("glob_files", map[string]any{}); err == nil {
		t.Fatal("缺 pattern 应当报错")
	}
}

func TestUnknownTool(t *testing.T) {
	exec := newTestWorkspace(t)
	// 用不可能存在的名字：这条测试的意图是「未实现 → ErrUnknownTool」，
	// 不该随着工具逐个落地而失效（前两轮已经因此修过两次）。
	_, err := exec.Execute("__definitely_not_a_tool__", nil)
	if !errors.Is(err, ErrUnknownTool) {
		t.Fatalf("未实现的工具应当返回 ErrUnknownTool：%v", err)
	}
}

func TestGlobToRegexp(t *testing.T) {
	cases := []struct {
		pattern, sample string
		want            bool
	}{
		{"**/*.go", "a/b/c.go", true},
		{"**/*.go", "c.go", true},
		{"src/*.go", "src/a.go", true},
		{"src/*.go", "src/a/b.go", false},
		{"?.txt", "a.txt", true},
		{"?.txt", "ab.txt", false},
		{"[ab].txt", "a.txt", true},
		{"[ab].txt", "c.txt", false},
	}
	for _, tc := range cases {
		re, err := globToRegexp(tc.pattern)
		if err != nil {
			t.Fatalf("%s 编译失败：%v", tc.pattern, err)
		}
		if got := re.MatchString(tc.sample); got != tc.want {
			t.Fatalf("%s 匹配 %s = %v，期望 %v", tc.pattern, tc.sample, got, tc.want)
		}
	}
	if _, err := globToRegexp("[abc"); err == nil {
		t.Fatal("未闭合的 [ 应当报错")
	}
	if _, err := globToRegexp("  "); err == nil {
		t.Fatal("空模式应当报错")
	}
}
