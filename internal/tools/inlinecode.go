package tools

import (
	"fmt"
	"strings"
)

// 终端工具的常量。对应 tools/terminal.py:31 与 41。
const (
	// DefaultShellTimeoutSeconds 是命令的默认超时。
	//
	// 120：两分钟。交互式命令该走后台作业，同步路径只服务
	// 快速命令。
	DefaultShellTimeoutSeconds = 120
)

// 内联代码的来源标记。
//
// 对应 SOURCE_STDIN / SOURCE_MODULE 等。**值要与 shellsafe 一致**：
// 这些字符串是跨模块契约。
const (
	// InlineSourceStdin 表示代码从标准输入读入。
	InlineSourceStdin = "stdin"
	// InlineSourceModule 表示走 `-m` 模块入口。
	InlineSourceModule = "module"
	// InlineSourceArg 表示代码直接写在参数里。
	InlineSourceArg = "arg"
)

// UninspectableSources 是无法静态检视的来源。
//
// 对应 _UNINSPECTABLE_SOURCES。**这两个来源的代码不在 argv 里**：
// stdin 要等运行时才知道内容，`-m module` 要去找模块文件。
//
// 它们不会被算成「携带内联代码」（那需要证据），
// 而是单独归类，供报告层说明「有东西没看清」。
var UninspectableSources = map[string]struct{}{
	InlineSourceStdin:  {},
	InlineSourceModule: {},
}

// IsUninspectableSource 判断来源是否无法静态检视。
func IsUninspectableSource(source string) bool {
	_, ok := UninspectableSources[source]
	return ok
}

// InlineCodeVerdict 是对一条 argv 的内联代码判定。
//
// 对应 shellsafe 的 InlineCodeVerdict。本文件只消费它，
// 判定逻辑在 shellsafe 的迁移里。
type InlineCodeVerdict struct {
	// TreatAsInline 表示这条 argv 确实携带内联代码。
	TreatAsInline bool
	// ProgramSource 是代码来源（arg / stdin / module / ...）。
	ProgramSource string
	// Carries 是「是否携带」的三态：nil 表示无法确定。
	//
	// **三态而不是布尔**：`python -m foo` 无法在不读模块文件的
	// 情况下判断，硬判成 false 会漏掉真正的问题。
	Carries *bool
	// Interpreter 是解释器名（python / node / perl / ...）。
	Interpreter string
	// Flag 是触发的开关（-c / -e / -pe ...）。
	Flag string
	// Code 是内联代码正文。
	Code string
	// Evidence 是无法确定时的依据说明。
	Evidence string
}

// InlineCodeFinding 是一条命中的判定。
type InlineCodeFinding struct {
	Argv    []string
	Verdict InlineCodeVerdict
}

// Kind 返回代码来源类型。
func (f InlineCodeFinding) Kind() string {
	return f.Verdict.ProgramSource
}

// Rendered 返回可读的 argv 文本。
func (f InlineCodeFinding) Rendered() string {
	return strings.Join(f.Argv, " ")
}

// InlineCodeAnalysis 是一次内联代码分析的结果。
type InlineCodeAnalysis struct {
	Command string
	Dialect string
	// Findings 是确认携带内联代码的条目。
	Findings []InlineCodeFinding
	// Uninspectable 是无法检视来源的条目（不计入 Carries）。
	Uninspectable []InlineCodeFinding
	// Error 是解析失败的原因。
	Error string
}

// Carries 判断命令是否携带内联代码。
//
// 对应 carries 属性。**解析失败也算携带**：
//
//	return bool(self.findings) or self.error is not None
//
// 这是 fail-closed：语法错的命令无法被分析，那就当它可疑。
// 报 false 会让 `python -c '...' $(` 这类畸形命令直接放行。
func (a InlineCodeAnalysis) Carries() bool {
	return len(a.Findings) > 0 || a.Error != ""
}

// Uncertain 判断分析结果是否不确定。
//
// 对应 uncertain 属性。**与 Carries 是两个独立信号**：
//
//	error 存在 或 某条 finding 的 carries 是 nil
//
// 「不确定」（无法判断）不该等同于「携带」（有证据）。
// 混淆会让报告层把「没看清」说成「确认有」。
func (a InlineCodeAnalysis) Uncertain() bool {
	if a.Error != "" {
		return true
	}
	for _, finding := range a.Findings {
		if finding.Verdict.Carries == nil {
			return true
		}
	}
	return false
}

// Interpreters 返回去重后的解释器名。
//
// 对应 interpreters 属性。**保持首次出现顺序**：
// 报告里「python、node」比「node、python」更贴近命令原文。
func (a InlineCodeAnalysis) Interpreters() []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(a.Findings))
	for _, finding := range a.Findings {
		name := finding.Verdict.Interpreter
		if name == "" {
			continue
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

// Codes 返回内联代码正文。
//
// 对应 codes()。按 findings 顺序返回非空正文。
func (a InlineCodeAnalysis) Codes() []string {
	out := make([]string, 0, len(a.Findings))
	for _, finding := range a.Findings {
		if finding.Verdict.Code != "" {
			out = append(out, finding.Verdict.Code)
		}
	}
	return out
}

// Reason 返回人类可读的拒绝理由。
//
// 对应 reason()。**三种形态**：
//  1. 解析失败 → 「无法静态判断内联代码：<error>」
//  2. 无命中 → 空
//  3. 有命中 → 列举每条依据并说明为什么这是问题
//
// 第 3 条的尾句很重要：它告诉模型「这类内容绕过了静态检查，
// 所以在这里被拦下」，而不是干巴巴地说「不允许」。
func (a InlineCodeAnalysis) Reason() string {
	if a.Error != "" {
		return "无法静态判断内联代码：" + a.Error
	}
	if len(a.Findings) == 0 {
		return ""
	}

	parts := make([]string, 0, len(a.Findings))
	for _, finding := range a.Findings {
		verdict := finding.Verdict
		if verdict.Carries == nil {
			parts = append(parts, verdict.Evidence)
			continue
		}
		flag := verdict.Flag
		if flag == "" {
			flag = "未知开关"
		}
		parts = append(parts, verdict.Interpreter+" "+flag)
	}

	return "命令携带内联代码（" + strings.Join(parts, "、") +
		"），这类内容绕过 run_code/execute_python 的静态检查，属于此处执行"
}

// DefaultShellDialect 返回平台默认的 shell 方言。
//
// 对应 _default_shell_dialect。
func DefaultShellDialect(isWindows bool) string {
	if isWindows {
		return "cmd"
	}
	return "posix"
}

// InlineArgvVerdict 是 argv 判定的注入点。
//
// 对应 shellsafe.argv_carries_inline_code。注入而不是内嵌：
// 判定逻辑属于 shellsafe，这里只负责组合与归类。
type InlineArgvVerdict func(argv []string) InlineCodeVerdict

// ShellProgramParser 是 shell 解析的注入点。
//
// 对应 parse_shell_program。返回与错误。
type ShellProgramParser func(command, dialect string) ([][]string, error)

// AnalyseInlineCode 分析命令是否携带内联代码。
//
// 对应 analyse_inline_code。**三类归类，顺序固定**：
//
//  1. `TreatAsInline` → findings（确认携带）
//  2. 否则若来源无法检视 → uninspectable（没看清）
//  3. 其余丢弃
//
// 第 2 条是 `elif` 而不是 `if`：确认携带的条目不该同时出现在
// 「没看清」列表里——同一件事只归一类。
func AnalyseInlineCode(command, dialect string, parser ShellProgramParser,
	verdictOf InlineArgvVerdict) InlineCodeAnalysis {

	if dialect == "" {
		dialect = DefaultShellDialect(isWindowsPlatform())
	}

	analysis := InlineCodeAnalysis{Command: command, Dialect: dialect}

	if strings.TrimSpace(command) == "" {
		return analysis
	}

	if parser == nil {
		analysis.Error = "no shell parser available"
		return analysis
	}

	programs, err := parser(command, dialect)
	if err != nil {
		analysis.Error = "invalid command syntax: " + err.Error()
		return analysis
	}

	for _, argv := range programs {
		if len(argv) == 0 {
			continue
		}
		if verdictOf == nil {
			continue
		}
		verdict := verdictOf(argv)
		finding := InlineCodeFinding{Argv: argv, Verdict: verdict}

		if verdict.TreatAsInline {
			analysis.Findings = append(analysis.Findings, finding)
			continue
		}
		if IsUninspectableSource(verdict.ProgramSource) {
			analysis.Uninspectable = append(analysis.Uninspectable, finding)
		}
	}

	return analysis
}

// CommandCarriesInlineCode 判断命令是否携带内联代码。
//
// 对应 command_carries_inline_code。
func CommandCarriesInlineCode(command, dialect string, parser ShellProgramParser,
	verdictOf InlineArgvVerdict) bool {
	return AnalyseInlineCode(command, dialect, parser, verdictOf).Carries()
}

// InlineCodeBodies 返回命令里的内联代码正文。
//
// 对应 inline_code_bodies_in_command。
func InlineCodeBodies(command, dialect string, parser ShellProgramParser,
	verdictOf InlineArgvVerdict) []string {
	return AnalyseInlineCode(command, dialect, parser, verdictOf).Codes()
}

// DescribeInlineCodeAnalysis 返回分析结果的一行描述。
func DescribeInlineCodeAnalysis(analysis InlineCodeAnalysis) string {
	if analysis.Error != "" {
		return "inline code: unanalysable (" + analysis.Error + ")"
	}
	if len(analysis.Findings) == 0 {
		if len(analysis.Uninspectable) > 0 {
			return fmt.Sprintf("inline code: %d uninspectable command(s)",
				len(analysis.Uninspectable))
		}
		return "inline code: none"
	}
	return fmt.Sprintf("inline code: %d via %s",
		len(analysis.Findings), strings.Join(analysis.Interpreters(), ", "))
}

// boolPtr 返回 bool 指针（便于构造三态）。
func boolPtr(value bool) *bool {
	return &value
}
