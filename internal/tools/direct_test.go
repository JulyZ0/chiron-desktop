package tools

import (
	"strings"
	"testing"
)

// ---------- 直接执行路径 ----------

func TestParseCommandSimple(t *testing.T) {
	argv, reason := ParseCommand("echo hello")
	if reason != "" {
		t.Fatalf("不该被拒：%s", reason)
	}
	if len(argv) != 2 || argv[0] != "echo" || argv[1] != "hello" {
		t.Fatalf("argv 不对：%v", argv)
	}
}

// 直接执行不接受任何 shell 语法：走 shell 等于绕过逐条命令的白名单。
func TestParseCommandRejectsShellSyntax(t *testing.T) {
	cases := []struct {
		command string
		reason  string
	}{
		{"cat a | grep b", "shell operators"},
		{"a && b", "shell operators"},
		{"a || b", "shell operators"},
		// `;` 是 list 分隔符，不进 operators 列表，所以先命中「命令数不等于 1」
		{"a ; b", "one command"},
		{"sleep 10 &", "shell operators"},
		{"(a; b)", "shell operators"},
	}
	for _, c := range cases {
		argv, reason := ParseCommand(c.command)
		if reason == "" {
			t.Errorf("%q 应被拒", c.command)
			continue
		}
		if argv != nil {
			t.Errorf("%q 被拒时不该返回 argv：%v", c.command, argv)
		}
		if !strings.Contains(reason, c.reason) {
			t.Errorf("%q 的原因应含 %q，实际 %q", c.command, c.reason, reason)
		}
	}
}

// 赋值与重定向在直接执行里没有 shell 来处理。
func TestParseCommandRejectsRedirections(t *testing.T) {
	cases := []string{
		"echo hi > out.txt",
		"echo hi >> out.txt",
		"cmd 2>&1",
		"FOO=bar echo hi",
	}
	for _, command := range cases {
		_, reason := ParseCommand(command)
		if reason == "" {
			t.Errorf("%q 应被拒", command)
			continue
		}
		if !strings.Contains(reason, "assignments or redirections") {
			t.Errorf("%q 的原因不对：%q", command, reason)
		}
	}
}

// 带路径的程序名绕过白名单：白名单按名字匹配，而路径可以指向任何东西。
func TestParseCommandRejectsPathExecutables(t *testing.T) {
	cases := []string{
		"./script.sh",
		"/tmp/evil",
		`C:\evil.exe`,
		"../tool",
	}
	for _, command := range cases {
		_, reason := ParseCommand(command)
		if reason == "" {
			t.Errorf("%q 应被拒", command)
			continue
		}
		if !strings.Contains(reason, "not allowed") {
			t.Errorf("%q 的原因不对：%q", command, reason)
		}
	}
}

func TestParseCommandRejectsNotAllowlisted(t *testing.T) {
	for _, command := range []string{"rm -rf /tmp/x", "curl http://x", "powershell -c x"} {
		_, reason := ParseCommand(command)
		if reason == "" {
			t.Errorf("%q 应被拒", command)
			continue
		}
		if !strings.Contains(reason, "not allowed") {
			t.Errorf("%q 的原因不对：%q", command, reason)
		}
	}
}

func TestParseCommandRejectsSyntaxError(t *testing.T) {
	for _, command := range []string{`echo "unterminated`, "a ;; b", "| a"} {
		_, reason := ParseCommand(command)
		if reason == "" {
			t.Errorf("%q 应被拒（语法错误）", command)
		}
	}
}

// 开发工具的离线检查也要在直接执行路径上生效。
func TestParseCommandOfflineCheck(t *testing.T) {
	// npm 不在基础白名单里，所以先被白名单拒
	_, reason := ParseCommand("npm install lodash")
	if reason == "" {
		t.Fatal("npm 应被拒（不在基础白名单）")
	}
}

func TestParseCommandNormalizesExe(t *testing.T) {
	// 大小写与扩展名都要归一化后才能查白名单
	argv, reason := ParseCommand("ECHO hi")
	if reason != "" {
		t.Fatalf("大写 ECHO 应被接受：%s", reason)
	}
	if argv[0] != "ECHO" {
		t.Fatalf("返回的 argv 应保留原样：%v", argv)
	}
}

// ---------- Python 操作数 ----------

func TestParsePythonOperandScript(t *testing.T) {
	operand := ParsePythonOperand([]string{"script.py"})
	if operand.Kind != OperandScript || operand.Value != "script.py" {
		t.Fatalf("应为脚本：%+v", operand)
	}
}

func TestParsePythonOperandInline(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"-c", "print(1)"}, "print(1)"},
		{[]string{"-cprint(1)"}, "print(1)"},      // 附着形式
		{[]string{"-uc", "print(1)"}, "print(1)"}, // 组合标志
	}
	for _, c := range cases {
		operand := ParsePythonOperand(c.args)
		if operand.Kind != OperandInline {
			t.Errorf("%v 应解析为 inline，实际 %+v", c.args, operand)
			continue
		}
		if operand.Value != c.want {
			t.Errorf("%v 的值应为 %q，实际 %q", c.args, c.want, operand.Value)
		}
	}
}

func TestParsePythonOperandModule(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"-m", "pytest"}, "pytest"},
		{[]string{"-mpytest"}, "pytest"},
		{[]string{"-um", "pytest"}, "pytest"},
	}
	for _, c := range cases {
		operand := ParsePythonOperand(c.args)
		if operand.Kind != OperandModule {
			t.Errorf("%v 应解析为 module，实际 %+v", c.args, operand)
			continue
		}
		if operand.Value != c.want {
			t.Errorf("%v 的值应为 %q，实际 %q", c.args, c.want, operand.Value)
		}
	}
}

func TestParsePythonOperandStdin(t *testing.T) {
	operand := ParsePythonOperand([]string{"-"})
	if operand.Kind != OperandStdin {
		t.Fatalf("应为 stdin：%+v", operand)
	}
}

func TestParsePythonOperandNone(t *testing.T) {
	// 只有选项没有操作数
	for _, args := range [][]string{
		{"--version"},
		{"-V"},
		{},
		{"-u"},
	} {
		operand := ParsePythonOperand(args)
		if operand.Kind != OperandNone {
			t.Errorf("%v 应解析为 none，实际 %+v", args, operand)
		}
	}
}

// 带值的选项要跳过它的值，否则值会被当成脚本路径。
func TestParsePythonOperandSkipsValueOptions(t *testing.T) {
	cases := []struct {
		args []string
		kind OperandKind
		val  string
	}{
		{[]string{"-X", "dev", "script.py"}, OperandScript, "script.py"},
		{[]string{"-W", "ignore", "script.py"}, OperandScript, "script.py"},
		{[]string{"--check-hash-based-pycs", "always", "script.py"}, OperandScript, "script.py"},
	}
	for _, c := range cases {
		operand := ParsePythonOperand(c.args)
		if operand.Kind != c.kind || operand.Value != c.val {
			t.Errorf("%v → %+v，期望 %s/%q", c.args, operand, c.kind, c.val)
		}
	}
}

// `--` 之后全是位置参数。
func TestParsePythonOperandDoubleDash(t *testing.T) {
	operand := ParsePythonOperand([]string{"--", "-weird-name.py"})
	// `-weird-name.py` 以 - 开头，所以不算位置参数
	if operand.Kind != OperandNone {
		t.Fatalf("以 - 开头的不算脚本：%+v", operand)
	}

	operand = ParsePythonOperand([]string{"--", "script.py"})
	if operand.Kind != OperandScript || operand.Value != "script.py" {
		t.Fatalf("-- 之后应作为脚本：%+v", operand)
	}
}

// 组合标志里 c/m 之后的字符就是值。
func TestParsePythonOperandAttachedValue(t *testing.T) {
	// `-c` 后面直接跟代码
	operand := ParsePythonOperand([]string{"-cx=1"})
	if operand.Kind != OperandInline || operand.Value != "x=1" {
		t.Fatalf("附着值不对：%+v", operand)
	}

	// `-m` 后面直接跟模块名
	operand = ParsePythonOperand([]string{"-mpytest"})
	if operand.Kind != OperandModule || operand.Value != "pytest" {
		t.Fatalf("附着模块名不对：%+v", operand)
	}
}

// c/m 在缺值时返回空值而不是报错：让上层决定怎么处理。
func TestParsePythonOperandMissingValue(t *testing.T) {
	operand := ParsePythonOperand([]string{"-c"})
	if operand.Kind != OperandInline || operand.Value != "" {
		t.Fatalf("缺值时应返回空值：%+v", operand)
	}
}

func TestIsExecutableArgv(t *testing.T) {
	if err := IsExecutableArgv([]string{"echo", "hi"}); err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if err := IsExecutableArgv(nil); err == nil {
		t.Fatal("空 argv 应报错")
	}
	if err := IsExecutableArgv([]string{"   "}); err == nil {
		t.Fatal("空白 argv[0] 应报错")
	}
}

// 完整链路：命令解析 → 程序名检查 → Python 操作数。
func TestCommandPipeline(t *testing.T) {
	// 一条合法的 python 命令
	argv, reason := ParseCommand("python script.py")
	if reason != "" {
		t.Fatalf("不该被拒：%s", reason)
	}
	operand := ParsePythonOperand(argv[1:])
	if operand.Kind != OperandScript || operand.Value != "script.py" {
		t.Fatalf("操作数不对：%+v", operand)
	}

	// 带内联代码
	argv, reason = ParseCommand(`python -c "print(1)"`)
	if reason != "" {
		t.Fatalf("不该被拒：%s", reason)
	}
	operand = ParsePythonOperand(argv[1:])
	if operand.Kind != OperandInline || operand.Value != "print(1)" {
		t.Fatalf("操作数不对：%+v", operand)
	}
}
