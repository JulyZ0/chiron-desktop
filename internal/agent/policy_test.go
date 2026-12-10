package agent

import (
	"strings"
	"testing"
)

func TestPolicyLevels(t *testing.T) {
	// 与 tool_policy.py:8-11 一致
	for _, level := range []string{"read", "write", "delete", "external"} {
		if !IsValidToolLevel(level) {
			t.Errorf("%q 应合法", level)
		}
	}
	if IsValidToolLevel("bogus") || IsValidToolLevel("") {
		t.Fatal("非法等级不该通过")
	}
}

// ---------- 静态等级 ----------

func TestDeclaredLevel(t *testing.T) {
	cases := map[string]string{
		// 只读
		"read_file":       LevelRead,
		"glob_files":      LevelRead,
		"git_status":      LevelRead,
		"memory_search":   LevelRead,
		"job_output":      LevelRead,
		"lsp_diagnostics": LevelRead,
		// 写
		"write_file": LevelWrite,
		"edit_file":  LevelWrite,
		"git_commit": LevelWrite,
		"subagent":   LevelWrite,
		// 删
		"delete_file": LevelDelete,
		"kb_delete":   LevelDelete,
		"forget":      LevelDelete,
		// 外部
		"web_fetch":     LevelExternal,
		"web_search":    LevelExternal,
		"skill_install": LevelExternal,
	}

	for name, want := range cases {
		if got := DeclaredLevel(name); got != want {
			t.Errorf("%q 应为 %q，实际 %q", name, want, got)
		}
	}
}

// 前缀规则：mcp_ 这类动态注册的工具不需要逐个登记。
func TestDeclaredLevelPrefixes(t *testing.T) {
	cases := map[string]string{
		"browser_navigate": LevelExternal,
		"browser_click":    LevelExternal,
		"computer_use":     LevelExternal,
		"web_custom":       LevelExternal,
		"mcp_github":       LevelExternal,
		"mcp_filesystem":   LevelExternal,
	}

	for name, want := range cases {
		if got := DeclaredLevel(name); got != want {
			t.Errorf("%q 应为 %q，实际 %q", name, want, got)
		}
	}
}

// **未知工具默认 write**：给 read 会让它绕过确认。
func TestDeclaredLevelDefault(t *testing.T) {
	for _, name := range []string{"unknown_tool", "something_new", "x"} {
		if got := DeclaredLevel(name); got != LevelWrite {
			t.Errorf("%q 应默认 write，实际 %q", name, got)
		}
	}
}

// ---------- 命令类工具 ----------

// **任意代码执行没有安全子集**。
func TestToolLevelCodeExecution(t *testing.T) {
	for _, name := range []string{"execute_python", "run_code"} {
		// 即使是空代码
		if got := ToolLevel(name, map[string]any{}); got != LevelDelete {
			t.Errorf("%q 应永远 delete，实际 %q", name, got)
		}
		// 即使是看起来无害的代码
		if got := ToolLevel(name, map[string]any{"code": "print(1)"}); got != LevelDelete {
			t.Errorf("%q 应永远 delete，实际 %q", name, got)
		}
	}
}

// 安全简单命令降到 write（不是 read：它仍然执行了程序）。
func TestToolLevelSafeCommand(t *testing.T) {
	safe := []string{
		"ls",
		"ls -la",
		"cat file.txt",
		"pwd",
		"whoami",
		"git status",
		"git log",
		"python --version",
	}

	for _, command := range safe {
		got := ToolLevel("shell_exec", map[string]any{"command": command})
		if got != LevelWrite {
			t.Errorf("%q 应为 write，实际 %q", command, got)
		}
	}
}

// 其余命令落到 delete：宁可多问一句。
func TestToolLevelDangerousCommand(t *testing.T) {
	dangerous := []string{
		"rm -rf /",
		"ls | grep x",  // 管道
		"ls && rm x",   // 操作符
		"ls > out.txt", // 重定向
		"FOO=bar ls",   // 赋值
		"ls; rm x",     // 分隔符
		"ls &",         // 后台
	}

	for _, command := range dangerous {
		got := ToolLevel("shell_exec", map[string]any{"command": command})
		if got != LevelDelete {
			t.Errorf("%q 应为 delete，实际 %q", command, got)
		}
	}
}

// 内联代码一律 delete。
func TestToolLevelInlineCode(t *testing.T) {
	inline := []string{
		`bash -c "rm -rf /"`,
		`sh -c "anything"`,
		`python -c "print(1)"`,
	}

	for _, command := range inline {
		got := ToolLevel("shell_exec", map[string]any{"command": command})
		if got != LevelDelete {
			t.Errorf("%q 应为 delete，实际 %q", command, got)
		}
	}
}

// 空命令落到 delete。
func TestToolLevelEmptyCommand(t *testing.T) {
	if got := ToolLevel("shell_exec", map[string]any{}); got != LevelDelete {
		t.Fatalf("空命令应为 delete，实际 %q", got)
	}
	if got := ToolLevel("shell_exec", nil); got != LevelDelete {
		t.Fatalf("nil 参数应为 delete，实际 %q", got)
	}
}

// 非命令类工具保持静态等级。
func TestToolLevelNonCommand(t *testing.T) {
	if got := ToolLevel("read_file", map[string]any{"path": "a"}); got != LevelRead {
		t.Fatalf("应为 read，实际 %q", got)
	}
	if got := ToolLevel("write_file", map[string]any{"path": "a"}); got != LevelWrite {
		t.Fatalf("应为 write，实际 %q", got)
	}
}

// ---------- 命令文本提取 ----------

func TestCommandText(t *testing.T) {
	// 各个键都认
	for _, key := range commandArgKeys {
		got := CommandText(map[string]any{key: "ls"})
		if got != "ls" {
			t.Errorf("%q 键应被识别，实际 %q", key, got)
		}
	}

	// 空值跳过
	if got := CommandText(map[string]any{"command": "  "}); got != "" {
		t.Fatalf("空白应返回空：%q", got)
	}

	// nil
	if got := CommandText(nil); got != "" {
		t.Fatalf("nil 应返回空：%q", got)
	}
}

// ---------- 安全命令判定 ----------

func TestIsSafeSimpleShellCommand(t *testing.T) {
	safe := []string{
		"ls",
		"cat file.txt",
		"git status",
		"git log",
		"git diff",
		"git show",
		"go version",
		"node --version",
	}
	for _, command := range safe {
		if !IsSafeSimpleShellCommand(command, "posix") {
			t.Errorf("%q 应是安全命令", command)
		}
	}
}

// **任何一条不满足就返回 false**。
func TestIsSafeSimpleShellCommandRejects(t *testing.T) {
	unsafe := []string{
		"",                         // 空
		"ls | grep x",              // 管道
		"ls && rm x",               // 操作符
		"ls > out",                 // 重定向
		"FOO=1 ls",                 // 赋值
		"./ls",                     // 路径可执行文件
		"/usr/bin/ls",              // 绝对路径
		"C:\\Windows\\ls.exe",      // Windows 路径
		"rm -rf /",                 // 不在安全名单
		"git push",                 // 不是只读子命令
		"git status --short extra", // git 参数太多
		"python script.py",         // 不是版本查询
		"cat ../../etc/passwd",     // 路径逃逸
	}

	for _, command := range unsafe {
		if IsSafeSimpleShellCommand(command, "posix") {
			t.Errorf("%q 不该被判定为安全", command)
		}
	}
}

// ---------- 确认规则 ----------

// yolo → 永不确认。
func TestRequiresConfirmationYolo(t *testing.T) {
	for _, level := range ValidToolLevels {
		if RequiresConfirmation(level, SessionModeYolo) {
			t.Errorf("%q 在 yolo 下不该确认", level)
		}
	}
}

// ask → write/delete/external 都确认，read 不确认。
func TestRequiresConfirmationAsk(t *testing.T) {
	if RequiresConfirmation(LevelRead, SessionModeAsk) {
		t.Fatal("read 不该确认")
	}
	for _, level := range []string{LevelWrite, LevelDelete, LevelExternal} {
		if !RequiresConfirmation(level, SessionModeAsk) {
			t.Errorf("%q 应确认", level)
		}
	}
}

// auto → 只确认 delete/external。
func TestRequiresConfirmationAuto(t *testing.T) {
	for _, level := range []string{LevelRead, LevelWrite} {
		if RequiresConfirmation(level, SessionModeAuto) {
			t.Errorf("%q 不该确认", level)
		}
	}
	for _, level := range []string{LevelDelete, LevelExternal} {
		if !RequiresConfirmation(level, SessionModeAuto) {
			t.Errorf("%q 应确认", level)
		}
	}
}

// 未知模式按 auto 处理（比 ask 宽松，比 yolo 严格）。
func TestRequiresConfirmationUnknownMode(t *testing.T) {
	if RequiresConfirmation(LevelWrite, "bogus") {
		t.Fatal("未知模式不该确认 write")
	}
	if !RequiresConfirmation(LevelDelete, "bogus") {
		t.Fatal("未知模式应确认 delete")
	}
}

// 只有不可回滚的才要二次确认。
func TestRequiresSecondCheck(t *testing.T) {
	for _, level := range []string{LevelRead, LevelWrite} {
		if RequiresSecondCheck(level) {
			t.Errorf("%q 不该二次确认", level)
		}
	}
	for _, level := range []string{LevelDelete, LevelExternal} {
		if !RequiresSecondCheck(level) {
			t.Errorf("%q 应二次确认", level)
		}
	}
}

// ---------- 路径归一化 ----------

// 两种分隔符不该让同一个路径算不同。
func TestNormalizePath(t *testing.T) {
	cases := map[string]string{
		`a\b\c`: "a/b/c",
		"./a/b": "a/b",
		"././a": "a",
		"a/b/":  "a/b",
		"a":     "a",
		"/":     "/",
		"./":    "",
	}

	for input, want := range cases {
		if got := normalizePath(input); got != want {
			t.Errorf("normalizePath(%q) = %q，期望 %q", input, got, want)
		}
	}
}

// ---------- 参数规范化 ----------

func TestCanonicalArgs(t *testing.T) {
	args := map[string]any{
		"path":    "  ./a/b/  ",
		"content": "  hello  ",
		"count":   42,
	}

	canonical := CanonicalArgs("write_file", args)

	if canonical["path"] != "a/b" {
		t.Fatalf("路径应归一化：%q", canonical["path"])
	}
	if canonical["content"] != "hello" {
		t.Fatalf("普通字符串应去空白：%q", canonical["content"])
	}
	if canonical["count"] != 42 {
		t.Fatalf("非字符串要原样：%v", canonical["count"])
	}

	// nil
	if got := CanonicalArgs("t", nil); len(got) != 0 {
		t.Fatalf("nil 应返回空 map：%v", got)
	}
}

// 各种路径键都要归一化。
func TestCanonicalArgsPathKeys(t *testing.T) {
	for key := range pathArgKeys {
		canonical := CanonicalArgs("tool", map[string]any{key: `a\b`})
		if canonical[key] != "a/b" {
			t.Errorf("%q 键应归一化，实际 %v", key, canonical[key])
		}
	}
}

// ---------- 参数哈希 ----------

// 目的是让「同一个操作的不同写法」得到同一个哈希。
func TestArgsHash(t *testing.T) {
	// 确定性
	first := ArgsHash("write_file", map[string]any{"path": "a.txt", "content": "x"})
	second := ArgsHash("write_file", map[string]any{"path": "a.txt", "content": "x"})
	if first != second {
		t.Fatal("相同输入应得相同哈希")
	}
	// 长度是 32
	if len(first) != 32 {
		t.Fatalf("应为 32 位，实际 %d", len(first))
	}

	// 不同工具不同哈希
	other := ArgsHash("edit_file", map[string]any{"path": "a.txt", "content": "x"})
	if other == first {
		t.Fatal("工具名应参与哈希")
	}

	// 不同参数不同哈希
	changed := ArgsHash("write_file", map[string]any{"path": "b.txt", "content": "x"})
	if changed == first {
		t.Fatal("参数应参与哈希")
	}
}

// 路径的不同写法应得到相同哈希。
func TestArgsHashPathEquivalence(t *testing.T) {
	first := ArgsHash("write_file", map[string]any{"path": "a/b.txt"})
	second := ArgsHash("write_file", map[string]any{"path": `.\a\b.txt`})
	third := ArgsHash("write_file", map[string]any{"path": "a/b.txt/"})

	if first != second || first != third {
		t.Fatalf("等价路径应得同一哈希：%q %q %q", first, second, third)
	}
}

// 键顺序不该影响哈希。
func TestArgsHashKeyOrder(t *testing.T) {
	first := ArgsHash("t", map[string]any{"a": "1", "b": "2"})
	second := ArgsHash("t", map[string]any{"b": "2", "a": "1"})
	if first != second {
		t.Fatal("键顺序不该影响哈希")
	}
}

// ---------- ToolPolicy 实现 ----------

// DefaultToolPolicy 把自由函数包成接口，供 EvaluateTool 注入。
func TestDefaultToolPolicy(t *testing.T) {
	policy := DefaultToolPolicy{}

	if got := policy.ToolLevel("read_file", nil); got != LevelRead {
		t.Fatalf("ToolLevel 不对：%q", got)
	}
	if !policy.IsRead(LevelRead) {
		t.Fatal("IsRead 不对")
	}
	if policy.IsRead(LevelWrite) {
		t.Fatal("write 不该是 read")
	}
	if !policy.RequiresConfirmation(LevelDelete, SessionModeAsk) {
		t.Fatal("RequiresConfirmation 不对")
	}
	if !policy.RequiresSecondCheck(LevelDelete) {
		t.Fatal("RequiresSecondCheck 不对")
	}
}

// **守卫的判定链要能闭合**：DefaultToolPolicy 注入后
// EvaluateTool 能完整走完四道检查。
func TestGuardWithDefaultPolicy(t *testing.T) {
	policy := DefaultToolPolicy{}

	// 只读工具 + 执行阶段 → 放行
	verdict := EvaluateTool("read_file", map[string]any{"path": "a.txt"},
		SessionModeYolo, PlanPhaseExecuting, policy)
	if verdict.Action != VerdictAllow {
		t.Fatalf("应放行：%+v", verdict)
	}
	if verdict.Level != LevelRead {
		t.Fatalf("等级应是 read：%q", verdict.Level)
	}

	// 写工具 + 规划阶段 → 拒绝
	verdict = EvaluateTool("write_file", map[string]any{"path": "a.txt"},
		SessionModeYolo, PlanPhasePlanning, policy)
	if verdict.Action != VerdictBlock {
		t.Fatalf("规划阶段应拒绝：%+v", verdict)
	}

	// 删除工具 + ask 模式 → 要求确认 + 二次确认
	verdict = EvaluateTool("delete_file", map[string]any{"path": "a.txt"},
		SessionModeAsk, PlanPhaseExecuting, policy)
	if verdict.Action != VerdictConfirm {
		t.Fatalf("应要求确认：%+v", verdict)
	}
	if !verdict.SecondCheck {
		t.Fatal("删除应要求二次确认")
	}
	if verdict.Level != LevelDelete {
		t.Fatalf("等级应是 delete：%q", verdict.Level)
	}

	// 危险命令 → delete 等级
	verdict = EvaluateTool("shell_exec", map[string]any{"command": "rm -rf /"},
		SessionModeAuto, PlanPhaseExecuting, policy)
	if verdict.Action != VerdictConfirm {
		t.Fatalf("危险命令应确认：%+v", verdict)
	}
	if verdict.Level != LevelDelete {
		t.Fatalf("等级应是 delete：%q", verdict.Level)
	}

	// 安全命令 → write 等级
	verdict = EvaluateTool("shell_exec", map[string]any{"command": "ls"},
		SessionModeAuto, PlanPhaseExecuting, policy)
	if verdict.Action != VerdictAllow {
		t.Fatalf("安全命令应放行：%+v", verdict)
	}
	if verdict.Level != LevelWrite {
		t.Fatalf("等级应是 write：%q", verdict.Level)
	}
}

// 工具集合的数量与原文一致。
func TestToolSetSizes(t *testing.T) {
	// 数量变化说明策略表被改动，**必须同步更新这里的期望值并说明原因**。
	// 最近一次：语音/视频类工具（speech_to_text、video_analyze、text_to_speech）
	// 随引擎退场移除 → 只读 37→35、写 16→15。见 docs/plans.md。
	if len(readTools) != 35 {
		t.Fatalf("只读工具应有 35 个，实际 %d", len(readTools))
	}
	if len(writeTools) != 15 {
		t.Fatalf("写工具应有 15 个，实际 %d", len(writeTools))
	}
	if len(deleteTools) != 4 {
		t.Fatalf("删除工具应有 4 个，实际 %d", len(deleteTools))
	}
	if len(externalTools) != 3 {
		t.Fatalf("外部工具应有 3 个，实际 %d", len(externalTools))
	}
	if len(CommandTools) != 6 {
		t.Fatalf("命令工具应有 6 个，实际 %d", len(CommandTools))
	}
	if len(safeSimpleExecutables) != 12 {
		t.Fatalf("安全可执行文件应有 12 个，实际 %d", len(safeSimpleExecutables))
	}
}

// 四组工具名不该重叠。
func TestToolSetsDisjoint(t *testing.T) {
	groups := map[string]map[string]struct{}{
		"read":     readTools,
		"write":    writeTools,
		"delete":   deleteTools,
		"external": externalTools,
	}

	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}

	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			for tool := range groups[names[i]] {
				if _, overlap := groups[names[j]][tool]; overlap {
					t.Errorf("%q 同时出现在 %s 与 %s",
						tool, names[i], names[j])
				}
			}
		}
	}
}

// 内联代码标志识别。
func TestIsInlineCodeFlag(t *testing.T) {
	flags := []string{"-c", "-e", "--eval", "--execute", "-Command", "-EncodedCommand", "-c=x"}
	for _, flag := range flags {
		if !isInlineCodeFlag(flag) {
			t.Errorf("%q 应识别为内联代码标志", flag)
		}
	}

	notFlags := []string{"-l", "--help", "-v", "file.txt", ""}
	for _, arg := range notFlags {
		if isInlineCodeFlag(arg) {
			t.Errorf("%q 不该识别为内联代码标志", arg)
		}
	}
}

// 一个易被误判的例子：命令行里含 -c 但不是内联代码。
func TestInlineCodeFalsePositive(t *testing.T) {
	// `grep -c pattern file` 里的 -c 是计数不是代码
	// 但它仍会被判为含内联代码 —— 这是保守的取舍
	// 记录这个行为：宁可误判为危险
	got := ToolLevel("shell_exec", map[string]any{"command": "grep -c x file.txt"})
	if got != LevelDelete {
		t.Fatalf("应保守判为 delete，实际 %q", got)
	}
}

// shell 方言选择。
func TestShellDialectFor(t *testing.T) {
	// 非 persistent_shell 一律 posix
	if got := shellDialectFor("shell_exec"); got != "posix" {
		t.Fatalf("应为 posix，实际 %q", got)
	}

	// persistent_shell 看平台
	got := shellDialectFor("persistent_shell")
	if got != "posix" && got != "cmd" {
		t.Fatalf("应是 posix 或 cmd，实际 %q", got)
	}
}

// 命令含路径逃逸时即使看似安全也拒绝。
func TestSafeCommandRejectsEscape(t *testing.T) {
	if IsSafeSimpleShellCommand("cat ../../../etc/passwd", "posix") {
		t.Fatal("路径逃逸不该判为安全")
	}
	if !strings.Contains("x", "x") {
		t.Fatal("占位")
	}
}
