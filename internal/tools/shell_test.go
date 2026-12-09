package tools

import (
	"strings"
	"testing"
)

// ---------- 词法 ----------

func TestLexShellSimple(t *testing.T) {
	tokens, err := LexShell("echo hello world", DialectPOSIX)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(tokens) != 3 {
		t.Fatalf("应有 3 个 token，实际 %d：%v", len(tokens), tokens)
	}
	for i, want := range []string{"echo", "hello", "world"} {
		if tokens[i].Raw != want || tokens[i].Kind != "word" {
			t.Errorf("第 %d 个 token 不对：%+v", i, tokens[i])
		}
	}
}

func TestLexShellOperators(t *testing.T) {
	cases := []struct {
		command string
		want    []string
	}{
		{"a && b", []string{"a", "&&", "b"}},
		{"a || b", []string{"a", "||", "b"}},
		{"a | b", []string{"a", "|", "b"}},
		{"a ; b", []string{"a", ";", "b"}},
		{"a > out", []string{"a", ">", "out"}},
		{"a >> out", []string{"a", ">>", "out"}},
		{"a &", []string{"a", "&"}},
		{"a &>> b", []string{"a", "&>>", "b"}},
		{"a <<< b", []string{"a", "<<<", "b"}},
	}
	for _, c := range cases {
		tokens, err := LexShell(c.command, DialectPOSIX)
		if err != nil {
			t.Errorf("%q 不该报错：%v", c.command, err)
			continue
		}
		got := make([]string, len(tokens))
		for i, tok := range tokens {
			got[i] = tok.Raw
		}
		if strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("%q → %v，期望 %v", c.command, got, c.want)
		}
	}
}

// 最长匹配：`&>>` 不能被拆成 `&` + `>>`。
func TestLexShellLongestMatch(t *testing.T) {
	tokens, _ := LexShell("cmd &>> file", DialectPOSIX)
	if len(tokens) != 3 || tokens[1].Raw != "&>>" {
		t.Fatalf("应匹配 &>>，实际 %v", tokens)
	}

	tokens, _ = LexShell("a && b", DialectPOSIX)
	if tokens[1].Raw != "&&" {
		t.Fatalf("应匹配 &&，实际 %q", tokens[1].Raw)
	}
}

// 引号内的运算符不当分隔。
func TestLexShellQuotedOperators(t *testing.T) {
	tokens, err := LexShell(`echo "a && b"`, DialectPOSIX)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(tokens) != 2 {
		t.Fatalf("引号内的运算符不该拆分，实际 %v", tokens)
	}
	if tokens[1].Raw != `"a && b"` {
		t.Fatalf("应保留引号：%q", tokens[1].Raw)
	}
}

func TestLexShellComment(t *testing.T) {
	tokens, _ := LexShell("echo hi # comment here", DialectPOSIX)
	// `#` 在词首才开始注释，这里前面有空格所以是注释
	if len(tokens) != 2 {
		t.Fatalf("注释应被丢弃，实际 %v", tokens)
	}

	// `#` 在词中不是注释
	tokens, _ = LexShell("echo a#b", DialectPOSIX)
	if len(tokens) != 2 || tokens[1].Raw != "a#b" {
		t.Fatalf("词中的 # 不该开始注释：%v", tokens)
	}
}

// POSIX 里换行等价于分号。
func TestLexShellNewlineAsSeparator(t *testing.T) {
	tokens, _ := LexShell("echo a\necho b", DialectPOSIX)
	found := false
	for _, tok := range tokens {
		if tok.Kind == "op" && tok.Raw == ";" {
			found = true
		}
	}
	if !found {
		t.Fatalf("换行应转成分号：%v", tokens)
	}
}

func TestLexShellErrors(t *testing.T) {
	if _, err := LexShell(`echo "unterminated`, DialectPOSIX); err == nil {
		t.Fatal("未闭合引号应报错")
	}
	if _, err := LexShell(`echo trailing\`, DialectPOSIX); err == nil {
		t.Fatal("结尾孤立反斜杠应报错")
	}
}

// cmd 方言里反斜杠不是转义符，单引号不是引号。
func TestLexShellCmdDialect(t *testing.T) {
	tokens, err := LexShell(`echo C:\Windows`, DialectCmd)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(tokens) != 2 || tokens[1].Raw != `C:\Windows` {
		t.Fatalf("反斜杠应原样保留：%v", tokens)
	}

	// cmd 里单引号只是普通字符
	tokens, _ = LexShell(`echo 'hi'`, DialectCmd)
	if len(tokens) != 2 || tokens[1].Raw != `'hi'` {
		t.Fatalf("单引号在 cmd 里不是引号：%v", tokens)
	}
}

// ---------- 词值 ----------

func TestWordValuePOSIX(t *testing.T) {
	cases := map[string]string{
		`hello`:   "hello",
		`"hello"`: "hello",
		`'hello'`: "hello",
		`"a b"`:   "a b",
		`'a b'`:   "a b",
		`a\ b`:    "a b",
		`"a\"b"`:  `a"b`,
		`'$HOME'`: "$HOME", // 单引号内不展开
	}
	for raw, want := range cases {
		got, err := WordValue(raw, DialectPOSIX)
		if err != nil {
			t.Errorf("%q 不该报错：%v", raw, err)
			continue
		}
		if got != want {
			t.Errorf("WordValue(%q) = %q，期望 %q", raw, got, want)
		}
	}
}

// `$` 参数展开在解析期不可知，必须拒绝。
func TestWordValueRejectsExpansion(t *testing.T) {
	for _, raw := range []string{`$HOME`, `"${VAR}"`, `a$b`} {
		if _, err := WordValue(raw, DialectPOSIX); err == nil {
			t.Errorf("%q 应被拒（参数展开不可检查）", raw)
		}
	}
	// 单引号内的是字面量，允许
	if _, err := WordValue(`'$HOME'`, DialectPOSIX); err != nil {
		t.Fatalf("单引号内不该报错：%v", err)
	}
}

func TestWordValueCmd(t *testing.T) {
	if got, err := WordValue(`hello`, DialectCmd); err != nil || got != "hello" {
		t.Fatalf("普通词：(%q, %v)", got, err)
	}
	if got, err := WordValue(`"a b"`, DialectCmd); err != nil || got != "a b" {
		t.Fatalf("带引号：(%q, %v)", got, err)
	}
	// `%CD%` 是特例，允许
	if _, err := WordValue(`%CD%`, DialectCmd); err != nil {
		t.Fatalf("%%CD%% 应允许：%v", err)
	}

	// 其他 `%VAR%` 不可检查
	if _, err := WordValue(`%PATH%`, DialectCmd); err == nil {
		t.Fatal("%PATH% 应被拒")
	}
	// `!VAR!` 延迟展开不可检查
	if _, err := WordValue(`!PATH!`, DialectCmd); err == nil {
		t.Fatal("延迟展开应被拒")
	}
}

// ---------- 解析 ----------

func TestParseShellProgramSimple(t *testing.T) {
	program, err := ParseShellProgram("echo hello", DialectPOSIX)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(program.Commands) != 1 {
		t.Fatalf("应有 1 条命令：%v", program.Commands)
	}
	argv := program.Commands[0].Argv
	if len(argv) != 2 || argv[0] != "echo" || argv[1] != "hello" {
		t.Fatalf("argv 不对：%v", argv)
	}
	if len(program.Operators) != 0 {
		t.Fatalf("不该有运算符：%v", program.Operators)
	}
}

func TestParseShellProgramPipeline(t *testing.T) {
	program, err := ParseShellProgram("cat file | grep pattern", DialectPOSIX)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(program.Commands) != 2 {
		t.Fatalf("管道应有 2 条命令：%v", program.Commands)
	}
	if len(program.Operators) != 1 || program.Operators[0] != "|" {
		t.Fatalf("运算符不对：%v", program.Operators)
	}
}

func TestParseShellProgramAndOr(t *testing.T) {
	program, err := ParseShellProgram("a && b || c", DialectPOSIX)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(program.Commands) != 3 {
		t.Fatalf("应有 3 条命令：%v", program.Commands)
	}
	if len(program.Operators) != 2 {
		t.Fatalf("应有 2 个运算符：%v", program.Operators)
	}
}

// 后台执行要标记出来：调用方需要知道命令不会等它完成。
func TestParseShellProgramBackground(t *testing.T) {
	program, err := ParseShellProgram("sleep 10 &", DialectPOSIX)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !program.Asynchronous {
		t.Fatal("应标记为异步")
	}
}

// 子 shell 要标记 grouped。
func TestParseShellProgramGrouped(t *testing.T) {
	program, err := ParseShellProgram("(a; b)", DialectPOSIX)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !program.Grouped {
		t.Fatal("应标记为分组")
	}
	if len(program.Commands) != 2 {
		t.Fatalf("应有 2 条命令：%v", program.Commands)
	}
}

func TestParseShellProgramRedirection(t *testing.T) {
	program, err := ParseShellProgram("echo hi > out.txt", DialectPOSIX)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	command := program.Commands[0]
	if len(command.Redirections) != 1 {
		t.Fatalf("应有 1 个重定向：%v", command.Redirections)
	}
	if command.Redirections[0][0] != ">" || command.Redirections[0][1] != "out.txt" {
		t.Fatalf("重定向不对：%v", command.Redirections)
	}
	if len(command.Argv) != 2 {
		t.Fatalf("argv 应只剩 echo hi：%v", command.Argv)
	}
}

// `2>&1` 里的数字是 fd，不该留在 argv 里。
func TestParseShellProgramFdRedirection(t *testing.T) {
	program, err := ParseShellProgram("cmd 2>&1", DialectPOSIX)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	command := program.Commands[0]
	if len(command.Argv) != 1 || command.Argv[0] != "cmd" {
		t.Fatalf("fd 数字应被移除：%v", command.Argv)
	}
	// `2>&1` 只有 1 个重定向（>& 指向 1），那个 `2` 是 fd 不是重定向
	if len(command.Redirections) != 1 {
		t.Fatalf("应有 1 个重定向：%v", command.Redirections)
	}
	if command.Redirections[0][0] != ">&" || command.Redirections[0][1] != "1" {
		t.Fatalf("重定向不对：%v", command.Redirections)
	}
}

func TestParseShellProgramAssignments(t *testing.T) {
	program, err := ParseShellProgram("FOO=bar cmd arg", DialectPOSIX)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	command := program.Commands[0]
	if len(command.Assignments) != 1 || command.Assignments[0] != "FOO=bar" {
		t.Fatalf("赋值不对：%v", command.Assignments)
	}
	if len(command.Argv) != 2 {
		t.Fatalf("argv 不对：%v", command.Argv)
	}
}

// 保留字说明命令里含控制流，静态分析覆盖不了，直接拒。
func TestParseShellProgramRejectsReservedWords(t *testing.T) {
	for _, word := range []string{"if", "for", "while", "case", "function"} {
		_, err := ParseShellProgram(word+" something", DialectPOSIX)
		if err == nil {
			t.Errorf("%q 应被拒（控制结构不可检查）", word)
			continue
		}
		if !strings.Contains(err.Error(), "control construct") {
			t.Errorf("%q 的错误应说明是控制结构：%v", word, err)
		}
	}
}

// heredoc 的内容在解析期无法静态确定。
func TestParseShellProgramRejectsHeredoc(t *testing.T) {
	for _, command := range []string{"cat << EOF", "cmd <<< data"} {
		_, err := ParseShellProgram(command, DialectPOSIX)
		if err == nil {
			t.Errorf("%q 应被拒", command)
		}
	}
}

func TestParseShellProgramRejectsDynamicFd(t *testing.T) {
	if _, err := ParseShellProgram("cmd >& $FD", DialectPOSIX); err == nil {
		t.Fatal("动态 fd 应被拒")
	}
}

func TestParseShellProgramErrors(t *testing.T) {
	cases := []string{
		"",       // 空命令
		";",      // 前导分隔符
		"a ;; b", // 连续分隔符
		"| a",    // 前导管道
		"(a",     // 未闭合子 shell
		"()",     // 空子 shell
		"a > ",   // 重定向缺目标
	}
	for _, command := range cases {
		if _, err := ParseShellProgram(command, DialectPOSIX); err == nil {
			t.Errorf("%q 应报错", command)
		}
	}
}

func TestParseShellProgramDialectDefault(t *testing.T) {
	// 空 dialect 用平台默认值，不该报错
	if _, err := ParseShellProgram("echo hi", ""); err != nil {
		t.Fatalf("空 dialect 应使用默认值：%v", err)
	}
	// 非法 dialect
	if _, err := ParseShellProgram("echo hi", "fish"); err == nil {
		t.Fatal("非法 dialect 应报错")
	}
}

func TestDialectOf(t *testing.T) {
	got := DialectOf()
	if got != DialectPOSIX && got != DialectCmd {
		t.Fatalf("方言只能是 posix 或 cmd，实际 %q", got)
	}
}

// 复杂的真实命令要能正确解析。
func TestParseShellProgramRealistic(t *testing.T) {
	command := `git log --oneline | head -20 > log.txt 2>&1`
	program, err := ParseShellProgram(command, DialectPOSIX)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(program.Commands) != 2 {
		t.Fatalf("应有 2 条命令：%v", program.Commands)
	}
	if program.Commands[0].Argv[0] != "git" {
		t.Fatalf("第一条应是 git：%v", program.Commands[0].Argv)
	}
	if program.Commands[1].Argv[0] != "head" {
		t.Fatalf("第二条应是 head：%v", program.Commands[1].Argv)
	}
}
