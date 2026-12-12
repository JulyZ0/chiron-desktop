package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFindRipgrepExplicitEnv(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "rg-custom.exe")
	if err := os.WriteFile(fake, []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(RipgrepEnvKey, fake)
	if got := findRipgrep(); got != fake {
		t.Fatalf("应当使用显式配置的 rg：got %q want %q", got, fake)
	}
}

func TestFindRipgrepDisabled(t *testing.T) {
	for _, value := range []string{"off", "0", "false", "none"} {
		t.Setenv(RipgrepEnvKey, value)
		if got := findRipgrep(); got != "" {
			t.Fatalf("%q 应当关闭 rg：got %q", value, got)
		}
	}
}

func TestFindRipgrepMissingExplicitPath(t *testing.T) {
	// 显式给了不存在的路径：不回落到 PATH，避免"以为指了 A 实际用了 B"。
	t.Setenv(RipgrepEnvKey, filepath.Join(t.TempDir(), "does-not-exist.exe"))
	if got := findRipgrep(); got != "" {
		t.Fatalf("不存在的显式路径应当返回空：got %q", got)
	}
}

func TestParseRipgrepStream(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "src", "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stream := strings.Join([]string{
		`{"type":"begin","data":{"path":{"text":"src/a.go"}}}`,
		`{"type":"match","data":{"path":{"text":"src/a.go"},"lines":{"text":"hello world\n"},"line_number":3}}`,
		`{"type":"end","data":{"path":{"text":"src/a.go"}}}`,
		`{"type":"summary","data":{"stats":{}}}`,
	}, "\n")

	hits, mtimes, truncated, err := parseRipgrepStream(strings.NewReader(stream), base, ".", GrepCollectMaxHits)
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if truncated {
		t.Fatal("不应当截断")
	}
	if len(hits) != 1 {
		t.Fatalf("应当命中 1 条：%+v", hits)
	}
	if hits[0].Path != "src/a.go" || hits[0].Line != 3 || hits[0].Text != "hello world" {
		t.Fatalf("命中内容不对：%+v", hits[0])
	}
	if _, ok := mtimes["src/a.go"]; !ok {
		t.Fatalf("应当记录 mtime：%+v", mtimes)
	}
}

func TestParseRipgrepStreamBytesField(t *testing.T) {
	// rg 对非 UTF-8 路径输出 bytes（base64）。这里用普通路径验证解码分支。
	stream := `{"type":"match","data":{"path":{"bytes":"c3JjL2IuZ28="},"lines":{"text":"x\n"},"line_number":1}}`
	hits, _, _, err := parseRipgrepStream(strings.NewReader(stream), t.TempDir(), ".", GrepCollectMaxHits)
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if len(hits) != 1 || hits[0].Path != "src/b.go" {
		t.Fatalf("bytes 字段解码不对：%+v", hits)
	}
}

func TestParseRipgrepStreamTruncates(t *testing.T) {
	stream := strings.Join([]string{
		`{"type":"match","data":{"path":{"text":"a.go"},"lines":{"text":"one\n"},"line_number":1}}`,
		`{"type":"match","data":{"path":{"text":"a.go"},"lines":{"text":"two\n"},"line_number":2}}`,
	}, "\n")
	hits, _, truncated, err := parseRipgrepStream(strings.NewReader(stream), t.TempDir(), ".", 1)
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if !truncated {
		t.Fatal("达到 maxHits 应当标记截断")
	}
	if len(hits) != 1 {
		t.Fatalf("截断后应当只剩 1 条：%+v", hits)
	}
}

func TestGrepFilesRipgrepFallback(t *testing.T) {
	exec := newTestWorkspace(t)
	exec.ripgrepExe = "fake-rg"
	exec.ripgrepRun = func(context.Context, string, string, string, string, string, int) ([]GrepHit, map[string]float64, error) {
		return nil, nil, errors.New("boom")
	}

	result, err := exec.Execute("grep_files", map[string]any{"query": "package"})
	if err != nil {
		t.Fatalf("回退后不该失败：%v", err)
	}
	if result["total"] == 0 {
		t.Fatalf("应当由内置扫描命中：%+v", result)
	}
}

func TestGrepFilesRipgrepHits(t *testing.T) {
	exec := newTestWorkspace(t)
	exec.ripgrepExe = "fake-rg"
	exec.ripgrepRun = func(_ context.Context, _, query, _, _, _ string, _ int) ([]GrepHit, map[string]float64, error) {
		if query != "needle" {
			t.Fatalf("pattern 不该被改写：%q", query)
		}
		return []GrepHit{{Path: "virtual/only.go", Line: 7, Text: "needle here"}},
			map[string]float64{"virtual/only.go": 1}, nil
	}

	result, err := exec.Execute("grep_files", map[string]any{"query": "needle"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	matches := result["matches"].([]map[string]any)
	if len(matches) != 1 || matches[0]["path"] != "virtual/only.go" || matches[0]["line"] != 7 {
		t.Fatalf("应当直接使用 rg 的结果：%+v", result)
	}
}
