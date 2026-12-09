// Package backends 定义文件系统后端的协议与结果类型。
//
// 对应 python-engine/app/backends/protocol.py。
package backends

import (
	"fmt"
	"strings"
)

// 协议的默认值。对应 protocol.py 里的参数默认值。
const (
	// DefaultReadLimit 是 read 的默认行数上限。
	//
	// 200：与 `tools` 包的 ReadFileDefaultLimit（2000）不同——
	// 200 是**后端层**的默认，工具层会显式传更大的值。
	// 后端默认保守，避免一次读取打爆内存。
	DefaultReadLimit = 200
	// DefaultGrepMaxResults 是 grep 的默认命中上限。
	DefaultGrepMaxResults = 100
	// DefaultPath 是相对路径的默认值。
	DefaultPath = "."
)

// ReadResult 是一次文本读取的结果。
//
// **错误放在结果里而不抛异常**。这一点贯穿整个协议包：
// 源实现的所有方法都返回带 `error` 字段的结果对象，
// 调用方写 `if result.error: ...`。
//
// Go 版保留这个形状而不是改成 `(Result, error)` 返回：
// 改形状会让所有调用点的控制流都变，而迁移的目标是行为等价。
type ReadResult struct {
	Path       string
	Content    string
	TotalLines int
	Offset     int
	Limit      int
	Truncated  bool
	// Error 为空表示成功。
	//
	// **成功与错误可以共存**：部分读取成功后又遇到错误时，
	// Content 有内容而 Error 非空。调用方要能同时看到两者。
	Error string
}

// HasError 判断是否有错误。
func (r ReadResult) HasError() bool { return r.Error != "" }

// ReadBytesResult 是一次二进制读取的结果。
type ReadBytesResult struct {
	Path  string
	Data  []byte
	Error string
}

// HasError 判断是否有错误。
func (r ReadBytesResult) HasError() bool { return r.Error != "" }

// FileStat 是一个路径的元信息。
type FileStat struct {
	Path   string
	Size   int64
	IsFile bool
	MTime  float64
}

// WriteResult 是一次写入的结果。
type WriteResult struct {
	Path         string
	BytesWritten int
	Error        string
}

// HasError 判断是否有错误。
func (r WriteResult) HasError() bool { return r.Error != "" }

// EditResult 是一次精确替换的结果。
type EditResult struct {
	Path        string
	Occurrences int
	Error       string
}

// HasError 判断是否有错误。
func (r EditResult) HasError() bool { return r.Error != "" }

// DeleteResult 是一次删除的结果。
type DeleteResult struct {
	Path    string
	Deleted bool
	Error   string
}

// HasError 判断是否有错误。
func (r DeleteResult) HasError() bool { return r.Error != "" }

// LsResult 是一次目录列举的结果。
type LsResult struct {
	Entries []string
	Error   string
}

// HasError 判断是否有错误。
func (r LsResult) HasError() bool { return r.Error != "" }

// GlobResult 是一次模式匹配的结果。
type GlobResult struct {
	Paths []string
	// Truncated 表示结果被截断。
	//
	// **截断与错误是独立的两件事**：截断意味着「还有更多」，
	// 错误意味着「这次没拿到」。调用方对两者的处理完全不同——
	// 截断可以调小范围重试，错误要报告给用户。
	Truncated bool
	// Reason 是截断的原因。
	Reason string
	Error  string
}

// HasError 判断是否有错误。
func (r GlobResult) HasError() bool { return r.Error != "" }

// GrepMatch 是一条匹配。
type GrepMatch struct {
	Path       string
	LineNumber int
	Line       string
}

// GrepResult 是一次内容搜索的结果。
type GrepResult struct {
	Matches   []GrepMatch
	Truncated bool
	Reason    string
	Error     string
}

// HasError 判断是否有错误。
func (r GrepResult) HasError() bool { return r.Error != "" }

// ExecuteResult 是一次命令执行的结果。
type ExecuteResult struct {
	Output string
	// HasExitCode 表示 ExitCode 有效。
	//
	// **用布尔而不是哨兵值**：退出码可以是任何整数，
	// 没有哪个值能安全地表示「没有退出码」。
	HasExitCode bool
	ExitCode    int
	Truncated   bool
	Error       string
}

// HasError 判断是否有错误。
func (r ExecuteResult) HasError() bool { return r.Error != "" }

// Backend 是文件系统后端的协议。
//
// 对应 BackendProtocol。**十个方法**：九个文件操作加一个能力查询。
//
// `SupportsExecution` 是能力查询而不是文件操作：它告诉调用方
// 「这个后端能不能跑命令」，让上层在调用 Execute 之前就能
// 决定走别的路径，而不是拿一个「不支持」的错误。
type Backend interface {
	Read(path string, offset, limit int) ReadResult
	ReadBytes(path string) ReadBytesResult
	// Stat 返回 nil 表示路径不存在。
	//
	// **用 nil 而不是「带错误的空结果」**：不存在是正常情况
	// （检查文件是否存在），不是错误。
	Stat(path string) *FileStat
	Write(path, content string) WriteResult
	Edit(path, oldText, newText string) EditResult
	Delete(path string) DeleteResult
	Ls(path string) LsResult
	Glob(pattern, searchPath string) GlobResult
	Grep(pattern, searchPath string, maxResults int) GrepResult
	SupportsExecution() bool
}

// ExecutingBackend 是可执行命令的后端。
//
// 对应 ExecutingBackendProtocol。**它是 Backend 的扩展而不是
// 独立协议**：能执行的后端一定也是完整后端。
type ExecutingBackend interface {
	Backend
	Execute(command string, timeoutSeconds float64) ExecuteResult
}

// AppendingBackend 是可追加写入的后端。
//
// 对应 AppendingBackendProtocol。**它是独立协议，不嵌入 Backend**：
//
// 不是所有后端都支持追加——远程后端可能只支持整体覆盖。
// 把它做成独立协议，调用方就能用类型断言查能力：
//
//	if appender, ok := backend.(AppendingBackend); ok { ... }
//
// 若把它塞进 Backend，所有后端都被迫实现一个「不支持」的方法。
type AppendingBackend interface {
	Append(path, content string) WriteResult
}

// AsAppender 尝试把后端当作可追加后端。
//
// 对应 Python 的 `isinstance(backend, AppendingBackendProtocol)`。
// 返回 (可追加后端, 是否支持)。
func AsAppender(backend any) (AppendingBackend, bool) {
	appender, ok := backend.(AppendingBackend)
	return appender, ok
}

// AsExecutor 尝试把后端当作可执行后端。
func AsExecutor(backend any) (ExecutingBackend, bool) {
	executor, ok := backend.(ExecutingBackend)
	return executor, ok
}

// SupportsAppend 判断后端是否支持追加。
func SupportsAppend(backend any) bool {
	_, ok := AsAppender(backend)
	return ok
}

// ReadAllLimit 表示「读取全部内容」。
//
// **0 在后端约定里是「不限」而不是「用默认值」**。
// 这一点很容易写错：`edit_file` 要读整个文件才能做精确替换，
// `composite.Append` 要读整个文件才能拼接后写回。
// 若把 0 归一成 200，两者都会把文件截断。
const ReadAllLimit = 0

// NormalizeReadBounds 归一读取偏移与行数。
//
// **两个值都不做「默认化」**：
//
//	偏移负数 → 0（负偏移没有意义）
//	行数 <= 0 → **保留原值**（0 表示全部）
//
// 第二条是对上一轮实现的修正：当时把 0 归一成默认 200，
// 会让「读全部」的调用只拿到前 200 行。
func NormalizeReadBounds(offset, limit int) (int, int) {
	if offset < 0 {
		offset = 0
	}
	if limit < 0 {
		limit = ReadAllLimit
	}
	return offset, limit
}

// NormalizeGrepMaxResults 归一 grep 命中上限。
//
// **非正值用默认 100**，而不是「不限」：不限会让一次搜索
// 返回几十万条，把响应撑爆。
func NormalizeGrepMaxResults(maxResults int) int {
	if maxResults <= 0 {
		return DefaultGrepMaxResults
	}
	return maxResults
}

// NormalizePath 归一搜索路径。
func NormalizePath(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return DefaultPath
	}
	return trimmed
}

// ErrorResult 构造一个只带错误的读取结果。
func ErrorResult(path, message string) ReadResult {
	return ReadResult{Path: path, Error: message}
}

// DescribeRead 返回读取结果的一行描述。
func DescribeRead(result ReadResult) string {
	if result.HasError() {
		return fmt.Sprintf("read %s: error (%s)", result.Path, result.Error)
	}
	desc := fmt.Sprintf("read %s: %d line(s)", result.Path, result.TotalLines)
	if result.Truncated {
		desc += " (truncated)"
	}
	return desc
}

// DescribeGrep 返回搜索结果的一行描述。
//
// **截断与错误分开说**：把截断混进错误描述里会让调用方
// 分不清「还有更多」与「这次失败」。
func DescribeGrep(result GrepResult) string {
	if result.HasError() {
		return fmt.Sprintf("grep: error (%s)", result.Error)
	}
	desc := fmt.Sprintf("grep: %d match(es)", len(result.Matches))
	if result.Truncated {
		desc += " (truncated"
		if result.Reason != "" {
			desc += ": " + result.Reason
		}
		desc += ")"
	}
	return desc
}

// DescribeExecute 返回执行结果的一行描述。
func DescribeExecute(result ExecuteResult) string {
	if result.HasError() {
		return fmt.Sprintf("execute: error (%s)", result.Error)
	}
	if !result.HasExitCode {
		return "execute: ok (no exit code)"
	}
	return fmt.Sprintf("execute: exit %d", result.ExitCode)
}
