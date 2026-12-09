package tools

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"unicode"
)

// 两种 shell 方言。对应 sandbox.py 的 dialect 参数。
const (
	DialectPOSIX = "posix"
	DialectCmd   = "cmd"
)

// posixOperators 是 POSIX shell 的运算符，**按长度降序**。
//
// 对应 _POSIX_OPERATORS。顺序不能乱：`&>>` 必须在 `&>` 之前、
// `&&` 在 `&` 之前，否则最长匹配退化成最短匹配。
var posixOperators = []string{
	"&>>", "<<<", "&&", "||", ">>", "<<", ">&", "<&", "<>", ">|", "&>",
	";", "&", "|", "<", ">", "(", ")",
}

// cmdOperators 是 cmd.exe 的运算符。对应 _CMD_OPERATORS。
var cmdOperators = []string{
	"&&", "||", ">>", ">&", "<&", ">", "<", "&", "|", ";", "(", ")",
}

// reservedWords 是 shell 控制结构关键字。对应 _RESERVED_WORDS。
//
// 出现这些词说明命令里含控制流，静态分析无法覆盖它的行为，直接拒绝。
var reservedWords = map[string]struct{}{
	"if": {}, "then": {}, "elif": {}, "else": {}, "fi": {},
	"for": {}, "while": {}, "until": {}, "do": {}, "done": {},
	"case": {}, "esac": {}, "function": {}, "select": {},
	"time": {}, "coproc": {}, "!": {},
}

// assignmentPattern 匹配 `NAME=value` 形式的变量赋值。对应 _ASSIGNMENT_RE。
var assignmentPattern = regexpMustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// ShellToken 是一个词法单元。
type ShellToken struct {
	// Kind 是 "word" 或 "op"。
	Kind string
	Raw  string
}

// ShellCommand 是一条简单命令。对应 ShellCommand。
type ShellCommand struct {
	Argv        []string
	Assignments []string
	// Redirections 是 (运算符, 目标) 的列表。
	Redirections [][2]string
}

// ShellProgram 是解析出的完整程序。对应 ShellProgram。
type ShellProgram struct {
	Commands     []ShellCommand
	Operators    []string
	Grouped      bool
	Asynchronous bool
}

// DialectOf 返回当前平台的默认方言。
func DialectOf() string {
	if runtime.GOOS == "windows" {
		return DialectCmd
	}
	return DialectPOSIX
}

// LexShell 把命令行拆成词法单元。
//
// 对应 _lex_shell。两种方言的差异：
//   - POSIX 处理 `\` 转义与单双引号，`#`（在词首时）开始注释，
//     换行等价于 `;`
//   - cmd 只处理双引号，反斜杠不是转义符
//
// 引号未闭合、结尾孤立反斜杠都报错：这些情况下无法确定命令的真实结构，
// 与其猜不如拒绝。
func LexShell(command, dialect string) ([]ShellToken, error) {
	operators := posixOperators
	if dialect == DialectCmd {
		operators = cmdOperators
	}

	var tokens []ShellToken
	var buf strings.Builder
	quote := byte(0)
	index := 0

	flush := func() {
		if buf.Len() > 0 {
			tokens = append(tokens, ShellToken{Kind: "word", Raw: buf.String()})
			buf.Reset()
		}
	}

	for index < len(command) {
		char := command[index]

		// POSIX：反斜杠转义下一个字符
		if dialect == DialectPOSIX && char == '\\' {
			if index+1 >= len(command) {
				return nil, errors.New("trailing escape")
			}
			buf.WriteByte(char)
			buf.WriteByte(command[index+1])
			index += 2
			continue
		}

		// POSIX：单双引号
		if dialect == DialectPOSIX && (char == '\'' || char == '"') {
			buf.WriteByte(char)
			switch {
			case quote == 0:
				quote = char
			case quote == char:
				quote = 0
			}
			index++
			continue
		}

		// cmd：只认双引号
		if dialect == DialectCmd && char == '"' {
			buf.WriteByte(char)
			if quote == 0 {
				quote = '"'
			} else {
				quote = 0
			}
			index++
			continue
		}

		if quote == 0 && isShellSpace(char) {
			flush()
			// POSIX 里换行等价于命令分隔
			if dialect == DialectPOSIX && (char == '\r' || char == '\n') {
				tokens = append(tokens, ShellToken{Kind: "op", Raw: ";"})
			}
			index++
			continue
		}

		// 词首的 `#` 开始注释（POSIX）
		if quote == 0 && char == '#' && buf.Len() == 0 {
			break
		}

		if quote == 0 {
			if matched := matchOperator(command, index, operators); matched != "" {
				flush()
				tokens = append(tokens, ShellToken{Kind: "op", Raw: matched})
				index += len(matched)
				continue
			}
		}

		buf.WriteByte(char)
		index++
	}

	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	flush()
	return tokens, nil
}

// matchOperator 在给定位置做最长匹配。
func matchOperator(command string, index int, operators []string) string {
	for _, op := range operators {
		if strings.HasPrefix(command[index:], op) {
			return op
		}
	}
	return ""
}

func isShellSpace(char byte) bool {
	return char == ' ' || char == '\t' || char == '\r' || char == '\n' || char == '\v' || char == '\f'
}

// WordValue 解析一个词的真实值（去引号、处理转义）。
//
// 对应 _word_value。**无法静态检查的情况一律报错**：
//   - cmd：`!` 延迟展开、`%VAR%` 环境展开
//   - posix：`$` 参数展开（单引号内的除外）
//
// 这些展开后的值在解析期不可知，放行等于让沙箱的检查被绕过。
func WordValue(raw, dialect string) (string, error) {
	if dialect == DialectCmd {
		if strings.Contains(raw, "!") {
			return "", errors.New("delayed environment expansion is not inspectable")
		}
		if strings.Contains(raw, "%") && raw != "%CD%" {
			return "", errors.New("environment expansion is not inspectable")
		}
		return strings.ReplaceAll(raw, `"`, ""), nil
	}

	quote := byte(0)
	index := 0
	for index < len(raw) {
		char := raw[index]
		if char == '\\' {
			index += 2
			continue
		}
		switch {
		case char == '\'' || char == '"':
			switch {
			case quote == 0:
				quote = char
			case quote == char:
				quote = 0
			}
		case char == '$' && quote != '\'':
			return "", errors.New("parameter expansion is not inspectable")
		}
		index++
	}

	parts, err := splitShellWords(raw)
	if err != nil {
		return "", fmt.Errorf("invalid word: %w", err)
	}
	if len(parts) != 1 {
		return "", errors.New("invalid shell word")
	}
	return parts[0], nil
}

// splitShellWords 是 shlex.split(posix=True) 的最小实现。
//
// 支持单双引号与反斜杠转义。不支持参数展开——那在 WordValue 里已经被拒了。
func splitShellWords(raw string) ([]string, error) {
	var parts []string
	var buf strings.Builder
	quote := byte(0)
	hasContent := false
	index := 0

	flush := func() {
		if hasContent {
			parts = append(parts, buf.String())
			buf.Reset()
			hasContent = false
		}
	}

	for index < len(raw) {
		char := raw[index]

		if quote == '\'' {
			if char == '\'' {
				quote = 0
			} else {
				buf.WriteByte(char)
			}
			hasContent = true
			index++
			continue
		}

		switch char {
		case '\\':
			if index+1 < len(raw) {
				buf.WriteByte(raw[index+1])
				hasContent = true
				index += 2
				continue
			}
			index++
		case '\'', '"':
			switch {
			case quote == 0:
				quote = char
				hasContent = true
			case quote == char:
				quote = 0
			default:
				buf.WriteByte(char)
			}
			index++
		case ' ', '\t', '\n', '\r', '\v', '\f':
			// 引号内的空格是内容不是分隔符
			if quote != 0 {
				buf.WriteByte(char)
				hasContent = true
				index++
				continue
			}
			flush()
			index++
		default:
			buf.WriteByte(char)
			hasContent = true
			index++
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	flush()
	return parts, nil
}

// shellParser 是递归下降解析器。对应 _ShellParser。
type shellParser struct {
	tokens       []ShellToken
	dialect      string
	index        int
	operators    []string
	grouped      bool
	asynchronous bool
}

// ParseShellProgram 把命令行解析成结构化程序。
//
// 对应 parse_shell_program。dialect 为空时按平台取默认值。
func ParseShellProgram(command, dialect string) (ShellProgram, error) {
	if dialect == "" {
		dialect = DialectOf()
	}
	if dialect != DialectPOSIX && dialect != DialectCmd {
		return ShellProgram{}, fmt.Errorf("unsupported shell dialect: %s", dialect)
	}

	tokens, err := LexShell(command, dialect)
	if err != nil {
		return ShellProgram{}, err
	}

	parser := &shellParser{tokens: tokens, dialect: dialect}
	return parser.parse()
}

func (p *shellParser) parse() (ShellProgram, error) {
	commands, err := p.parseList(nil)
	if err != nil {
		return ShellProgram{}, err
	}
	if p.peek() != "" {
		return ShellProgram{}, fmt.Errorf("unexpected token: %s", p.peek())
	}
	if len(commands) == 0 {
		return ShellProgram{}, errors.New("empty command")
	}
	return ShellProgram{
		Commands:     commands,
		Operators:    p.operators,
		Grouped:      p.grouped,
		Asynchronous: p.asynchronous,
	}, nil
}

// peek 返回当前 token 的原文，没有时返回空串。
func (p *shellParser) peek() string {
	if p.index < len(p.tokens) {
		return p.tokens[p.index].Raw
	}
	return ""
}

func (p *shellParser) take() ShellToken {
	token := p.tokens[p.index]
	p.index++
	return token
}

func (p *shellParser) inStops(stops map[string]struct{}) bool {
	raw := p.peek()
	if raw == "" && p.index >= len(p.tokens) {
		return false
	}
	if stops == nil {
		return false
	}
	_, ok := stops[raw]
	return ok
}

// parseList 处理 `;` 与 `&` 分隔。
func (p *shellParser) parseList(stops map[string]struct{}) ([]ShellCommand, error) {
	var commands []ShellCommand

	for p.index < len(p.tokens) && !p.inStops(stops) {
		if p.peek() == ";" {
			if len(commands) == 0 {
				return nil, errors.New("leading command separator")
			}
			p.take()
			if p.peek() == ";" {
				return nil, errors.New("consecutive command separators")
			}
			continue
		}

		next, err := p.parseAndOr()
		if err != nil {
			return nil, err
		}
		commands = append(commands, next...)

		switch p.peek() {
		case ";":
			p.take()
			if p.peek() == ";" {
				return nil, errors.New("consecutive command separators")
			}
			continue
		case "&":
			p.take()
			p.operators = append(p.operators, "&")
			p.asynchronous = true
			if p.peek() == ";" || p.peek() == "&" {
				return nil, errors.New("invalid background command separator")
			}
			continue
		}
		break
	}
	return commands, nil
}

func (p *shellParser) parseAndOr() ([]ShellCommand, error) {
	commands, err := p.parsePipeline()
	if err != nil {
		return nil, err
	}
	for p.peek() == "&&" || p.peek() == "||" {
		p.operators = append(p.operators, p.take().Raw)
		next, err := p.parsePipeline()
		if err != nil {
			return nil, err
		}
		commands = append(commands, next...)
	}
	return commands, nil
}

func (p *shellParser) parsePipeline() ([]ShellCommand, error) {
	commands, err := p.parseSimple()
	if err != nil {
		return nil, err
	}
	for p.peek() == "|" {
		p.operators = append(p.operators, p.take().Raw)
		next, err := p.parseSimple()
		if err != nil {
			return nil, err
		}
		commands = append(commands, next...)
	}
	return commands, nil
}

// parseSimple 处理子 shell、命令组与普通命令。
func (p *shellParser) parseSimple() ([]ShellCommand, error) {
	if p.peek() == "(" {
		p.take()
		p.grouped = true
		commands, err := p.parseList(map[string]struct{}{")": {}})
		if err != nil {
			return nil, err
		}
		if p.peek() != ")" || len(commands) == 0 {
			return nil, errors.New("unclosed or empty subshell")
		}
		p.take()
		return commands, nil
	}

	// `{ ... }` 组在源实现里也有这个分支，但 `{` 不在运算符表里，
	// 所以 peek() 永远不会返回 "{"——那个分支是死代码。
	// 这里不实现它，行为保持一致。

	var argv []string
	var assignments []string
	var redirections [][2]string

	for p.index < len(p.tokens) {
		token := p.take()

		if token.Kind == "op" {
			switch token.Raw {
			case ")", "}":
				p.index--
				goto done
			case ";", "&", "&&", "||", "|":
				p.index--
				goto done
			case "<<", "<<<", "<>":
				return nil, errors.New("heredoc and complex redirection are not inspectable")
			}

			if p.index >= len(p.tokens) || p.tokens[p.index].Kind != "word" {
				return nil, errors.New("redirection missing target")
			}
			targetRaw := p.take().Raw
			target, valueErr := WordValue(targetRaw, p.dialect)
			if valueErr != nil {
				return nil, valueErr
			}

			if token.Raw == ">&" || token.Raw == "<&" {
				if !isDigits(target) {
					return nil, errors.New("dynamic file descriptor redirection is not inspectable")
				}
				// **偏离源实现**：源实现只对 `<`/`>`/`>>`/`&>` 等 pop 前导数字，
				// 漏了 `>&`/`<&`。于是 `cmd 2>&1` 解析出来 argv 是 [cmd 2]，
				// 那个 `2` 会被当成参数传给程序。这里一并 pop 掉。
				if len(argv) > 0 && isDigits(argv[len(argv)-1]) {
					argv = argv[:len(argv)-1]
				}
			} else if len(argv) > 0 && isDigits(argv[len(argv)-1]) &&
				(token.Raw == "<" || token.Raw == ">" || token.Raw == ">>" ||
					token.Raw == "&>" || token.Raw == "&>>" || token.Raw == ">|") {
				// `2>&1` 这类：数字紧贴在运算符前，那是 fd 不是参数
				argv = argv[:len(argv)-1]
			}
			redirections = append(redirections, [2]string{token.Raw, target})
			continue
		}

		if len(argv) == 0 && len(redirections) == 0 && assignmentPattern.MatchString(token.Raw) {
			assignments = append(assignments, token.Raw)
			continue
		}

		value, valueErr := WordValue(token.Raw, p.dialect)
		if valueErr != nil {
			return nil, valueErr
		}

		if len(argv) == 0 {
			if _, reserved := reservedWords[value]; reserved {
				return nil, fmt.Errorf("shell control construct is not inspectable: %s", value)
			}
			if value == "{" && token.Raw == "{" {
				return nil, errors.New("invalid command group")
			}
		}
		argv = append(argv, value)
	}

done:
	if len(argv) == 0 && len(assignments) == 0 && len(redirections) == 0 {
		return nil, errors.New("missing command")
	}
	return []ShellCommand{{Argv: argv, Assignments: assignments, Redirections: redirections}}, nil
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}
