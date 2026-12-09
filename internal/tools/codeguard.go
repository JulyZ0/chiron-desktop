package tools

import (
	"fmt"
	"regexp"
	"strings"
)

// GuardAPIVersion 是守卫 API 的版本。对应 GUARD_API_VERSION。
//
// 版本号存在的意义：守卫规则会随攻击面演进。
// 2 表示引入了属性链检查（防止通过 re-export 绕过）。
const GuardAPIVersion = 2

// DangerousModules 是禁止导入的模块。对应 DANGEROUS_MODULES。
//
// 分三类：
//   - 能执行任意命令：os / subprocess / ctypes / runpy
//   - 能读写任意文件：pathlib / shutil / tempfile / glob
//   - 能绕过检查：builtins / gc / inspect / types / importlib
var DangerousModules = map[string]struct{}{
	"os": {}, "subprocess": {}, "sys": {}, "ctypes": {}, "socket": {},
	"importlib": {}, "pathlib": {}, "shutil": {}, "tempfile": {}, "glob": {},
	"atexit": {}, "signal": {}, "multiprocessing": {}, "pickle": {}, "marshal": {},
	"dbm": {}, "shelve": {},
	"asyncio.tasks": {}, "asyncio.subprocess": {},
	"http.client": {}, "urllib": {}, "requests": {},
	"telnetlib": {}, "ftplib": {}, "smtplib": {}, "imaplib": {}, "poplib": {},
	"builtins": {}, "gc": {}, "inspect": {}, "types": {},
	"_thread": {}, "fcntl": {}, "pty": {}, "resource": {}, "mmap": {}, "runpy": {},
}

// DangerousModuleRoots 是危险模块的根名。对应 DANGEROUS_MODULE_ROOTS。
//
// 比 DangerousModules 窄：这里只列「出现即危险」的根。
// 用于属性链检查（`something.os.system` 里的 `os`）。
var DangerousModuleRoots = map[string]struct{}{
	"os": {}, "sys": {}, "subprocess": {}, "socket": {}, "importlib": {},
	"ctypes": {}, "shutil": {}, "pathlib": {}, "tempfile": {},
	"multiprocessing": {}, "pickle": {}, "marshal": {}, "signal": {}, "atexit": {},
}

// BlockedReexportNames 是禁止经由属性访问暴露的名字。
//
// 对应 BLOCKED_REEXPORT_NAMES。它们都是「能执行命令」或「能导入模块」
// 的能力——即使通过 `sys.modules['os'].system` 这样的路径也要拦住。
var BlockedReexportNames = map[string]struct{}{
	"system": {}, "popen": {}, "spawn": {}, "spawnl": {}, "spawnv": {}, "spawnve": {},
	"execv": {}, "execve": {}, "execl": {}, "fork": {}, "forkpty": {}, "posix_spawn": {},
	"__import__": {}, "import_module": {}, "load_module": {}, "open_code": {},
}

// DangerousCalls 是禁止直接调用的内建函数。对应 DANGEROUS_CALLS。
var DangerousCalls = map[string]struct{}{
	"open": {}, "exec": {}, "eval": {}, "compile": {},
	"__import__": {}, "input": {}, "breakpoint": {},
}

// DangerousAttrPaths 是禁止的属性调用路径。对应 DANGEROUS_ATTR_PATHS。
var DangerousAttrPaths = map[string]struct{}{
	"os.system": {}, "os.popen": {}, "os.startfile": {},
	"os.remove": {}, "os.rename": {}, "os.chdir": {},
	"os.mkdir": {}, "os.makedirs": {},
	"sys.exit":       {},
	"subprocess.run": {}, "subprocess.Popen": {}, "subprocess.call": {},
	"socket.socket": {},
	"shutil.rmtree": {}, "shutil.copy": {}, "shutil.move": {},
	"pathlib.Path": {},
}

// BlockedSubclassAttrs 是禁止的属性（对象内省）。对应 BLOCKED_SUBCLASS_ATTRS。
//
// 这批是沙箱逃逸的经典路径：`().__class__.__bases__[0].__subclasses__()`
// 能从任意对象爬到整个类型系统，进而拿到 `os` 模块。
var BlockedSubclassAttrs = map[string]struct{}{
	"__class__": {}, "__subclasses__": {}, "__base__": {}, "__bases__": {},
	"__mro__": {}, "__dict__": {}, "__globals__": {}, "__closure__": {},
	"__code__": {}, "__getattribute__": {}, "__build_class__": {},
}

// SafeImports 是允许导入的模块。对应 SAFE_IMPORTS。
//
// 白名单而不是黑名单：Python 生态太大，黑名单列不全。
var SafeImports = map[string]struct{}{
	"json": {}, "math": {}, "random": {}, "datetime": {}, "re": {},
	"collections": {}, "itertools": {}, "typing": {}, "time": {},
	"functools": {}, "decimal": {}, "string": {}, "asyncio": {},
}

// BlockedBuiltins 是运行时要屏蔽的内建函数。对应 BLOCKED_BUILTINS。
var BlockedBuiltins = BlockedCalls()

// BlockedReflective 是运行时要屏蔽的内省函数。对应 BLOCKED_REFLECTIVE。
//
// 它们本身无害，但配合 `__class__` 之类的属性就能爬出沙箱。
// 静态检查拦不住 `getattr(o, "__cl" + "ass__")`，所以运行时也要屏蔽。
var BlockedReflective = map[string]struct{}{
	"getattr": {}, "setattr": {}, "delattr": {},
	"dir": {}, "vars": {}, "locals": {}, "globals": {},
}

// BlockedCalls 返回禁止调用的内建函数集合。
//
// 单独的函数是为了让 BlockedBuiltins 的初始化有明确的来源。
func BlockedCalls() map[string]struct{} {
	out := make(map[string]struct{}, len(DangerousCalls))
	for name := range DangerousCalls {
		out[name] = struct{}{}
	}
	return out
}

// ModuleBlocked 判断模块名是否被禁止。
//
// 对应 _module_blocked。**逐级检查**：`os.path` 的 `os` 在禁止列表里，
// 所以 `os.path` 也被禁。
//
// 逐级而不是精确匹配的原因：一次 import 会连带导入父模块，
// 精确匹配 `os.path` 会漏掉 `os.path.join` 这类写法。
func ModuleBlocked(name string) bool {
	if name == "" {
		return false
	}
	parts := strings.Split(name, ".")
	for i := range parts {
		prefix := strings.Join(parts[:i+1], ".")
		if _, blocked := DangerousModules[prefix]; blocked {
			return true
		}
	}
	return false
}

// AttributeChainReason 判断一条属性链是否危险。
//
// 对应 _attribute_chain_reason。三处检查，顺序有意义：
//
//  1. 链上有危险模块根（`x.os.system` 里的 `os`）→ re-export 逃逸
//  2. 最后一段是禁止的转出名字（`x.system`）→ 暴露能力
//  3. 完整路径在禁止列表里（`os.system`）→ 直接禁止
//
// 顺序的理由：第 1 条最宽（任何含 `os` 的链都拦），第 3 条最窄。
// 先窄后宽会让 `x.os.system` 走不到第 1 条就被第 3 条放过。
func AttributeChainReason(dotted string) string {
	if dotted == "" {
		return ""
	}

	parts := strings.Split(dotted, ".")
	if len(parts) == 0 {
		return ""
	}

	// 第一道：链上有危险模块根
	for _, segment := range parts[1:] {
		if _, blocked := DangerousModuleRoots[segment]; blocked {
			return fmt.Sprintf(
				"attribute path '%s' reaches blocked module '%s' (re-export escape)",
				dotted, segment)
		}
	}

	// 第二道：最后一段是禁止的转出名字
	if len(parts) > 1 {
		last := parts[len(parts)-1]
		if _, blocked := BlockedReexportNames[last]; blocked {
			return fmt.Sprintf(
				"attribute path '%s' exposes blocked capability '%s'", dotted, last)
		}
	}

	// 第三道：完整路径在禁止列表里
	if _, blocked := DangerousAttrPaths[dotted]; blocked {
		return fmt.Sprintf("call '%s()' is not allowed — use tools.* instead", dotted)
	}
	return ""
}

// CallBlocked 判断一个直接调用是否被禁止。
func CallBlocked(name string) string {
	if _, blocked := DangerousCalls[name]; blocked {
		return fmt.Sprintf("call '%s()' is not allowed — use tools.* instead", name)
	}
	return ""
}

// AttributeBlocked 判断一个属性访问是否被禁止。
func AttributeBlocked(attr string) string {
	if _, blocked := BlockedSubclassAttrs[attr]; blocked {
		return fmt.Sprintf("attribute '%s' is not allowed (object introspection)", attr)
	}
	return ""
}

// CapabilityReason 判断一个运行时对象是否可以被暴露。
//
// 对应 capability_reason。三处检查：
//
//  1. 名字在禁止的转出列表里（`module.system`）
//  2. 是模块且不在安全白名单里
//  3. 对象来自危险模块
//
// 这是运行时的第二道防线：静态检查拦不住 `getattr(mod, name)`
// 这种动态访问，所以每次属性访问都要再查一次。
func CapabilityReason(name, moduleName string, isModule bool) string {
	if _, blocked := BlockedReexportNames[name]; blocked {
		return fmt.Sprintf("attribute '%s' exposes a blocked capability", name)
	}

	if isModule {
		root := strings.Split(moduleName, ".")[0]
		if _, safe := SafeImports[root]; !safe || ModuleBlocked(moduleName) {
			return fmt.Sprintf(
				"module '%s' is not allowed (re-export of blocked module)", moduleName)
		}
		return ""
	}

	if moduleName != "" {
		if _, danger := DangerousModuleRoots[strings.Split(moduleName, ".")[0]]; danger {
			return fmt.Sprintf("object from blocked module '%s' is not allowed", moduleName)
		}
	}
	return ""
}

// GuardedModuleName 返回守卫模块的展示名。
//
// 对应 _GuardedModule.__repr__。
func GuardedModuleName(moduleName string) string {
	return fmt.Sprintf("<guarded module '%s'>", moduleName)
}

// ImportGuardReason 判断一次 import 是否被禁止。
//
// 对应 safe_builtins 里的 `_guarded_import`。**白名单放行**：
// 只有根名在 SafeImports 里且模块本身未被禁止才能导入。
func ImportGuardReason(name string) string {
	root := strings.Split(name, ".")[0]
	if _, safe := SafeImports[root]; safe && !ModuleBlocked(name) {
		return ""
	}
	return fmt.Sprintf("blocked by runtime guard: import '%s'", name)
}

// ---------- 词法级扫描（尽力而为） ----------

// scanImportPatterns 匹配 import 语句里的模块名。
//
// **这是尽力而为的替代**：源实现用 Python 的 ast 模块做精确解析。
// Go 侧没有 Python 解析器，只能做词法扫描。
//
// 局限（必须明确告知）：
//   - 字符串与注释里的内容会被误扫
//   - 动态构造的模块名（`__import__("o" + "s")`）拦不住
//   - 别名导入（`import os as x`）能识别出 os，但后续用 x 时看不出
var scanImportPatterns = []struct {
	pattern *regexp.Regexp
	kind    string
}{
	// import a, b as c, d
	{regexp.MustCompile(`(?m)^\s*import\s+([\w.]+(?:\s*,\s*[\w.\s]+)*)`), "import"},
	// from a import b
	{regexp.MustCompile(`(?m)^\s*from\s+([\w.]+)\s+import`), "from"},
	// __import__("name") / importlib.import_module("name")
	{regexp.MustCompile(`__import__\s*\(\s*['"]([\w.]+)['"]`), "dynamic"},
	{regexp.MustCompile(`import_module\s*\(\s*['"]([\w.]+)['"]`), "dynamic"},
}

// scanCallPatterns 匹配危险的裸调用。
var scanCallPatterns = []struct {
	pattern *regexp.Regexp
	kind    string
}{
	{regexp.MustCompile(`\b(exec|eval|compile|breakpoint)\s*\(`), "call"},
	{regexp.MustCompile(`\bopen\s*\(`), "call"},
}

// scanAttrPatterns 匹配危险的属性访问。
var scanAttrPatterns = []struct {
	pattern *regexp.Regexp
	kind    string
}{
	// 属性链上出现危险模块根
	{regexp.MustCompile(`\.[\w.]*\b(os|sys|subprocess|socket|importlib|ctypes|shutil|pathlib|tempfile|multiprocessing|pickle|marshal|signal|atexit)\b`), "module-root"},
	// 内省属性
	{regexp.MustCompile(`\.(__class__|__subclasses__|__bases__|__base__|__mro__|__globals__|__closure__|__code__)`), "introspect"},
	// 危险转出名字
	{regexp.MustCompile(`\.(system|popen|spawnv|spawnve|execv|execve|fork|posix_spawn|open_code)\b`), "reexport"},
}

// ScanCode 对代码做词法级安全检查。
//
// 返回空串表示没发现问题（**不代表代码安全**）。
//
// 源实现用 Python 的 ast 做精确检查。Go 侧无法复刻，
// 所以这个函数是**尽力而为的第一道筛子**：真正的防线必须在
// Python 子进程里（`safe_builtins` 与 `_GuardedModule`）。
//
// 调用方不该把这当成安全边界的替代。
func ScanCode(code string) string {
	if strings.TrimSpace(code) == "" {
		return ""
	}

	// **动态 import 的检查必须在剥离字符串之前**：
	// `__import__("os")` 的模块名就在字符串里，剥离后就看不见了
	for _, entry := range scanImportPatterns {
		if entry.kind != "dynamic" {
			continue
		}
		for _, match := range entry.pattern.FindAllStringSubmatch(code, -1) {
			if len(match) < 2 {
				continue
			}
			if ModuleBlocked(match[1]) {
				return fmt.Sprintf("module '%s' is not allowed — use tools.* instead", match[1])
			}
		}
	}

	// 去掉字符串字面量与注释，减少误报
	stripped := stripPythonStringsAndComments(code)
	if stripped == "" {
		return ""
	}

	for _, entry := range scanImportPatterns {
		if entry.kind == "dynamic" {
			continue // 已在上面查过
		}
		for _, match := range entry.pattern.FindAllStringSubmatch(stripped, -1) {
			if len(match) < 2 {
				continue
			}
			// `import a, b` 要拆开
			for _, name := range strings.Split(match[1], ",") {
				fields := strings.Fields(strings.TrimSpace(name))
				if len(fields) == 0 {
					continue
				}
				name = fields[0]
				if ModuleBlocked(name) {
					return fmt.Sprintf("module '%s' is not allowed — use tools.* instead", name)
				}
			}
		}
	}

	for _, entry := range scanCallPatterns {
		if match := entry.pattern.FindString(stripped); match != "" {
			name := strings.TrimSuffix(strings.TrimSpace(match), "(")
			return fmt.Sprintf("call '%s()' is not allowed — use tools.* instead",
				strings.TrimSpace(name))
		}
	}

	// 属性检查：命中就按类别生成原因。
	// 不能绕道 AttributeChainReason——正则抓到的是链的一段
	// （比如 `.os`），单独传进去时它是单段名，判定函数返回空。
	for _, entry := range scanAttrPatterns {
		match := entry.pattern.FindString(stripped)
		if match == "" {
			continue
		}
		switch entry.kind {
		case "module-root":
			return fmt.Sprintf(
				"attribute path reaches blocked module (re-export escape): %s", match)
		case "introspect":
			return fmt.Sprintf("attribute '%s' is not allowed (object introspection)",
				strings.TrimPrefix(match, "."))
		case "reexport":
			return fmt.Sprintf("attribute path exposes blocked capability: %s", match)
		}
	}

	return ""
}

// stripPythonStringsAndComments 去掉 Python 字符串与注释。
//
// 简单实现：处理单引号、双引号、三引号与 `#` 注释。
// 不做完整词法分析——目的是减少误报，不是精确解析。
func stripPythonStringsAndComments(code string) string {
	var builder strings.Builder
	builder.Grow(len(code))

	runes := []rune(code)
	i := 0
	for i < len(runes) {
		char := runes[i]

		// 注释
		if char == '#' {
			for i < len(runes) && runes[i] != '\n' {
				i++
			}
			continue
		}

		// 三引号
		if char == '"' || char == '\'' {
			quote := char
			if i+2 < len(runes) && runes[i+1] == quote && runes[i+2] == quote {
				i += 3
				for i+2 < len(runes) {
					if runes[i] == quote && runes[i+1] == quote && runes[i+2] == quote {
						i += 3
						break
					}
					i++
				}
				continue
			}

			// 单引号字符串
			i++
			for i < len(runes) && runes[i] != quote {
				if runes[i] == '\\' {
					i++
				}
				i++
			}
			i++
			continue
		}

		builder.WriteRune(char)
		i++
	}
	return builder.String()
}

// IsSafeImport 判断模块是否在白名单里。
func IsSafeImport(name string) bool {
	root := strings.Split(name, ".")[0]
	_, safe := SafeImports[root]
	return safe
}
