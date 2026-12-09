package tools

import (
	"fmt"
	"strings"
)

// 持久终端的常量。对应 tools/terminal.py:31 / 268 / 311。
const (
	// TerminalDefaultTimeoutSeconds 是默认超时。
	TerminalDefaultTimeoutSeconds = 120
	// TerminalPollIntervalSeconds 是轮询完成标志的间隔。
	//
	// **0.05 秒**：够快让短命令感觉即时，够慢不至于把 CPU 打满。
	TerminalPollIntervalSeconds = 0.05
	// TerminalScratchPrefix 是临时工作目录的前缀。
	TerminalScratchPrefix = "chiron_sh_"
	// TerminalBlockedExitCode 是命令被策略拒绝时的退出码。
	//
	// **-1**：与任何真实退出码都不同，调用方一眼能看出
	// 「它根本没跑」而不是「跑了但失败」。
	TerminalBlockedExitCode = -1
	// TerminalTimeoutExitCode 是超时的退出码。
	TerminalTimeoutExitCode = -1
)

// 持久终端的四种结局。
const (
	// TerminalOutcomeOK 表示命令跑完了。
	TerminalOutcomeOK = "ok"
	// TerminalOutcomeBlocked 表示命令被策略拒绝。
	TerminalOutcomeBlocked = "blocked"
	// TerminalOutcomeShellExited 表示 shell 进程死了。
	TerminalOutcomeShellExited = "shell-exited"
	// TerminalOutcomeTimedOut 表示超时。
	TerminalOutcomeTimedOut = "timed-out"
)

// TerminalResult 是一次持久命令执行的结果。
type TerminalResult struct {
	Output string
	// ExitCode 是退出码。
	ExitCode int
	// Persistent 表示会话仍是活的、可继续用。
	Persistent bool
	// Reset 表示会话已被丢弃，下次会重建。
	Reset bool
	// Outcome 是结局分类。
	Outcome string
}

// AsDict 把结果转成映射。
//
// 对应 `execute` 的各个返回点。**只写存在的键**：
//
//	`reset` 只在会话被丢弃时出现
//	成功时不写 `reset` —— 写了会让调用方以为要重建
func (r TerminalResult) AsDict() map[string]any {
	out := map[string]any{
		"output":     r.Output,
		"exit_code":  r.ExitCode,
		"persistent": r.Persistent,
	}
	if r.Reset {
		out["reset"] = true
	}
	return out
}

// ---------- 会话复用 ----------

// ShouldReuseTerminalProcess 判断能否复用已有的 shell 进程。
//
// 对应 `_get_proc` 里的 `if proc is not None and proc.returncode is None`。
//
// **两个条件都要满足**：存在，且**还没退出**。只判存在的话
// 会往一个死进程的 stdin 里写，然后拿到一次 BrokenPipe。
func ShouldReuseTerminalProcess(exists bool, exited bool) bool {
	return exists && !exited
}

// TerminalProcessEntry 是进程表里的一条。
type TerminalProcessEntry struct {
	Key    string
	Exited bool
}

// PruneTerminalProcesses 找出该回收的进程键。
//
// 对应 `_prune_procs`。**在每次取进程前都调**：不调的话进程表
// 会随会话数单调增长，而死进程的 session/job 句柄也不会释放。
//
// 返回的键由调用方负责连带清理 `levels` / `sessions` / `jobs`
// 三张表——**四张表必须一起清**，只清 procs 会留下悬空引用。
func PruneTerminalProcesses(entries []TerminalProcessEntry) []string {
	dead := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Exited {
			dead = append(dead, entry.Key)
		}
	}
	return dead
}

// NeedsTerminalWorkspaceScratch 判断是否要给临时目录一个工作区基底。
//
// 对应 `_needs_workspace_scratch`。**两处判定**：
//
//  1. 隔离层级未知 → 退回旧判据「这个键有会话吗」
//  2. 层级 rank >= LOW_IL → 需要
//
// 第 1 步的退回很重要：隔离模块异常时**不阻断命令执行**，
// 而是用「有没有会话」这个保守判据。判错的代价只是临时目录
// 放错位置，而抛异常会让命令完全跑不了。
func NeedsTerminalWorkspaceScratch(levelKnown bool, levelRank, lowILRank int,
	hasSession bool) bool {

	if !levelKnown {
		return hasSession
	}
	return levelRank >= lowILRank
}

// ---------- 执行结局 ----------

// ClassifyTerminalOutcome 判定一次执行该返回什么。
//
// 对应 `execute` 的五个返回点。**三种「会话不再可用」的形态
// 各有不同的消息，但 `persistent` 都是 false、`reset` 都是 true**：
//
//	write-failed → `[shell exited — reset]`
//	exited       → `[shell exited: code N — reset]`
//	timed-out    → 部分输出 + `[timed out after Ns — shell reset]`
//
// 三者的共同点：**会话已经没了**。`persistent: false` 告诉调用方
// 下次要重建，`reset: true` 告诉用户这次不是命令的错。
//
// 超时那条**带上已产生的部分输出**：丢掉的话用户看不到任何线索，
// 只能猜「是卡在哪一步」。
func ClassifyTerminalOutcome(input TerminalOutcomeInput) TerminalResult {
	// 1. **被策略拒绝**
	if input.BlockedReason != "" {
		return TerminalResult{
			Output:     "[blocked: " + input.BlockedReason + "] command not allowed in sandbox",
			ExitCode:   TerminalBlockedExitCode,
			Persistent: true,
			Outcome:    TerminalOutcomeBlocked,
		}
	}

	// 2. **写管道失败** —— shell 已经死了
	if input.WriteFailed {
		return TerminalResult{
			Output:     "[shell exited — reset]",
			ExitCode:   TerminalBlockedExitCode,
			Persistent: false,
			Reset:      true,
			Outcome:    TerminalOutcomeShellExited,
		}
	}

	// 3. **shell 进程退出**
	if input.Exited {
		return TerminalResult{
			Output:     fmt.Sprintf("[shell exited: code %d — reset]", input.ExitCode),
			ExitCode:   input.ExitCode,
			Persistent: false,
			Reset:      true,
			Outcome:    TerminalOutcomeShellExited,
		}
	}

	// 4. **超时**
	if input.TimedOut {
		partial := input.Output
		prefix := ""
		if partial != "" {
			prefix = partial + "\n"
		}
		return TerminalResult{
			Output: prefix + fmt.Sprintf(
				"[timed out after %ds — shell reset]", input.TimeoutSeconds),
			ExitCode:   TerminalTimeoutExitCode,
			Persistent: false,
			Reset:      true,
			Outcome:    TerminalOutcomeTimedOut,
		}
	}

	// 5. 成功
	return TerminalResult{
		Output:     input.Output,
		ExitCode:   input.ExitCode,
		Persistent: true,
		Outcome:    TerminalOutcomeOK,
	}
}

// TerminalOutcomeInput 是结局判定的观测值。
type TerminalOutcomeInput struct {
	// BlockedReason 是策略拒绝的原因（空表示没有）。
	BlockedReason string
	// WriteFailed 表示往 stdin 写入失败。
	WriteFailed bool
	// Exited 表示 shell 进程在轮询期间退出。
	Exited bool
	// TimedOut 表示轮询耗尽超时。
	TimedOut bool
	// ExitCode 是命令或 shell 的退出码。
	ExitCode int
	// TimeoutSeconds 是本次超时设置。
	TimeoutSeconds int
	// Output 是已产生的输出（超时时有部分内容）。
	Output string
}

// ShouldTimeOutTerminal 判定轮询是否该判超时。
//
// 对应 `while elapsed < timeout: ... else: 超时`。**Python 的
// `while...else` 在循环未被 break 时执行**，所以「超时」等于
// 「`elapsed` 涨到 `timeout` 而完成标志始终没出现」。
//
// 三个参数的顺序即判定顺序：**完成标志优先于超时**——
// 恰好在最后一刻完成的命令应该算成功。
func ShouldTimeOutTerminal(done bool, shellExited bool,
	elapsed, timeout float64) bool {

	if done {
		return false
	}
	if shellExited {
		return false
	}
	return elapsed >= timeout
}

// NextTerminalElapsed 累加一次轮询的耗时。
//
// **用累加而不是读时钟**：源实现就是 `elapsed += 0.05`，这让
// 超时判定与墙钟解耦——系统时间被改、进程被挂起都不会让
// 超时提前或延后触发。
func NextTerminalElapsed(elapsed float64) float64 {
	return elapsed + TerminalPollIntervalSeconds
}

// ---------- 临时目录 ----------

// TerminalScratchPaths 是一次执行用到的三个临时文件。
type TerminalScratchPaths struct {
	Out  string
	Code string
	Done string
}

// BuildTerminalScratchPaths 构造三个临时文件的路径。
//
// 对应 `out_file` / `code_file` / `done_file`。**三个文件分工**：
//
//	`out`  → 命令的 stdout + stderr（`> file 2>&1`）
//	`code` → 退出码（`echo $?` / `echo %errorlevel%`）
//	`done` → 完成标志（`touch` / `type nul >`）
//
// `done` 单独存在而不是靠 `code` 判断：**退出码文件可能在命令
// 写完退出码之前就被读到**（写是两次独立的 shell 操作）。
// 一个空文件是最可靠的「全部结束了」信号。
func BuildTerminalScratchPaths(workdir string, isWindows bool) TerminalScratchPaths {
	separator := "/"
	if isWindows {
		separator = `\`
	}
	join := func(name string) string {
		return workdir + separator + name
	}
	return TerminalScratchPaths{
		Out:  join("out.txt"),
		Code: join("code.txt"),
		Done: join("done.txt"),
	}
}

// BuildTerminalShellLines 构造写进 shell 的三行脚本文本。
//
// 对应 `execute` 里的 `lines` 元组。**两个平台的语法不同**：
//
//	Windows：`echo %errorlevel%` + `type nul >`
//	POSIX：  `echo $?` + `touch`
//
// 三行必须**按序执行且互不依赖**：任何一行失败都不该影响
// 后两行，否则 `done` 永远不出现，命令会一直等到超时。
func BuildTerminalShellLines(command string, paths TerminalScratchPaths,
	isWindows bool) []string {

	outRedirect := command + ` > "` + paths.Out + `" 2>&1`
	if isWindows {
		return []string{
			outRedirect,
			`echo %errorlevel% > "` + paths.Code + `"`,
			`type nul > "` + paths.Done + `"`,
		}
	}
	return []string{
		outRedirect,
		`echo $? > "` + paths.Code + `"`,
		`touch "` + paths.Done + `"`,
	}
}

// BuildTerminalCDLine 构造进入工作区的第一行。
//
// 对应 `_get_proc` 里的 `cd /d "{ws}"`（Windows）/ `cd "{ws}"`（POSIX）。
//
// **Windows 的 `/d` 不能省**：不加它 `cd` 不切换盘符，
// 而影子工作区经常在另一个盘上——那时 shell 会留在原盘，
// 之后所有相对路径都指向错误的位置。
func BuildTerminalCDLine(workspace string, isWindows bool) string {
	if isWindows {
		return `cd /d "` + workspace + `"` + "\n"
	}
	return `cd "` + workspace + `"` + "\n"
}

// ---------- 门控 ----------

// ShouldRunPersistentShell 判断能否执行一条持久命令。
//
// 对应 `persistent_shell` 开头的 `if not command.strip()`。
// **空白也算空**：一串空格跑不出任何东西，而它会走完整个
// 临时目录创建 + 轮询流程。
func ShouldRunPersistentShell(command string) (bool, string) {
	if strings.TrimSpace(command) == "" {
		return false, "command is required"
	}
	return true, ""
}

// ---------- 描述 ----------

// DescribeTerminalResult 返回执行结果的一行描述。
func DescribeTerminalResult(result TerminalResult) string {
	state := "persistent"
	if result.Reset {
		state = "reset"
	}
	return fmt.Sprintf("terminal: %s exit=%d %s (%d chars)",
		result.Outcome, result.ExitCode, state, len([]rune(result.Output)))
}

// DescribeTerminalPrune 返回回收结果的一行描述。
func DescribeTerminalPrune(keys []string) string {
	if len(keys) == 0 {
		return "terminal prune: nothing to reclaim"
	}
	return fmt.Sprintf("terminal prune: %d process(es) reclaimed [%s]",
		len(keys), strings.Join(keys, ", "))
}
