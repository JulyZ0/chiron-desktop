package tools

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newCodeTestExecutor(t *testing.T) (*Executor, string) {
	t.Helper()
	root := t.TempDir()
	executor, err := NewExecutor(root)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	return executor, root
}

func TestExecutePythonDecodesBase64(t *testing.T) {
	executor, _ := newCodeTestExecutor(t)
	code := base64.StdEncoding.EncodeToString([]byte("print('decoded-ok')"))
	result, err := executor.Execute("execute_python", map[string]any{"code": code})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(fmtString(result["stdout"]), "decoded-ok") {
		t.Fatalf("base64 源码应当被解码执行：%+v", result)
	}
}

func TestRunCodeToolBridge(t *testing.T) {
	executor, root := newCodeTestExecutor(t)
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("bridge-content"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	result, err := executor.ExecuteContext(t.Context(), "run_code", map[string]any{
		"code": "content = tools.read_file(path=\"hello.txt\")\nprint(\"bridge:\" + content[\"content\"])",
	})
	if err != nil {
		t.Fatalf("ExecuteContext: %v", err)
	}
	if result["ok"] != true {
		t.Fatalf("脚本应当成功：%+v", result)
	}
	if result["tool_calls"] != int64(1) {
		t.Fatalf("应当回调一次工具：%+v", result)
	}
	stdout := fmtString(result["stdout"])
	if !strings.Contains(stdout, "bridge:") || !strings.Contains(stdout, "bridge-content") {
		t.Fatalf("stdout 应当包含工具结果：%q", stdout)
	}
}

func TestRunCodeRejectsDangerousTool(t *testing.T) {
	executor, _ := newCodeTestExecutor(t)
	result, err := executor.ExecuteContext(t.Context(), "run_code", map[string]any{
		"code": "tools.execute_command(command=\"echo hi\")",
	})
	if err != nil {
		t.Fatalf("ExecuteContext: %v", err)
	}
	if result["ok"] == true {
		t.Fatalf("破坏性工具应当被拒绝：%+v", result)
	}
	stderr := fmtString(result["stderr"])
	if !strings.Contains(stderr, "not allowed inside run_code") {
		t.Fatalf("stderr 应当说明拒绝原因：%q", stderr)
	}
}

func TestOutlineFileDefinitions(t *testing.T) {
	executor, root := newCodeTestExecutor(t)
	source := "package sample\n\nfunc Alpha() {}\n\ntype Beta struct{}\n"
	if err := os.WriteFile(filepath.Join(root, "sample.go"), []byte(source), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	result, err := executor.Execute("outline_file", map[string]any{"path": "sample.go"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	definitions, ok := result["definitions"].([]outlineDefinition)
	if !ok {
		t.Fatalf("definitions 类型不对：%T", result["definitions"])
	}
	names := make([]string, 0, len(definitions))
	for _, definition := range definitions {
		names = append(names, definition.Name)
	}
	joined := strings.Join(names, ",")
	if !strings.Contains(joined, "Alpha") || !strings.Contains(joined, "Beta") {
		t.Fatalf("应当识别函数与类型：%v", names)
	}
}

func TestPersistentShellTracksCwd(t *testing.T) {
	executor, _ := newCodeTestExecutor(t)
	// NewExecutor 会把工作区根解析成真实长路径；CI 上 t.TempDir() 可能
	// 返回 8.3 短名，期望值必须基于 executor.Root，不能拿原始 root 拼。
	root := executor.Root
	sub := filepath.Join(root, "sub")
	child := filepath.Join(sub, "child")
	if err := os.MkdirAll(child, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	result, err := executor.Execute("persistent_shell", map[string]any{"command": "cd sub"})
	if err != nil {
		t.Fatalf("cd: %v", err)
	}
	if fmtString(result["cwd"]) != sub {
		t.Fatalf("cd 后 cwd 不对：%+v", result)
	}
	// cd 必须相对当前 cwd，而不是每次都回到工作区根。
	result, err = executor.Execute("persistent_shell", map[string]any{"command": "cd child"})
	if err != nil {
		t.Fatalf("cd child: %v", err)
	}
	if fmtString(result["cwd"]) != child {
		t.Fatalf("嵌套 cd 后 cwd 不对：%+v", result)
	}
	result, err = executor.Execute("persistent_shell", map[string]any{"command": "pwd"})
	if err != nil {
		t.Fatalf("pwd: %v", err)
	}
	if fmtString(result["output"]) != child {
		t.Fatalf("pwd 应当返回子目录：%+v", result)
	}
	_, err = executor.Execute("persistent_shell", map[string]any{"command": "pwd", "reset": true})
	if err != nil {
		t.Fatalf("reset: %v", err)
	}
	result, err = executor.Execute("persistent_shell", map[string]any{"command": "pwd"})
	if err != nil {
		t.Fatalf("pwd after reset: %v", err)
	}
	if fmtString(result["output"]) != root {
		t.Fatalf("reset 后应当回到工作区根：%+v", result)
	}
}

func TestReplaceInFilesDryRun(t *testing.T) {
	executor, root := newCodeTestExecutor(t)
	target := filepath.Join(root, "note.txt")
	if err := os.WriteFile(target, []byte("old value\n"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	result, err := executor.Execute("replace_in_files", map[string]any{
		"path": ".", "old": "old", "new": "new", "glob": "*.txt",
	})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if result["files_changed"] != 0 {
		t.Fatalf("dry run 不该写文件：%+v", result)
	}
	content, _ := os.ReadFile(target)
	if !strings.Contains(string(content), "old") {
		t.Fatalf("dry run 后内容应保持：%q", content)
	}
	_, err = executor.Execute("replace_in_files", map[string]any{
		"path": ".", "old": "old", "new": "new", "glob": "*.txt", "dry_run": false,
	})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	content, _ = os.ReadFile(target)
	if !strings.Contains(string(content), "new") {
		t.Fatalf("应用后内容应被替换：%q", content)
	}
}

func fmtString(value any) string {
	text, _ := value.(string)
	return text
}
