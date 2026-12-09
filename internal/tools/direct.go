package tools

import (
	"errors"
	"fmt"
	"strings"
)

// pythonValueOpts 是带值的 Python 选项。对应 _PYTHON_VALUE_OPTS。
//
// 这些选项后面跟一个值，解析时要跳过它——不跳过会把值当成脚本路径。
var pythonValueOpts = map[string]struct{}{
	"-X": {}, "-W": {}, "--check-hash-based-pycs": {},
}

// OperandKind 是 Python 操作数的类型。
type OperandKind string

const (
	// OperandScript 表示操作数是文件路径。
	OperandScript OperandKind = "script"
	// OperandStdin 表示从标准输入读代码（`python -`）。
	OperandStdin OperandKind = "stdin"
	// OperandInline 表示 `-c` 后面直接跟代码。
	OperandInline OperandKind = "inline"
	// OperandModule 表示 `-m` 后面跟模块名。
	OperandModule OperandKind = "module"
	// OperandNone 表示没有操作数（比如 `python --version`）。
	OperandNone OperandKind = "none"
)

// PythonOperand 是解析出的 Python 操作数。
type PythonOperand struct {
	Kind  OperandKind
	Value string
}

// ParseCommand 把一条命令解析成可直接执行的 argv。
//
// 对应 _parse_command。它比 ParseShellProgram 严格得多：
// 直接执行路径**不接受任何 shell 语法**，因为那些语法需要 shell 解释，
// 而走 shell 就绕过了逐条命令的白名单检查。
//
// 返回的第二个值是拒绝原因，空串表示可以执行。
func ParseCommand(command string) ([]string, string) {
	program, err := ParseShellProgram(command, DialectPOSIX)
	if err != nil {
		return nil, fmt.Sprintf("invalid command syntax: %v", err)
	}

	// 有运算符、分组或后台执行：说明调用方想跑 shell 脚本，
	// 那需要 shell 解释器——而走 shell 等于绕过白名单。
	if len(program.Operators) > 0 || program.Grouped || program.Asynchronous {
		return nil, "shell operators require a shell-aware execution entrypoint"
	}
	if len(program.Commands) != 1 {
		return nil, "expected exactly one command"
	}

	parsed := program.Commands[0]
	if len(parsed.Assignments) > 0 {
		return nil, "direct exec does not support assignments or redirections"
	}
	if len(parsed.Redirections) > 0 {
		return nil, "direct exec does not support assignments or redirections"
	}
	if len(parsed.Argv) == 0 {
		return nil, "direct exec does not support assignments or redirections"
	}

	parts := append([]string(nil), parsed.Argv...)
	exeName := NormalizeExe(parts[0])

	// 带路径分隔符的程序名直接拒：`./script.sh` 或 `/tmp/evil` 都会
	// 绕过白名单——白名单是按程序名匹配的，而路径可以指向任何东西。
	if strings.ContainsAny(parts[0], `/\`) {
		return nil, fmt.Sprintf("executable not allowed: %s", exeName)
	}
	if !ExeAllowed(exeName, false) {
		return nil, fmt.Sprintf("executable not allowed: %s", exeName)
	}

	if reason := OfflineDevReason(exeName, parts[1:]); reason != "" {
		return nil, reason
	}

	return parts, ""
}

// ParsePythonOperand 解析 Python 命令的操作数。
//
// 对应 _python_code_operand。需要它是因为 `python -c "..."` 的代码
// 是内联字符串，`python script.py` 的是文件——两者的检查方式完全不同。
//
// 返回的类型决定后续怎么查：
//   - inline：代码就在参数里，直接扫
//   - script：要读文件
//   - module：查模块白名单
//   - stdin：内容不在参数里，无法检查
func ParsePythonOperand(args []string) PythonOperand {
	index := 0

	for index < len(args) {
		arg := args[index]
		index++

		// `--` 之后全是位置参数
		if arg == "--" {
			for _, item := range args[index:] {
				if !strings.HasPrefix(item, "-") {
					return PythonOperand{Kind: OperandScript, Value: item}
				}
			}
			return PythonOperand{Kind: OperandNone}
		}

		// 单独的 `-` 表示从 stdin 读
		if arg == "-" {
			return PythonOperand{Kind: OperandStdin}
		}

		// 不以 `-` 开头：脚本路径
		if !strings.HasPrefix(arg, "-") {
			return PythonOperand{Kind: OperandScript, Value: arg}
		}

		// 长选项
		if strings.HasPrefix(arg, "--") {
			if _, takesValue := pythonValueOpts[arg]; takesValue {
				index++ // 跳过它的值
			}
			continue
		}

		// 短选项里带值的
		if _, takesValue := pythonValueOpts[arg]; takesValue {
			index++
			continue
		}

		// `-cm` 这类组合标志：找 c 或 m
		flags := strings.TrimLeft(arg, "-")
		if flags == "" {
			continue
		}

		for pos, char := range flags {
			if char != 'c' && char != 'm' {
				continue
			}

			attached := flags[pos+1:]
			value := attached
			if value == "" {
				if index < len(args) {
					value = args[index]
					index++
				}
			}

			kind := OperandModule
			if char == 'c' {
				kind = OperandInline
			}
			return PythonOperand{Kind: kind, Value: value}
		}
	}

	return PythonOperand{Kind: OperandNone}
}

// IsExecutableArgv 判断 argv 是否可以不经 shell 直接执行。
//
// 这是 ParseCommand 的宽松版本：只检查结构不检查白名单，
// 用于「这条命令能否直接 exec」这个判断。
func IsExecutableArgv(argv []string) error {
	if len(argv) == 0 {
		return errors.New("tools: argv 为空")
	}
	if strings.TrimSpace(argv[0]) == "" {
		return errors.New("tools: argv[0] 为空")
	}
	return nil
}
