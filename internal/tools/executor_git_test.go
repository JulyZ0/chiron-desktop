package tools

import (
	"os"
	osExec "os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// newGitWorkspace 建一个真实的 git 仓库（没有 git 就跳过）。
func newGitWorkspace(t *testing.T) *Executor {
	t.Helper()
	if _, err := osExec.LookPath("git"); err != nil {
		t.Skip("环境里没有 git，跳过 git 工具测试")
	}
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := osExec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(cmd.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
			"GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败：%v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.name", "t")
	run("config", "user.email", "t@example.com")
	run("config", "commit.gpgsign", "false")

	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-q", "-m", "initial")
	return mustExecutor(t, root)
}

func mustExecutor(t *testing.T, root string) *Executor {
	t.Helper()
	exec, err := NewExecutor(root)
	if err != nil {
		t.Fatalf("构造执行器失败：%v", err)
	}
	return exec
}

func TestGitStatusCleanAndDirty(t *testing.T) {
	exec := newGitWorkspace(t)

	clean, err := exec.Execute("git_status", nil)
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if clean["count"] != 0 {
		t.Fatalf("初始应当干净：%+v", clean)
	}

	if err := os.WriteFile(filepath.Join(exec.Root, "a.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(exec.Root, "new.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	dirty, err := exec.Execute("git_status", nil)
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	files, ok := dirty["files"].([]map[string]any)
	if !ok || len(files) != 2 {
		t.Fatalf("应当有 2 个变更：%+v", dirty["files"])
	}
	found := map[string]string{}
	for _, entry := range files {
		found[entry["path"].(string)] = entry["status"].(string)
	}
	if found["a.txt"] != "M" {
		t.Fatalf("a.txt 应当是 M：%+v", found)
	}
	if found["new.txt"] != "??" {
		t.Fatalf("new.txt 应当是未跟踪：%+v", found)
	}
	if _, ok := dirty["raw"]; !ok {
		t.Fatalf("应当带 raw 字段：%+v", dirty)
	}
}

func TestGitDiffAndStaged(t *testing.T) {
	target := newGitWorkspace(t)
	if err := os.WriteFile(filepath.Join(target.Root, "a.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	unstaged, err := target.Execute("git_diff", nil)
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if unstaged["staged"] != false {
		t.Fatalf("默认应当 unstaged：%+v", unstaged)
	}
	if !strings.Contains(unstaged["diff"].(string), "-hello") {
		t.Fatalf("diff 应当包含删除行：%q", unstaged["diff"])
	}

	// 暂存后再看 staged diff。
	cmd := osExec.Command("git", "add", "-A")
	cmd.Dir = target.Root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("add 失败：%v %s", err, out)
	}
	staged, err := target.Execute("git_diff", map[string]any{"staged": true})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if staged["staged"] != true || !strings.Contains(staged["diff"].(string), "+changed") {
		t.Fatalf("staged diff 不对：%+v", staged)
	}
	// 暂存后 unstaged 应当为空。
	again, _ := target.Execute("git_diff", nil)
	if strings.TrimSpace(again["diff"].(string)) != "" {
		t.Fatalf("暂存后 unstaged diff 应当为空：%q", again["diff"])
	}
}

func TestGitLog(t *testing.T) {
	exec := newGitWorkspace(t)
	result, err := exec.Execute("git_log", nil)
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["count"] != 1 {
		t.Fatalf("应当有 1 条提交：%+v", result)
	}
	commits := result["commits"].([]map[string]any)
	if len(commits[0]["hash"].(string)) < 7 {
		t.Fatalf("hash 太短：%+v", commits[0])
	}
	if commits[0]["message"] != "initial" {
		t.Fatalf("message 不对：%+v", commits[0])
	}

	// limit 生效。
	if err := os.WriteFile(filepath.Join(exec.Root, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.Execute("git_commit", map[string]any{"message": "second"}); err != nil {
		t.Fatalf("失败：%v", err)
	}
	limited, _ := exec.Execute("git_log", map[string]any{"limit": float64(1)})
	if limited["count"] != 1 {
		t.Fatalf("limit=1 应当只返回 1 条：%+v", limited)
	}
}

func TestGitCommit(t *testing.T) {
	exec := newGitWorkspace(t)
	if err := os.WriteFile(filepath.Join(exec.Root, "c.txt"), []byte("c\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := exec.Execute("git_commit", map[string]any{"message": "add c"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["exit_code"] != 0 {
		t.Fatalf("提交应当成功：%+v", result)
	}
	if result["message"] != "add c" {
		t.Fatalf("message 不对：%+v", result)
	}
	if _, ok := result["output"]; !ok {
		t.Fatalf("应当带 output：%+v", result)
	}
	// 提交后工作区应当干净。
	status, _ := exec.Execute("git_status", nil)
	if status["count"] != 0 {
		t.Fatalf("提交后应当干净：%+v", status)
	}
	if _, err := exec.Execute("git_commit", map[string]any{}); err == nil {
		t.Fatal("缺 message 应当报错")
	}
}

func TestGitBranch(t *testing.T) {
	exec := newGitWorkspace(t)
	result, err := exec.Execute("git_branch", nil)
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	branches := result["branches"].([]string)
	if len(branches) == 0 {
		t.Fatalf("应当至少有一个分支：%+v", result)
	}
	if result["current"] == "" {
		t.Fatalf("应当识别当前分支：%+v", result)
	}
	if !containsString(branches, result["current"].(string)) {
		t.Fatalf("当前分支应当在列表里：%+v", result)
	}
}

func TestGitToolsRejectNonRepo(t *testing.T) {
	// 工作区不是 git 仓库：所有 git 工具都必须给出明确错误而不是崩。
	exec := newTestWorkspace(t)
	for _, tool := range []string{"git_status", "git_diff", "git_log", "git_branch"} {
		result, err := exec.Execute(tool, nil)
		if err != nil {
			t.Fatalf("%s 不该抛 Go 错误：%v", tool, err)
		}
		if result["error"] == nil {
			t.Fatalf("%s 在非仓库目录应当报错：%+v", tool, result)
		}
		if !strings.Contains(result["error"].(string), "git repository") {
			t.Fatalf("%s 错误文案不对：%v", tool, result["error"])
		}
	}
}

func TestGitRejectsNestedRepoRoot(t *testing.T) {
	// 工作区是仓库的子目录：必须拒绝，否则工具会在错误的根上操作。
	exec := newGitWorkspace(t)
	sub := filepath.Join(exec.Root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	nested := mustExecutor(t, sub)
	result, err := nested.Execute("git_status", nil)
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["error"] == nil || !strings.Contains(result["error"].(string), "does not match workspace") {
		t.Fatalf("子目录应当被拒：%+v", result)
	}
}

func TestBoolArg(t *testing.T) {
	args := map[string]any{"yes": true, "no": false, "text": "true"}
	if !boolArg(args, "yes", false) {
		t.Fatal("true 解析失败")
	}
	if boolArg(args, "no", true) {
		t.Fatal("false 解析失败")
	}
	if boolArg(args, "text", false) {
		t.Fatal("字符串不该被当成布尔")
	}
	if !boolArg(args, "missing", true) {
		t.Fatal("缺失应当回落")
	}
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}
