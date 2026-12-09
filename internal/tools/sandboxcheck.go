package tools

import (
	"fmt"
	"sort"
	"strings"
)

// 命令文本判定的常量。对应 tools/sandbox.py:741 / 862-872。
const (
	// ScriptInspectMaxBytes 是脚本静态检查的大小上限。
	//
	// **1 MiB**：超过它的脚本不是「一段代码」而是数据文件或
	// 生成物。读它会把内存和检查时间都拖垮，而它几乎不可能
	// 是用户手写来绕过检查的。
	ScriptInspectMaxBytes = 1024 * 1024
	// WholeTreeAddListedMax 是「整树暂存」错误里列出的路径数。
	WholeTreeAddListedMax = 5
	// ShellPythonExe 是主 Python 可执行文件名。
	ShellPythonExe = "python"
	// ShellPython3Exe 是 Python 3 的可执行文件名。
	ShellPython3Exe = "python3"
)

// ShellUninspectableBuiltins 是无法安全检查的 shell 内置命令。
//
// `source` / `.` 会把另一个文件的内容带进当前 shell，
// `alias` / `unalias` 会改写后续命令的含义——**两者都能让
// 「我检查过这串文本」这个结论失效**。
var ShellUninspectableBuiltins = map[string]struct{}{
	"source": {}, ".": {}, "alias": {}, "unalias": {},
}

// ShellEnvBuiltins 是能设置环境变量的内置命令。
var ShellEnvBuiltins = map[string]struct{}{
	"export": {}, "set": {},
}

// ShellDangerousEnvNames 是不允许通过前缀赋值改写的环境变量。
//
// 改 `PATH` 能换掉可执行文件解析结果，改 `PYTHONPATH` /
// `PYTHONSTARTUP` 能在解释器启动时注入代码——两者都会让
// 「允许这个可执行文件」这个判断失去意义。
var ShellDangerousEnvNames = map[string]struct{}{
	"PATH": {}, "PATHEXT": {}, "HOME": {}, "USERPROFILE": {},
	"CDPATH": {}, "COMSPEC": {}, "SYSTEMROOT": {}, "WINDIR": {},
	"ENV": {}, "BASH_ENV": {},
	"PYTHONPATH": {}, "PYTHONHOME": {}, "PYTHONSTARTUP": {},
	"PYTHONINSPECT": {}, "PYTHONWARNINGS": {}, "PYTHONBREAKPOINT": {},
	"PYTHONUSERBASE": {},
}

// ---------- 环境赋值 ----------

// ShellAssignmentReason 检查一组前置赋值是否安全。
//
// 对应 `_assignment_reason`。**三步归一**：
//
//  1. `strip('"\”)` 去掉首尾引号
//  2. `split("=", 1)[0]` 取变量名
//  3. **`upper()`** 转大写后比对
//
// 第 3 步让 `path=` 与 `PATH=` 等价——Windows 的环境变量名
// 不区分大小写，攻击者写小写就能绕过只认大写的检查。
//
// 返回空串表示通过。
func ShellAssignmentReason(assignments []string) string {
	for _, assignment := range assignments {
		trimmed := strings.Trim(assignment, `"'`)
		name := trimmed
		if index := strings.Index(trimmed, "="); index >= 0 {
			name = trimmed[:index]
		}
		upper := strings.ToUpper(name)
		if _, dangerous := ShellDangerousEnvNames[upper]; dangerous {
			return "environment assignment is not allowed: " + upper
		}
	}
	return ""
}

// ---------- 整树暂存 ----------

// WholeTreeAddInput 是「整树暂存」检查的输入。
type WholeTreeAddInput struct {
	// Argv 是 `git` 之后的参数。
	Argv []string
	// StagesWholeTree 判断这组参数是否会把整棵树暂存。
	StagesWholeTree func(argv []string) bool
	// UntrackedSecretPaths 返回未被跟踪的密钥路径。
	//
	// 实现方要跑 `git ls-files -z --others --exclude-standard`
	// 并过滤 `is_secret_path`。取不到时返回 nil。
	UntrackedSecretPaths func() []string
}

// WholeTreeAddReason 检查 `git add` 是否会把密钥文件写进对象库。
//
// 对应 `_whole_tree_add_reason`。**三道前置**：
//
//  1. 不是整树暂存 → 无问题（`git add src/main.go` 很安全）
//  2. 取不到未跟踪文件列表 → 无问题（**交给后续白名单判定**）
//  3. 没有被判定为密钥的路径 → 无问题
//
// 第 2 条刻意放行：读不到不代表有问题，而在读不到时拒绝所有
// `git add -A` 会让用户以为工具坏了。真正的保护在「能读到且
// 确实有密钥」这一支。
//
// 错误消息列出前 5 条并给出总数——**用户需要知道具体是哪些
// 文件**，否则他不知道该 gitignore 什么。
func WholeTreeAddReason(input WholeTreeAddInput) string {
	if input.StagesWholeTree == nil || !input.StagesWholeTree(input.Argv) {
		return ""
	}
	if input.UntrackedSecretPaths == nil {
		return ""
	}
	hits := input.UntrackedSecretPaths()
	if len(hits) == 0 {
		return ""
	}

	sorted := make([]string, len(hits))
	copy(sorted, hits)
	sort.Strings(sorted)

	shown := sorted
	if len(shown) > WholeTreeAddListedMax {
		shown = shown[:WholeTreeAddListedMax]
	}
	more := ""
	if len(sorted) > WholeTreeAddListedMax {
		more = fmt.Sprintf(" 等 %d 个", len(sorted))
	}

	return "git add 会整树暂存，而这会把密钥文件写进 .git 对象库：" +
		strings.Join(shown, ", ") + more +
		"。请改为显式路径（git add <文件>），或先把它们加入 .gitignore。"
}

// ---------- 命令文本判定 ----------

// CommandTextInput 是一次命令文本判定的输入。
type CommandTextInput struct {
	Program ShellProgram
	// SafeJoin 校验一个重定向目标是否在工作区内。
	SafeJoin func(target string) error
	// ShadowGitDenial 检查 git 子命令是否被影子模式禁止。
	ShadowGitDenial func(args []string) string
	// WholeTreeAdd 是整树暂存检查。
	WholeTreeAdd WholeTreeAddInput
	// ExeAllowed 判断可执行文件是否在白名单里（含内置）。
	ExeAllowed func(exeName string, allowBuiltins bool) bool
	// OfflineDevReason 判断是否被离线策略拒绝。
	OfflineDevReason func(exeName string, args []string) string
	// PythonSourceReason 检查 Python 调用的源码。
	PythonSourceReason func(argv, assignments []string) string
	// InlineCodeReason 判断 argv 是否携带内联代码。
	InlineCodeReason func(argv []string) string
}

// CommandTextReason 检查一条已解析的命令是否可执行。
//
// 对应 `_command_text_reason`。**十一条，顺序即诊断优先级**：
//
//  1. 前置赋值（危险环境变量）
//  2. **重定向目标必须落在工作区内**（跳过 `>&` / `<&`）
//  3. 无 argv → 跳过（纯赋值或纯重定向）
//  4. **含路径分隔符的程序名 → 拒**
//  5. `git` → 影子禁止项，再整树暂存
//  6. 白名单
//  7. 离线策略
//  8. **`source` / `.` / `alias` / `unalias` → 拒**
//  9. `export` / `set` + 危险赋值 → 拒
//  10. `python` / `python3` → 源码检查
//  11. 内联代码
//
// 第 2 条跳过 `>&` / `<&`：那两个的目标是**文件描述符号**，
// 不是路径。对 `2>&1` 做 `safe_join("1")` 会把它当成一个叫
// `1` 的文件，然后因为「工作区里没有这个文件」——不，是因为
// 路径检查通过但语义全错。源码直接 `continue` 掉了。
//
// 第 4 条独立于第 6 条：`./script.sh` 的白名单名是 `script`，
// 可能恰好在白名单里，但那个路径指向的是工作区里任意文件。
func CommandTextReason(input CommandTextInput) string {
	for _, command := range input.Program.Commands {
		// 1. 前置赋值
		if reason := ShellAssignmentReason(command.Assignments); reason != "" {
			return reason
		}

		// 2. 重定向目标
		for _, redirection := range command.Redirections {
			operator, target := redirection[0], redirection[1]
			if operator == ">&" || operator == "<&" {
				// **文件描述符不是路径**
				continue
			}
			if input.SafeJoin != nil {
				if err := input.SafeJoin(target); err != nil {
					return "redirection target rejected: " + err.Error()
				}
			}
		}

		// 3. 无 argv
		if len(command.Argv) == 0 {
			continue
		}

		exeName := NormalizeExe(command.Argv[0])

		// 4. **含路径分隔符**
		if strings.ContainsAny(command.Argv[0], `/\`) {
			return "executable not allowed: " + exeName
		}

		// 5. git
		if exeName == "git" {
			args := command.Argv[1:]
			if input.ShadowGitDenial != nil {
				if reason := input.ShadowGitDenial(args); reason != "" {
					return reason
				}
			}
			wholeTree := input.WholeTreeAdd
			wholeTree.Argv = args
			if reason := WholeTreeAddReason(wholeTree); reason != "" {
				return reason
			}
		}

		// 6. 白名单（含内置）
		if input.ExeAllowed != nil && !input.ExeAllowed(exeName, true) {
			return "executable not allowed: " + exeName
		}

		// 7. 离线策略
		if input.OfflineDevReason != nil {
			if reason := input.OfflineDevReason(exeName, command.Argv[1:]); reason != "" {
				return reason
			}
		}

		// 8. **无法安全检查的内置**
		if _, uninspectable := ShellUninspectableBuiltins[exeName]; uninspectable {
			return "shell builtin cannot be inspected safely: " + exeName
		}

		// 9. **环境变量内置 + 危险赋值**
		if _, envBuiltin := ShellEnvBuiltins[exeName]; envBuiltin {
			if ShellAssignmentReason(command.Argv[1:]) != "" {
				return "environment assignment is not allowed"
			}
		}

		// 10. Python
		if exeName == ShellPythonExe || exeName == ShellPython3Exe {
			if input.PythonSourceReason != nil {
				return input.PythonSourceReason(command.Argv, command.Assignments)
			}
			return ""
		}

		// 11. 内联代码
		if input.InlineCodeReason != nil {
			if reason := input.InlineCodeReason(command.Argv); reason != "" {
				return "command carries inline code: " + reason
			}
		}
	}
	return ""
}

// CheckCommandTextInput 是完整文本检查的输入。
type CheckCommandTextInput struct {
	Command string
	Dialect string
	// CheckEscape 返回命中的逃逸模式（空串表示没有）。
	CheckEscape func(command string) string
	// Parse 解析命令。
	Parse func(command, dialect string) (ShellProgram, error)
	// Reason 是命令文本判定的注入点。
	Reason CommandTextInput
}

// CheckCommandText 做完整的命令文本检查。
//
// 对应 `check_command_text`。**三步，顺序即代价**：
//
//  1. **逃逸模式（纯正则，最快）** —— 命中就不必解析
//  2. 解析（语法错误也在这里被发现）
//  3. 逐命令语义检查
//
// 第 1 步放在最前：`rm -rf /` 这种文本用正则一眼能拒，
// 而解析它要先跑完整个词法器。
//
// 返回空串表示通过。
func CheckCommandText(input CheckCommandTextInput) string {
	if input.CheckEscape != nil {
		if pattern := input.CheckEscape(input.Command); pattern != "" {
			return "escape pattern blocked: " + pattern
		}
	}

	parse := input.Parse
	if parse == nil {
		parse = ParseShellProgram
	}
	program, err := parse(input.Command, input.Dialect)
	if err != nil {
		return "invalid command syntax: " + err.Error()
	}

	reasonInput := input.Reason
	reasonInput.Program = program
	return CommandTextReason(reasonInput)
}

// ---------- Python 调用 ----------

// PythonInvocationInput 是 Python 调用检查的输入。
type PythonInvocationInput struct {
	Argv        []string
	Assignments []string
	// DevModules 是允许通过 `-m` 调用的离线模块。
	DevModules map[string]struct{}
}

// PythonInvocationReason 检查一次 Python 调用是否可静态检查。
//
// 对应 `_python_invocation_reason`。**六道，顺序固定**：
//
//  1. **有环境赋值 → 拒**（`PYTHONPATH` 之类能改变导入结果）
//  2. **`python --version` / `python3 --version` 放行**
//  3. `-X` → 拒（能在检查前加载代码）
//  4. `-W` → 拒（能在检查前导入警告类别）
//  5. **`-i` → 拒**（交互式入口）
//  6. 操作数：module 必须在白名单，stdin/none 拒，inline 空拒
//
// 第 2 条是唯一的放行口：`--version` 不执行任何用户代码。
//
// 第 5 条的 `-i` 检查要**在组合短选项里找**：`-ic "code"` 与
// `-i` 等价，只比对完整参数会漏掉它。
func PythonInvocationReason(input PythonInvocationInput) string {
	// 1. 环境赋值
	if len(input.Assignments) > 0 {
		return "python environment assignments cannot be inspected"
	}

	// 2. **`--version` 放行**
	if len(input.Argv) == 2 {
		lowered := strings.ToLower(input.Argv[0])
		if (lowered == ShellPythonExe || lowered == ShellPython3Exe) &&
			input.Argv[1] == "--version" {
			return ""
		}
	}

	args := input.Argv[1:]

	// 3. `-X`
	for _, arg := range args {
		if arg == "-X" || (strings.HasPrefix(arg, "-X") && !strings.HasPrefix(arg, "--")) {
			return "python -X options can load code before static inspection"
		}
	}
	// 4. `-W`
	for _, arg := range args {
		if arg == "-W" || (strings.HasPrefix(arg, "-W") && !strings.HasPrefix(arg, "--")) {
			return "python -W options can import warning categories before static inspection"
		}
	}
	// 5. **`-i` 含在组合里**
	for _, arg := range args {
		if arg == "-i" {
			return "interactive python entrypoints cannot be inspected"
		}
		if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") &&
			strings.Contains(arg[1:], "i") {
			return "interactive python entrypoints cannot be inspected"
		}
	}

	// 6. 操作数
	operand := ParsePythonOperand(args)
	switch operand.Kind {
	case OperandModule:
		module := operand.Value
		if index := strings.Index(module, "."); index >= 0 {
			module = module[:index]
		}
		if _, allowed := input.DevModules[module]; !allowed {
			return "python module source cannot be inspected in the sandbox"
		}
		return ""
	case OperandStdin, OperandNone:
		return "python code source cannot be inspected in the sandbox"
	case OperandInline:
		if operand.Value == "" {
			return "python missing inline code operand"
		}
		return ""
	}
	return ""
}

// PythonSourceInput 是 Python 源码检查的输入。
type PythonSourceInput struct {
	Argv        []string
	Assignments []string
	DevModules  map[string]struct{}
	// OfflineModuleReason 检查模块调用的离线策略。
	OfflineModuleReason func(module string, argv []string) string
	// ReadScript 读取工作区里的脚本（返回内容或错误消息）。
	ReadScript func(name string) (string, string)
	// CheckStatic 静态检查代码（返回阻塞原因）。
	CheckStatic func(code string) string
}

// PythonSourceReason 检查一次 Python 调用的源码是否安全。
//
// 对应 `_python_source_reason`。**四步**：
//
//  1. 调用形式检查（`PythonInvocationReason`）
//  2. module 的离线策略
//  3. **script 要读文件**：读不到就是拒绝的理由
//  4. `check_static(code)`
//
// 第 3 步把「读不到」当成拒绝：读不到就无法检查，而**无法
// 检查的代码不该放行**。这与 `_whole_tree_add_reason` 里
// 「读不到 git 列表就放行」相反——那里拒绝的代价是工具不可用，
// 这里放行的代价是执行任意代码。
func PythonSourceReason(input PythonSourceInput) string {
	if reason := PythonInvocationReason(PythonInvocationInput{
		Argv: input.Argv, Assignments: input.Assignments,
		DevModules: input.DevModules,
	}); reason != "" {
		return reason
	}

	operand := ParsePythonOperand(input.Argv[1:])

	if operand.Kind == OperandModule && operand.Value != "" {
		if input.OfflineModuleReason != nil {
			if reason := input.OfflineModuleReason(operand.Value, input.Argv); reason != "" {
				return reason
			}
		}
	}

	code := ""
	switch operand.Kind {
	case OperandInline:
		code = operand.Value
	case OperandScript:
		if operand.Value == "" {
			return "python missing script operand"
		}
		if input.ReadScript == nil {
			return "script not readable as utf-8 source: no reader available"
		}
		content, readReason := input.ReadScript(operand.Value)
		if readReason != "" {
			return readReason
		}
		code = content
	}

	if code != "" && input.CheckStatic != nil {
		if blocked := input.CheckStatic(code); blocked != "" {
			return "python code rejected — " + blocked
		}
	}
	return ""
}

// ---------- 描述 ----------

// DescribeCommandTextVerdict 返回命令文本判定的一行描述。
func DescribeCommandTextVerdict(reason string) string {
	if reason == "" {
		return "command text: allowed"
	}
	return "command text: denied (" + reason + ")"
}
