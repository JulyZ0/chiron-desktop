package tools

import (
	"strings"
	"testing"
)

func TestGuardConstants(t *testing.T) {
	if GuardAPIVersion != 2 {
		t.Fatalf("API 版本应为 2，实际 %d", GuardAPIVersion)
	}

	// 集合大小与源实现一致
	if len(DangerousModules) != 37 {
		t.Fatalf("危险模块应有 37 个，实际 %d", len(DangerousModules))
	}
	if len(DangerousModuleRoots) != 14 {
		t.Fatalf("危险根应有 14 个，实际 %d", len(DangerousModuleRoots))
	}
	if len(BlockedReexportNames) != 16 {
		t.Fatalf("禁止转出名字应有 16 个，实际 %d", len(BlockedReexportNames))
	}
	if len(DangerousCalls) != 7 {
		t.Fatalf("危险调用应有 7 个，实际 %d", len(DangerousCalls))
	}
	if len(DangerousAttrPaths) != 17 {
		t.Fatalf("危险属性路径应有 17 个，实际 %d", len(DangerousAttrPaths))
	}
	if len(BlockedSubclassAttrs) != 11 {
		t.Fatalf("禁止内省属性应有 11 个，实际 %d", len(BlockedSubclassAttrs))
	}
	if len(SafeImports) != 13 {
		t.Fatalf("安全导入应有 13 个，实际 %d", len(SafeImports))
	}
	if len(BlockedReflective) != 7 {
		t.Fatalf("反射函数应有 7 个，实际 %d", len(BlockedReflective))
	}
}

// 危险模块根是危险模块的子集。
func TestDangerousRootsSubset(t *testing.T) {
	for root := range DangerousModuleRoots {
		if _, ok := DangerousModules[root]; !ok {
			t.Errorf("%q 在根列表里但不在模块列表里", root)
		}
	}
}

// ---------- 模块判定 ----------

func TestModuleBlocked(t *testing.T) {
	blocked := []string{
		"os",
		"sys",
		"subprocess",
		"ctypes",
		"socket",
		"importlib",
		"runpy",
		"_thread",
		"builtins",
	}
	for _, name := range blocked {
		if !ModuleBlocked(name) {
			t.Errorf("%q 应被阻止", name)
		}
	}

	allowed := []string{
		"json",
		"math",
		"re",
		"collections",
		"",
	}
	for _, name := range allowed {
		if ModuleBlocked(name) {
			t.Errorf("%q 不该被阻止", name)
		}
	}
}

// **逐级检查**：`os.path` 的 `os` 在禁止列表里。
func TestModuleBlockedSubmodule(t *testing.T) {
	if !ModuleBlocked("os.path") {
		t.Fatal("os.path 应被阻止（父模块 os 被禁）")
	}
	if !ModuleBlocked("subprocess.run") {
		t.Fatal("subprocess.run 应被阻止")
	}
	if !ModuleBlocked("asyncio.subprocess") {
		t.Fatal("asyncio.subprocess 在显式列表里")
	}

	// asyncio 本身安全
	if ModuleBlocked("asyncio") {
		t.Fatal("asyncio 本身应允许")
	}
}

// ---------- 属性链判定 ----------

// **检查顺序有意义**：先宽后窄。
func TestAttributeChainReason(t *testing.T) {
	// 第一道：链上有危险模块根
	reasons := map[string]string{
		"x.os.system":        "re-export escape",
		"foo.subprocess.run": "re-export escape",
		"a.b.socket.connect": "re-export escape",
	}
	for path, want := range reasons {
		reason := AttributeChainReason(path)
		if reason == "" {
			t.Errorf("%q 应被拒绝", path)
			continue
		}
		if !strings.Contains(reason, want) {
			t.Errorf("%q 的原因应是 %q，实际 %q", path, want, reason)
		}
	}

	// 第二道：最后一段是禁止的转出名字
	reason := AttributeChainReason("mod.system")
	if !strings.Contains(reason, "exposes blocked capability") {
		t.Errorf("应说明暴露能力：%q", reason)
	}

	// 第三道：完整路径。
	// 注意 os.system 会先被第二道命中（system 在 BlockedReexportNames 里），
	// 所以这里要找一个「两段且最后一段不是禁止转出名」的路径
	reason = AttributeChainReason("shutil.rmtree")
	if !strings.Contains(reason, "not allowed") {
		t.Errorf("应说明不允许：%q", reason)
	}
}

// 安全的属性链不报错。
func TestAttributeChainSafe(t *testing.T) {
	safe := []string{
		"",
		"json.dumps",
		"math.sqrt",
		"re.match",
		"collections.OrderedDict",
	}
	for _, path := range safe {
		if reason := AttributeChainReason(path); reason != "" {
			t.Errorf("%q 不该被拒绝：%q", path, reason)
		}
	}
}

// 单段名不触发 re-export 检查（没有链）。
func TestAttributeChainSingleSegment(t *testing.T) {
	// 单段时第二道不适用
	if reason := AttributeChainReason("system"); reason != "" {
		// 它不在 DangerousAttrPaths 里，所以不该被拒
		t.Fatalf("单段名不该触发：%q", reason)
	}
}

// ---------- 调用与属性判定 ----------

func TestCallBlocked(t *testing.T) {
	for _, name := range []string{"exec", "eval", "compile", "open", "input", "breakpoint", "__import__"} {
		if reason := CallBlocked(name); reason == "" {
			t.Errorf("%q 应被阻止", name)
		}
	}

	for _, name := range []string{"print", "len", "str", "json"} {
		if reason := CallBlocked(name); reason != "" {
			t.Errorf("%q 不该被阻止：%q", name, reason)
		}
	}
}

// **内省属性是沙箱逃逸的经典路径**。
func TestAttributeBlocked(t *testing.T) {
	dangerous := []string{
		"__class__", "__subclasses__", "__bases__", "__base__",
		"__mro__", "__globals__", "__closure__", "__code__",
	}
	for _, attr := range dangerous {
		if reason := AttributeBlocked(attr); reason == "" {
			t.Errorf("%q 应被阻止", attr)
		}
	}

	for _, attr := range []string{"name", "value", "keys", "items"} {
		if reason := AttributeBlocked(attr); reason != "" {
			t.Errorf("%q 不该被阻止：%q", attr, reason)
		}
	}
}

// ---------- 运行时能力检查 ----------

func TestCapabilityReasonReexport(t *testing.T) {
	reason := CapabilityReason("system", "", false)
	if !strings.Contains(reason, "blocked capability") {
		t.Fatalf("应说明暴露能力：%q", reason)
	}
}

func TestCapabilityReasonModule(t *testing.T) {
	// 危险模块
	reason := CapabilityReason("m", "os", true)
	if !strings.Contains(reason, "not allowed") {
		t.Fatalf("应拒绝危险模块：%q", reason)
	}

	// 安全模块
	if reason := CapabilityReason("m", "json", true); reason != "" {
		t.Fatalf("安全模块应通过：%q", reason)
	}

	// 安全根但完整模块被禁
	reason = CapabilityReason("m", "asyncio.subprocess", true)
	if reason == "" {
		t.Fatal("asyncio.subprocess 应被拒")
	}
}

func TestCapabilityReasonObject(t *testing.T) {
	// 来自危险模块的对象
	reason := CapabilityReason("obj", "os.path", false)
	if !strings.Contains(reason, "blocked module") {
		t.Fatalf("应拒绝：%q", reason)
	}

	// 来自安全模块
	if reason := CapabilityReason("obj", "json.decoder", false); reason != "" {
		t.Fatalf("应通过：%q", reason)
	}

	// 无模块归属
	if reason := CapabilityReason("obj", "", false); reason != "" {
		t.Fatalf("应通过：%q", reason)
	}
}

// ---------- 导入守卫 ----------

func TestImportGuardReason(t *testing.T) {
	// 安全模块
	for _, name := range []string{"json", "math", "re", "collections.abc"} {
		if reason := ImportGuardReason(name); reason != "" {
			t.Errorf("%q 应允许：%q", name, reason)
		}
	}

	// 危险模块
	for _, name := range []string{"os", "sys", "subprocess", "runpy"} {
		reason := ImportGuardReason(name)
		if reason == "" {
			t.Errorf("%q 应被阻止", name)
			continue
		}
		if !strings.Contains(reason, "runtime guard") {
			t.Errorf("原因应说明：%q", reason)
		}
	}

	// 安全根但完整模块被禁
	if reason := ImportGuardReason("asyncio.subprocess"); reason == "" {
		t.Error("asyncio.subprocess 应被阻止")
	}
}

func TestIsSafeImport(t *testing.T) {
	if !IsSafeImport("json") {
		t.Fatal("json 应安全")
	}
	if !IsSafeImport("json.decoder") {
		t.Fatal("json.decoder 的根是 json，应安全")
	}
	if IsSafeImport("os") {
		t.Fatal("os 不该安全")
	}
}

func TestGuardedModuleName(t *testing.T) {
	got := GuardedModuleName("json")
	if !strings.Contains(got, "guarded") || !strings.Contains(got, "json") {
		t.Fatalf("格式不对：%q", got)
	}
}

// ---------- 词法扫描 ----------

// 危险的 import 要被抓到。
func TestScanCodeImports(t *testing.T) {
	cases := map[string]string{
		"import os":                  "os",
		"import subprocess":          "subprocess",
		"from os import system":      "os",
		"from subprocess import run": "subprocess",
		"import json\nimport os":     "os",
		"  import sys  ":             "sys",
	}
	for code := range cases {
		if reason := ScanCode(code); reason == "" {
			t.Errorf("%q 应被抓到", code)
		}
	}
}

// 安全的 import 不误报。
func TestScanCodeSafeImports(t *testing.T) {
	safe := []string{
		"import json",
		"import math",
		"from collections import OrderedDict",
		"import re\nimport decimal",
		"",
	}
	for _, code := range safe {
		if reason := ScanCode(code); reason != "" {
			t.Errorf("%q 不该抓：%q", code, reason)
		}
	}
}

// 危险调用要被抓到。
func TestScanCodeCalls(t *testing.T) {
	cases := []string{
		"eval('1+1')",
		"exec('code')",
		"compile('x', 'f', 'eval')",
		"open('/etc/passwd')",
	}
	for _, code := range cases {
		if reason := ScanCode(code); reason == "" {
			t.Errorf("%q 应被抓到", code)
		}
	}
}

// 内省属性要被抓到。
func TestScanCodeIntrospection(t *testing.T) {
	cases := []string{
		"x.__class__",
		"x.__subclasses__()",
		"obj.__globals__",
		"f.__code__",
	}
	for _, code := range cases {
		if reason := ScanCode(code); reason == "" {
			t.Errorf("%q 应被抓到", code)
		}
	}
}

// 危险的属性链要被抓到。
func TestScanCodeAttrChain(t *testing.T) {
	cases := []string{
		"x.os.system('ls')",
		"foo.subprocess.run(['ls'])",
		"obj.system('rm')",
	}
	for _, code := range cases {
		if reason := ScanCode(code); reason == "" {
			t.Errorf("%q 应被抓到", code)
		}
	}
}

// **字符串与注释里的内容不该误报**。
func TestScanCodeIgnoresStrings(t *testing.T) {
	safe := []string{
		`print("import os")`,
		`msg = "eval is dangerous"`,
		`# import subprocess`,
		`# eval('x')`,
		`doc = """import os\nimport sys"""`,
	}
	for _, code := range safe {
		if reason := ScanCode(code); reason != "" {
			t.Errorf("%q 不该误报：%q", code, reason)
		}
	}
}

// 空代码不报错。
func TestScanCodeEmpty(t *testing.T) {
	for _, code := range []string{"", "   ", "\n\n"} {
		if reason := ScanCode(code); reason != "" {
			t.Errorf("%q 不该报错：%q", code, reason)
		}
	}
}

// **明确记录的局限**：动态构造的名字拦不住。
func TestScanCodeLimitation(t *testing.T) {
	// 这条能拦住（字面量在 __import__ 里）
	if reason := ScanCode(`__import__("os")`); reason == "" {
		t.Fatal("字面量的 __import__ 应被抓到")
	}

	// 这条拦不住（字符串拼接）——记录已知局限
	code := `__import__("o" + "s")`
	// 不做断言：这是已知局限，不是 bug。
	// 真正的防线在 Python 子进程里。
	_ = ScanCode(code)
}

// ---------- 字符串剥离 ----------

func TestStripPythonStringsAndComments(t *testing.T) {
	// 双引号
	if got := stripPythonStringsAndComments(`a = "hello"`); strings.Contains(got, "hello") {
		t.Fatalf("应去掉字符串：%q", got)
	}
	// 单引号
	if got := stripPythonStringsAndComments(`a = 'hello'`); strings.Contains(got, "hello") {
		t.Fatalf("应去掉字符串：%q", got)
	}
	// 三引号
	if got := stripPythonStringsAndComments(`a = """multi\nline"""`); strings.Contains(got, "multi") {
		t.Fatalf("应去掉三引号：%q", got)
	}
	// 注释
	if got := stripPythonStringsAndComments("a = 1 # 注释"); strings.Contains(got, "注释") {
		t.Fatalf("应去掉注释：%q", got)
	}
	// 代码保留
	if got := stripPythonStringsAndComments("import os"); !strings.Contains(got, "os") {
		t.Fatalf("代码应保留：%q", got)
	}
	// 转义引号
	if got := stripPythonStringsAndComments(`a = "he\"llo"`); strings.Contains(got, "he") {
		t.Fatalf("应处理转义：%q", got)
	}
}

// ---------- 集合一致性 ----------

// BlockedBuiltins 与 DangerousCalls 内容相同。
func TestBlockedBuiltinsMatchesCalls(t *testing.T) {
	if len(BlockedBuiltins) != len(DangerousCalls) {
		t.Fatalf("大小应一致：%d vs %d", len(BlockedBuiltins), len(DangerousCalls))
	}
	for name := range DangerousCalls {
		if _, ok := BlockedBuiltins[name]; !ok {
			t.Errorf("%q 应存在于 BlockedBuiltins", name)
		}
	}
}

// 两个集合不该重叠。
func TestBlockedSetsDisjoint(t *testing.T) {
	for name := range BlockedBuiltins {
		if _, overlap := BlockedReflective[name]; overlap {
			t.Errorf("%q 同时在内建与反射列表里", name)
		}
	}
}

// 安全导入与危险模块不该重叠。
func TestSafeImportsDisjointFromDangerous(t *testing.T) {
	for name := range SafeImports {
		if _, overlap := DangerousModules[name]; overlap {
			t.Errorf("%q 同时在安全与危险列表里", name)
		}
	}
}
