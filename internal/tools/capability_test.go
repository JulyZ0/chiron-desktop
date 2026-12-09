package tools

import (
	"errors"
	"strings"
	"testing"
)

func TestCapabilityConstants(t *testing.T) {
	if UseCapabilityName != "use_capability" {
		t.Fatalf("工具名不对：%q", UseCapabilityName)
	}

	// 三种来源
	if SourceBuiltin != "builtin" || SourceMCP != "mcp" || SourcePlugin != "plugin" {
		t.Fatal("来源常量不对")
	}

	// **内置不在隐藏来源里**
	if IsHiddenSource(SourceBuiltin) {
		t.Fatal("builtin 不该是隐藏来源")
	}
	if !IsHiddenSource(SourceMCP) {
		t.Fatal("mcp 应是隐藏来源")
	}
	if !IsHiddenSource(SourcePlugin) {
		t.Fatal("plugin 应是隐藏来源")
	}
	if IsHiddenSource("unknown") {
		t.Fatal("未知来源不该是隐藏")
	}
}

// ---------- 插件范围 ----------

// **没有选定插件时全部允许**。
func TestCapabilityAllowed(t *testing.T) {
	// 空选择
	if !CapabilityAllowed("anything", nil) {
		t.Fatal("空选择应全部允许")
	}
	if !CapabilityAllowed("anything", []string{}) {
		t.Fatal("空切片应全部允许")
	}

	// 有选择
	selected := []string{"browser"}
	if !CapabilityAllowed("browser_navigate", selected) {
		t.Fatal("应匹配前缀")
	}
	if CapabilityAllowed("git_status", selected) {
		t.Fatal("不该匹配")
	}

	// 多个插件
	selected = []string{"browser", "git"}
	if !CapabilityAllowed("git_status", selected) {
		t.Fatal("应匹配第二个")
	}

	// 空插件名不匹配任何
	selected = []string{""}
	if CapabilityAllowed("anything", selected) {
		t.Fatal("空插件名不该匹配")
	}
}

// ---------- 提示文案 ----------

// **内置工具的错误要给出两步走的具体做法**。
func TestBuiltinToolMessage(t *testing.T) {
	msg := BuiltinToolMessage("read_file")

	if !strings.Contains(msg, "read_file") {
		t.Fatalf("应含工具名：%q", msg)
	}
	if !strings.Contains(msg, "built-in") {
		t.Fatalf("应说明是内置：%q", msg)
	}
	// **指路：tool_search 然后下一轮直接调用**
	if !strings.Contains(msg, "tool_search") {
		t.Fatalf("应指路 tool_search：%q", msg)
	}
	if !strings.Contains(msg, "next turn") {
		t.Fatalf("应说明下一轮：%q", msg)
	}
}

func TestUseCapabilityListNote(t *testing.T) {
	note := UseCapabilityListNote

	if !strings.Contains(note, "external integrations") {
		t.Fatalf("应说明是外部集成：%q", note)
	}
	if !strings.Contains(note, "built-in tools are called directly") {
		t.Fatalf("应说明内置直调：%q", note)
	}
}

func TestUseCapabilityScopedNote(t *testing.T) {
	note := UseCapabilityScopedNote([]string{"browser", "git"})

	if !strings.Contains(note, "browser") || !strings.Contains(note, "git") {
		t.Fatalf("应列出插件：%q", note)
	}
}

// ---------- 注册表桩 ----------

type stubRegistry struct {
	capabilities []Capability
	tools        map[string]Capability
	results      map[string]map[string]any
	errs         map[string]error
	executed     []string
}

func newStubRegistry() *stubRegistry {
	return &stubRegistry{
		tools:   map[string]Capability{},
		results: map[string]map[string]any{},
		errs:    map[string]error{},
	}
}

func (r *stubRegistry) ListCapabilities() []Capability {
	return r.capabilities
}

func (r *stubRegistry) Get(name string) (Capability, bool) {
	tool, ok := r.tools[name]
	return tool, ok
}

func (r *stubRegistry) Execute(name string, args map[string]any) (map[string]any, error) {
	r.executed = append(r.executed, name)
	if err := r.errs[name]; err != nil {
		return nil, err
	}
	return r.results[name], nil
}

// ---------- 列表模式 ----------

func TestUseCapabilityList(t *testing.T) {
	registry := newStubRegistry()
	registry.capabilities = []Capability{
		{Name: "mcp_search", Source: SourceMCP},
		{Name: "browser_navigate", Source: SourcePlugin},
	}

	result := UseCapability("", nil, registry, nil)

	if !result.IsList {
		t.Fatal("应是列表模式")
	}
	if result.Count != 2 {
		t.Fatalf("应有 2 个：%d", result.Count)
	}
	if result.Note == "" {
		t.Fatal("应有提示")
	}
}

// 有插件范围时只列范围内的。
func TestUseCapabilityListScoped(t *testing.T) {
	registry := newStubRegistry()
	registry.capabilities = []Capability{
		{Name: "mcp_search", Source: SourceMCP},
		{Name: "browser_navigate", Source: SourcePlugin},
		{Name: "browser_click", Source: SourcePlugin},
	}

	result := UseCapability("   ", nil, registry, []string{"browser"})

	if result.Count != 2 {
		t.Fatalf("应只列 browser 的 2 个：%d", result.Count)
	}
	if len(result.ScopedTo) != 1 {
		t.Fatalf("应记录范围：%v", result.ScopedTo)
	}
	// 提示应追加范围说明
	if !strings.Contains(result.Note, "browser") {
		t.Fatalf("提示应含范围：%q", result.Note)
	}
}

// ---------- 执行模式 ----------

// 外部能力可以执行。
func TestUseCapabilityExecute(t *testing.T) {
	registry := newStubRegistry()
	registry.tools["mcp_search"] = Capability{Name: "mcp_search", Source: SourceMCP}
	registry.results["mcp_search"] = map[string]any{"answer": "结果"}

	result := UseCapability("mcp_search", map[string]any{"q": "x"}, registry, nil)

	if result.ErrMsg != "" {
		t.Fatalf("不该报错：%q", result.ErrMsg)
	}
	if result.Execution["answer"] != "结果" {
		t.Fatalf("执行结果不对：%v", result.Execution)
	}
	if len(registry.executed) != 1 {
		t.Fatalf("应执行 1 次：%d", len(registry.executed))
	}
}

// **内置工具要被拒绝**——这是这个工具的立身之本。
func TestUseCapabilityRejectsBuiltin(t *testing.T) {
	registry := newStubRegistry()
	registry.tools["read_file"] = Capability{Name: "read_file", Source: SourceBuiltin}

	result := UseCapability("read_file", nil, registry, nil)

	if result.ErrMsg == "" {
		t.Fatal("应拒绝内置工具")
	}
	if !strings.Contains(result.ErrMsg, "built-in") {
		t.Fatalf("应说明：%q", result.ErrMsg)
	}
	if !strings.Contains(result.ErrMsg, "tool_search") {
		t.Fatalf("应指路：%q", result.ErrMsg)
	}
	// **不该执行**
	if len(registry.executed) != 0 {
		t.Fatalf("不该执行：%v", registry.executed)
	}
}

// 未知能力。
func TestUseCapabilityUnknown(t *testing.T) {
	registry := newStubRegistry()
	registry.capabilities = []Capability{{Name: "known", Source: SourceMCP}}

	result := UseCapability("ghost", nil, registry, nil)

	if result.ErrMsg == "" {
		t.Fatal("应报错")
	}
	if !strings.Contains(result.ErrMsg, "unknown capability") {
		t.Fatalf("应说明：%q", result.ErrMsg)
	}
	// 应附带可用列表
	if len(result.Available) != 1 || result.Available[0] != "known" {
		t.Fatalf("应给出可用列表：%v", result.Available)
	}
}

// 插件范围外的要被拒绝。
func TestUseCapabilityOutOfScope(t *testing.T) {
	registry := newStubRegistry()
	registry.capabilities = []Capability{
		{Name: "browser_navigate", Source: SourcePlugin},
		{Name: "git_status", Source: SourcePlugin},
	}
	registry.tools["git_status"] = Capability{Name: "git_status", Source: SourcePlugin}

	result := UseCapability("git_status", nil, registry, []string{"browser"})

	if result.ErrMsg == "" {
		t.Fatal("应拒绝范围外的")
	}
	if !strings.Contains(result.ErrMsg, "not enabled") {
		t.Fatalf("应说明未启用：%q", result.ErrMsg)
	}
	// 可用列表应已过滤
	if len(result.Available) != 1 || result.Available[0] != "browser_navigate" {
		t.Fatalf("可用列表应过滤：%v", result.Available)
	}
	if len(result.ScopedTo) != 1 {
		t.Fatalf("应记录范围：%v", result.ScopedTo)
	}
}

// 执行出错要透传。
func TestUseCapabilityExecutionError(t *testing.T) {
	registry := newStubRegistry()
	registry.tools["mcp_x"] = Capability{Name: "mcp_x", Source: SourceMCP}
	registry.errs["mcp_x"] = errors.New("远程超时")

	result := UseCapability("mcp_x", nil, registry, nil)

	if result.ErrMsg == "" {
		t.Fatal("应报错")
	}
	if !strings.Contains(result.ErrMsg, "远程超时") {
		t.Fatalf("应含原始错误：%q", result.ErrMsg)
	}
}

// nil 注册表不 panic。
func TestUseCapabilityNilRegistry(t *testing.T) {
	// 列表模式
	result := UseCapability("", nil, nil, nil)
	if !result.IsList {
		t.Fatal("应是列表模式")
	}

	// 执行模式
	result = UseCapability("x", nil, nil, nil)
	if result.ErrMsg == "" {
		t.Fatal("应报错")
	}
}

// nil 参数变成空字典。
func TestUseCapabilityNilArgs(t *testing.T) {
	registry := newStubRegistry()
	registry.tools["mcp_x"] = Capability{Name: "mcp_x", Source: SourceMCP}
	registry.results["mcp_x"] = map[string]any{"ok": true}

	result := UseCapability("mcp_x", nil, registry, nil)

	if result.ErrMsg != "" {
		t.Fatalf("不该报错：%q", result.ErrMsg)
	}
}

// ---------- 结果字典 ----------

func TestUseCapabilityResultDict(t *testing.T) {
	// 列表
	listResult := UseCapability("", nil, newStubRegistry(), nil)
	dict := listResult.Dict()

	if dict["count"] != 0 {
		t.Fatalf("count 不对：%v", dict)
	}
	if _, exists := dict["note"]; !exists {
		t.Fatalf("应有 note：%v", dict)
	}

	// 错误
	errorResult := UseCapabilityResult{ErrMsg: "出错了", Available: []string{"a"}}
	errorDict := errorResult.Dict()
	if errorDict["error"] != "出错了" {
		t.Fatalf("error 不对：%v", errorDict)
	}
	if errorDict["available"] == nil {
		t.Fatalf("应含 available：%v", errorDict)
	}

	// 执行
	execResult := UseCapabilityResult{Execution: map[string]any{"k": "v"}}
	execDict := execResult.Dict()
	if execDict["k"] != "v" {
		t.Fatalf("执行结果不对：%v", execDict)
	}
}

// ---------- glob ----------

func TestNormalizeGlobRoot(t *testing.T) {
	if got := NormalizeGlobRoot(""); got != "." {
		t.Fatalf("空 root 应用 .：%q", got)
	}
	if got := NormalizeGlobRoot("   "); got != "." {
		t.Fatalf("空白 root 应用 .：%q", got)
	}
	if got := NormalizeGlobRoot("src"); got != "src" {
		t.Fatalf("应保留：%q", got)
	}
}

// **两道过滤：stat 失败跳过，非文件跳过**。
func TestBuildGlobResult(t *testing.T) {
	candidates := []string{"a.py", "dir", "missing", "b.py"}
	stats := map[string]*GlobStat{
		"a.py": {Path: "a.py", Size: 100, IsFile: true},
		"dir":  {Path: "dir", Size: 0, IsFile: false}, // **目录要跳过**
		"b.py": {Path: "b.py", Size: 200, IsFile: true},
	}

	result := BuildGlobResult(candidates, stats)

	if result.Count != 2 {
		t.Fatalf("应只剩 2 个文件：%d", result.Count)
	}
	if result.Files[0].Path != "a.py" || result.Files[1].Path != "b.py" {
		t.Fatalf("结果不对：%v", result.Files)
	}
	// 大小要保留
	if result.Files[0].Size != 100 {
		t.Fatalf("大小不对：%d", result.Files[0].Size)
	}
}

// nil stat 要跳过。
func TestBuildGlobResultNilStat(t *testing.T) {
	candidates := []string{"a.py"}
	stats := map[string]*GlobStat{"a.py": nil}

	result := BuildGlobResult(candidates, stats)

	if result.Count != 0 {
		t.Fatalf("nil stat 应跳过：%d", result.Count)
	}
}

// 空候选。
func TestBuildGlobResultEmpty(t *testing.T) {
	result := BuildGlobResult(nil, nil)

	if result.Count != 0 {
		t.Fatalf("应是 0：%d", result.Count)
	}
	// 应是空切片而不是 nil
	if result.Files == nil {
		t.Fatal("files 不该是 nil")
	}
}

func TestBuildGlobError(t *testing.T) {
	result := BuildGlobError(ErrGlobEscapesSandbox)

	if result.ErrMsg != ErrGlobEscapesSandbox {
		t.Fatalf("错误不对：%q", result.ErrMsg)
	}

	dict := result.Dict()
	if dict["error"] != ErrGlobEscapesSandbox {
		t.Fatalf("字典错误不对：%v", dict)
	}
	// 错误时 count 应是 0
	if dict["count"] != 0 {
		t.Fatalf("count 应是 0：%v", dict)
	}
}

func TestGlobResultDict(t *testing.T) {
	result := BuildGlobResult([]string{"a.py"}, map[string]*GlobStat{
		"a.py": {Path: "a.py", Size: 42, IsFile: true},
	})

	dict := result.Dict()

	if dict["count"] != 1 {
		t.Fatalf("count 不对：%v", dict)
	}
	files := dict["files"].([]map[string]any)
	if len(files) != 1 {
		t.Fatalf("files 不对：%v", files)
	}
	if files[0]["path"] != "a.py" || files[0]["size"] != int64(42) {
		t.Fatalf("文件信息不对：%v", files[0])
	}
}

func TestDescribeGlob(t *testing.T) {
	// 成功
	desc := DescribeGlob(BuildGlobResult([]string{"a"}, map[string]*GlobStat{
		"a": {Path: "a", IsFile: true},
	}))
	if !strings.Contains(desc, "1") {
		t.Fatalf("应含数量：%q", desc)
	}

	// 错误
	desc = DescribeGlob(BuildGlobError("越界"))
	if !strings.Contains(desc, "error") {
		t.Fatalf("应说明错误：%q", desc)
	}
}

// ---------- 端到端 ----------

// 能力调用的完整链路：列表 → 选中范围 → 执行。
func TestCapabilityEndToEnd(t *testing.T) {
	registry := newStubRegistry()
	registry.capabilities = []Capability{
		{Name: "browser_navigate", Source: SourcePlugin},
		{Name: "git_status", Source: SourcePlugin},
	}
	registry.tools["browser_navigate"] = Capability{Name: "browser_navigate", Source: SourcePlugin}
	registry.tools["git_status"] = Capability{Name: "git_status", Source: SourcePlugin}
	registry.results["browser_navigate"] = map[string]any{"url": "https://x.com"}

	selected := []string{"browser"}

	// 1. 列表
	list := UseCapability("", nil, registry, selected)
	if list.Count != 1 {
		t.Fatalf("范围内应只有 1 个：%d", list.Count)
	}

	// 2. 执行范围内的
	result := UseCapability("browser_navigate", map[string]any{"url": "https://x.com"}, registry, selected)
	if result.ErrMsg != "" {
		t.Fatalf("不该报错：%q", result.ErrMsg)
	}
	if result.Execution["url"] != "https://x.com" {
		t.Fatalf("结果不对：%v", result.Execution)
	}

	// 3. 范围外的被拒
	outOfScope := UseCapability("git_status", nil, registry, selected)
	if outOfScope.ErrMsg == "" {
		t.Fatal("应拒绝")
	}
}

// glob 的完整链路。
func TestGlobEndToEnd(t *testing.T) {
	// 模拟 glob 返回文件与目录混合
	candidates := []string{"src/a.go", "src/b.go", "src/sub", "src/c.go"}
	stats := map[string]*GlobStat{
		"src/a.go": {Path: "src/a.go", Size: 1000, IsFile: true},
		"src/b.go": {Path: "src/b.go", Size: 2000, IsFile: true},
		"src/sub":  {Path: "src/sub", Size: 0, IsFile: false},
		"src/c.go": {Path: "src/c.go", Size: 3000, IsFile: true},
	}

	// 1. 归一 root
	root := NormalizeGlobRoot("")
	if root != "." {
		t.Fatalf("root 不对：%q", root)
	}

	// 2. 构建结果
	result := BuildGlobResult(candidates, stats)

	if result.Count != 3 {
		t.Fatalf("应只剩 3 个文件：%d", result.Count)
	}

	// 3. 转字典
	dict := result.Dict()
	files := dict["files"].([]map[string]any)
	if len(files) != 3 {
		t.Fatalf("文件数不对：%v", files)
	}

	// 4. 越界场景
	escaped := BuildGlobError(ErrGlobEscapesSandbox)
	if escaped.Dict()["count"] != 0 {
		t.Fatal("越界时 count 应是 0")
	}
}
