package plugins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/backends"
	"github.com/JulyZ0/chiron-desktop/internal/market"
)

func TestExtensionsConstants(t *testing.T) {
	if OwnerDeployment != "deployment" || OwnerTenant != "tenant" {
		t.Fatalf("归属常量不对：%q/%q", OwnerDeployment, OwnerTenant)
	}
	if ManifestName != "extensions.json" {
		t.Fatalf("清单名不对：%q", ManifestName)
	}
	if SourceDeployment != "deployment" {
		t.Fatalf("来源不对：%q", SourceDeployment)
	}
	// 三个无登记点能力
	if len(NoRegistrationPoint) != 3 {
		t.Fatalf("应有三项：%v", NoRegistrationPoint)
	}
	for _, name := range []string{"provider", "interceptor", "theme"} {
		if _, ok := NoRegistrationPoint[name]; !ok {
			t.Errorf("%q 应在集合里", name)
		}
	}
}

// ---------- 装载报告 ----------

// **只看 Errors，不看加载数量**。
func TestLoadReportOK(t *testing.T) {
	// 空空也 OK
	if !(&LoadReport{}).OK() {
		t.Fatal("空报告应 OK")
	}
	// 有加载也没错
	report := &LoadReport{LoadedTools: []string{"a"}}
	if !report.OK() {
		t.Fatal("有加载应 OK")
	}
	// 有错不 OK
	report.AddError("坏了")
	if report.OK() {
		t.Fatal("有错不该 OK")
	}
	if len(report.Errors) != 1 {
		t.Fatalf("应记录错误：%v", report.Errors)
	}
}

// ---------- within 路径 ----------

// **空值一律 false**。
func TestWithinPath(t *testing.T) {
	root := filepath.Join("a", "b")

	if !WithinPath(root, root) {
		t.Fatal("相等应算之内")
	}
	if !WithinPath(root, filepath.Join(root, "c")) {
		t.Fatal("子路径应算之内")
	}
	// **前缀相似但不是子路径**
	if WithinPath(root, root+"c") {
		t.Fatal("前缀相似不该算之内")
	}
	if WithinPath(root, filepath.Join("x", "y")) {
		t.Fatal("外部不该算之内")
	}

	if WithinPath("", root) {
		t.Fatal("空根应是 false")
	}
	if WithinPath(root, "") {
		t.Fatal("空路径应是 false")
	}
}

// ---------- 路径解析 ----------

// **逃逸要拒绝**。
func TestResolveWithinRootEscape(t *testing.T) {
	root := t.TempDir()

	for _, rel := range []string{"../outside.py", "a/../../b.py"} {
		_, err := ResolveWithinRoot(root, rel)
		if err == nil {
			t.Errorf("%q 应拒绝", rel)
		}
		if err != nil && !strings.Contains(err.Error(), "escapes") {
			t.Errorf("%q 应说明逃逸：%v", rel, err)
		}
	}
}

// **必须是文件**。
func TestResolveWithinRootNotFile(t *testing.T) {
	root := t.TempDir()

	// 不存在的文件
	_, err := ResolveWithinRoot(root, "missing.py")
	if err == nil {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(err.Error(), "not a readable file") {
		t.Fatalf("消息不对：%v", err)
	}

	// 目录
	_ = os.MkdirAll(filepath.Join(root, "adir"), 0o755)
	_, err = ResolveWithinRoot(root, "adir")
	if err == nil {
		t.Fatal("目录应拒绝")
	}
}

// 正常文件通过。
func TestResolveWithinRootValid(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "ext.py")
	_ = os.WriteFile(target, []byte("x"), 0o644)

	resolved, err := ResolveWithinRoot(root, "ext.py")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if resolved == "" {
		t.Fatal("应返回路径")
	}
	// 子目录
	_ = os.MkdirAll(filepath.Join(root, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "sub", "mod.py"), []byte("x"), 0o644)
	if _, err := ResolveWithinRoot(root, "sub/mod.py"); err != nil {
		t.Fatalf("子目录应通过：%v", err)
	}
}

// ---------- 模块引用拆分 ----------

// **按最后一个冒号拆**（Windows 盘符）。
func TestSplitModuleReference(t *testing.T) {
	// 正常
	rel, attr, err := SplitModuleReference("sub/mod.py:handler")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if rel != "sub/mod.py" || attr != "handler" {
		t.Fatalf("拆分不对：%q/%q", rel, attr)
	}

	// **带盘符的路径**
	rel, attr, err = SplitModuleReference(`C:\deploy\mod.py:build`)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if attr != "build" {
		t.Fatalf("应按最后冒号拆：%q（rel=%q）", attr, rel)
	}
	if !strings.Contains(rel, "mod.py") {
		t.Fatalf("rel 应含文件名：%q", rel)
	}

	// **无冒号 → 报错**
	// 注意：这里用独立变量名，避免被 if 内部的 `:=` 遮蔽。
	_, _, noColonErr := SplitModuleReference("no-colon")
	if noColonErr == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(noColonErr.Error(), "invalid module reference") {
		t.Fatalf("消息不对：%v", noColonErr)
	}
}

// ---------- 属性解析 ----------

func TestResolveAttribute(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "mod.py"), []byte("x"), 0o644)

	resolver := func(rel, attr string) (any, error) {
		if attr == "handler" {
			return func() {}, nil
		}
		if attr == "notCallable" {
			return 42, nil
		}
		return nil, os.ErrNotExist
	}

	// 正常
	value, err := ResolveAttribute(root, "mod.py:handler", resolver)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !IsCallable(value) {
		t.Fatal("应是可调用")
	}

	// **属性缺失**
	_, err = ResolveAttribute(root, "mod.py:missing", resolver)
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Fatalf("消息不对：%v", err)
	}

	// **不是可调用**
	_, err = ResolveAttribute(root, "mod.py:notCallable", resolver)
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "does not resolve to a callable") {
		t.Fatalf("消息不对：%v", err)
	}
}

// 路径逃逸在解析属性前就挡住。
func TestResolveAttributeEscape(t *testing.T) {
	root := t.TempDir()

	_, err := ResolveAttribute(root, "../outside.py:handler", func(string, string) (any, error) {
		return func() {}, nil
	})

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("应说明逃逸：%v", err)
	}
}

func TestIsCallable(t *testing.T) {
	if !IsCallable(func() {}) {
		t.Fatal("函数应可调用")
	}
	if IsCallable(nil) {
		t.Fatal("nil 不该可调用")
	}
	if IsCallable(42) {
		t.Fatal("数字不该可调用")
	}
	if IsCallable("text") {
		t.Fatal("字符串不该可调用")
	}
}

// ---------- provides 校验 ----------

// 缺 provides 或 nil 通过。
func TestCheckManifestProvidesAbsent(t *testing.T) {
	if err := CheckManifestProvides(map[string]any{}, "m.json"); err != nil {
		t.Fatalf("缺失应通过：%v", err)
	}
	if err := CheckManifestProvides(map[string]any{"provides": nil}, "m.json"); err != nil {
		t.Fatalf("nil 应通过：%v", err)
	}
}

// **不是列表 → 报错并给出实际类型**。
func TestCheckManifestProvidesNotList(t *testing.T) {
	err := CheckManifestProvides(map[string]any{"provides": "tool"}, "m.json")

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "must be a list") {
		t.Fatalf("消息不对：%v", err)
	}
	if !strings.Contains(err.Error(), "string") {
		t.Fatalf("应给出实际类型：%v", err)
	}
}

// **空项或非字符串 → 报错**。
func TestCheckManifestProvidesBadEntry(t *testing.T) {
	for _, bad := range []any{"", "   ", 42, nil} {
		err := CheckManifestProvides(map[string]any{"provides": []any{bad}}, "m.json")
		if err == nil {
			t.Errorf("%v 应报错", bad)
		}
		if err != nil && !strings.Contains(err.Error(), "non-string or empty") {
			t.Errorf("%v 消息不对：%v", bad, err)
		}
	}
}

// 支持的能力通过。
func TestCheckManifestProvidesSupported(t *testing.T) {
	err := CheckManifestProvides(
		map[string]any{"provides": []any{"tool", "route"}}, "m.json")
	if err != nil {
		t.Fatalf("应通过：%v", err)
	}
}

// **三路诊断**。
func TestCheckManifestProvidesThreeDiagnoses(t *testing.T) {
	// 1. **尚无登记点**：provider
	err := CheckManifestProvides(map[string]any{"provides": []any{"provider"}}, "m.json")
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "尚无登记点") {
		t.Fatalf("应说无登记点：%v", err)
	}

	// 2. **认得但无登记点**：skill（KNOWN 里有，但不在 NO_REGISTRATION_POINT）
	err = CheckManifestProvides(map[string]any{"provides": []any{"skill"}}, "m.json")
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "认得该能力") {
		t.Fatalf("应说认得：%v", err)
	}
	if !strings.Contains(err.Error(), "由内置包声明") {
		t.Fatalf("应说明该由谁声明：%v", err)
	}

	// 3. **未知能力**
	err = CheckManifestProvides(map[string]any{"provides": []any{"bogus"}}, "m.json")
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "未知能力名") {
		t.Fatalf("应说未知：%v", err)
	}
}

// **每条错误都要说明「静默忽略的后果」**。
func TestCheckManifestProvidesExplainsConsequence(t *testing.T) {
	err := CheckManifestProvides(map[string]any{"provides": []any{"theme"}}, "m.json")

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "静默忽略会让你以为部署成功") {
		t.Fatalf("应说明后果：%v", err)
	}
	if !strings.Contains(err.Error(), "声明了就说明预期它被接入") {
		t.Fatalf("应说明意图：%v", err)
	}
}

// ---------- 工具装载 ----------

type recordingRegistrar struct {
	names        []string
	descriptions []string
	parameters   []map[string]any
	sources      []string
}

func (r *recordingRegistrar) Register(name, description string,
	parameters map[string]any, handler any, source string) {
	r.names = append(r.names, name)
	r.descriptions = append(r.descriptions, description)
	r.parameters = append(r.parameters, parameters)
	r.sources = append(r.sources, source)
}

func TestLoadTools(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "tools.py"), []byte("x"), 0o644)

	resolver := func(string, string) (any, error) { return func() {}, nil }
	registrar := &recordingRegistrar{}
	report := &LoadReport{}

	LoadTools([]any{
		map[string]any{
			"name":        "my_tool",
			"handler":     "tools.py:handler",
			"description": "说明",
		},
	}, root, registrar, report, resolver)

	if len(report.Errors) != 0 {
		t.Fatalf("不该报错：%v", report.Errors)
	}
	if len(report.LoadedTools) != 1 || report.LoadedTools[0] != "my_tool" {
		t.Fatalf("应加载：%v", report.LoadedTools)
	}
	if registrar.sources[0] != SourceDeployment {
		t.Fatalf("来源不对：%q", registrar.sources[0])
	}
	// 描述符
	if len(report.Descriptors) != 1 {
		t.Fatalf("应有描述符：%v", report.Descriptors)
	}
	if report.Descriptors[0].Provides[0] != market.ProvideTool {
		t.Fatalf("能力不对：%v", report.Descriptors[0].Provides)
	}
}

// **默认值：描述空串、参数 type=object**。
func TestLoadToolsDefaults(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "t.py"), []byte("x"), 0o644)

	registrar := &recordingRegistrar{}
	report := &LoadReport{}

	LoadTools([]any{map[string]any{
		"name": "bare", "handler": "t.py:h",
	}}, root, registrar, report, func(string, string) (any, error) { return func() {}, nil })

	if registrar.descriptions[0] != "" {
		t.Fatalf("描述应是空：%q", registrar.descriptions[0])
	}
	// **参数默认必须有 type**
	if registrar.parameters[0]["type"] != "object" {
		t.Fatalf("参数默认不对：%v", registrar.parameters[0])
	}
}

// **三种单条失败都继续**。
func TestLoadToolsFailures(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "t.py"), []byte("x"), 0o644)

	report := &LoadReport{}
	resolver := func(_, attr string) (any, error) {
		if attr == "ok" {
			return func() {}, nil
		}
		return nil, os.ErrNotExist
	}

	LoadTools([]any{
		"not an object",                                       // 1. 不是对象
		map[string]any{"handler": "t.py:ok"},                  // 2. 缺名字
		map[string]any{"name": "   ", "handler": "t.py:ok"},   // 2'. 空名字
		map[string]any{"name": "bad", "handler": "t.py:nope"}, // 3. 引用失败
		map[string]any{"name": "good", "handler": "t.py:ok"},  // 应成功
	}, root, nil, report, resolver)

	if len(report.Errors) != 4 {
		t.Fatalf("应有 4 条错误：%v", report.Errors)
	}
	// **好的那个仍被加载**
	if len(report.LoadedTools) != 1 || report.LoadedTools[0] != "good" {
		t.Fatalf("应只加载 good：%v", report.LoadedTools)
	}
}

// ---------- 路由装载 ----------

// fakeBackendForRoute 是路由用的桩件。
type fakeBackendForRoute struct {
	backends.LocalBackend
}

func TestLoadBackendRoutes(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "be.py"), []byte("x"), 0o644)

	extensions := NewDeploymentExtensions()
	report := &LoadReport{}

	factoryOf := func(any) BackendFactory {
		return func() backends.Backend { return &fakeBackendForRoute{} }
	}

	LoadBackendRoutes([]any{map[string]any{
		"mount": "data", "factory": "be.py:make",
	}}, root, extensions, report,
		func(string, string) (any, error) { return func() {}, nil }, factoryOf)

	if len(report.Errors) != 0 {
		t.Fatalf("不该报错：%v", report.Errors)
	}
	// **挂载点归一**
	if len(report.LoadedRoutes) != 1 || report.LoadedRoutes[0] != "/data/" {
		t.Fatalf("挂载点应归一：%v", report.LoadedRoutes)
	}
	if len(extensions.Routes()) != 1 {
		t.Fatalf("应登记一条：%v", extensions.Routes())
	}
	// 描述符用归一后的 id
	if report.Descriptors[0].ID != "/data/" {
		t.Fatalf("描述符 id 应归一：%q", report.Descriptors[0].ID)
	}
	if report.Descriptors[0].Provides[0] != market.ProvideRoute {
		t.Fatalf("能力不对：%v", report.Descriptors[0].Provides)
	}
}

// **工厂返回 nil 要报错**。
func TestLoadBackendRoutesNilFactory(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "be.py"), []byte("x"), 0o644)

	report := &LoadReport{}
	factoryOf := func(any) BackendFactory {
		return func() backends.Backend { return nil }
	}

	LoadBackendRoutes([]any{map[string]any{
		"mount": "data", "factory": "be.py:make",
	}}, root, NewDeploymentExtensions(), report,
		func(string, string) (any, error) { return func() {}, nil }, factoryOf)

	if len(report.Errors) != 1 {
		t.Fatalf("应报错：%v", report.Errors)
	}
	if !strings.Contains(report.Errors[0], "returned nil") {
		t.Fatalf("消息不对：%v", report.Errors)
	}
	// **不该登记**
	if len(report.LoadedRoutes) != 0 {
		t.Fatalf("不该加载：%v", report.LoadedRoutes)
	}
}

// 四种单条失败都继续。
func TestLoadBackendRoutesFailures(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "be.py"), []byte("x"), 0o644)

	report := &LoadReport{}
	factoryOf := func(any) BackendFactory {
		return func() backends.Backend { return &fakeBackendForRoute{} }
	}

	LoadBackendRoutes([]any{
		"not an object",
		map[string]any{"factory": "be.py:make"},
		map[string]any{"mount": "  ", "factory": "be.py:make"},
		map[string]any{"mount": "x", "factory": "be.py:nope"},
		map[string]any{"mount": "good", "factory": "be.py:make"},
	}, root, NewDeploymentExtensions(), report,
		func(_, attr string) (any, error) {
			if attr == "make" {
				return func() {}, nil
			}
			return nil, os.ErrNotExist
		}, factoryOf)

	if len(report.Errors) != 4 {
		t.Fatalf("应有 4 条错误：%v", report.Errors)
	}
	if len(report.LoadedRoutes) != 1 {
		t.Fatalf("应加载 good：%v", report.LoadedRoutes)
	}
}

// ---------- 整体装载 ----------

func writeManifest(t *testing.T, root string, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, ManifestName), []byte(content), 0o644); err != nil {
		t.Fatalf("写清单失败：%v", err)
	}
}

// **四种整体失败**。
func TestLoadDeploymentExtensionsFailures(t *testing.T) {
	// 1. 清单不存在
	report := LoadDeploymentExtensions(t.TempDir(), LoadOptions{})
	if report.OK() {
		t.Fatal("应报错")
	}
	if !strings.Contains(report.Errors[0], "cannot read") {
		t.Fatalf("消息不对：%v", report.Errors)
	}

	// 2. 非法 JSON
	root := t.TempDir()
	writeManifest(t, root, "{not json")
	report = LoadDeploymentExtensions(root, LoadOptions{})
	if report.OK() {
		t.Fatal("应报错")
	}

	// 3. **不是对象**
	root = t.TempDir()
	writeManifest(t, root, `[1,2,3]`)
	report = LoadDeploymentExtensions(root, LoadOptions{})
	if report.OK() {
		t.Fatal("应报错")
	}
	if !strings.Contains(report.Errors[0], "must be a JSON object") {
		t.Fatalf("消息不对：%v", report.Errors)
	}
}

// **provides 失败 → 直接返回，不装载任何条目**。
func TestLoadDeploymentExtensionsProvidesBlocks(t *testing.T) {
	root := t.TempDir()
	writeManifest(t, root, `{
		"provides": ["theme"],
		"tools": [{"name": "should_not_load", "handler": "x.py:h"}]
	}`)

	registrar := &recordingRegistrar{}
	report := LoadDeploymentExtensions(root, LoadOptions{Registrar: registrar})

	if report.OK() {
		t.Fatal("应报错")
	}
	// **一个好条目都不该被装载**
	if len(report.LoadedTools) != 0 {
		t.Fatalf("不该装载任何工具：%v", report.LoadedTools)
	}
	if len(registrar.names) != 0 {
		t.Fatalf("登记处不该被调用：%v", registrar.names)
	}
}

// 正常装载。
func TestLoadDeploymentExtensionsSuccess(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "mod.py"), []byte("x"), 0o644)
	writeManifest(t, root, `{
		"provides": ["tool"],
		"tools": [{"name": "t1", "handler": "mod.py:h"}]
	}`)

	registrar := &recordingRegistrar{}
	report := LoadDeploymentExtensions(root, LoadOptions{
		Registrar: registrar,
		Resolver:  func(string, string) (any, error) { return func() {}, nil },
	})

	if !report.OK() {
		t.Fatalf("不该报错：%v", report.Errors)
	}
	if len(report.LoadedTools) != 1 {
		t.Fatalf("应加载一个：%v", report.LoadedTools)
	}
}

// 没有 provides 也合法。
func TestLoadDeploymentExtensionsNoProvides(t *testing.T) {
	root := t.TempDir()
	writeManifest(t, root, `{"tools": []}`)

	report := LoadDeploymentExtensions(root, LoadOptions{})

	if !report.OK() {
		t.Fatalf("不该报错：%v", report.Errors)
	}
}

// 自定义清单名。
func TestLoadDeploymentExtensionsCustomManifest(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "custom.json"), []byte(`{}`), 0o644)

	report := LoadDeploymentExtensions(root, LoadOptions{ManifestName: "custom.json"})

	if !report.OK() {
		t.Fatalf("不该报错：%v", report.Errors)
	}
}

// ---------- 租户能力 ----------

// **递归拒绝可执行值**。
func TestRejectExecutables(t *testing.T) {
	// 顶层函数
	if err := RejectExecutables(func() {}); err == nil {
		t.Fatal("应拒绝")
	}
	// **嵌套在映射值里**
	if err := RejectExecutables(map[string]any{"a": func() {}}); err == nil {
		t.Fatal("应拒绝嵌套值")
	}
	// **嵌套在序列里**
	if err := RejectExecutables([]any{"ok", func() {}}); err == nil {
		t.Fatal("应拒绝嵌套项")
	}
	// **深层嵌套**
	if err := RejectExecutables(map[string]any{
		"a": []any{map[string]any{"b": func() {}}},
	}); err == nil {
		t.Fatal("应拒绝深层嵌套")
	}

	// 纯数据通过
	if err := RejectExecutables(map[string]any{
		"a": []any{"x", 1, true}, "b": map[string]any{"c": "y"},
	}); err != nil {
		t.Fatalf("纯数据应通过：%v", err)
	}
}

// 消息要指路正确做法。
func TestRejectExecutablesMessage(t *testing.T) {
	err := RejectExecutables(func() {})

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "declarative data") {
		t.Fatalf("应说明声明式：%v", err)
	}
	if !strings.Contains(err.Error(), "MCP server") {
		t.Fatalf("应指路：%v", err)
	}
}

func TestStringList(t *testing.T) {
	// 正常去空白
	got := StringList([]any{"  a  ", "b", "", "   ", 42})
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("应去空白与过滤：%v", got)
	}

	// **非列表返回空**
	if got := StringList("a"); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
	if got := StringList(nil); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}

	// []string 也支持
	got = StringList([]string{"  x  ", "y"})
	if len(got) != 2 || got[0] != "x" {
		t.Fatalf("应支持 []string：%v", got)
	}
}

func TestStringMap(t *testing.T) {
	got := StringMap(map[string]any{
		"  a  ": "  v  ",
		"":      "empty-key",
		"b":     42,
		"c":     "w",
	})

	if got["a"] != "v" {
		t.Fatalf("应去空白：%v", got)
	}
	// **空键被去掉**
	if _, exists := got[""]; exists {
		t.Fatalf("空键应去掉：%v", got)
	}
	// **非字符串值被去掉**
	if _, exists := got["b"]; exists {
		t.Fatalf("非字符串值应去掉：%v", got)
	}
	if got["c"] != "w" {
		t.Fatalf("c 应保留：%v", got)
	}

	// **非映射返回空**
	if got := StringMap("x"); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// **空配置 → 空能力**。
func TestInterpretTenantConfigEmpty(t *testing.T) {
	capabilities, err := InterpretTenantConfig(nil, nil)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(capabilities.EnabledTools) != 0 {
		t.Fatalf("应是空：%+v", capabilities)
	}

	capabilities, err = InterpretTenantConfig(map[string]any{}, nil)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(capabilities.EnabledTools) != 0 {
		t.Fatalf("应是空：%+v", capabilities)
	}
}

func TestInterpretTenantConfig(t *testing.T) {
	config := map[string]any{
		"enabled_tools":    []any{"a", "b"},
		"prompt_fragments": []any{" frag "},
		"backend_routes":   map[string]any{"/data/": "http://x"},
		"mcp_servers":      []any{"srv"},
	}

	capabilities, err := InterpretTenantConfig(config, nil)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	if len(capabilities.EnabledTools) != 2 {
		t.Fatalf("工具不对：%v", capabilities.EnabledTools)
	}
	if len(capabilities.PromptFragments) != 1 || capabilities.PromptFragments[0] != "frag" {
		t.Fatalf("片段不对：%v", capabilities.PromptFragments)
	}
	if capabilities.BackendRoutes["/data/"] != "http://x" {
		t.Fatalf("路由不对：%v", capabilities.BackendRoutes)
	}
	if len(capabilities.MCPServers) != 1 {
		t.Fatalf("mcp 不对：%v", capabilities.MCPServers)
	}
}

// `knownTools` 非 nil 时过滤。
func TestInterpretTenantConfigFiltersTools(t *testing.T) {
	config := map[string]any{
		"enabled_tools": []any{"known", "unknown"},
	}

	// 不过滤
	capabilities, _ := InterpretTenantConfig(config, nil)
	if len(capabilities.EnabledTools) != 2 {
		t.Fatalf("不该过滤：%v", capabilities.EnabledTools)
	}

	// **过滤**
	capabilities, _ = InterpretTenantConfig(config, []string{"known"})
	if len(capabilities.EnabledTools) != 1 || capabilities.EnabledTools[0] != "known" {
		t.Fatalf("应过滤：%v", capabilities.EnabledTools)
	}

	// 空已知集合 → 全部过滤掉
	capabilities, _ = InterpretTenantConfig(config, []string{})
	if len(capabilities.EnabledTools) != 0 {
		t.Fatalf("应全过滤：%v", capabilities.EnabledTools)
	}
}

// **含可执行值的配置被拒**。
func TestInterpretTenantConfigRejectsExecutables(t *testing.T) {
	config := map[string]any{
		"enabled_tools": []any{"a"},
		"handler":       func() {},
	}

	capabilities, err := InterpretTenantConfig(config, nil)

	if err == nil {
		t.Fatal("应报错")
	}
	// **不该返回部分解析结果**
	if len(capabilities.EnabledTools) != 0 {
		t.Fatalf("不该有部分结果：%+v", capabilities)
	}
}

// ---------- 租户扩展 ----------

// **register_tool 总是拒绝**。
func TestTenantExtensionsRegisterTool(t *testing.T) {
	extensions := TenantExtensions{}

	err := extensions.RegisterTool("my-tenant")

	if err == nil {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(err.Error(), "my-tenant") {
		t.Fatalf("应含租户名：%v", err)
	}
	if !strings.Contains(err.Error(), "declarative only") {
		t.Fatalf("应说明只能声明：%v", err)
	}
	if !strings.Contains(err.Error(), "plugin sandbox") {
		t.Fatalf("应指路：%v", err)
	}
}

func TestTenantExtensionsInterpret(t *testing.T) {
	extensions := TenantExtensions{}

	capabilities, err := extensions.Interpret(map[string]any{
		"enabled_tools": []any{"a"},
	}, nil)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(capabilities.EnabledTools) != 1 {
		t.Fatalf("应解析：%+v", capabilities)
	}
}

// ---------- 描述 ----------

func TestDescribeLoadReport(t *testing.T) {
	if got := DescribeLoadReport(nil); !strings.Contains(got, "no report") {
		t.Fatalf("应说明无：%q", got)
	}

	report := &LoadReport{LoadedTools: []string{"a"}, LoadedRoutes: []string{"/b/"}}
	got := DescribeLoadReport(report)
	if !strings.Contains(got, "ok") {
		t.Fatalf("应说 OK：%q", got)
	}
	if !strings.Contains(got, "1 tool") {
		t.Fatalf("应含工具数：%q", got)
	}
	if !strings.Contains(got, "1 route") {
		t.Fatalf("应含路由数：%q", got)
	}

	report.AddError("坏了")
	got = DescribeLoadReport(report)
	if !strings.Contains(got, "1 error") {
		t.Fatalf("应含错误数：%q", got)
	}
}

func TestDescribeTenantCapabilities(t *testing.T) {
	// 空
	if got := DescribeTenantCapabilities(TenantCapabilities{}); !strings.Contains(got, "none") {
		t.Fatalf("应说明无：%q", got)
	}

	got := DescribeTenantCapabilities(TenantCapabilities{
		EnabledTools:    []string{"b", "a"},
		PromptFragments: []string{"x"},
		BackendRoutes:   map[string]string{"/z/": "u", "/a/": "v"},
		MCPServers:      []string{"s"},
	})

	if !strings.Contains(got, "a, b") {
		t.Fatalf("工具应排序：%q", got)
	}
	if !strings.Contains(got, "/a/, /z/") {
		t.Fatalf("路由应排序：%q", got)
	}
	if !strings.Contains(got, "1 mcp") {
		t.Fatalf("应含 mcp：%q", got)
	}
}

// ---------- 端到端 ----------

// 完整部署装载：工具 + 路由。
func TestExtensionsEndToEnd(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "ext.py"), []byte("x"), 0o644)
	writeManifest(t, root, `{
		"provides": ["tool", "route"],
		"tools": [
			{"name": "greet", "handler": "ext.py:greet", "description": "打招呼",
			 "parameters": {"type": "object", "properties": {"who": {"type": "string"}}}}
		],
		"backends": [
			{"mount": "files", "factory": "ext.py:make_backend"}
		]
	}`)

	registrar := &recordingRegistrar{}
	extensions := NewDeploymentExtensions()

	report := LoadDeploymentExtensions(root, LoadOptions{
		Registrar:  registrar,
		Extensions: extensions,
		Resolver:   func(string, string) (any, error) { return func() {}, nil },
		FactoryOf: func(any) BackendFactory {
			return func() backends.Backend { return &fakeBackendForRoute{} }
		},
	})

	if !report.OK() {
		t.Fatalf("不该报错：%v", report.Errors)
	}
	if len(report.LoadedTools) != 1 || report.LoadedTools[0] != "greet" {
		t.Fatalf("工具不对：%v", report.LoadedTools)
	}
	if len(report.LoadedRoutes) != 1 || report.LoadedRoutes[0] != "/files/" {
		t.Fatalf("路由不对：%v", report.LoadedRoutes)
	}
	// **描述符两个**
	if len(report.Descriptors) != 2 {
		t.Fatalf("应有两个描述符：%d", len(report.Descriptors))
	}
	// **参数被保留**
	if registrar.parameters[0]["type"] != "object" {
		t.Fatalf("参数不对：%v", registrar.parameters[0])
	}
	if _, ok := registrar.parameters[0]["properties"]; !ok {
		t.Fatalf("参数属性应保留：%v", registrar.parameters[0])
	}
	// **能构造组合后端**
	composite := extensions.BuildBackend(&fakeBackendForRoute{})
	if composite == nil {
		t.Fatal("应能构造组合后端")
	}
	if len(composite.Mounts()) != 1 {
		t.Fatalf("应有一条挂载：%v", composite.Mounts())
	}
}

// 租户配置的完整解析链路。
func TestTenantConfigEndToEnd(t *testing.T) {
	// 从 JSON 解析（真实场景）
	raw := `{
		"enabled_tools": ["read_file", "not_a_real_tool"],
		"prompt_fragments": ["你是财务助手"],
		"backend_routes": {"/data/": "http://tenant-data"},
		"mcp_servers": ["finance-mcp"]
	}`
	var config map[string]any
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		t.Fatalf("解析失败：%v", err)
	}

	// 已知工具
	knownTools := []string{"read_file", "write_file"}

	capabilities, err := InterpretTenantConfig(config, knownTools)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// **未知工具被过滤**
	if len(capabilities.EnabledTools) != 1 || capabilities.EnabledTools[0] != "read_file" {
		t.Fatalf("应过滤未知工具：%v", capabilities.EnabledTools)
	}
	if len(capabilities.MCPServers) != 1 {
		t.Fatalf("mcp 应保留：%v", capabilities.MCPServers)
	}

	desc := DescribeTenantCapabilities(capabilities)
	if !strings.Contains(desc, "read_file") {
		t.Fatalf("描述应含工具：%q", desc)
	}
}

// 含函数的租户配置被拒（安全边界）。
func TestTenantConfigSecurityEndToEnd(t *testing.T) {
	config := map[string]any{
		"enabled_tools": []any{"read_file"},
		"hooks":         []any{map[string]any{"on_load": func() {}}},
	}

	capabilities, err := InterpretTenantConfig(config, nil)

	if err == nil {
		t.Fatal("应拒绝可执行值")
	}
	if len(capabilities.EnabledTools) != 0 {
		t.Fatal("不该返回部分结果")
	}
}
