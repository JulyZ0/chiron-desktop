package backends

import (
	"strings"
	"testing"
)

// ---------- 后端上下文 ----------

// countingBackend 记录被构造的次数。
type countingBackend struct {
	fakeBackend
	built *int
}

// **惰性构造只在需要时发生**。
func TestBackendContextLazyFactory(t *testing.T) {
	built := 0
	context := NewBackendContext(func() Backend {
		built++
		return &fakeBackend{}
	})

	// 构造时不该调用工厂
	if built != 0 {
		t.Fatalf("构造时不该建：%d", built)
	}

	// 首次取才建
	if context.GetBackend() == nil {
		t.Fatal("应有后端")
	}
	if built != 1 {
		t.Fatalf("应建一次：%d", built)
	}

	// **再次取复用**
	context.GetBackend()
	context.GetBackend()
	if built != 1 {
		t.Fatalf("不该重复建：%d", built)
	}
}

// **三级解析：请求级 → 进程级 → 惰性构造**。
func TestBackendContextResolution(t *testing.T) {
	built := 0
	context := NewBackendContext(func() Backend {
		built++
		return &fakeBackend{}
	})

	// 1. 进程级
	fallback := &fakeBackend{supportsExec: true}
	context.SetDefaultBackend(fallback)
	if context.GetBackend() != fallback {
		t.Fatal("应用进程级")
	}
	if built != 0 {
		t.Fatalf("不该用工厂：%d", built)
	}

	// 2. **请求级覆盖**
	current := &fakeBackend{}
	context.SetBackend(current)
	if context.GetBackend() != current {
		t.Fatal("应用请求级")
	}

	// 3. 清除覆盖回落
	context.SetBackend(nil)
	if context.GetBackend() != fallback {
		t.Fatal("应回落到进程级")
	}
}

// 无工厂无默认时返回 nil。
func TestBackendContextEmpty(t *testing.T) {
	context := NewBackendContext(nil)

	if context.GetBackend() != nil {
		t.Fatal("应是 nil")
	}
}

// Current / Default 不回落也不构造。
func TestBackendContextAccessors(t *testing.T) {
	built := 0
	context := NewBackendContext(func() Backend {
		built++
		return &fakeBackend{}
	})

	if context.Current() != nil {
		t.Fatal("Current 不该回落")
	}
	if context.Default() != nil {
		t.Fatal("Default 不该构造")
	}
	if built != 0 {
		t.Fatalf("访问不该构造：%d", built)
	}
}

// ---------- 挂载点归一 ----------

// **空挂载点归一成 `/`，非空都加前后斜杠**。
func TestNormalizeMount(t *testing.T) {
	cases := map[string]string{
		"mnt":       "/mnt/",
		"/mnt":      "/mnt/",
		"/mnt/":     "/mnt/",
		"  /mnt/  ": "/mnt/",
		"":          "/",
		"/":         "/",
		"//":        "/",
		"a/b":       "/a/b/",
		"/a/b/":     "/a/b/",
	}
	for input, want := range cases {
		if got := NormalizeMount(input); got != want {
			t.Errorf("%q 应是 %q，实际 %q", input, want, got)
		}
	}
}

// **末尾斜杠防止前缀误匹配**。
func TestNormalizeMountTrailingSlash(t *testing.T) {
	mount := NormalizeMount("/mnt")

	// `/mnt2/x` 不该被 `/mnt/` 匹配
	if strings.HasPrefix("/mnt2/x", mount) {
		t.Fatalf("不该误匹配：%q", mount)
	}
	// `/mnt/x` 应该被匹配
	if !strings.HasPrefix("/mnt/x", mount) {
		t.Fatalf("应该匹配：%q", mount)
	}
}

// ---------- 组合后端 ----------

// **按挂载点长度降序**。
func TestCompositeMountOrder(t *testing.T) {
	composite := NewCompositeBackend(&fakeBackend{}, map[string]Backend{
		"/a":     &fakeBackend{},
		"/a/b/c": &fakeBackend{},
		"/a/b":   &fakeBackend{},
	})

	mounts := composite.Mounts()

	if len(mounts) != 3 {
		t.Fatalf("应有 3 个：%v", mounts)
	}
	// 最长在前
	if mounts[0] != "/a/b/c/" {
		t.Fatalf("最长应在前：%v", mounts)
	}
	if mounts[2] != "/a/" {
		t.Fatalf("最短应在后：%v", mounts)
	}
}

// 同长度按字典序。
func TestCompositeMountTie(t *testing.T) {
	composite := NewCompositeBackend(&fakeBackend{}, map[string]Backend{
		"/z": &fakeBackend{},
		"/a": &fakeBackend{},
	})

	mounts := composite.Mounts()

	if mounts[0] != "/a/" || mounts[1] != "/z/" {
		t.Fatalf("同长度应字典序：%v", mounts)
	}
}

// **最长匹配优先**。
func TestCompositeResolveLongest(t *testing.T) {
	short := &fakeBackend{}
	long := &fakeBackend{}
	composite := NewCompositeBackend(&fakeBackend{}, map[string]Backend{
		"/mnt":     short,
		"/mnt/sub": long,
	})

	// 长挂载点
	backend, inner := composite.Resolve("/mnt/sub/file.txt")
	if backend != long {
		t.Fatal("应用长挂载点")
	}
	if inner != "file.txt" {
		t.Fatalf("内部路径不对：%q", inner)
	}

	// 短挂载点
	backend, inner = composite.Resolve("/mnt/file.txt")
	if backend != short {
		t.Fatal("应用短挂载点")
	}
	if inner != "file.txt" {
		t.Fatalf("内部路径不对：%q", inner)
	}
}

// **未命中返回原始 path，不是补过斜杠的**。
func TestCompositeResolveFallbackKeepsOriginal(t *testing.T) {
	fallback := &fakeBackend{}
	composite := NewCompositeBackend(fallback, map[string]Backend{
		"/mnt": &fakeBackend{},
	})

	// 相对路径
	backend, inner := composite.Resolve("relative/path.txt")
	if backend != fallback {
		t.Fatal("应用默认后端")
	}
	// **返回原始值**
	if inner != "relative/path.txt" {
		t.Fatalf("应保留原始：%q", inner)
	}

	// 绝对路径未命中
	backend, inner = composite.Resolve("/other/x.txt")
	if backend != fallback {
		t.Fatal("应用默认后端")
	}
	if inner != "/other/x.txt" {
		t.Fatalf("应保留原始：%q", inner)
	}
}

// 相对路径先补斜杠再匹配。
func TestCompositeResolveRelative(t *testing.T) {
	mounted := &fakeBackend{}
	composite := NewCompositeBackend(&fakeBackend{}, map[string]Backend{
		"/mnt": mounted,
	})

	backend, inner := composite.Resolve("mnt/x.txt")

	if backend != mounted {
		t.Fatal("相对路径应能命中挂载点")
	}
	if inner != "x.txt" {
		t.Fatalf("内部路径不对：%q", inner)
	}
}

// 根挂载点不会遮蔽具体挂载点。
func TestCompositeRootMount(t *testing.T) {
	root := &fakeBackend{}
	specific := &fakeBackend{}
	composite := NewCompositeBackend(&fakeBackend{}, map[string]Backend{
		"":     root,
		"/mnt": specific,
	})

	// 具体挂载点仍优先（长度降序）
	backend, _ := composite.Resolve("/mnt/x")
	if backend != specific {
		t.Fatal("具体挂载点应优先")
	}
}

// ---------- 分发 ----------

// 各操作都分发到对应后端。
func TestCompositeDispatch(t *testing.T) {
	recorder := &recordingBackend{}
	composite := NewCompositeBackend(&fakeBackend{}, map[string]Backend{
		"/mnt": recorder,
	})

	composite.Read("/mnt/a.txt", 0, 10)
	if recorder.lastRead != "a.txt" {
		t.Fatalf("read 路径不对：%q", recorder.lastRead)
	}

	composite.Write("/mnt/b.txt", "x")
	if recorder.lastWrite != "b.txt" {
		t.Fatalf("write 路径不对：%q", recorder.lastWrite)
	}

	composite.Edit("/mnt/c.txt", "o", "n")
	if recorder.lastEdit != "c.txt" {
		t.Fatalf("edit 路径不对：%q", recorder.lastEdit)
	}

	composite.Delete("/mnt/d.txt")
	if recorder.lastDelete != "d.txt" {
		t.Fatalf("delete 路径不对：%q", recorder.lastDelete)
	}

	composite.Ls("/mnt/sub")
	if recorder.lastLs != "sub" {
		t.Fatalf("ls 路径不对：%q", recorder.lastLs)
	}

	composite.Glob("*.go", "/mnt/src")
	if recorder.lastGlobPath != "src" {
		t.Fatalf("glob 路径不对：%q", recorder.lastGlobPath)
	}

	composite.Grep("needle", "/mnt/src", 50)
	if recorder.lastGrepPath != "src" {
		t.Fatalf("grep 路径不对：%q", recorder.lastGrepPath)
	}
}

// recordingBackend 记录最后一次调用的内部路径。
type recordingBackend struct {
	fakeBackend
	lastRead     string
	lastWrite    string
	lastEdit     string
	lastDelete   string
	lastLs       string
	lastGlobPath string
	lastGrepPath string
}

func (r *recordingBackend) Read(path string, offset, limit int) ReadResult {
	r.lastRead = path
	return ReadResult{Path: path}
}
func (r *recordingBackend) Write(path, content string) WriteResult {
	r.lastWrite = path
	return WriteResult{Path: path}
}
func (r *recordingBackend) Edit(path, oldText, newText string) EditResult {
	r.lastEdit = path
	return EditResult{Path: path}
}
func (r *recordingBackend) Delete(path string) DeleteResult {
	r.lastDelete = path
	return DeleteResult{Path: path}
}
func (r *recordingBackend) Ls(path string) LsResult {
	r.lastLs = path
	return LsResult{}
}
func (r *recordingBackend) Glob(pattern, searchPath string) GlobResult {
	r.lastGlobPath = searchPath
	return GlobResult{}
}
func (r *recordingBackend) Grep(pattern, searchPath string, maxResults int) GrepResult {
	r.lastGrepPath = searchPath
	return GrepResult{}
}

// Execute 让 recordingBackend 也满足 ExecutingBackend
// （remote_exec 的委托测试要用它当内层）。
func (r *recordingBackend) Execute(string, float64) ExecuteResult {
	return ExecuteResult{}
}

func (r *recordingBackend) SupportsExecution() bool { return true }

// ---------- 追加的两级策略 ----------

// 支持追加的后端直接调用。
func TestCompositeAppendNative(t *testing.T) {
	appender := &appendingBackend{}
	composite := NewCompositeBackend(&fakeBackend{}, map[string]Backend{
		"/mnt": appender,
	})

	result := composite.Append("/mnt/a.txt", "x")

	if result.BytesWritten != 3 {
		t.Fatalf("应走原生追加：%+v", result)
	}
}

// **不支持追加时「读全部 + 拼接 + 写回」**。
func TestCompositeAppendFallback(t *testing.T) {
	reader := &readWriteBackend{content: "原有内容"}
	composite := NewCompositeBackend(&fakeBackend{}, map[string]Backend{
		"/mnt": reader,
	})

	result := composite.Append("/mnt/a.txt", "追加")

	if result.HasError() {
		t.Fatalf("不该报错：%q", result.Error)
	}
	// **必须读全部内容**
	if reader.lastLimit != ReadAllLimit {
		t.Fatalf("应读全部（limit=0）：%d", reader.lastLimit)
	}
	// 内容拼接
	if reader.writtenContent != "原有内容追加" {
		t.Fatalf("拼接不对：%q", reader.writtenContent)
	}
}

// 读取失败时把错误透传。
func TestCompositeAppendReadError(t *testing.T) {
	reader := &readWriteBackend{readError: "读不了"}
	composite := NewCompositeBackend(&fakeBackend{}, map[string]Backend{
		"/mnt": reader,
	})

	result := composite.Append("/mnt/a.txt", "x")

	if !result.HasError() {
		t.Fatal("应报错")
	}
	if !strings.Contains(result.Error, "读不了") {
		t.Fatalf("应透传错误：%q", result.Error)
	}
}

// readWriteBackend 支持读与写但**不支持追加**。
type readWriteBackend struct {
	fakeBackend
	content        string
	readError      string
	lastLimit      int
	writtenContent string
}

func (r *readWriteBackend) Read(path string, offset, limit int) ReadResult {
	r.lastLimit = limit
	if r.readError != "" {
		return ReadResult{Path: path, Error: r.readError}
	}
	return ReadResult{Path: path, Content: r.content}
}

func (r *readWriteBackend) Write(path, content string) WriteResult {
	r.writtenContent = content
	return WriteResult{Path: path, BytesWritten: len(content)}
}

// ---------- 执行能力 ----------

// **只看默认后端的能力**。
func TestCompositeSupportsExecution(t *testing.T) {
	// 默认可执行
	composite := NewCompositeBackend(&fakeBackend{supportsExec: true}, map[string]Backend{
		"/mnt": &fakeBackend{},
	})
	if !composite.SupportsExecution() {
		t.Fatal("应报告可执行")
	}

	// 默认不可执行
	composite = NewCompositeBackend(&fakeBackend{supportsExec: false}, map[string]Backend{
		"/mnt": &fakeBackend{supportsExec: true},
	})
	if composite.SupportsExecution() {
		t.Fatal("挂载点的能力不该影响结论")
	}

	// 无默认
	composite = NewCompositeBackend(nil, nil)
	if composite.SupportsExecution() {
		t.Fatal("无默认应报不可执行")
	}
}

// **两道不同的错误**。
func TestCompositeExecute(t *testing.T) {
	// 1. 不支持执行
	composite := NewCompositeBackend(&fakeBackend{supportsExec: false}, nil)
	result := composite.Execute("ls", 0)
	if !result.HasError() {
		t.Fatal("应报错")
	}
	if !strings.Contains(result.Error, "does not support execution") {
		t.Fatalf("错误不对：%q", result.Error)
	}

	// 2. **声称支持但没实现**
	liar := &liarBackend{}
	composite = NewCompositeBackend(liar, nil)
	result = composite.Execute("ls", 0)
	if !result.HasError() {
		t.Fatal("应报错")
	}
	if !strings.Contains(result.Error, "lacks execute()") {
		t.Fatalf("应报不一致：%q", result.Error)
	}

	// 3. 正常执行
	executor := &executableBackend{}
	composite = NewCompositeBackend(executor, nil)
	result = composite.Execute("ls", 0)
	if result.HasError() {
		t.Fatalf("不该报错：%q", result.Error)
	}
	if result.ExitCode != 1 {
		t.Fatalf("执行结果不对：%+v", result)
	}
}

// liarBackend 声称支持执行但没有 Execute 方法。
type liarBackend struct {
	fakeBackend
}

func (l *liarBackend) SupportsExecution() bool { return true }

// 无默认后端执行时报错。
func TestCompositeExecuteNoDefault(t *testing.T) {
	composite := NewCompositeBackend(nil, nil)

	result := composite.Execute("ls", 0)

	if !result.HasError() {
		t.Fatal("应报错")
	}
}

// ---------- 描述 ----------

func TestDescribeComposite(t *testing.T) {
	if got := DescribeComposite(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说明无：%q", got)
	}

	composite := NewCompositeBackend(&fakeBackend{}, nil)
	if got := DescribeComposite(composite); !strings.Contains(got, "default only") {
		t.Fatalf("应说明仅默认：%q", got)
	}

	composite = NewCompositeBackend(&fakeBackend{}, map[string]Backend{
		"/a": &fakeBackend{},
		"/b": &fakeBackend{},
	})
	desc := DescribeComposite(composite)
	if !strings.Contains(desc, "2 mount") {
		t.Fatalf("应含数量：%q", desc)
	}
}

// ---------- 端到端 ----------

// 上下文 + 组合后端的完整链路。
func TestBackendsEndToEnd(t *testing.T) {
	// 1. 请求级后端是一个组合后端
	mounted := &readWriteBackend{content: "挂载内容"}
	defaultBackend := &readWriteBackend{content: "默认内容"}

	composite := NewCompositeBackend(defaultBackend, map[string]Backend{
		"/mnt": mounted,
	})

	context := NewBackendContext(nil)
	context.SetBackend(composite)

	// 2. 取到组合后端
	active := context.GetBackend()
	if active == nil {
		t.Fatal("应有后端")
	}

	// 3. 挂载路径走挂载后端
	result := composite.Read("/mnt/x.txt", ReadAllLimit, ReadAllLimit)
	if result.Content != "挂载内容" {
		t.Fatalf("应走挂载：%q", result.Content)
	}

	// 4. 其他路径走默认
	result = composite.Read("x.txt", ReadAllLimit, ReadAllLimit)
	if result.Content != "默认内容" {
		t.Fatalf("应走默认：%q", result.Content)
	}
}

// 嵌套挂载的完整链路。
func TestCompositeNestedEndToEnd(t *testing.T) {
	root := &readWriteBackend{content: "root"}
	outer := &readWriteBackend{content: "outer"}
	inner := &readWriteBackend{content: "inner"}

	composite := NewCompositeBackend(root, map[string]Backend{
		"/a":     outer,
		"/a/b/c": inner,
	})

	// `/a/b/c/x` → inner
	if got := composite.Read("/a/b/c/x", ReadAllLimit, 0).Content; got != "inner" {
		t.Fatalf("应走 inner：%q", got)
	}
	// `/a/b/x` → outer（/a/b 没有专属后端）
	if got := composite.Read("/a/b/x", ReadAllLimit, 0).Content; got != "outer" {
		t.Fatalf("应走 outer：%q", got)
	}
	// `/a/x` → outer
	if got := composite.Read("/a/x", ReadAllLimit, 0).Content; got != "outer" {
		t.Fatalf("应走 outer：%q", got)
	}
	// `/x` → root
	if got := composite.Read("/x", ReadAllLimit, 0).Content; got != "root" {
		t.Fatalf("应走 root：%q", got)
	}
}
