package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 沙箱执行的资源与输出常量。对应 tools/sandbox.py:951-961。
const (
	// SandboxMemLimitBytes 是内存上限。
	SandboxMemLimitBytes = 512 * 1024 * 1024
	// SandboxCPULimitSeconds 是 CPU 时间上限。
	SandboxCPULimitSeconds = 30
	// SandboxFileLimitBytes 是单文件写入上限。
	SandboxFileLimitBytes = 10 * 1024 * 1024

	// MustExecuteMaxOutputBytes 是执行输出的总上限。
	MustExecuteMaxOutputBytes = 512 * 1024
	// ExecuteHeadBytes 是截断时保留的头部字节数。
	ExecuteHeadBytes = 8 * 1024
	// ExecuteTailBytes 是截断时保留的尾部字节数。
	ExecuteTailBytes = 2 * 1024

	// ExecOffloadDir 是输出落盘的相对目录。
	ExecOffloadDir = ".chiron/exec"
	// ExecOffloadKeep 是保留的日志文件数。
	ExecOffloadKeep = 40
	// ExecOffloadPrefix 是日志文件名前缀。
	ExecOffloadPrefix = "exec-"
	// ExecOffloadSuffix 是日志文件名后缀。
	ExecOffloadSuffix = ".log"
	// ExecOffloadStampLayout 是文件名里的时间戳格式。
	ExecOffloadStampLayout = "20060102-150405"
	// ExecReplacementRune 是非法 UTF-8 字节的替代字符。
	ExecReplacementRune = "\uFFFD"
)

// ---------- 截断 ----------

// ExecuteOutputTruncation 是一次输出的截断结果。
type ExecuteOutputTruncation struct {
	// Text 是截断后的文本。
	Text string
	// Truncated 表示是否发生了截断。
	Truncated bool
	// Omitted 是被省略的字节数。
	Omitted int64
}

// TruncateExecuteOutput 把执行输出截断到上限。
//
// 对应 `truncate_execute_output`。**按字节判定，头部与尾部分别
// 保留 8 KiB 与 2 KiB**：
//
//	头部是命令回显与最早的输出，能看出「跑了什么」
//	尾部是错误堆栈与最后的结果，能看出「为什么失败」
//
// 中间被省略的部分给出**确切的字节数**，而不是一个模糊的
// 「输出过长」。
//
// **解码用「替换非法字节」而不是严格模式**：8 KiB 的边界
// 几乎必然切在多字节字符中间（中文 3 字节）。严格解码会让
// 整段输出因为一个断字变成空，而替换只是多一个 U+FFFD。
func TruncateExecuteOutput(text string) ExecuteOutputTruncation {
	encoded := []byte(text)
	if len(encoded) <= MustExecuteMaxOutputBytes {
		return ExecuteOutputTruncation{Text: text}
	}

	head := decodeReplacing(encoded[:ExecuteHeadBytes])
	tail := decodeReplacing(encoded[len(encoded)-ExecuteTailBytes:])
	omitted := int64(len(encoded) - ExecuteHeadBytes - ExecuteTailBytes)

	return ExecuteOutputTruncation{
		Text: fmt.Sprintf("%s\n... [%d bytes truncated] ...\n%s",
			head, omitted, tail),
		Truncated: true,
		Omitted:   omitted,
	}
}

// decodeReplacing 解码 UTF-8 并把非法字节替换成替代字符。
//
// 对应 Python 的 `decode("utf-8", errors="replace")`。
func decodeReplacing(raw []byte) string {
	return strings.ToValidUTF8(string(raw), ExecReplacementRune)
}

// ---------- 落盘 ----------

// ExecuteOffload 是一次输出落盘的结果。
type ExecuteOffload struct {
	// Text 是交给调用方的文本。
	Text string
	// Truncated 表示是否截断。
	Truncated bool
	// RelPath 是落盘文件的相对路径（空表示没落盘）。
	RelPath string
	// Omitted 是被省略的字节数。
	Omitted int64
}

// BuildExecuteOffloadFileName 构造一个落盘文件名。
//
// 对应 `offload_execute_output` 里的命名。**四段**：
//
//	exec-{stamp}-{pid}-{kind}.log
//
// 带 pid 是因为多个 worker 可能在同一秒各自落盘。带 kind 是因为
// 一次执行可能同时落 stdout 与 stderr——同名会互相覆盖，而
// 覆盖掉的那份恰恰是另一半的日志。
//
// **重名时追加 `-{counter}`，counter 从 1 开始**。
func BuildExecuteOffloadFileName(stamp string, pid int, kind string,
	exists func(string) bool) string {

	base := ExecOffloadPrefix + stamp + "-" + strconv.Itoa(pid) + "-" + kind
	candidate := base + ExecOffloadSuffix

	if exists == nil {
		return candidate
	}
	counter := 1
	for exists(candidate) {
		candidate = base + "-" + strconv.Itoa(counter) + ExecOffloadSuffix
		counter++
	}
	return candidate
}

// FormatExecuteOffloadDir 返回落盘目录的相对路径。
func FormatExecuteOffloadDir() string {
	return filepath.ToSlash(ExecOffloadDir)
}

// FormatExecuteOffloadRelativePath 返回落盘文件的相对路径。
func FormatExecuteOffloadRelativePath(fileName string) string {
	return FormatExecuteOffloadDir() + "/" + fileName
}

// OffloadExecuteOutput 处理一次超限输出的落盘。
//
// 对应 `offload_execute_output`。**三条分支**：
//
//  1. 不超限 → 原样返回，不落盘
//  2. **落盘成功** → head + 带路径的提示 + tail，返回相对路径
//  3. **落盘失败** → head + 纯字节数提示 + tail，返回空路径
//
// 第 3 条不能连累执行结果：落盘失败只是「没有完整文件」，
// 截断本身仍然有效。
//
// 成功时的提示**必须给出「怎么读回中间部分」**：只说「已保存
// 到 X」而不说怎么读，等于没说——模型会去猜路径格式。
func OffloadExecuteOutput(text, kind, stamp string, pid int,
	writeFile func(name string, data []byte) (string, error)) ExecuteOffload {

	encoded := []byte(text)
	if len(encoded) <= MustExecuteMaxOutputBytes {
		return ExecuteOffload{Text: text}
	}

	head := decodeReplacing(encoded[:ExecuteHeadBytes])
	tail := decodeReplacing(encoded[len(encoded)-ExecuteTailBytes:])
	omitted := int64(len(encoded) - ExecuteHeadBytes - ExecuteTailBytes)

	relPath := ""
	if writeFile != nil {
		if written, err := writeFile(kind, encoded); err == nil {
			relPath = written
		}
	}

	if relPath == "" {
		// **落盘失败：退回纯字节数提示**
		return ExecuteOffload{
			Text: fmt.Sprintf("%s\n... [%d bytes truncated] ...\n%s",
				head, omitted, tail),
			Truncated: true,
			Omitted:   omitted,
		}
	}

	notice := fmt.Sprintf(
		"\n... [%d bytes truncated of %d total; FULL output saved at %s — "+
			"read the middle with read_file(path=%q, offset=N) or narrow it "+
			"with grep_files(query, root=%q)] ...\n",
		omitted, len(encoded), relPath, relPath, FormatExecuteOffloadDir())

	return ExecuteOffload{
		Text:      head + notice + tail,
		Truncated: true,
		RelPath:   relPath,
		Omitted:   omitted,
	}
}

// PruneExecuteLogs 剪枝落盘目录，只保留最新的若干个。
//
// 对应 `_prune_exec_logs`。**按 mtime 降序保留前 40 个**：
//
//	最新的日志最可能被用到。按名字排序会使「同一天内的多个
//	文件」顺序错乱（`-10` 排在 `-2` 前面）。
//
// 单个删除失败不影响其余；列目录失败直接返回——
// 剪枝是维护动作，失败不该让执行报错。
func PruneExecuteLogs(folder string, keep int) int {
	if keep <= 0 {
		keep = ExecOffloadKeep
	}

	entries, err := os.ReadDir(folder)
	if err != nil {
		return 0
	}

	type logFile struct {
		name    string
		modTime time.Time
	}
	logs := make([]logFile, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ExecOffloadSuffix) {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		logs = append(logs, logFile{name: entry.Name(), modTime: info.ModTime()})
	}

	// **按 mtime 降序**
	sort.Slice(logs, func(left, right int) bool {
		return logs[left].modTime.After(logs[right].modTime)
	})

	removed := 0
	for index := keep; index < len(logs); index++ {
		if removeErr := os.Remove(filepath.Join(folder, logs[index].name)); removeErr == nil {
			removed++
		}
	}
	return removed
}

// ---------- 载荷附加 ----------

// AttachExecuteLogPaths 把日志路径附加到执行载荷上。
//
// 对应 `_attach_log_paths`。**三处条件写入**：
//
//	stdout_log  非空 → 写
//	stderr_log  非空 → 写
//	**任一非空** → 写 log_note
//
// 第 3 条的「任一」而不是「都有」：只有 stderr 落盘时也需要
// 告诉调用方文件在哪，而 note 里的目录与保留数量是共享的。
func AttachExecuteLogPaths(payload map[string]any, stdoutLog, stderrLog string) {
	if payload == nil {
		return
	}
	if stdoutLog != "" {
		payload["stdout_log"] = stdoutLog
	}
	if stderrLog != "" {
		payload["stderr_log"] = stderrLog
	}
	if stdoutLog != "" || stderrLog != "" {
		payload["log_note"] = fmt.Sprintf(
			"full output under %s/ (keeps the latest %d files)",
			FormatExecuteOffloadDir(), ExecOffloadKeep)
	}
}

// FormatExecuteOffloadStamp 把时间格式化成文件名里的时间戳。
func FormatExecuteOffloadStamp(moment time.Time) string {
	return moment.Format(ExecOffloadStampLayout)
}

// ---------- 描述 ----------

// DescribeExecuteTruncation 返回截断结果的一行描述。
func DescribeExecuteTruncation(result ExecuteOutputTruncation) string {
	if !result.Truncated {
		return "execute output: complete"
	}
	return fmt.Sprintf("execute output: truncated, %d byte(s) omitted "+
		"(head %d + tail %d kept)", result.Omitted, ExecuteHeadBytes, ExecuteTailBytes)
}

// DescribeExecuteOffload 返回落盘结果的一行描述。
func DescribeExecuteOffload(result ExecuteOffload) string {
	if !result.Truncated {
		return "execute offload: not needed"
	}
	if result.RelPath == "" {
		return fmt.Sprintf("execute offload: unavailable, %d byte(s) omitted",
			result.Omitted)
	}
	return fmt.Sprintf("execute offload: %s (%d byte(s) omitted)",
		result.RelPath, result.Omitted)
}
