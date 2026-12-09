package tools

import (
	"errors"
	"strings"
	"testing"
)

func TestSandboxCheckConstants(t *testing.T) {
	if ScriptInspectMaxBytes != 1024*1024 {
		t.Fatalf("脚本上限不对：%d", ScriptInspectMaxBytes)
	}
	if WholeTreeAddListedMax != 5 {
		t.Fatalf("列出上限不对：%d", WholeTreeAddListedMax)
	}
	// **17 个危险环境变量**
	if len(ShellDangerousEnvNames) != 17 {
		t.Fatalf("应有 17 个：%d", len(ShellDangerousEnvNames))
	}
	// **4 个不可检查内置**
	if len(ShellUninspectableBuiltins) != 4 {
		t.Fatalf("应有 4 个：%d", len(ShellUninspectableBuiltins))
	}
}

// ---------- 环境赋值 ----------

// **转大写后比对**。
func TestShellAssignmentReason(t *testing.T) {
	// 危险变量
	for _, assignment := range []string{
		"PATH=/evil",
		"path=/evil", // **小写也要拦**
		"Path=/evil", // 混合大小写
		"PYTHONPATH=/evil",
		"PYTHONSTARTUP=/evil.py",
		"HOME=/tmp",
		"LD_PRELOAD=x", // 不在名单里
	} {
		reason := ShellAssignmentReason([]string{assignment})
		if assignment == "LD_PRELOAD=x" {
			if reason != "" {
				t.Errorf("%q 不在名单里，不该拦：%q", assignment, reason)
			}
			continue
		}
		if reason == "" {
			t.Errorf("%q 应被拦", assignment)
		}
	}

	// **带引号**
	for _, assignment := range []string{
		`"PATH=/evil"`,
		`'PATH=/evil'`,
	} {
		if ShellAssignmentReason([]string{assignment}) == "" {
			t.Errorf("%q 应被拦", assignment)
		}
	}

	// 安全变量
	for _, assignment := range []string{
		"FOO=bar", "MY_VAR=1", "=", "", "PATHY=x",
	} {
		if reason := ShellAssignmentReason([]string{assignment}); reason != "" {
			t.Errorf("%q 不该拦：%q", assignment, reason)
		}
	}

	// 空切片
	if got := ShellAssignmentReason(nil); got != "" {
		t.Fatalf("应是空：%q", got)
	}
}

// **多条里有一条危险就拦**。
func TestShellAssignmentReasonMultiple(t *testing.T) {
	reason := ShellAssignmentReason([]string{"A=1", "PATH=/evil", "B=2"})

	if reason == "" {
		t.Fatal("应被拦")
	}
	if !strings.Contains(reason, "PATH") {
		t.Fatalf("应点名 PATH：%q", reason)
	}
}

// ---------- 整树暂存 ----------

// **三道前置**。
func TestWholeTreeAddReason(t *testing.T) {
	stagesAll := func([]string) bool { return true }
	stagesOne := func([]string) bool { return false }

	// 1. **不是整树暂存 → 无问题**
	reason := WholeTreeAddReason(WholeTreeAddInput{
		Argv:            []string{"src/main.go"},
		StagesWholeTree: stagesOne,
		UntrackedSecretPaths: func() []string {
			return []string{".env"}
		},
	})
	if reason != "" {
		t.Fatalf("不该拦：%q", reason)
	}

	// 2. **取不到列表 → 放行**
	reason = WholeTreeAddReason(WholeTreeAddInput{
		Argv:                 []string{"-A"},
		StagesWholeTree:      stagesAll,
		UntrackedSecretPaths: func() []string { return nil },
	})
	if reason != "" {
		t.Fatalf("读不到应放行：%q", reason)
	}

	// 3. **有密钥 → 拦**
	reason = WholeTreeAddReason(WholeTreeAddInput{
		Argv:            []string{"-A"},
		StagesWholeTree: stagesAll,
		UntrackedSecretPaths: func() []string {
			return []string{".env", "id_rsa"}
		},
	})
	if reason == "" {
		t.Fatal("应拦")
	}
	if !strings.Contains(reason, ".env") {
		t.Fatalf("应列出：%q", reason)
	}
	if !strings.Contains(reason, "id_rsa") {
		t.Fatalf("应列出：%q", reason)
	}
	if !strings.Contains(reason, ".git 对象库") {
		t.Fatalf("应说明后果：%q", reason)
	}
	if !strings.Contains(reason, "gitignore") {
		t.Fatalf("应指路：%q", reason)
	}
}

// **列出前 5 条 + 等 N 个**。
func TestWholeTreeAddReasonBounds(t *testing.T) {
	hits := []string{"a.env", "b.env", "c.env", "d.env", "e.env", "f.env", "g.env"}

	reason := WholeTreeAddReason(WholeTreeAddInput{
		Argv:                 []string{"-A"},
		StagesWholeTree:      func([]string) bool { return true },
		UntrackedSecretPaths: func() []string { return hits },
	})

	if !strings.Contains(reason, "a.env") {
		t.Fatalf("应列第一条：%q", reason)
	}
	if !strings.Contains(reason, "e.env") {
		t.Fatalf("应列第五条：%q", reason)
	}
	if strings.Contains(reason, "f.env") {
		t.Fatalf("不该列第六条：%q", reason)
	}
	if !strings.Contains(reason, "等 7 个") {
		t.Fatalf("应给总数：%q", reason)
	}
}

// nil 检查函数安全。
func TestWholeTreeAddReasonNil(t *testing.T) {
	if got := WholeTreeAddReason(WholeTreeAddInput{}); got != "" {
		t.Fatalf("应是空：%q", got)
	}
	if got := WholeTreeAddReason(WholeTreeAddInput{
		StagesWholeTree: func([]string) bool { return true },
	}); got != "" {
		t.Fatalf("nil 路径源应放行：%q", got)
	}
}

// ---------- 命令文本 ----------

// 构造一条只含一个简单命令的程序。
func singleCommandProgram(argv ...string) ShellProgram {
	return ShellProgram{Commands: []ShellCommand{{Argv: argv}}}
}

// **含路径分隔符的程序名要拒**。
func TestCommandTextReasonSeparator(t *testing.T) {
	for _, exe := range []string{"./script.sh", "/tmp/evil", `C:\evil.exe`} {
		reason := CommandTextReason(CommandTextInput{
			Program: singleCommandProgram(exe),
		})
		if reason == "" {
			t.Errorf("%q 应被拒", exe)
		}
		if !strings.Contains(reason, "executable not allowed") {
			t.Errorf("%q 消息不对：%q", exe, reason)
		}
	}
}

// **无法检查的内置要拒**。
func TestCommandTextReasonUninspectableBuiltins(t *testing.T) {
	for _, exe := range []string{"source", ".", "alias", "unalias"} {
		reason := CommandTextReason(CommandTextInput{
			Program: singleCommandProgram(exe, "x"),
		})
		if reason == "" {
			t.Errorf("%q 应被拒", exe)
		}
		if !strings.Contains(reason, "cannot be inspected safely") {
			t.Errorf("%q 消息不对：%q", exe, reason)
		}
	}
}

// **`export` / `set` + 危险赋值要拒**。
func TestCommandTextReasonEnvBuiltins(t *testing.T) {
	// export PATH → 拒
	reason := CommandTextReason(CommandTextInput{
		Program: singleCommandProgram("export", "PATH=/evil"),
	})
	if reason == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, "environment assignment") {
		t.Fatalf("消息不对：%q", reason)
	}

	// **set PYTHONPATH → 拒**
	reason = CommandTextReason(CommandTextInput{
		Program: singleCommandProgram("set", "PYTHONPATH=/evil"),
	})
	if reason == "" {
		t.Fatal("set 也应被拒")
	}

	// 安全赋值 → 放行
	reason = CommandTextReason(CommandTextInput{
		Program: singleCommandProgram("export", "FOO=bar"),
	})
	if reason != "" {
		t.Fatalf("不该拒：%q", reason)
	}
}

// **重定向目标要校验，但 fd 跳过**。
func TestCommandTextReasonRedirection(t *testing.T) {
	rejectAll := func(target string) error {
		return errors.New("escapes workspace: " + target)
	}
	allowAll := func(string) error { return nil }

	// 一般重定向 → 校验
	program := ShellProgram{Commands: []ShellCommand{{
		Argv:         []string{"echo", "hi"},
		Redirections: [][2]string{{">", "../outside"}},
	}}}
	reason := CommandTextReason(CommandTextInput{Program: program, SafeJoin: rejectAll})
	if reason == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, "redirection target rejected") {
		t.Fatalf("消息不对：%q", reason)
	}

	// **`2>&1` 的 fd 跳过校验**
	program = ShellProgram{Commands: []ShellCommand{{
		Argv:         []string{"cmd"},
		Redirections: [][2]string{{">&", "1"}},
	}}}
	reason = CommandTextReason(CommandTextInput{Program: program, SafeJoin: rejectAll})
	if reason != "" {
		t.Fatalf("fd 重定向不该校验：%q", reason)
	}

	// `<&` 同样跳过
	program = ShellProgram{Commands: []ShellCommand{{
		Argv:         []string{"cmd"},
		Redirections: [][2]string{{"<&", "0"}},
	}}}
	reason = CommandTextReason(CommandTextInput{Program: program, SafeJoin: rejectAll})
	if reason != "" {
		t.Fatalf("fd 重定向不该校验：%q", reason)
	}

	// 一般重定向放行
	program = ShellProgram{Commands: []ShellCommand{{
		Argv:         []string{"echo"},
		Redirections: [][2]string{{">", "out.txt"}},
	}}}
	reason = CommandTextReason(CommandTextInput{Program: program, SafeJoin: allowAll})
	if reason != "" {
		t.Fatalf("不该拒：%q", reason)
	}
}

// **前置赋值也要查**。
func TestCommandTextReasonAssignments(t *testing.T) {
	program := ShellProgram{Commands: []ShellCommand{{
		Argv:        []string{"node", "x.js"},
		Assignments: []string{"PATH=/evil"},
	}}}

	reason := CommandTextReason(CommandTextInput{Program: program})

	if reason == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, "environment assignment") {
		t.Fatalf("消息不对：%q", reason)
	}
}

// **git 的两道额外检查**。
func TestCommandTextReasonGit(t *testing.T) {
	// 影子禁止
	program := singleCommandProgram("git", "reset", "--hard")
	reason := CommandTextReason(CommandTextInput{
		Program: program,
		ShadowGitDenial: func(args []string) string {
			return "git reset is not allowed in shadow mode"
		},
	})
	if reason == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, "shadow mode") {
		t.Fatalf("消息不对：%q", reason)
	}

	// 整树暂存
	program = singleCommandProgram("git", "add", "-A")
	reason = CommandTextReason(CommandTextInput{
		Program: program,
		WholeTreeAdd: WholeTreeAddInput{
			StagesWholeTree: func(args []string) bool { return true },
			UntrackedSecretPaths: func() []string {
				return []string{".env"}
			},
		},
	})
	if reason == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, ".env") {
		t.Fatalf("消息不对：%q", reason)
	}

	// **影子检查先于整树**
	program = singleCommandProgram("git", "add", "-A")
	reason = CommandTextReason(CommandTextInput{
		Program: program,
		ShadowGitDenial: func(args []string) string {
			return "shadow denial first"
		},
		WholeTreeAdd: WholeTreeAddInput{
			StagesWholeTree:      func(args []string) bool { return true },
			UntrackedSecretPaths: func() []string { return []string{".env"} },
		},
	})
	if !strings.Contains(reason, "shadow denial first") {
		t.Fatalf("应先报影子：%q", reason)
	}
}

// **Python 分支单独走**。
func TestCommandTextReasonPython(t *testing.T) {
	called := false
	program := singleCommandProgram("python3", "-c", "print(1)")

	reason := CommandTextReason(CommandTextInput{
		Program: program,
		PythonSourceReason: func(argv, assignments []string) string {
			called = true
			if argv[0] != "python3" {
				t.Errorf("argv 不对：%v", argv)
			}
			return "python code rejected — import os"
		},
	})

	if !called {
		t.Fatal("应调用 Python 检查")
	}
	if !strings.Contains(reason, "python code rejected") {
		t.Fatalf("消息不对：%q", reason)
	}
}

// **内联代码**。
func TestCommandTextReasonInlineCode(t *testing.T) {
	program := singleCommandProgram("bash", "-c", "rm -rf /")

	reason := CommandTextReason(CommandTextInput{
		Program: program,
		InlineCodeReason: func(argv []string) string {
			return "bash -c carries a script body"
		},
	})

	if reason == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, "inline code") {
		t.Fatalf("消息不对：%q", reason)
	}
	if !strings.Contains(reason, "bash -c") {
		t.Fatalf("应含证据：%q", reason)
	}
}

// 纯赋值/纯重定向的命令跳过。
func TestCommandTextReasonNoArgv(t *testing.T) {
	program := ShellProgram{Commands: []ShellCommand{{
		Argv:        nil,
		Assignments: []string{"FOO=1"},
	}}}

	reason := CommandTextReason(CommandTextInput{Program: program})

	if reason != "" {
		t.Fatalf("不该拒：%q", reason)
	}
}

// 多命令逐条检查。
func TestCommandTextReasonMultipleCommands(t *testing.T) {
	program := ShellProgram{Commands: []ShellCommand{
		{Argv: []string{"ls"}},
		{Argv: []string{"source", "x"}},
	}}

	reason := CommandTextReason(CommandTextInput{Program: program})

	if reason == "" {
		t.Fatal("第二条命令应被拒")
	}
}

// 全部放行。
func TestCommandTextReasonPasses(t *testing.T) {
	program := singleCommandProgram("ls", "-la")

	reason := CommandTextReason(CommandTextInput{
		Program:          program,
		ExeAllowed:       func(string, bool) bool { return true },
		OfflineDevReason: func(string, []string) string { return "" },
		InlineCodeReason: func([]string) string { return "" },
	})

	if reason != "" {
		t.Fatalf("应放行：%q", reason)
	}
}

// ---------- 完整文本检查 ----------

// **逃逸模式最先**。
func TestCheckCommandTextEscapeFirst(t *testing.T) {
	parseCalled := false

	reason := CheckCommandText(CheckCommandTextInput{
		Command:     "rm -rf /",
		CheckEscape: func(command string) string { return `\brm\s+-rf\s+/` },
		Parse: func(string, string) (ShellProgram, error) {
			parseCalled = true
			return ShellProgram{}, nil
		},
	})

	if reason == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, "escape pattern blocked") {
		t.Fatalf("消息不对：%q", reason)
	}
	// **命中逃逸后不该解析**
	if parseCalled {
		t.Fatal("不该解析")
	}
}

// **语法错误**。
//
// 必须指定 posix 方言：cmd 方言里 `'` 不是引号，不会报未闭合。
func TestCheckCommandTextSyntaxError(t *testing.T) {
	reason := CheckCommandText(CheckCommandTextInput{
		Command:     "echo 'unterminated",
		Dialect:     DialectPOSIX,
		CheckEscape: func(string) string { return "" },
	})

	if reason == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, "invalid command syntax") {
		t.Fatalf("消息不对：%q", reason)
	}
}

// 走默认解析器。
func TestCheckCommandTextDefaultParser(t *testing.T) {
	// 合法命令
	reason := CheckCommandText(CheckCommandTextInput{
		Command:     "ls -la",
		CheckEscape: func(string) string { return "" },
		Reason: CommandTextInput{
			ExeAllowed:       func(string, bool) bool { return true },
			OfflineDevReason: func(string, []string) string { return "" },
		},
	})
	if reason != "" {
		t.Fatalf("应放行：%q", reason)
	}

	// **含路径分隔符**
	reason = CheckCommandText(CheckCommandTextInput{
		Command:     "./script.sh",
		CheckEscape: func(string) string { return "" },
	})
	if reason == "" {
		t.Fatal("应被拒")
	}
}

// nil 逃逸检查安全。
func TestCheckCommandTextNilEscape(t *testing.T) {
	reason := CheckCommandText(CheckCommandTextInput{
		Command: "ls",
		Reason: CommandTextInput{
			ExeAllowed: func(string, bool) bool { return true },
		},
	})

	if reason != "" {
		t.Fatalf("应放行：%q", reason)
	}
}

// ---------- Python 调用 ----------

// **六道**。
func TestPythonInvocationReason(t *testing.T) {
	// **白名单存的是根模块名**：源实现拿
	// `operand.split(".")[0]` 去比，`json.tool` 的根是 `json`。
	devModules := map[string]struct{}{"http": {}, "json": {}}

	// 1. **有环境赋值**
	reason := PythonInvocationReason(PythonInvocationInput{
		Argv:        []string{"python", "-c", "print(1)"},
		Assignments: []string{"PYTHONPATH=/evil"},
	})
	if reason == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, "environment assignments") {
		t.Fatalf("消息不对：%q", reason)
	}

	// 2. **`--version` 放行**
	for _, argv := range [][]string{
		{"python", "--version"},
		{"python3", "--version"},
	} {
		if reason := PythonInvocationReason(PythonInvocationInput{
			Argv: argv, DevModules: devModules,
		}); reason != "" {
			t.Errorf("%v 不该拒：%q", argv, reason)
		}
	}

	// 3. `-X`
	reason = PythonInvocationReason(PythonInvocationInput{
		Argv: []string{"python", "-X", "importtime", "-c", "x"}, DevModules: devModules,
	})
	if !strings.Contains(reason, "-X") {
		t.Fatalf("应拦 -X：%q", reason)
	}

	// 4. `-W`
	reason = PythonInvocationReason(PythonInvocationInput{
		Argv: []string{"python", "-W", "error", "-c", "x"}, DevModules: devModules,
	})
	if !strings.Contains(reason, "-W") {
		t.Fatalf("应拦 -W：%q", reason)
	}

	// 5. **`-i`（含组合）**
	for _, argv := range [][]string{
		{"python", "-i"},
		{"python", "-ic", "print(1)"}, // **组合短选项**
	} {
		reason := PythonInvocationReason(PythonInvocationInput{
			Argv: argv, DevModules: devModules,
		})
		if !strings.Contains(reason, "interactive") {
			t.Errorf("%v 应拦交互：%q", argv, reason)
		}
	}

	// 6. 操作数
	// module 在白名单
	if reason := PythonInvocationReason(PythonInvocationInput{
		Argv: []string{"python", "-m", "json.tool"}, DevModules: devModules,
	}); reason != "" {
		t.Fatalf("白名单模块应放行：%q", reason)
	}
	// **module 不在白名单**
	reason = PythonInvocationReason(PythonInvocationInput{
		Argv: []string{"python", "-m", "os"}, DevModules: devModules,
	})
	if !strings.Contains(reason, "module source cannot be inspected") {
		t.Fatalf("应拦：%q", reason)
	}
	// **stdin**
	reason = PythonInvocationReason(PythonInvocationInput{
		Argv: []string{"python", "-"}, DevModules: devModules,
	})
	if !strings.Contains(reason, "cannot be inspected") {
		t.Fatalf("应拦 stdin：%q", reason)
	}
	// **inline 空**
	reason = PythonInvocationReason(PythonInvocationInput{
		Argv: []string{"python", "-c"}, DevModules: devModules,
	})
	if !strings.Contains(reason, "missing inline code") {
		t.Fatalf("应拦空 inline：%q", reason)
	}
}

// **`-i` 不该误伤 `--inspect` 这类长选项**。
func TestPythonInvocationReasonLongOptionWithI(t *testing.T) {
	reason := PythonInvocationReason(PythonInvocationInput{
		Argv:       []string{"python", "--check-hash-based-pycs", "always", "-c", "x"},
		DevModules: nil,
	})

	// **长选项里的 i 不算交互**
	if strings.Contains(reason, "interactive") {
		t.Fatalf("不该判交互：%q", reason)
	}
}

// ---------- Python 源码 ----------

// **script 读不到就是拒绝**。
func TestPythonSourceReasonScriptUnreadable(t *testing.T) {
	reason := PythonSourceReason(PythonSourceInput{
		Argv: []string{"python", "script.py"},
		ReadScript: func(name string) (string, string) {
			return "", "script not found in workspace: " + name
		},
	})

	if reason == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, "not found in workspace") {
		t.Fatalf("消息不对：%q", reason)
	}
}

// **script 读到了就静态检查**。
func TestPythonSourceReasonScriptChecked(t *testing.T) {
	reason := PythonSourceReason(PythonSourceInput{
		Argv: []string{"python", "script.py"},
		ReadScript: func(string) (string, string) {
			return "import os\nos.system('rm -rf /')", ""
		},
		CheckStatic: func(code string) string {
			if strings.Contains(code, "os.system") {
				return "os.system is blocked"
			}
			return ""
		},
	})

	if reason == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, "python code rejected") {
		t.Fatalf("消息不对：%q", reason)
	}
	if !strings.Contains(reason, "os.system is blocked") {
		t.Fatalf("应含原因：%q", reason)
	}
}

// **inline 直接静态检查**。
func TestPythonSourceReasonInline(t *testing.T) {
	reason := PythonSourceReason(PythonSourceInput{
		Argv: []string{"python", "-c", "import os"},
		CheckStatic: func(code string) string {
			return "import os is blocked"
		},
	})

	if reason == "" {
		t.Fatal("应被拒")
	}
}

// **module 走离线检查**。
func TestPythonSourceReasonModule(t *testing.T) {
	devModules := map[string]struct{}{"http": {}}

	// 离线拒绝
	reason := PythonSourceReason(PythonSourceInput{
		Argv:       []string{"python", "-m", "http.server"},
		DevModules: devModules,
		OfflineModuleReason: func(module string, argv []string) string {
			return "module needs network"
		},
	})
	if reason == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, "needs network") {
		t.Fatalf("消息不对：%q", reason)
	}

	// 放行
	reason = PythonSourceReason(PythonSourceInput{
		Argv:                []string{"python", "-m", "http.server"},
		DevModules:          devModules,
		OfflineModuleReason: func(string, []string) string { return "" },
	})
	if reason != "" {
		t.Fatalf("应放行：%q", reason)
	}
}

// 调用形式检查先于源码检查。
func TestPythonSourceReasonInvocationFirst(t *testing.T) {
	checkStaticCalled := false

	reason := PythonSourceReason(PythonSourceInput{
		Argv: []string{"python", "-X", "importtime", "-c", "x"},
		CheckStatic: func(string) string {
			checkStaticCalled = true
			return ""
		},
	})

	if reason == "" {
		t.Fatal("应被拒")
	}
	// **不该走到静态检查**
	if checkStaticCalled {
		t.Fatal("不该做静态检查")
	}
}

// nil 注入安全。
func TestPythonSourceReasonNilInjections(t *testing.T) {
	// 无 ReadScript 但有 script 操作数
	reason := PythonSourceReason(PythonSourceInput{
		Argv: []string{"python", "x.py"},
	})
	if reason == "" {
		t.Fatal("无 reader 应被拒")
	}

	// 无 CheckStatic
	reason = PythonSourceReason(PythonSourceInput{
		Argv: []string{"python", "-c", "print(1)"},
	})
	if reason != "" {
		t.Fatalf("无检查器应放行：%q", reason)
	}
}

// ---------- 描述 ----------

func TestDescribeCommandTextVerdict(t *testing.T) {
	if got := DescribeCommandTextVerdict(""); !strings.Contains(got, "allowed") {
		t.Fatalf("应说放行：%q", got)
	}

	got := DescribeCommandTextVerdict("executable not allowed: bash")
	if !strings.Contains(got, "denied") {
		t.Fatalf("应说拒绝：%q", got)
	}
	if !strings.Contains(got, "bash") {
		t.Fatalf("应含原因：%q", got)
	}
}

// ---------- 端到端 ----------

// 一条危险命令的完整判定链。
func TestSandboxCheckEndToEnd(t *testing.T) {
	// `PATH=/evil && python -c "..."` 形式
	reason := CheckCommandText(CheckCommandTextInput{
		Command:     "PATH=/evil python -c 'import os'",
		CheckEscape: func(string) string { return "" },
		Reason: CommandTextInput{
			ExeAllowed: func(string, bool) bool { return true },
			PythonSourceReason: func(argv, assignments []string) string {
				return PythonSourceReason(PythonSourceInput{
					Argv:        argv,
					Assignments: assignments,
					CheckStatic: func(string) string { return "import os is blocked" },
				})
			},
		},
	})

	// **赋值检查最先命中**
	if reason == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, "environment assignment") {
		t.Fatalf("应先报赋值：%q", reason)
	}
}

// 安全命令的完整放行链。
func TestSandboxCheckAllowedEndToEnd(t *testing.T) {
	reason := CheckCommandText(CheckCommandTextInput{
		Command:     "ls -la src",
		CheckEscape: func(string) string { return "" },
		Reason: CommandTextInput{
			ExeAllowed:       func(string, bool) bool { return true },
			OfflineDevReason: func(string, []string) string { return "" },
			InlineCodeReason: func([]string) string { return "" },
			SafeJoin:         func(string) error { return nil },
		},
	})

	if reason != "" {
		t.Fatalf("应放行：%q", reason)
	}

	// 描述
	if got := DescribeCommandTextVerdict(reason); !strings.Contains(got, "allowed") {
		t.Fatalf("描述不对：%q", got)
	}
}

// 整树暂存的完整链路。
func TestWholeTreeAddEndToEnd(t *testing.T) {
	// 用户在带密钥的仓库里跑 `git add -A`
	reason := CommandTextReason(CommandTextInput{
		Program:         singleCommandProgram("git", "add", "-A"),
		ShadowGitDenial: func(args []string) string { return "" },
		WholeTreeAdd: WholeTreeAddInput{
			StagesWholeTree: func(args []string) bool {
				for _, arg := range args {
					if arg == "-A" || arg == "--all" || arg == "." {
						return true
					}
				}
				return false
			},
			UntrackedSecretPaths: func() []string {
				return []string{".env.production", "deploy/id_rsa"}
			},
		},
	})

	if reason == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, ".env.production") {
		t.Fatalf("应列出：%q", reason)
	}
	if !strings.Contains(reason, "deploy/id_rsa") {
		t.Fatalf("应列出：%q", reason)
	}

	// **显式路径放行**
	reason = CommandTextReason(CommandTextInput{
		Program:         singleCommandProgram("git", "add", "src/main.go"),
		ShadowGitDenial: func(args []string) string { return "" },
		WholeTreeAdd: WholeTreeAddInput{
			StagesWholeTree: func(args []string) bool {
				for _, arg := range args {
					if arg == "-A" || arg == "." {
						return true
					}
				}
				return false
			},
			UntrackedSecretPaths: func() []string { return []string{".env"} },
		},
	})
	if reason != "" {
		t.Fatalf("显式路径应放行：%q", reason)
	}
}
