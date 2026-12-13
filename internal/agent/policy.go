package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// 工具的四个风险等级。对应 tool_policy.py:8-11。
const (
	// LevelRead 只读取，不改变任何外部状态。
	LevelRead = "read"
	// LevelWrite 写文件或产生可回滚的副作用。
	LevelWrite = "write"
	// LevelDelete 能删除或产生不可回滚的副作用。
	LevelDelete = "delete"
	// LevelExternal 会与外部服务交互（网络、浏览器、MCP）。
	LevelExternal = "external"
)

// ValidToolLevels 是全部合法等级。
var ValidToolLevels = []string{LevelRead, LevelWrite, LevelDelete, LevelExternal}

// IsValidToolLevel 判断等级是否合法。
func IsValidToolLevel(level string) bool {
	for _, known := range ValidToolLevels {
		if level == known {
			return true
		}
	}
	return false
}

// readTools 是确认只读的工具。对应 _READ_TOOLS（38 个）。
var readTools = stringSet(
	"read_file", "read_image", "ls", "glob_files", "grep_files", "search_files", "file_analyzer",
	"git_status", "git_log", "git_diff",
	"kb_list", "kb_search", "knowledge",
	"memory_search", "recall",
	"skill_list", "skill_discover", "skill_run",
	"compact_conversation",
	"graph_templates",
	"read_subagent_result", "read_tool_result", "read_archive", "list_subagent_runs",
	"job_output", "job_list", "stderr_drain",
	"lsp_definition", "lsp_diagnostics",
	"requirement_validate",
	// 交互/发现/代码浏览都不改外部状态。
	"ask_user", "best_of_n", "tool_search", "outline_file",
	// 语音/视频/图像分析只读输入、返回文本。
	"vision_analyze", "video_analyze", "speech_to_text",
	"tool",
	// 显式阻塞只改变循环状态，不写外部世界。
	"report_blocked",
)

// writeTools 是写操作工具。对应 _WRITE_TOOLS。
var writeTools = stringSet(
	"write_file", "edit_file", "replace_in_files",
	"git_commit", "git_branch",
	"remember", "media_create",
	"image_generate", "text_to_speech", "skill_generate",
	"prd_generate", "tech_design", "task_decompose",
	"subagent", "workflow_run", "graph_run",
	"graph_create",
	"rerun_subagent",
	"resume_subagent",
)

// deleteTools 是删除类工具。对应 _DELETE_TOOLS（4 个）。
var deleteTools = stringSet("job_kill", "forget", "delete_file", "kb_delete")

// externalTools 是外部交互工具。对应 _EXTERNAL_TOOLS。
var externalTools = stringSet("web_fetch", "web_search", "skill_install", "use_capability")

// prefixLevels 是前缀规则。
//
// 命名前缀走外部等级：任何以 `mcp_` 开头的工具都是外部调用，
// 不需要在名单里逐个登记——MCP 工具是动态注册的。
var prefixLevels = []struct {
	prefix string
	level  string
}{
	{"browser", LevelExternal},
	{"computer", LevelExternal},
	{"web_", LevelExternal},
	{"mcp_", LevelExternal},
}

// toolLevels 是工具名到等级的静态映射。
var toolLevels = func() map[string]string {
	out := make(map[string]string, 64)
	for name := range readTools {
		out[name] = LevelRead
	}
	for name := range writeTools {
		out[name] = LevelWrite
	}
	for name := range deleteTools {
		out[name] = LevelDelete
	}
	for name := range externalTools {
		out[name] = LevelExternal
	}
	return out
}()

// CommandTools 是通过命令执行任意操作的工具。对应 COMMAND_TOOLS（6 个）。
//
// 这批工具**不能按名字给等级**：同一个 shell_exec 既能 `ls`
// 也能 `rm -rf`。等级要按实际命令算。
var CommandTools = stringSet(
	"shell_exec", "execute_command", "persistent_shell",
	"execute_python", "run_code", "run_in_background",
)

// safeSimpleExecutables 是纯读信息的可执行文件。
//
// 对应 _SAFE_SIMPLE_EXECUTABLES。它们在命令行里出现时，
// 命令整体可以降到 write 等级。
var safeSimpleExecutables = stringSet(
	"ls", "dir", "cat", "type", "head", "tail", "wc", "pwd", "echo", "which", "where", "whoami",
)

// safeVersionArgv 是纯查版本号的安全命令。
var safeVersionArgv = map[string]struct{}{
	"python --version":  {},
	"python3 --version": {},
	"go version":        {},
	"node --version":    {},
	"npm --version":     {},
}

// commandArgKeys 是可能承载命令文本的参数名。
var commandArgKeys = []string{"command", "cmd", "script", "code", "source"}

// DeclaredLevel 返回工具名声明的等级（不看参数）。
//
// 对应 _declared_level。三级查找：
//  1. 静态映射
//  2. 前缀规则
//  3. **默认 write**
//
// 默认是 write 而不是 read：未知工具更可能写东西，
// 给 read 会让它绕过确认。
func DeclaredLevel(name string) string {
	if level, ok := toolLevels[name]; ok {
		return level
	}
	for _, rule := range prefixLevels {
		if strings.HasPrefix(name, rule.prefix) {
			return rule.level
		}
	}
	return LevelWrite
}

// CommandText 从参数里提取命令文本。
func CommandText(args map[string]any) string {
	if args == nil {
		return ""
	}
	for _, key := range commandArgKeys {
		value, ok := args[key].(string)
		if ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// ToolLevel 计算工具的实际风险等级。
//
// 对应 tool_level。**命令类工具要按命令内容算**：
//
//   - `execute_python` / `run_code` → 永远 delete
//     （任意代码能做任何事，没有"安全"的子集）
//   - 命令含内联代码（`bash -c "..."`）→ delete
//   - 是安全的简单命令 → write（不是 read：它仍然执行了程序）
//   - 其余 → delete
//
// 命令类工具默认落到 delete 而不是 write：宁可多问一句，
// 也不能让 `rm -rf` 静默执行。
func ToolLevel(name string, args map[string]any) string {
	base := DeclaredLevel(name)

	if _, isCommand := CommandTools[name]; !isCommand {
		return base
	}

	// 任意代码执行没有安全子集
	if name == "execute_python" || name == "run_code" {
		return LevelDelete
	}

	command := CommandText(args)
	dialect := shellDialectFor(name)
	if command != "" && commandCarriesInlineCode(command, dialect) {
		return LevelDelete
	}
	if command != "" && IsSafeSimpleShellCommand(command, dialect) {
		return LevelWrite
	}
	return LevelDelete
}

// shellDialectFor 返回该工具使用的 shell 方言。
//
// 对应 _shell_dialect。persistent_shell 在 Windows 上跑 cmd，
// 其他情况按 POSIX 解析。
func shellDialectFor(toolName string) string {
	if toolName == "persistent_shell" && tools.DialectOf() == tools.DialectCmd {
		return tools.DialectCmd
	}
	return tools.DialectPOSIX
}

// commandCarriesInlineCode 判断命令里是否含内联代码。
//
// 对应 command_carries_inline_code。内联代码意味着「这条命令
// 实际执行的是另一段程序」，静态分析无法判断它做什么，所以
// 直接当作 delete。
//
// 判据：`-c` / `-e` / `--eval` 这类带代码字符串的参数。
func commandCarriesInlineCode(command, dialect string) bool {
	program, err := tools.ParseShellProgram(command, dialect)
	if err != nil {
		// 解析失败也当作危险：看不懂的命令不该放行
		return true
	}

	for _, cmd := range program.Commands {
		for _, arg := range cmd.Argv {
			if isInlineCodeFlag(arg) {
				return true
			}
		}
	}
	return false
}

// isInlineCodeFlag 判断是不是内联代码标志。
func isInlineCodeFlag(arg string) bool {
	switch arg {
	case "-c", "-e", "--eval", "--execute", "-Command", "-EncodedCommand":
		return true
	}
	// bash -c"..." 这种紧贴写法
	return strings.HasPrefix(arg, "-c=") || strings.HasPrefix(arg, "--eval=")
}

// IsSafeSimpleShellCommand 判断命令是否是安全的简单只读命令。
//
// 对应 _is_safe_simple_shell_command。全部条件都要满足：
//
//   - 没有路径逃逸
//   - 能解析成单条简单命令（无操作符、无分组、无后台）
//   - 无变量赋值、无重定向、有 argv
//   - 可执行文件名不含路径分隔符
//   - 在安全名单里 / 是版本查询 / 是 git 只读子命令
//
// **任何一条不满足就返回 false**，落到 delete 等级。
func IsSafeSimpleShellCommand(command, dialect string) bool {
	if tools.CheckEscape(command).Blocked {
		return false
	}

	program, err := tools.ParseShellProgram(command, dialect)
	if err != nil {
		return false
	}

	if len(program.Operators) > 0 || program.Grouped || program.Asynchronous {
		return false
	}
	if len(program.Commands) != 1 {
		return false
	}

	parsed := program.Commands[0]
	if len(parsed.Assignments) > 0 || len(parsed.Redirections) > 0 || len(parsed.Argv) == 0 {
		return false
	}

	argv := make([]string, len(parsed.Argv))
	for i, arg := range parsed.Argv {
		argv[i] = strings.ToLower(arg)
	}

	exe := argv[0]
	if strings.Contains(exe, "/") || strings.Contains(exe, "\\") {
		return false
	}

	if _, ok := safeSimpleExecutables[exe]; ok {
		return true
	}
	if _, ok := safeVersionArgv[strings.Join(argv, " ")]; ok {
		return true
	}
	if exe == "git" && len(argv) == 2 {
		switch argv[1] {
		case "status", "log", "diff", "show":
			return true
		}
	}
	return false
}

// RequiresConfirmation 判断某等级在某模式下是否需要用户确认。
//
// 对应 requires_confirmation。三种模式：
//
//	yolo → 永不确认
//	ask  → write / delete / external 都确认
//	auto → 只确认 delete / external
func RequiresConfirmation(level, mode string) bool {
	if mode == SessionModeYolo {
		return false
	}
	if mode == SessionModeAsk {
		return level == LevelWrite || level == LevelDelete || level == LevelExternal
	}
	// auto 与未知模式都按 auto 处理（比 ask 宽松，比 yolo 严格）
	return level == LevelDelete || level == LevelExternal
}

// RequiresSecondCheck 判断某等级是否需要二次确认。
//
// 对应 requires_second_check。只有不可回滚的才要二次确认。
func RequiresSecondCheck(level string) bool {
	return level == LevelDelete || level == LevelExternal
}

// IsReadLevel 判断等级是否只读。
func IsReadLevel(level string) bool {
	return level == LevelRead
}

// pathArgKeys 是可能承载路径的参数名。
var pathArgKeys = stringSet(
	"path", "file", "filepath", "filename", "dir", "directory",
	"root", "cwd", "target", "dest", "source",
)

// normalizePath 归一化路径以便比较。
//
// 对应 _normalize_path。三处：
//   - 反斜杠转正斜杠（两种分隔符不该让同一个路径算不同）
//   - 去掉开头的 `./`
//   - 去掉结尾的 `/`（但保留根本身）
func normalizePath(value string) string {
	path := strings.ReplaceAll(value, "\\", "/")
	for strings.HasPrefix(path, "./") {
		path = path[2:]
	}
	trimmed := strings.TrimRight(path, "/")
	if trimmed == "" {
		return path
	}
	return trimmed
}

// CanonicalArgs 归一化参数以便比较与哈希。
//
// 对应 canonical_args。两件事：
//   - 键按字典序排序
//   - 路径类参数归一化
//
// 目的是让「同一个操作的不同写法」得到同一个哈希，
// 去重与幂等判断才有意义。
func CanonicalArgs(name string, args map[string]any) map[string]any {
	if args == nil {
		return map[string]any{}
	}

	keys := make([]string, 0, len(args))
	for key := range args {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	out := make(map[string]any, len(args))
	for _, key := range keys {
		value := args[key]
		if text, ok := value.(string); ok {
			text = strings.TrimSpace(text)
			if _, isPath := pathArgKeys[strings.ToLower(key)]; isPath {
				text = normalizePath(text)
			}
			value = text
		}
		out[key] = value
	}
	return out
}

// ArgsHash 计算一次工具调用的参数哈希。
//
// 对应 args_hash。取 SHA256 的前 32 位十六进制。
//
// 用途：判断「这两个调用是不是同一件事」。用于去重、
// 缓存、以及「同一操作连续失败三次就停下来」这类保护。
func ArgsHash(name string, args map[string]any) string {
	payload, err := json.Marshal(map[string]any{
		"name": name,
		"args": CanonicalArgs(name, args),
	})
	if err != nil {
		// 编不出来时用空串的哈希——总比 panic 好
		payload = []byte("{}")
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])[:32]
}

// DefaultToolPolicy 是 ToolPolicy 接口的实现。
//
// 把上面这些自由函数包成结构体，供 EvaluateTool 注入。
type DefaultToolPolicy struct{}

// ToolLevel 实现 ToolPolicy。
func (DefaultToolPolicy) ToolLevel(toolName string, args map[string]any) string {
	return ToolLevel(toolName, args)
}

// RequiresConfirmation 实现 ToolPolicy。
func (DefaultToolPolicy) RequiresConfirmation(level, mode string) bool {
	return RequiresConfirmation(level, mode)
}

// RequiresSecondCheck 实现 ToolPolicy。
func (DefaultToolPolicy) RequiresSecondCheck(level string) bool {
	return RequiresSecondCheck(level)
}

// IsRead 实现 ToolPolicy。
func (DefaultToolPolicy) IsRead(level string) bool {
	return IsReadLevel(level)
}
