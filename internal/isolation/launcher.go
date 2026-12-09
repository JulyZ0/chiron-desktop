package isolation

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// 启动器退出码。对应 _low_il_launcher.py:7 及 sys.exit 的约定。
const (
	// ExitUsage 表示参数有问题（缺少命令、层级名非法）。
	ExitUsage = 2
	// ExitNotFound 表示找不到要执行的程序。
	ExitNotFound = 127
	// ExitCannotExecute 表示找到了但执行失败。
	ExitCannotExecute = 126
)

// LauncherSeparator 分隔启动器自身参数与要执行的命令。
//
// 对应 SEPARATOR。用 `--` 而不是靠位置：命令本身可能也带 `-` 开头的参数，
// 没有分隔符就无法区分。
const LauncherSeparator = "--"

// SplitLauncherArgv 把参数拆成「启动器的」与「要执行的」两段。
//
// 对应 _split_argv。没有分隔符时整段都是启动器参数，命令为空——
// 这种情形下调用方应报错退出（缺少要执行的命令）。
func SplitLauncherArgv(argv []string) (ownArgs []string, command []string) {
	for index, item := range argv {
		if item == LauncherSeparator {
			return argv[:index], argv[index+1:]
		}
	}
	return argv, nil
}

// ParseLevelArg 从启动器参数里取 `--level=` 的值。
//
// 对应 _level_of。没有该参数时返回空串（由 parse_level 决定默认值）。
//
// 只认 `--level=X` 这种等号形式，不认 `--level X`：分隔符是 `--`，
// 用空格形式会让 `--level high -- cmd` 的解析产生歧义。
func ParseLevelArg(ownArgs []string) string {
	for _, item := range ownArgs {
		if value, found := strings.CutPrefix(item, "--level="); found {
			return value
		}
	}
	return ""
}

// LauncherPlan 是启动器的执行计划。
type LauncherPlan struct {
	// Level 是解析出的隔离层级，空串表示用默认。
	Level string
	// Command 是要执行的命令。
	Command []string
}

// PlanLauncher 解析启动器参数并校验。
//
// 对应 _low_il_launcher.py 的 main 前半段。返回的错误带退出码，
// 调用方直接用它退出即可。
func PlanLauncher(argv []string) (LauncherPlan, int, error) {
	ownArgs, command := SplitLauncherArgv(argv)

	if len(command) == 0 {
		return LauncherPlan{}, ExitUsage, errors.New("[isolation] low_il launcher: 缺少要执行的命令")
	}

	levelText := ParseLevelArg(ownArgs)
	level, err := ParseLevel(levelText)
	if err != nil {
		return LauncherPlan{}, ExitUsage, fmt.Errorf("[isolation] FATAL: %w", err)
	}

	return LauncherPlan{Level: string(level), Command: command}, 0, nil
}

// LaunchPlan 把执行结果映射成退出码。
//
// 对应 main 里对 FileNotFoundError / OSError 的处理。分开映射的意义：
// 127 与 126 在 shell 约定里有明确含义（找不到 / 不可执行），
// 脚本能据此做不同处理。
func LaunchPlanExitCode(err error) int {
	if err == nil {
		return 0
	}
	var pathErr *PathError
	if errors.As(err, &pathErr) {
		if pathErr.Op == "find" {
			return ExitNotFound
		}
		return ExitCannotExecute
	}
	return ExitCannotExecute
}

// PathError 描述可执行文件查找或执行阶段的失败。
type PathError struct {
	Op   string // "find" 或 "execute"
	Path string
	Err  error
}

func (e *PathError) Error() string {
	if e.Op == "find" {
		return fmt.Sprintf("[isolation] 无法找到可执行文件: %s", e.Path)
	}
	return fmt.Sprintf("[isolation] 执行失败: %v", e.Err)
}

func (e *PathError) Unwrap() error { return e.Err }

// StatusReport 是 status 命令的输出结构。
// StatusJSON 返回 status 命令的 JSON 输出。
//
// 复用 status.go 里已有的 StatusReport：那是真正的状态结构，
// 这里是给 CLI 用的序列化包装。
//
// 对应 `json.dumps(info, ensure_ascii=False, indent=2)`。
// 用缩进而非紧凑：这个输出是给人看的（运维排障时直接读）。
func StatusJSON(report StatusReport) (string, error) {
	encoded, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// StatusSummary 返回 status 命令的人类可读摘要。
//
// 对应 __main__.py 里打到 stderr 的那几行。JSON 给机器看，摘要给人看——
// 排障时先看摘要能省掉扫一遍 JSON 的时间。
func StatusSummary(report StatusReport) string {
	var builder strings.Builder
	builder.WriteString("请求档位: " + report.Requested + "\n")
	builder.WriteString("实际生效: " + report.Effective)
	if report.Degraded && len(report.Reasons) > 0 {
		builder.WriteString("  → 已降级: " + strings.Join(report.Reasons, "; "))
	}
	builder.WriteString("\n")

	if !report.Capabilities.IsWindows {
		builder.WriteString("非 Windows 平台：使用 POSIX setrlimit 路径。\n")
	}
	return builder.String()
}

// RevokeJSON 返回 revoke 命令的 JSON 输出。
//
// 对应 `json.dumps(result, ensure_ascii=False, indent=2)`。
func RevokeJSON(result map[string]any) (string, error) {
	encoded, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// RevokeSummary 返回 revoke 命令的说明。
//
// 对应 __main__.py 最后那行。说清「撤了什么」与「什么不用撤」：
// Job Object 与 Low IL 是进程级的，进程退出就自动消失，
// 不需要也没有办法显式撤销。
const RevokeSummary = "已撤销。Job Object 与 Low IL 是进程级的，随进程退出自动消失。"
