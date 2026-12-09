package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerificationConstants(t *testing.T) {
	// 与 verification.py:14-16 一致
	if VerifyConfigPath != ".chiron/verify.json" {
		t.Fatalf("路径不对：%q", VerifyConfigPath)
	}
	if MaxVerifyConfigBytes != 65536 {
		t.Fatalf("上限应为 64KB，实际 %d", MaxVerifyConfigBytes)
	}
	if MaxVerifyConfigCommands != 50 {
		t.Fatalf("命令数上限应为 50，实际 %d", MaxVerifyConfigCommands)
	}
}

// ---------- 命令分类 ----------

func TestClassifyVerificationCommand(t *testing.T) {
	cases := map[string]string{
		// test
		"pytest":        VerifyKindTest,
		"go test ./...": VerifyKindTest,
		"npm test":      VerifyKindTest,
		"npm run test":  VerifyKindTest,
		"pnpm test":     VerifyKindTest,
		"yarn test":     VerifyKindTest,
		"bun test":      VerifyKindTest,
		"vitest":        VerifyKindTest,
		"jest":          VerifyKindTest,
		"mocha":         VerifyKindTest,
		"cargo test":    VerifyKindTest,
		"mvn test":      VerifyKindTest,
		"make test":     VerifyKindTest,
		"make check":    VerifyKindTest,
		// typecheck
		"tsc --noEmit": VerifyKindTypecheck,
		"vue-tsc":      VerifyKindTypecheck,
		"mypy src":     VerifyKindTypecheck,
		"pyright":      VerifyKindTypecheck,
		"go vet ./...": VerifyKindTypecheck,
		"dart analyze": VerifyKindTypecheck,
		// lint
		"eslint .":          VerifyKindLint,
		"ruff check .":      VerifyKindLint,
		"golangci-lint run": VerifyKindLint,
		"flake8":            VerifyKindLint,
		"pylint src":        VerifyKindLint,
		"gofmt -l .":        VerifyKindLint,
		// build
		"go build ./...": VerifyKindBuild,
		"npm run build":  VerifyKindBuild,
		"cargo build":    VerifyKindBuild,
		"make build":     VerifyKindBuild,
		"mvn package":    VerifyKindBuild,
		"gradle build":   VerifyKindBuild,
	}

	for command, want := range cases {
		if got := ClassifyVerificationCommand(command); got != want {
			t.Errorf("%q 应为 %q，实际 %q", command, want, got)
		}
	}
}

// 非验证命令返回空。
func TestClassifyVerificationCommandNonVerify(t *testing.T) {
	nonVerify := []string{
		"",
		"ls",
		"cat file.txt",
		"git status",
		"rm -rf node_modules",
		"echo hello",
		"node script.js",
	}

	for _, command := range nonVerify {
		if got := ClassifyVerificationCommand(command); got != "" {
			t.Errorf("%q 不该分类，实际 %q", command, got)
		}
	}
}

// 大小写不敏感。
func TestClassifyCaseInsensitive(t *testing.T) {
	cases := map[string]string{
		"PYTEST":        VerifyKindTest,
		"Go Test ./...": VerifyKindTest,
		"ESLINT .":      VerifyKindLint,
		"Cargo Build":   VerifyKindBuild,
	}
	for command, want := range cases {
		if got := ClassifyVerificationCommand(command); got != want {
			t.Errorf("%q 应为 %q，实际 %q", command, want, got)
		}
	}
}

// 顺序：test 优先于 build（比如 `npm run test && npm run build`）。
func TestClassifyOrder(t *testing.T) {
	if got := ClassifyVerificationCommand("npm run test"); got != VerifyKindTest {
		t.Fatalf("应优先识别 test，实际 %q", got)
	}
}

// ---------- 命令提取 ----------

func TestCommandOf(t *testing.T) {
	// map 形态
	if got := CommandOf(map[string]any{"command": "go test"}); got != "go test" {
		t.Fatalf("map 应提取：%q", got)
	}

	// JSON 字符串形态
	if got := CommandOf(`{"command":"go test"}`); got != "go test" {
		t.Fatalf("JSON 应提取：%q", got)
	}

	// 坏 JSON
	if got := CommandOf("not json"); got != "" {
		t.Fatalf("坏 JSON 应返回空：%q", got)
	}

	// 非对象 JSON
	if got := CommandOf(`[1,2]`); got != "" {
		t.Fatalf("数组应返回空：%q", got)
	}

	// 其他类型
	if got := CommandOf(42); got != "" {
		t.Fatalf("数字应返回空：%q", got)
	}
	if got := CommandOf(nil); got != "" {
		t.Fatalf("nil 应返回空：%q", got)
	}

	// 没有 command 键
	if got := CommandOf(map[string]any{"other": "x"}); got != "" {
		t.Fatalf("无 command 键应返回空：%q", got)
	}
}

// ---------- 命令归一化 ----------

// **反复剥掉 `cd xxx && ` 前缀**。
func TestNormalizeVerifyCommand(t *testing.T) {
	cases := map[string]string{
		"go test ./...":           "go test ./...",
		"cd sub && go test ./...": "go test ./...",
		"cd a && cd b && go test": "go test",
		"  go   test   ./...  ":   "go test ./...",
		"":                        "",
	}

	for input, want := range cases {
		if got := NormalizeVerifyCommand(input); got != want {
			t.Errorf("NormalizeVerifyCommand(%q) = %q，期望 %q", input, got, want)
		}
	}
}

// 不剥不带 && 的 cd。
func TestNormalizeKeepsPlainCd(t *testing.T) {
	got := NormalizeVerifyCommand("cd sub")
	if got != "cd sub" {
		t.Fatalf("不该剥掉纯 cd：%q", got)
	}
}

// ---------- 配置匹配 ----------

// 匹配规则是前缀匹配：加了参数也算匹配。
func TestCommandMatchesConfig(t *testing.T) {
	configured := []string{"go test ./...", "npm run build"}

	// 完全相同
	if got := CommandMatchesConfig("go test ./...", configured); got != "go test ./..." {
		t.Fatalf("应匹配：%q", got)
	}

	// 加了参数
	if got := CommandMatchesConfig("go test ./... -count=1", configured); got != "go test ./..." {
		t.Fatalf("前缀应匹配：%q", got)
	}

	// 带 cd 前缀
	if got := CommandMatchesConfig("cd sub && go test ./...", configured); got != "go test ./..." {
		t.Fatalf("剥 cd 后应匹配：%q", got)
	}

	// 不匹配
	if got := CommandMatchesConfig("go build ./...", configured); got != "" {
		t.Fatalf("不该匹配：%q", got)
	}

	// 只匹配前缀而不是任意子串
	if got := CommandMatchesConfig("xx go test ./...", configured); got != "" {
		t.Fatalf("不该匹配非前缀：%q", got)
	}
}

func TestCommandMatchesConfigEmpty(t *testing.T) {
	if got := CommandMatchesConfig("", []string{"go test"}); got != "" {
		t.Fatalf("空命令应不匹配：%q", got)
	}
	if got := CommandMatchesConfig("go test", nil); got != "" {
		t.Fatalf("空配置应不匹配：%q", got)
	}
	// 配置项为空
	if got := CommandMatchesConfig("go test", []string{"", "  "}); got != "" {
		t.Fatalf("空配置项应跳过：%q", got)
	}
}

// ---------- 配置加载 ----------

func TestLoadVerifyConfig(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".chiron")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("准备失败：%v", err)
	}

	content := `{"commands":["go test ./...","go vet ./..."]}`
	if err := os.WriteFile(filepath.Join(dir, "verify.json"), []byte(content), 0o600); err != nil {
		t.Fatalf("准备失败：%v", err)
	}

	commands := LoadVerifyConfig(root)
	if len(commands) != 2 {
		t.Fatalf("应读到 2 条：%v", commands)
	}
	if commands[0] != "go test ./..." {
		t.Fatalf("第一条不对：%q", commands[0])
	}
}

// 文件不存在返回空。
func TestLoadVerifyConfigMissing(t *testing.T) {
	root := t.TempDir()
	if commands := LoadVerifyConfig(root); len(commands) != 0 {
		t.Fatalf("应返回空：%v", commands)
	}
}

// 空根返回空。
func TestLoadVerifyConfigEmptyRoot(t *testing.T) {
	if commands := LoadVerifyConfig(""); len(commands) != 0 {
		t.Fatalf("应返回空：%v", commands)
	}
}

// 坏 JSON 返回空。
func TestLoadVerifyConfigCorrupt(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".chiron")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, "verify.json"), []byte("not json"), 0o600)

	if commands := LoadVerifyConfig(root); len(commands) != 0 {
		t.Fatalf("应返回空：%v", commands)
	}
}

// commands 不是数组返回空。
func TestLoadVerifyConfigWrongShape(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".chiron")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, "verify.json"), []byte(`{"commands":"go test"}`), 0o600)

	if commands := LoadVerifyConfig(root); len(commands) != 0 {
		t.Fatalf("应返回空：%v", commands)
	}
}

// 去重且过滤非字符串。
func TestLoadVerifyConfigDedup(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".chiron")
	_ = os.MkdirAll(dir, 0o700)

	content := `{"commands":["go test","go test","  go vet  ",42,""]}`
	_ = os.WriteFile(filepath.Join(dir, "verify.json"), []byte(content), 0o600)

	commands := LoadVerifyConfig(root)
	if len(commands) != 2 {
		t.Fatalf("应去重后 2 条：%v", commands)
	}
	if commands[0] != "go test" || commands[1] != "go vet" {
		t.Fatalf("内容不对：%v", commands)
	}
}

// **路径逃逸要拒绝**：符号链接指到外面就不读。
func TestLoadVerifyConfigSymlinkEscape(t *testing.T) {
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.json")
	_ = os.WriteFile(outsideFile, []byte(`{"commands":["evil"]}`), 0o600)

	root := t.TempDir()
	dir := filepath.Join(root, ".chiron")
	_ = os.MkdirAll(dir, 0o700)

	// 把 verify.json 做成指向外面的符号链接
	if err := os.Symlink(outsideFile, filepath.Join(dir, "verify.json")); err != nil {
		t.Skip("当前环境不支持符号链接")
	}

	if commands := LoadVerifyConfig(root); len(commands) != 0 {
		t.Fatalf("不该读到外部文件：%v", commands)
	}
}

// ---------- 追踪器 ----------

// **未真正执行的调用不算**。
func TestNoteExecutionNotExecuted(t *testing.T) {
	tracker := NewVerificationTracker(nil)

	// 被拒绝的写操作
	tracker.NoteExecution("write_file", nil, nil, false)
	if tracker.WroteFiles {
		t.Fatal("未执行不该标记写了文件")
	}

	// 被拒绝的验证命令
	tracker.NoteExecution("shell_exec",
		map[string]any{"command": "go test"},
		map[string]any{"exit_code": 0}, false)
	if len(tracker.Records) != 0 {
		t.Fatal("未执行不该记录")
	}
}

// 写类工具标记写了文件。
func TestNoteExecutionWriteTools(t *testing.T) {
	for _, name := range []string{"write_file", "edit_file", "delete_file"} {
		tracker := NewVerificationTracker(nil)
		tracker.NoteExecution(name, nil, nil, true)
		if !tracker.WroteFiles {
			t.Errorf("%q 应标记写了文件", name)
		}
	}
}

// 只读工具不算写。
func TestNoteExecutionReadTool(t *testing.T) {
	tracker := NewVerificationTracker(nil)
	tracker.NoteExecution("read_file", nil, nil, true)
	if tracker.WroteFiles {
		t.Fatal("read_file 不该标记写了文件")
	}
}

// 只有 shell_exec 才可能是验证。
func TestNoteExecutionNonShell(t *testing.T) {
	tracker := NewVerificationTracker(nil)
	tracker.NoteExecution("git_status",
		map[string]any{"command": "go test"},
		map[string]any{"exit_code": 0}, true)

	if len(tracker.Records) != 0 {
		t.Fatal("非 shell_exec 不该记录")
	}
}

// result 不是 map 时跳过。
func TestNoteExecutionBadResult(t *testing.T) {
	tracker := NewVerificationTracker(nil)
	tracker.NoteExecution("shell_exec",
		map[string]any{"command": "go test"}, "not a map", true)

	if len(tracker.Records) != 0 {
		t.Fatal("坏 result 不该记录")
	}
}

// **exit_code 必须是 int 而不是 bool**：Python 的 True 是 int 子类。
func TestNoteExecutionRejectsBoolExitCode(t *testing.T) {
	tracker := NewVerificationTracker(nil)
	tracker.NoteExecution("shell_exec",
		map[string]any{"command": "go test"},
		map[string]any{"exit_code": true}, true)

	if len(tracker.Records) != 0 {
		t.Fatal("bool 不该被当成 exit_code")
	}
}

func TestNoteExecutionRecordsVerification(t *testing.T) {
	tracker := NewVerificationTracker(nil)

	// 成功的测试
	tracker.NoteExecution("shell_exec",
		map[string]any{"command": "go test ./..."},
		map[string]any{"exit_code": 0}, true)

	if len(tracker.Records) != 1 {
		t.Fatalf("应记录 1 条：%v", tracker.Records)
	}
	if tracker.Records[0].Kind != VerifyKindTest {
		t.Fatalf("类别不对：%q", tracker.Records[0].Kind)
	}
	if !tracker.Records[0].Passed {
		t.Fatal("exit 0 应算通过")
	}
}

// 非验证命令不记录。
func TestNoteExecutionIgnoresNonVerify(t *testing.T) {
	tracker := NewVerificationTracker(nil)
	tracker.NoteExecution("shell_exec",
		map[string]any{"command": "ls -la"},
		map[string]any{"exit_code": 0}, true)

	if len(tracker.Records) != 0 {
		t.Fatal("非验证命令不该记录")
	}
}

// 有配置时只认配置里的命令。
func TestNoteExecutionWithConfig(t *testing.T) {
	tracker := NewVerificationTracker([]string{"go test ./..."})

	// 配置内的命令
	tracker.NoteExecution("shell_exec",
		map[string]any{"command": "go test ./..."},
		map[string]any{"exit_code": 0}, true)
	if len(tracker.Records) != 1 {
		t.Fatalf("应记录：%v", tracker.Records)
	}

	// 配置外的验证命令
	tracker.NoteExecution("shell_exec",
		map[string]any{"command": "npm test"},
		map[string]any{"exit_code": 0}, true)
	if len(tracker.Records) != 1 {
		t.Fatalf("配置外的不该记录：%v", tracker.Records)
	}
}

// 配置里的自定义命令（不匹配四类模式）标为 custom。
func TestNoteExecutionCustomKind(t *testing.T) {
	tracker := NewVerificationTracker([]string{"./scripts/check.sh"})

	tracker.NoteExecution("shell_exec",
		map[string]any{"command": "./scripts/check.sh"},
		map[string]any{"exit_code": 0}, true)

	if len(tracker.Records) != 1 {
		t.Fatalf("应记录：%v", tracker.Records)
	}
	if tracker.Records[0].Kind != VerifyKindCustom {
		t.Fatalf("应标为 custom，实际 %q", tracker.Records[0].Kind)
	}
}

// ---------- 摘要 ----------

// **`unverified` 是最重要的状态**：改了文件但没跑任何检查。
func TestSummaryUnverified(t *testing.T) {
	tracker := NewVerificationTracker(nil)
	tracker.NoteExecution("write_file", nil, nil, true)

	summary := tracker.Summary()
	if summary.Status != VerifyStatusUnverified {
		t.Fatalf("应为 unverified，实际 %q", summary.Status)
	}
	if !summary.WroteFiles {
		t.Fatal("应标记写了文件")
	}
	if summary.Source != "heuristic" {
		t.Fatalf("source 不对：%q", summary.Source)
	}
}

func TestSummaryNotNeeded(t *testing.T) {
	tracker := NewVerificationTracker(nil)
	tracker.NoteExecution("read_file", nil, nil, true)

	summary := tracker.Summary()
	if summary.Status != VerifyStatusNotNeeded {
		t.Fatalf("应为 not-needed，实际 %q", summary.Status)
	}
}

func TestSummaryPassed(t *testing.T) {
	tracker := NewVerificationTracker(nil)
	tracker.NoteExecution("write_file", nil, nil, true)
	tracker.NoteExecution("shell_exec",
		map[string]any{"command": "go test ./..."},
		map[string]any{"exit_code": 0}, true)

	summary := tracker.Summary()
	if summary.Status != VerifyStatusPassed {
		t.Fatalf("应为 passed，实际 %q", summary.Status)
	}
	if summary.Kind != VerifyKindTest {
		t.Fatalf("kind 不对：%q", summary.Kind)
	}
	if summary.ExitCode == nil || *summary.ExitCode != 0 {
		t.Fatalf("exit_code 不对：%v", summary.ExitCode)
	}
}

// **取第一条失败而不是最后一条**：先失败的更接近根因。
func TestSummaryTakesFirstFailure(t *testing.T) {
	tracker := NewVerificationTracker(nil)

	// 第一条失败
	tracker.NoteExecution("shell_exec",
		map[string]any{"command": "go build ./..."},
		map[string]any{"exit_code": 2}, true)
	// 第二条通过
	tracker.NoteExecution("shell_exec",
		map[string]any{"command": "go test ./..."},
		map[string]any{"exit_code": 0}, true)

	summary := tracker.Summary()
	if summary.Status != VerifyStatusFailed {
		t.Fatalf("应为 failed，实际 %q", summary.Status)
	}
	// 应是第一条失败的
	if summary.Kind != VerifyKindBuild {
		t.Fatalf("应取第一条失败（build），实际 %q", summary.Kind)
	}
	if summary.ExitCode == nil || *summary.ExitCode != 2 {
		t.Fatalf("exit_code 应是 2：%v", summary.ExitCode)
	}
}

// 全部通过时取最后一条。
func TestSummaryTakesLastWhenAllPassed(t *testing.T) {
	tracker := NewVerificationTracker(nil)

	tracker.NoteExecution("shell_exec",
		map[string]any{"command": "go build ./..."},
		map[string]any{"exit_code": 0}, true)
	tracker.NoteExecution("shell_exec",
		map[string]any{"command": "go test ./..."},
		map[string]any{"exit_code": 0}, true)

	summary := tracker.Summary()
	if summary.Kind != VerifyKindTest {
		t.Fatalf("应取最后一条（test），实际 %q", summary.Kind)
	}
}

// source 反映用的是配置还是启发式。
func TestSummarySource(t *testing.T) {
	heuristic := NewVerificationTracker(nil).Summary()
	if heuristic.Source != "heuristic" {
		t.Fatalf("应为 heuristic：%q", heuristic.Source)
	}

	config := NewVerificationTracker([]string{"go test"}).Summary()
	if config.Source != "config" {
		t.Fatalf("应为 config：%q", config.Source)
	}
}

// ---------- 返工判断 ----------

// **只在写了文件时才有意义**：没改东西就没什么要修的。
func TestNeedsRevision(t *testing.T) {
	// 没写文件 + 没验证 → 不需要返工
	tracker := NewVerificationTracker(nil)
	if tracker.NeedsRevision() {
		t.Fatal("没写文件不该返工")
	}

	// 写了文件 + 未验证 → 需要返工
	tracker.NoteExecution("write_file", nil, nil, true)
	if !tracker.NeedsRevision() {
		t.Fatal("写了文件未验证应返工")
	}

	// 写了文件 + 验证失败 → 需要返工
	tracker.NoteExecution("shell_exec",
		map[string]any{"command": "go test"},
		map[string]any{"exit_code": 1}, true)
	if !tracker.NeedsRevision() {
		t.Fatal("验证失败应返工")
	}

	// 写了文件 + 验证通过 → 不需要返工
	passed := NewVerificationTracker(nil)
	passed.NoteExecution("write_file", nil, nil, true)
	passed.NoteExecution("shell_exec",
		map[string]any{"command": "go test"},
		map[string]any{"exit_code": 0}, true)
	if passed.NeedsRevision() {
		t.Fatal("验证通过不该返工")
	}
}

// ---------- 返工提示 ----------

// 两种情形都要求"不要直接结束"。
func TestRevisionNudge(t *testing.T) {
	// 失败
	exitCode := 2
	failed := VerificationSummary{
		Status:   VerifyStatusFailed,
		Command:  "go build ./...",
		ExitCode: &exitCode,
	}
	nudge := RevisionNudge(failed)

	if !strings.Contains(nudge, "go build ./...") {
		t.Fatalf("应含命令：%q", nudge)
	}
	if !strings.Contains(nudge, "exit 2") {
		t.Fatalf("应含退出码：%q", nudge)
	}
	if !strings.Contains(nudge, "不要直接结束") {
		t.Fatalf("应禁止直接结束：%q", nudge)
	}
	if !strings.Contains(nudge, "剩余风险") {
		t.Fatalf("应要求说明风险：%q", nudge)
	}

	// 未验证
	unverified := VerificationSummary{Status: VerifyStatusUnverified}
	nudge = RevisionNudge(unverified)

	if !strings.Contains(nudge, "未经验证") {
		t.Fatalf("应说明未验证：%q", nudge)
	}
	// unverified 版本没有"不要直接结束"——它给的是行动指引
	// （去跑验证命令），而不是对"提前收尾"的禁止
	if !strings.Contains(nudge, "验证命令") {
		t.Fatalf("应指引去跑验证：%q", nudge)
	}
	if !strings.Contains(nudge, "风险") {
		t.Fatalf("应要求说明风险：%q", nudge)
	}
}

// nil exit code 不该 panic。
func TestRevisionNudgeNilExitCode(t *testing.T) {
	nudge := RevisionNudge(VerificationSummary{Status: VerifyStatusFailed})
	if nudge == "" {
		t.Fatal("不该是空串")
	}
}

// ---------- 事件输出 ----------

func TestVerificationSummaryDict(t *testing.T) {
	exitCode := 0
	summary := VerificationSummary{
		Status:     VerifyStatusPassed,
		Command:    "go test",
		Kind:       VerifyKindTest,
		ExitCode:   &exitCode,
		WroteFiles: true,
		Source:     "heuristic",
	}

	dict := summary.Dict()
	if dict["status"] != VerifyStatusPassed {
		t.Fatalf("status 不对：%v", dict)
	}
	if dict["exit_code"] != 0 {
		t.Fatalf("exit_code 不对：%v", dict)
	}
	if dict["wrote_files"] != true {
		t.Fatalf("wrote_files 不对：%v", dict)
	}
}

// nil exit_code 输出 nil。
func TestVerificationSummaryDictNilExitCode(t *testing.T) {
	summary := VerificationSummary{Status: VerifyStatusUnverified}
	dict := summary.Dict()

	if dict["exit_code"] != nil {
		t.Fatalf("exit_code 应为 nil：%v", dict["exit_code"])
	}
}

// 只有 not-needed 时不发事件。
func TestShouldEmitVerification(t *testing.T) {
	for _, status := range []string{
		VerifyStatusPassed, VerifyStatusFailed, VerifyStatusUnverified,
	} {
		if !ShouldEmitVerification(VerificationSummary{Status: status}) {
			t.Errorf("%q 应发事件", status)
		}
	}
	if ShouldEmitVerification(VerificationSummary{Status: VerifyStatusNotNeeded}) {
		t.Fatal("not-needed 不该发事件")
	}
}

// ---------- 严格整数转换 ----------

func TestToIntStrict(t *testing.T) {
	cases := []struct {
		value  any
		want   int
		wantOK bool
	}{
		{0, 0, true},
		{1, 1, true},
		{int64(2), 2, true},
		{float64(3), 3, true},
		{"4", 0, false},  // 字符串不认
		{true, 0, false}, // **bool 不认**
		{false, 0, false},
		{nil, 0, false},
	}

	for _, c := range cases {
		got, ok := toIntStrict(c.value)
		if ok != c.wantOK {
			t.Errorf("%v：ok 应为 %v，实际 %v", c.value, c.wantOK, ok)
		}
		if ok && got != c.want {
			t.Errorf("%v：应为 %d，实际 %d", c.value, c.want, got)
		}
	}
}
