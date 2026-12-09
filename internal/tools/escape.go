package tools

import (
	"fmt"
	"regexp"
	"strings"
)

// escapePatterns 是命令里必须拒绝的模式。对应 sandbox.py:185 的 _ESCAPE_PATTERNS。
//
// 每一条都对应一种具体的逃逸手法：
//  1. Windows 盘符路径（`C:\...`）——直接访问沙箱外的文件
//  2. UNC 路径（`\\server\share`）——访问网络位置
//  3. `../` 目录穿越（用前后字符排除 `a..b` 这类合法标识符）
//  4. `cd C:\...` ——换到沙箱外再执行
//  5. Unix 绝对路径 / `~` / `$HOME` ——同上
//  6. curl/wget 访问云元数据端点与回环——SSRF 的经典目标
//  7. `$(` 命令替换
//  8. 反引号命令替换
//  9. 换行——一次注入多条命令
var escapePatterns = []*regexp.Regexp{
	// **偏离源实现**：源实现写的是 `[A-Za-z]:[\\/]`，它会把 `https://` 里的
	// `s:/` 也匹配上——等于拒绝所有 URL。`git clone https://...`、
	// `curl https://...` 全被当成「盘符路径逃逸」。
	// 加词边界之后，`C:\` 前面是空格/行首（有边界）能命中，
	// 而 `https://` 里的 `s` 前面是 `p`（同为单词字符，无边界）不命中。
	regexp.MustCompile(`\b[A-Za-z]:[\\/]`),
	regexp.MustCompile(`\\\\`),
	regexp.MustCompile(`(^|[^A-Za-z0-9_.])(\.\.)[\\/]`),
	regexp.MustCompile(`\bcd\b[^&|;]*[A-Za-z]:[\\/]`),
	regexp.MustCompile(`(?:^|[\s"';])(?:/(?:[A-Za-z0-9_.-]{2,}|$)|~/?|\$\{?HOME\}?\b)`),
	regexp.MustCompile(`(?:^|[\s"';])(?:curl|wget)\s+https?://(?:169\.254\.169\.254|127\.0\.0\.1|localhost)`),
	regexp.MustCompile(`\$\(`),
	regexp.MustCompile("`"),
	regexp.MustCompile(`[\r\n]`),
}

// escapeDescriptions 与 escapePatterns 一一对应，用于给出可读的拒绝原因。
//
// 只说「不允许」而不说「为什么」的话，用户会反复尝试直到猜对规则。
var escapeDescriptions = []string{
	"命令里不能出现 Windows 盘符路径",
	"命令里不能出现 UNC 路径",
	"命令里不能出现 ../ 目录穿越",
	"不能 cd 到沙箱外的盘符路径",
	"命令里不能出现绝对路径或 HOME 引用",
	"不能访问云元数据端点或本地回环地址",
	"命令里不能出现 $( 命令替换",
	"命令里不能出现反引号命令替换",
	"命令里不能出现换行（可能是一次注入多条命令）",
}

// allowedExecutables 是基础白名单。对应 _ALLOWED_EXECUTABLES。
var allowedExecutables = map[string]struct{}{
	"python": {}, "python3": {},
	"git":  {},
	"echo": {}, "ls": {}, "dir": {}, "cat": {}, "type": {},
	"head": {}, "tail": {}, "wc": {}, "find": {}, "grep": {},
	"sort": {}, "uniq": {}, "cut": {}, "tr": {}, "tee": {},
}

// devExecutables 是开发工具白名单。对应 _DEV_EXECUTABLES。
var devExecutables = map[string]struct{}{
	"npm": {}, "npx": {}, "pnpm": {}, "yarn": {}, "bun": {},
	"node": {}, "tsc": {},
	"pip": {}, "pip3": {}, "pytest": {}, "uv": {}, "poetry": {}, "tox": {}, "nox": {},
	"cargo": {}, "rustc": {}, "go": {}, "make": {}, "cmake": {},
	"mvn": {}, "gradle": {},
}

// devNetworkSubcommands 是各开发工具里会联网的子命令。
// 对应 _DEV_NETWORK_SUBCOMMANDS。离线策略下这些要被拦。
var devNetworkSubcommands = map[string]map[string]struct{}{
	"npm":    setOf("install", "i", "add", "ci", "update", "upgrade", "up", "dedupe", "publish", "dlx", "exec", "create", "init", "link", "view", "search", "outdated", "audit"),
	"pnpm":   setOf("install", "i", "add", "update", "up", "upgrade", "dlx", "create", "publish", "import", "outdated", "audit", "fetch"),
	"yarn":   setOf("install", "add", "upgrade", "up", "dlx", "create", "publish", "import", "outdated", "audit"),
	"bun":    setOf("install", "i", "add", "update", "create", "publish", "x"),
	"npx":    setOf(),
	"pip":    setOf("install", "download", "wheel"),
	"pip3":   setOf("install", "download", "wheel"),
	"uv":     setOf("add", "sync", "lock", "pip", "tool", "run"),
	"poetry": setOf("add", "install", "update", "lock", "publish"),
	"cargo":  setOf("fetch", "install", "add", "update", "publish", "vendor", "search", "login"),
	"go":     setOf("get", "install"),
	"mvn":    setOf("dependency:resolve", "install", "deploy"),
	"gradle": setOf("dependencies"),
}

// offlineFriendlyFlags 是可以让联网命令变成离线的标志。
// 对应 _OFFLINE_FRIENDLY_FLAGS。
var offlineFriendlyFlags = setOf(
	"--no-index", "--offline", "--frozen-lockfile",
	"--prefer-offline", "--fetch", "--no-remote",
)

// pythonDevModules 是允许的 Python 开发模块。对应 _PYTHON_DEV_MODULES。
var pythonDevModules = setOf(
	"pytest", "unittest", "tox", "nox", "pip", "pip3",
	"uv", "poetry", "build", "venv", "compileall",
)

// devModuleNetworkNames 是把 `python -m X` 映射成对应可执行名的表。
// 对应 _DEV_MODULE_NETWORK_NAMES。
var devModuleNetworkNames = map[string]string{
	"pip": "pip", "pip3": "pip3", "uv": "uv", "poetry": "poetry",
}

func setOf(values ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(values))
	for _, value := range values {
		out[value] = struct{}{}
	}
	return out
}

// EscapeCheck 是一次逃逸检测的结果。
type EscapeCheck struct {
	// Blocked 表示命令被拒。
	Blocked bool
	// Reason 是可读的拒绝原因，Blocked 为 false 时为空。
	Reason string
}

// CheckEscape 检查命令里有没有逃逸模式。
//
// 对应 _ESCAPE_PATTERNS 的逐条匹配。返回第一个命中的原因——
// 同时报所有问题没有额外价值，用户改掉第一个之后还会再撞上第二个。
func CheckEscape(command string) EscapeCheck {
	for i, pattern := range escapePatterns {
		if pattern.MatchString(command) {
			return EscapeCheck{Blocked: true, Reason: escapeDescriptions[i]}
		}
	}
	return EscapeCheck{}
}

// NormalizeExe 归一化可执行文件名。
//
// 对应 _normalize_exe：取 basename、去扩展名、小写。
//
// 必须做：`C:\Python\python.exe` / `./python` / `PYTHON.EXE` 都是同一个程序，
// 不归一化白名单形同虚设。
func NormalizeExe(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}

	// 取路径最后一段（两种分隔符都处理）
	if idx := strings.LastIndexAny(trimmed, `/\`); idx >= 0 {
		trimmed = trimmed[idx+1:]
	}
	// 去扩展名
	if idx := strings.LastIndex(trimmed, "."); idx > 0 {
		trimmed = trimmed[:idx]
	}
	return strings.ToLower(trimmed)
}

// ExeAllowed 判断可执行文件是否在白名单里。
//
// 对应 _exe_allowed。AllowDev 控制是否包含开发工具——
// 开发工具比基础命令危险得多（它们能装包、能跑构建脚本）。
func ExeAllowed(exeName string, allowDev bool) bool {
	normalized := NormalizeExe(exeName)
	if normalized == "" {
		return false
	}
	if _, ok := allowedExecutables[normalized]; ok {
		return true
	}
	if allowDev {
		if _, ok := devExecutables[normalized]; ok {
			return true
		}
	}
	return false
}

// OfflineDevReason 判断开发命令在离线策略下是否该被拦。
//
// 对应 offline_dev_reason。返回空串表示放行，否则是拒绝原因。
//
// 三处放行：
//  1. 命令带离线友好标志（`--offline` 等）
//  2. 子命令本身不联网（`npm run build`）
//  3. 该工具没有任何网络子命令（npx）
func OfflineDevReason(exeName string, args []string) string {
	normalized := NormalizeExe(exeName)
	if normalized == "" {
		return ""
	}

	networkSubs, ok := devNetworkSubcommands[normalized]
	if !ok {
		return "" // 不是开发工具，或不需要检查
	}
	if len(networkSubs) == 0 {
		return "" // npx：没有需要拦的子命令
	}

	sub := ""
	if len(args) > 0 {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
	}
	if _, network := networkSubs[sub]; !network {
		return "" // 不联网的子命令
	}

	for _, arg := range args {
		if _, friendly := offlineFriendlyFlags[strings.ToLower(arg)]; friendly {
			return ""
		}
	}

	return fmt.Sprintf("%s %s 需要访问网络，当前处于离线策略", normalized, sub)
}

// OfflineModuleReason 判断 `python -m <module>` 在离线策略下是否该被拦。
//
// 对应 offline_module_reason。只看模块名，不看后续参数——
// 参数层面的判断交给 OfflineDevReason。
func OfflineModuleReason(module string, argv []string) string {
	normalized := strings.ToLower(strings.TrimSpace(module))
	if normalized == "" {
		return ""
	}

	if _, allowed := pythonDevModules[normalized]; !allowed {
		// 不在白名单里的模块直接拦：`python -m http.server` 之类
		// 不在开发工具的名单上，但能开网络服务。
		return fmt.Sprintf("不允许执行模块 %s", normalized)
	}

	networkName, hasNetwork := devModuleNetworkNames[normalized]
	if !hasNetwork {
		return ""
	}
	// 把模块名换成对应的可执行名再走一遍子命令判断
	return OfflineDevReason(networkName, moduleTail(argv, module))
}

// moduleTail 返回 `-m module` 之后的参数。
//
// 对应 _module_tail。找不到模块位置时返回空——宁可少判也不误判。
func moduleTail(args []string, module string) []string {
	for i := 0; i < len(args); i++ {
		if args[i] == "-m" && i+1 < len(args) && strings.EqualFold(args[i+1], module) {
			return args[i+2:]
		}
	}
	return nil
}
