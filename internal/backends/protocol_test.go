package backends

import (
	"errors"
	"strings"
	"testing"
)

func TestProtocolConstants(t *testing.T) {
	if DefaultReadLimit != 200 {
		t.Fatalf("读取默认应为 200，实际 %d", DefaultReadLimit)
	}
	if DefaultGrepMaxResults != 100 {
		t.Fatalf("grep 默认应为 100，实际 %d", DefaultGrepMaxResults)
	}
	if DefaultPath != "." {
		t.Fatalf("默认路径不对：%q", DefaultPath)
	}
}

// ---------- 结果类型 ----------

// **错误为空表示成功**。
func TestResultHasError(t *testing.T) {
	if (ReadResult{}).HasError() {
		t.Fatal("空错误应是成功")
	}
	if !(ReadResult{Error: "坏了"}).HasError() {
		t.Fatal("应判有错")
	}

	// 各类型都有 HasError
	if (ReadBytesResult{}).HasError() {
		t.Fatal("ReadBytes 空应成功")
	}
	if (WriteResult{Error: "x"}).HasError() != true {
		t.Fatal("Write 应判有错")
	}
	if (EditResult{Error: "x"}).HasError() != true {
		t.Fatal("Edit 应判有错")
	}
	if (DeleteResult{Error: "x"}).HasError() != true {
		t.Fatal("Delete 应判有错")
	}
	if (LsResult{Error: "x"}).HasError() != true {
		t.Fatal("Ls 应判有错")
	}
	if (GlobResult{Error: "x"}).HasError() != true {
		t.Fatal("Glob 应判有错")
	}
	if (GrepResult{Error: "x"}).HasError() != true {
		t.Fatal("Grep 应判有错")
	}
	if (ExecuteResult{Error: "x"}).HasError() != true {
		t.Fatal("Execute 应判有错")
	}
}

// **成功与错误可以共存**。
func TestReadResultPartialWithError(t *testing.T) {
	result := ReadResult{
		Path:    "big.log",
		Content: "前几行",
		Error:   "读取中断",
	}

	if !result.HasError() {
		t.Fatal("应判有错")
	}
	// **但内容仍在**
	if result.Content != "前几行" {
		t.Fatalf("部分内容应保留：%q", result.Content)
	}
}

// ---------- 边界归一 ----------

func TestNormalizeReadBounds(t *testing.T) {
	// 正常值
	offset, limit := NormalizeReadBounds(10, 50)
	if offset != 10 || limit != 50 {
		t.Fatalf("应保留：%d/%d", offset, limit)
	}

	// **负偏移夹到 0**
	offset, limit = NormalizeReadBounds(-5, 50)
	if offset != 0 {
		t.Fatalf("负偏移应夹到 0：%d", offset)
	}

	// **0 表示读全部，不归一成默认 200**
	_, limit = NormalizeReadBounds(0, 0)
	if limit != ReadAllLimit {
		t.Fatalf("0 应保留为 ReadAllLimit：%d", limit)
	}
	// 负数也归一成「读全部」
	_, limit = NormalizeReadBounds(0, -10)
	if limit != ReadAllLimit {
		t.Fatalf("负数应归一成 ReadAllLimit：%d", limit)
	}
	// **正值保留**
	_, limit = NormalizeReadBounds(0, 50)
	if limit != 50 {
		t.Fatalf("正值应保留：%d", limit)
	}
}

func TestNormalizeGrepMaxResults(t *testing.T) {
	if got := NormalizeGrepMaxResults(50); got != 50 {
		t.Fatalf("应保留：%d", got)
	}
	// **非正值用默认而不是不限**
	if got := NormalizeGrepMaxResults(0); got != DefaultGrepMaxResults {
		t.Fatalf("0 应用默认：%d", got)
	}
	if got := NormalizeGrepMaxResults(-1); got != DefaultGrepMaxResults {
		t.Fatalf("负数应用默认：%d", got)
	}
}

func TestNormalizePath(t *testing.T) {
	if got := NormalizePath(""); got != DefaultPath {
		t.Fatalf("空应用默认：%q", got)
	}
	if got := NormalizePath("   "); got != DefaultPath {
		t.Fatalf("空白应用默认：%q", got)
	}
	if got := NormalizePath("src"); got != "src" {
		t.Fatalf("应保留：%q", got)
	}
}

func TestErrorResult(t *testing.T) {
	result := ErrorResult("a.txt", "不存在")

	if result.Path != "a.txt" {
		t.Fatalf("路径不对：%q", result.Path)
	}
	if !result.HasError() {
		t.Fatal("应判有错")
	}
	if result.Content != "" {
		t.Fatalf("内容应是空：%q", result.Content)
	}
}

// ---------- 协议断言 ----------

// fakeBackend 实现 Backend。
type fakeBackend struct {
	supportsExec bool
}

// Read 回显路径：真实后端都会回显，测试依赖这一点。
func (f *fakeBackend) Read(path string, offset, limit int) ReadResult {
	return ReadResult{Path: path, Offset: offset, Limit: limit}
}
func (f *fakeBackend) ReadBytes(string) ReadBytesResult       { return ReadBytesResult{} }
func (f *fakeBackend) Stat(string) *FileStat                  { return nil }
func (f *fakeBackend) Write(string, string) WriteResult       { return WriteResult{} }
func (f *fakeBackend) Edit(string, string, string) EditResult { return EditResult{} }
func (f *fakeBackend) Delete(string) DeleteResult             { return DeleteResult{} }
func (f *fakeBackend) Ls(string) LsResult                     { return LsResult{} }
func (f *fakeBackend) Glob(string, string) GlobResult         { return GlobResult{} }
func (f *fakeBackend) Grep(string, string, int) GrepResult    { return GrepResult{} }
func (f *fakeBackend) SupportsExecution() bool                { return f.supportsExec }

// executableBackend 同时实现 ExecutingBackend。
type executableBackend struct {
	fakeBackend
}

func (e *executableBackend) Execute(string, float64) ExecuteResult {
	return ExecuteResult{HasExitCode: true, ExitCode: 1}
}

// **可执行后端必须自己报告支持执行**。
//
// 嵌入的 fakeBackend 默认返回 false；不覆盖的话
// CompositeBackend 会认为它不支持执行。
func (e *executableBackend) SupportsExecution() bool { return true }

// appendingBackend 只额外实现 Append。
type appendingBackend struct {
	fakeBackend
}

func (a *appendingBackend) Append(string, string) WriteResult {
	return WriteResult{BytesWritten: 3}
}

// fullBackend 三者都实现。
type fullBackend struct {
	executableBackend
}

func (f *fullBackend) Append(string, string) WriteResult {
	return WriteResult{BytesWritten: 5}
}

// Backend 接口可被实现。
func TestBackendInterfaceSatisfied(t *testing.T) {
	var backend Backend = &fakeBackend{}
	if backend.SupportsExecution() {
		t.Fatal("默认不该支持执行")
	}

	var exec Backend = &fakeBackend{supportsExec: true}
	if !exec.SupportsExecution() {
		t.Fatal("应支持执行")
	}
}

// **ExecutingBackend 是 Backend 的扩展**。
func TestAsExecutor(t *testing.T) {
	// 普通后端不能当执行后端
	if _, ok := AsExecutor(&fakeBackend{}); ok {
		t.Fatal("不该判为可执行")
	}

	// 可执行后端可以
	executor, ok := AsExecutor(&executableBackend{})
	if !ok {
		t.Fatal("应判为可执行")
	}
	result := executor.Execute("ls", 0)
	if result.ExitCode != 1 {
		t.Fatalf("执行结果不对：%+v", result)
	}
}

// **AppendingBackend 是独立协议，只在实现了才有**。
func TestAsAppender(t *testing.T) {
	// **普通后端不支持追加**
	if _, ok := AsAppender(&fakeBackend{}); ok {
		t.Fatal("不该判为可追加")
	}
	if SupportsAppend(&fakeBackend{}) {
		t.Fatal("SupportsAppend 应是 false")
	}

	// 追加后端可以
	appender, ok := AsAppender(&appendingBackend{})
	if !ok {
		t.Fatal("应判为可追加")
	}
	if appender.Append("a", "b").BytesWritten != 3 {
		t.Fatal("追加结果不对")
	}
	if !SupportsAppend(&appendingBackend{}) {
		t.Fatal("SupportsAppend 应是 true")
	}
}

// **三种能力可以叠加**。
func TestFullBackendCapabilities(t *testing.T) {
	backend := &fullBackend{}

	// 是完整后端
	var _ Backend = backend

	// 可执行
	if _, ok := AsExecutor(backend); !ok {
		t.Fatal("应可执行")
	}
	// 可追加
	if _, ok := AsAppender(backend); !ok {
		t.Fatal("应可追加")
	}
}

// nil 当后端时类型断言安全。
func TestAsAppenderNil(t *testing.T) {
	if _, ok := AsAppender(nil); ok {
		t.Fatal("nil 不该判为可追加")
	}
	if _, ok := AsExecutor(nil); ok {
		t.Fatal("nil 不该判为可执行")
	}
}

// ---------- 描述 ----------

func TestDescribeRead(t *testing.T) {
	// 成功
	desc := DescribeRead(ReadResult{Path: "a.txt", TotalLines: 42})
	if !strings.Contains(desc, "42 line") {
		t.Fatalf("应含行数：%q", desc)
	}

	// 截断
	desc = DescribeRead(ReadResult{Path: "a.txt", TotalLines: 10, Truncated: true})
	if !strings.Contains(desc, "truncated") {
		t.Fatalf("应说明截断：%q", desc)
	}

	// 错误
	desc = DescribeRead(ReadResult{Path: "a.txt", Error: "找不到"})
	if !strings.Contains(desc, "error") {
		t.Fatalf("应说明错误：%q", desc)
	}
}

// **截断与错误分开说**。
func TestDescribeGrep(t *testing.T) {
	// 成功
	desc := DescribeGrep(GrepResult{Matches: []GrepMatch{{}, {}}})
	if !strings.Contains(desc, "2 match") {
		t.Fatalf("应含数量：%q", desc)
	}

	// 截断带原因
	desc = DescribeGrep(GrepResult{Matches: []GrepMatch{{}}, Truncated: true, Reason: "超出上限"})
	if !strings.Contains(desc, "truncated") {
		t.Fatalf("应说明截断：%q", desc)
	}
	if !strings.Contains(desc, "超出上限") {
		t.Fatalf("应含原因：%q", desc)
	}
	// **截断不是错误**
	if strings.Contains(desc, "error") {
		t.Fatalf("截断不该说成错误：%q", desc)
	}

	// 错误
	desc = DescribeGrep(GrepResult{Error: "搜索失败"})
	if !strings.Contains(desc, "error") {
		t.Fatalf("应说明错误：%q", desc)
	}
}

// **没有退出码与退出码 0 是两件事**。
func TestDescribeExecute(t *testing.T) {
	// 有退出码
	desc := DescribeExecute(ExecuteResult{HasExitCode: true, ExitCode: 0})
	if !strings.Contains(desc, "exit 0") {
		t.Fatalf("应含退出码：%q", desc)
	}

	// **无退出码**
	desc = DescribeExecute(ExecuteResult{})
	if !strings.Contains(desc, "no exit code") {
		t.Fatalf("应说明无退出码：%q", desc)
	}

	// 错误
	desc = DescribeExecute(ExecuteResult{Error: "启动失败"})
	if !strings.Contains(desc, "error") {
		t.Fatalf("应说明错误：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次完整读取链路：归一 → 调用 → 判定 → 描述。
func TestReadFlowEndToEnd(t *testing.T) {
	backend := &fakeBackend{}

	offset, limit := NormalizeReadBounds(-3, 0)

	// **归一后的边界**
	if offset != 0 {
		t.Fatalf("偏移应夹到 0：%d", offset)
	}
	if limit != ReadAllLimit {
		t.Fatalf("行数应保留为读全部：%d", limit)
	}

	result := backend.Read("a.txt", offset, limit)

	// 空结果没有错误
	if result.HasError() {
		t.Fatal("不该有错")
	}

	desc := DescribeRead(result)
	if !strings.Contains(desc, "a.txt") {
		t.Fatalf("描述应含路径：%q", desc)
	}
}

// 能力探测链路：先查再调。
func TestCapabilityProbeEndToEnd(t *testing.T) {
	// 1. 普通后端：不能执行
	var backend any = &fakeBackend{}
	if _, ok := AsExecutor(backend); ok {
		t.Fatal("不该可执行")
	}

	// 2. 可执行后端：探测通过后调用
	var exec any = &executableBackend{}
	executor, ok := AsExecutor(exec)
	if !ok {
		t.Fatal("应可执行")
	}
	result := executor.Execute("echo hi", 30)
	if !result.HasExitCode {
		t.Fatal("应有退出码")
	}

	// 3. 追加能力独立探测
	if _, ok := AsAppender(exec); ok {
		t.Fatal("可执行不代表可追加")
	}
}

// 错误与部分结果的共存链路。
func TestPartialResultEndToEnd(t *testing.T) {
	// 后端返回了部分内容并附带错误
	result := ReadResult{
		Path:       "huge.log",
		Content:    "第一万行",
		TotalLines: 2000000,
		Truncated:  true,
		Error:      "读取超时",
	}

	// **三者都能读到**
	if !result.HasError() {
		t.Fatal("应判有错")
	}
	if result.Content == "" {
		t.Fatal("内容应保留")
	}
	if !result.Truncated {
		t.Fatal("应标记截断")
	}

	desc := DescribeRead(result)
	// 描述优先报错误
	if !strings.Contains(desc, "error") {
		t.Fatalf("应优先报错误：%q", desc)
	}
}

// 用 Go 的 error 与结果里的 Error 字段是两个通道。
//
// 这条测试记录设计决定：**协议不返回 Go error**，
// 因为源实现的失败是「结果态」而不是「异常」。
func TestProtocolDoesNotUseGoErrors(t *testing.T) {
	backend := &fakeBackend{}

	// 调用签名里没有 error 返回
	result := backend.Read("missing.txt", 0, 10)

	// 失败通过 result.Error 表达
	_ = result
	_ = errors.New // 保留 import 说明：协议层不需要 errors.New

	// 这条断言的价值在于：如果有人把签名改成返回 error，
	// 这里会编译失败。
	if result.HasError() {
		t.Log("失败以结果态表达")
	}
}
