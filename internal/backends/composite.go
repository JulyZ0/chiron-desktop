package backends

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

// ---------- 后端上下文 ----------

// BackendFactory 构造一个惰性默认后端。
//
// 对应 context.py 里 `LocalWorkspaceBackend()` 的惰性构造。
// 用工厂注入而不是直接 import 本地实现：这个包不该知道
// 具体后端类型，而且测试可以塞桩件。
type BackendFactory func() Backend

// BackendContext 是后端的作用域解析器。
//
// 对应 context.py 的两个槽位：
//
//	_current → 请求级（ContextVar）
//	_default → 进程级（全局）
//
// Go 侧用一个结构体承载两者，由调用方决定生命周期：
// 请求作用域持有一个实例，进程级持有一个共享实例。
type BackendContext struct {
	mu       sync.RWMutex
	current  Backend
	fallback Backend
	factory  BackendFactory
}

// NewBackendContext 返回一个空上下文。
func NewBackendContext(factory BackendFactory) *BackendContext {
	return &BackendContext{factory: factory}
}

// SetBackend 设置请求级后端。
//
// 对应 set_backend。传 nil 清除覆盖，回落到进程级默认。
func (c *BackendContext) SetBackend(backend Backend) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current = backend
}

// SetDefaultBackend 设置进程级默认后端。
//
// 对应 set_default_backend。
func (c *BackendContext) SetDefaultBackend(backend Backend) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fallback = backend
}

// GetBackend 解析当前生效的后端。
//
// 对应 get_backend。**三级解析**：
//
//  1. 请求级覆盖
//  2. 进程级默认
//  3. **惰性构造**（只在真的要用时构造）
//
// 第 3 条是惰性单例：进程启动时不该为了「可能用到」而
// 构造一个后端。构造出来的实例会被记住，后续复用。
func (c *BackendContext) GetBackend() Backend {
	c.mu.RLock()
	active := c.current
	c.mu.RUnlock()
	if active != nil {
		return active
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.current != nil {
		return c.current
	}
	if c.fallback != nil {
		return c.fallback
	}
	if c.factory != nil {
		c.fallback = c.factory()
	}
	return c.fallback
}

// Current 返回请求级后端（不回落）。
func (c *BackendContext) Current() Backend {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.current
}

// Default 返回进程级默认后端（不构造）。
func (c *BackendContext) Default() Backend {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.fallback
}

// ---------- 挂载点归一 ----------

// MountRoot 是根挂载点。
const MountRoot = "/"

// NormalizeMount 归一一个挂载点。
//
// 对应 _normalize_mount。**空挂载点归一成 `/`（带斜杠）**：
//
//	"mnt"   → "/mnt/"
//	"/mnt"  → "/mnt/"
//	"/mnt/" → "/mnt/"
//	""      → "/"
//
// 末尾的斜杠不是装饰：它让 `startswith(mount)` 不会把
// `/mnt2/x` 误判成挂载在 `/mnt` 下。
//
// 根挂载点归一成 `/`，它在按长度排序时永远排最后，
// 因此不会遮蔽任何具体挂载点。
func NormalizeMount(mount string) string {
	trimmed := strings.TrimSpace(mount)
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" {
		return MountRoot
	}
	return "/" + trimmed + "/"
}

// ---------- 组合后端 ----------

// CompositeBackend 按挂载点把请求分发到不同后端。
//
// 对应 CompositeBackend。**路由按挂载点长度降序**：
// 最长匹配优先，让 `/mnt/sub/` 胜过 `/mnt/`。
type CompositeBackend struct {
	fallback Backend
	mounts   []string
	routes   map[string]Backend
}

// NewCompositeBackend 构造组合后端。
//
// 对应 `__init__`。**排序在这里完成并固定**，不在每次解析时排：
// 分发是热点路径，重复排序会白烧 CPU。
func NewCompositeBackend(fallback Backend, routes map[string]Backend) *CompositeBackend {
	normalized := make(map[string]Backend, len(routes))
	for mount, backend := range routes {
		if backend == nil {
			continue
		}
		normalized[NormalizeMount(mount)] = backend
	}

	ordered := make([]string, 0, len(normalized))
	for mount := range normalized {
		ordered = append(ordered, mount)
	}
	// **按长度降序**；同长度按字典序，保证确定性
	sort.SliceStable(ordered, func(i, j int) bool {
		if len(ordered[i]) != len(ordered[j]) {
			return len(ordered[i]) > len(ordered[j])
		}
		return ordered[i] < ordered[j]
	})

	return &CompositeBackend{
		fallback: fallback,
		mounts:   ordered,
		routes:   normalized,
	}
}

// Mounts 返回已排序的挂载点。
func (c *CompositeBackend) Mounts() []string {
	out := make([]string, len(c.mounts))
	copy(out, c.mounts)
	return out
}

// Resolve 把路径解析成 (后端, 内部路径)。
//
// 对应 _resolve。**三处语义**：
//
//  1. 路径先补前导斜杠再匹配
//  2. 命中后**剥掉挂载点前缀**，得到后端内部的相对路径
//  3. **未命中时返回原始 path，不是补过斜杠的 normalized**
//
// 第 3 条容易写错：默认后端拿到的应该是调用方原本给的路径，
// 补斜杠是组合层为了匹配而做的内部处理。
func (c *CompositeBackend) Resolve(path string) (Backend, string) {
	normalized := path
	if !strings.HasPrefix(normalized, "/") {
		normalized = "/" + normalized
	}

	for _, mount := range c.mounts {
		if strings.HasPrefix(normalized, mount) {
			return c.routes[mount], normalized[len(mount):]
		}
	}
	return c.fallback, path
}

// Read 读取文本。
func (c *CompositeBackend) Read(path string, offset, limit int) ReadResult {
	backend, inner := c.Resolve(path)
	if backend == nil {
		return ErrorResult(path, "no backend for path")
	}
	return backend.Read(inner, offset, limit)
}

// ReadBytes 读取二进制。
func (c *CompositeBackend) ReadBytes(path string) ReadBytesResult {
	backend, inner := c.Resolve(path)
	if backend == nil {
		return ReadBytesResult{Path: inner, Error: "no backend for path"}
	}
	return backend.ReadBytes(inner)
}

// Stat 读取元信息。
func (c *CompositeBackend) Stat(path string) *FileStat {
	backend, inner := c.Resolve(path)
	if backend == nil {
		return nil
	}
	return backend.Stat(inner)
}

// Write 写入。
func (c *CompositeBackend) Write(path, content string) WriteResult {
	backend, inner := c.Resolve(path)
	if backend == nil {
		return WriteResult{Path: inner, Error: "no backend for path"}
	}
	return backend.Write(inner, content)
}

// Append 追加。
//
// 对应 `append`。**两级策略**：
//
//  1. 后端支持追加 → 直接调
//  2. **否则「读完整内容 + 拼接 + 整体写回」**
//
// 第 2 条里的读取必须拿**全部内容**（`limit=0`）——
// 只读到前 N 行就把文件截断了。
func (c *CompositeBackend) Append(path, content string) WriteResult {
	backend, inner := c.Resolve(path)
	if backend == nil {
		return WriteResult{Path: inner, Error: "no backend for path"}
	}

	if appender, ok := AsAppender(backend); ok {
		return appender.Append(inner, content)
	}

	existing := backend.Read(inner, 0, ReadAllLimit)
	if existing.HasError() {
		return WriteResult{Path: inner, Error: existing.Error}
	}
	return backend.Write(inner, existing.Content+content)
}

// Edit 精确替换。
func (c *CompositeBackend) Edit(path, oldText, newText string) EditResult {
	backend, inner := c.Resolve(path)
	if backend == nil {
		return EditResult{Path: inner, Error: "no backend for path"}
	}
	return backend.Edit(inner, oldText, newText)
}

// Delete 删除。
func (c *CompositeBackend) Delete(path string) DeleteResult {
	backend, inner := c.Resolve(path)
	if backend == nil {
		return DeleteResult{Path: inner, Error: "no backend for path"}
	}
	return backend.Delete(inner)
}

// Ls 列举目录。
func (c *CompositeBackend) Ls(path string) LsResult {
	backend, inner := c.Resolve(path)
	if backend == nil {
		return LsResult{Error: "no backend for path"}
	}
	return backend.Ls(inner)
}

// Glob 模式匹配。
func (c *CompositeBackend) Glob(pattern, searchPath string) GlobResult {
	backend, inner := c.Resolve(searchPath)
	if backend == nil {
		return GlobResult{Error: "no backend for path"}
	}
	return backend.Glob(pattern, inner)
}

// Grep 内容搜索。
func (c *CompositeBackend) Grep(pattern, searchPath string, maxResults int) GrepResult {
	backend, inner := c.Resolve(searchPath)
	if backend == nil {
		return GrepResult{Error: "no backend for path"}
	}
	return backend.Grep(pattern, inner, maxResults)
}

// SupportsExecution 报告能不能执行命令。
//
// 对应 `supports_execution`。**只看默认后端**：
// 执行不是路径作用域的行为——挂载点决定文件读写去哪，
// 但命令跑在哪台机器上由默认后端决定。
func (c *CompositeBackend) SupportsExecution() bool {
	if c.fallback == nil {
		return false
	}
	return c.fallback.SupportsExecution()
}

// Execute 执行命令。
//
// 对应 `execute`。**两道不同的错误**：
//
//  1. 默认后端声明不支持执行
//  2. **默认后端声称支持但没实现 ExecutingBackend**
//
// 第 2 条是防御性检查：一个后端可能 `SupportsExecution()`
// 返回 true 却忘了实现 `Execute`。那种不一致要明确报出来，
// 不然会退化成一个 nil 调用或空结果。
func (c *CompositeBackend) Execute(command string, timeoutSeconds float64) ExecuteResult {
	if c.fallback == nil {
		return ExecuteResult{Error: "default backend does not support execution"}
	}
	if !c.fallback.SupportsExecution() {
		return ExecuteResult{Error: "default backend does not support execution"}
	}

	executor, ok := AsExecutor(c.fallback)
	if !ok {
		return ExecuteResult{
			Error: "default backend claims execution support but lacks execute()",
		}
	}
	return executor.Execute(command, timeoutSeconds)
}

// DescribeComposite 返回组合后端的一行描述。
func DescribeComposite(c *CompositeBackend) string {
	if c == nil {
		return "composite backend: none"
	}
	mounts := c.Mounts()
	if len(mounts) == 0 {
		return "composite backend: default only"
	}
	return fmt.Sprintf("composite backend: default + %d mount(s) [%s]",
		len(mounts), strings.Join(mounts, ", "))
}
