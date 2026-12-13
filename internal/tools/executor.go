package tools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/JulyZ0/chiron-desktop/internal/isolation"
	"github.com/JulyZ0/chiron-desktop/internal/pathresolve"
)

// Go 侧工具执行器（P7-2）。
//
// 第一批只做**只读文件工具**：`ls` 与 `glob_files`。选它们的理由是
// 语义边界清楚（不需要审批、不改磁盘、没有撤销栈），可以把「路径沙箱
// + 结果形状 + 错误文案」这三件事先钉死；写类工具（write_file /
// delete_file）要连带 undo 快照与审批流程，放到下一批。
//
// **结果形状与 Python 侧逐字段对齐**（`app/tools/fs_tools.py`、
// `app/tools/glob_tools.py`）：
//
//	ls           → {path, count, entries}
//	glob_files   → {count, files:[{path, size}]}
//	路径逃逸      → {error:"path escapes sandbox", ...}
//
// 模型看到的是这些字段，少一个或改名都会让提示词里的用法说明失真。

// ErrPathEscapes 是「路径逃出工作区」的统一错误。
var ErrPathEscapes = errors.New("path escapes sandbox")

// Executor 在工作区根目录下执行工具。
type Executor struct {
	// Root 是工作区根（绝对路径）。空则拒绝执行——没有沙箱根就没有边界。
	Root string
	// guard 记录「上次读到的文件指纹」，用于写前冲突检测。
	guard *FSGuard
	// undo 拍写前快照；为空表示不可撤销（写操作照常进行，只是不带 undo_warning）。
	undo *UndoStack
	// sessionID 用于把快照按会话隔离。
	sessionID string
	// tenantID 与 sessionID 一起决定任务板归属。
	tenantID string
	// todoBoard 是任务板存储；为空时用进程内实现。
	todoBoard TodoBoardStore
	// jobs 是后台作业登记表（懒初始化）。
	jobs  *JobManager
	jobMu sync.Mutex
	// RuntimeEnv 可选：把沙箱 env 变成「最终 env」，并回灌环境摘要。
	//
	// **nil 表示未绑定运行时 profile**，此时执行路径与引入该字段前完全一致
	// （零分支、零额外分配）。注入逻辑由 api 层用 runtime.BuildOverlay/Apply
	// 组装好后交进来——tools 不认识 overlay，也不需要认识。
	RuntimeEnv RuntimeEnvProvider
	// Interpreters 可选：execute_python / run_code 的解释器来源。
	//
	// nil 表示没有受管运行时，两个工具回落到系统 PATH 里的 python。
	Interpreters InterpreterResolver
	// ripgrepExe 是探测到的 rg 可执行文件；空表示不可用，grep_files 回退内置扫描。
	ripgrepExe string
	// ripgrepRun 可注入（测试用）；nil 时使用 runRipgrep。
	ripgrepRun ripgrepRunner
	// searchCfg 是 web_search 的后端配置；零值表示默认（DuckDuckGo）。
	searchCfg SearchConfig
	// cua 是桌面自动化驱动；懒创建，由 cuaMu 保护。
	cua   *CuaDriver
	cuaMu sync.Mutex
	// SandboxLevel 是系统级隔离级别；空值按配置/默认值决策。
	SandboxLevel isolation.Level
	// NetworkPolicy 是给子进程的网络策略（default / offline）。
	//
	// **空串表示策略未绑定**：execute_command 会 fail-closed 到 offline，
	// 而不是在配置读不到时把网络放开。api 层每轮从隔离设置写入。
	NetworkPolicy string
	// SandboxAllowWrite 是额外可写目录（AppContainer 下授权）。
	SandboxAllowWrite []string
	// Deps 是可选能力装配（会话、记忆、知识库、技能、媒体、能力）。
	// nil 时扩展工具返回结构化错误，文件工具不受影响。
	Deps *Deps
	// shells 是 persistent_shell 的会话状态（cwd/env），由 shellMu 保护。
	shellMu sync.Mutex
	shells  map[string]*shellState
}

// RuntimeEnvProvider 由上层提供运行时注入。
//
// 契约：
//
//	base   沙箱过滤后的 env（SandboxedEnv 的结果，**只读**）
//	返回   最终 env（可以是同一个 map）+ 要合并进工具结果的摘要
//	error  非 nil 时命令**不执行**（fail-closed，R2）
type RuntimeEnvProvider func(base map[string]string, workspace string) (map[string]string, map[string]any, error)

// InterpreterResolver 由上层提供受管解释器。
//
// workspace 是工作区根（作用域键）；kind 目前是 "python"。
// ok=false 表示没有受管解释器，调用方回落系统 PATH。
type InterpreterResolver interface {
	ResolveInterpreter(ctx context.Context, workspace, kind string) (path, source string, ok bool)
}

// NewExecutor 构造执行器。
func NewExecutor(root string) (*Executor, error) {
	trimmed := strings.TrimSpace(root)
	if trimmed == "" {
		return nil, errors.New("工作区根为空")
	}
	// **解析到真实路径**：Windows 上 `t.TempDir()` 之类可能给出 8.3 短名
	// （`C:\Users\RUNNER~1\...`），而后续 `EvalSymlinks` 返回长名。根与
	// 目标不统一时 `withinRoot` 会把合法写入误判成逃逸。
	abs, err := pathresolve.Resolve(trimmed)
	if err != nil {
		return nil, fmt.Errorf("解析工作区根失败：%w", err)
	}
	// requireObservation=false：与 Python 的默认策略一致——
	// 新建文件不需要先读，但「读过又被别人改了」仍然会被拦住。
	level, levelErr := isolation.ConfiguredLevel()
	if levelErr != nil {
		return nil, fmt.Errorf("解析沙箱级别失败：%w", levelErr)
	}
	return &Executor{
		Root:              abs,
		guard:             NewFSGuard("", "", false),
		ripgrepExe:        findRipgrep(),
		SandboxLevel:      level,
		SandboxAllowWrite: isolation.ConfiguredAllowWrite(),
	}, nil
}

// Execute 按工具名分发。
//
// 未知工具返回 (nil, ErrUnknownTool)；参数缺失或类型不对返回 (nil, error)，
// 由调用方决定是转成工具错误还是 HTTP 400。
func (e *Executor) Execute(name string, args map[string]any) (map[string]any, error) {
	return e.ExecuteContext(context.Background(), name, args)
}

// SetSession 设置会话/租户归属（快照、任务板、扩展工具的事件归属）。
func (e *Executor) SetSession(sessionID, tenantID string) {
	e.sessionID = sessionID
	e.tenantID = tenantID
}

// ExecuteContext 与 Execute 相同，但把调用方 ctx 带进需要等待/取消的工具
// （ask_user、子代理、模型调用）。agent loop 走这条路径。
func (e *Executor) ExecuteContext(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// 兼容名归一化（shell_exec → execute_command、search_files → glob_files）。
	// 入口处做一次，后面的 switch 只认规范名。
	name = CanonicalToolName(name)
	if result, handled := e.executeExtended(ctx, name, args); handled {
		return result, nil
	}
	return e.executeCore(name, args)
}

// executeCore 是原有的工具分发（文件、命令、任务板、桌面、搜索、git）。
func (e *Executor) executeCore(name string, args map[string]any) (map[string]any, error) {
	switch name {
	case "ls":
		return e.listDir(stringArg(args, "path", "."))
	case "run_in_background":
		command := stringArg(args, "command", "")
		if command == "" {
			return map[string]any{"error": "command is required"}, nil
		}
		jobID := e.jobManagerFor().Start(command, jobSessionKey(e.sessionID))
		return map[string]any{
			"job_id": jobID,
			"status": JobStatusStarted,
			"note":   "check with job_output(job_id)",
		}, nil
	case "job_output":
		jobID := stringArg(args, "job_id", "")
		if jobID == "" {
			return nil, errors.New("job_id is required")
		}
		view := ResolveJobOutput(e.jobManagerFor().Snapshot(jobID))
		return view.AsDict(), nil
	case "job_kill":
		jobID := stringArg(args, "job_id", "")
		if jobID == "" {
			return nil, errors.New("job_id is required")
		}
		return e.jobManagerFor().Kill(jobID), nil
	case "job_list":
		return e.jobManagerFor().List(jobSessionKey(e.sessionID),
			intArg(args, "limit", ClampJobListLimit(0))), nil
	case "todo_write":
		return e.todoWrite(args)
	case "computer_read":
		return e.computerRead(args)
	case "computer_act":
		return e.computerAct(args)
	case "web_search":
		query := stringArg(args, "query", "")
		if strings.TrimSpace(query) == "" {
			return map[string]any{"error": "query is required"}, nil
		}
		return e.webSearch(query, intArg(args, "max_results", SearchMaxResults))
	case "web_fetch":
		return e.webFetch(stringArg(args, "url", ""), intArg(args, "max_chars", FetchMaxChars))
	case "execute_command":
		command := stringArg(args, "command", "")
		if command == "" {
			return nil, errors.New("command is required")
		}
		return e.executeCommand(command, intArg(args, "timeout", ExecuteCommandDefaultTimeout))
	case "git_status":
		return e.gitStatus()
	case "git_diff":
		return e.gitDiff(boolArg(args, "staged", false))
	case "git_log":
		return e.gitLog(intArg(args, "limit", GitLogDefaultLimit))
	case "git_commit":
		message := stringArg(args, "message", "")
		if message == "" {
			return nil, errors.New("message is required")
		}
		return e.gitCommit(message)
	case "git_branch":
		return e.gitBranch()
	case "grep_files":
		query := stringArg(args, "query", "")
		if query == "" {
			return nil, errors.New("query is required")
		}
		return e.grepFiles(query,
			stringArg(args, "root", "."),
			stringArg(args, "glob", ""),
			intArg(args, "max_results", 200),
			intArg(args, "offset", 0))
	case "edit_file":
		rel := stringArg(args, "path", "")
		if rel == "" {
			return nil, errors.New("path is required")
		}
		return e.editFile(rel, args)
	case "delete_file":
		rel := stringArg(args, "path", "")
		if rel == "" {
			return nil, errors.New("path is required")
		}
		return e.deleteFile(rel)
	case "write_file":
		rel := stringArg(args, "path", "")
		if rel == "" {
			return nil, errors.New("path is required")
		}
		return e.writeFile(rel, stringContent(args, "content"), writeToolAllowed(args))
	case "read_file":
		rel := stringArg(args, "path", "")
		if rel == "" {
			return nil, errors.New("path is required")
		}
		return e.readFile(rel, intArg(args, "offset", 0), intArg(args, "limit", ReadFileDefaultLimit))
	case "glob_files":
		pattern := stringArg(args, "pattern", "")
		if pattern == "" {
			return nil, errors.New("pattern is required")
		}
		return e.globFiles(pattern, stringArg(args, "root", "."))
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnknownTool, name)
	}
}

// ErrUnknownTool 表示该工具还没有 Go 实现。
var ErrUnknownTool = errors.New("tool not implemented in Go")

// Resolve 把工作区相对路径解析成绝对路径，越界返回 ErrPathEscapes。
//
// 三道关：
//
//  1. 绝对路径一律拒绝（模型不该知道宿主机的真实路径）
//  2. 用 `filepath.Clean` 后按分隔符比较，避免 `../x` 之类
//  3. `EvalSymlinks`（存在时）再比一次，避免符号链接把边界绕过去
func (e *Executor) Resolve(rel string) (string, error) {
	return e.resolveFrom(e.Root, rel)
}

// resolveFrom 把 rel 解析到 base 之下，并保证结果仍在工作区根内。
//
// base 是当前 shell 的 cwd；cd 必须相对当前目录解析，而不是每次都
// 回到 e.Root，否则 `cd sub` 后再 `cd child` 会解析成 root/child。
func (e *Executor) resolveFrom(base, rel string) (string, error) {
	cleaned := strings.TrimSpace(rel)
	if cleaned == "" {
		cleaned = "."
	}
	// Windows 上 `/etc/passwd` 这类「当前卷根」路径 IsAbs 为 false，
	// 但它在语义上仍是绝对路径，必须一起拒绝。
	if filepath.IsAbs(cleaned) || filepath.VolumeName(cleaned) != "" ||
		strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, `\`) {
		return "", ErrPathEscapes
	}
	if strings.TrimSpace(base) == "" {
		base = e.Root
	}
	joined := filepath.Join(base, filepath.FromSlash(cleaned))
	resolved, err := filepath.Abs(joined)
	if err != nil {
		return "", err
	}
	if !withinRoot(e.Root, resolved) {
		return "", ErrPathEscapes
	}
	if real, err := filepath.EvalSymlinks(resolved); err == nil {
		if !withinRoot(e.Root, real) {
			return "", ErrPathEscapes
		}
		return real, nil
	}
	return resolved, nil
}

// withinRoot 判断 target 是否在 root 之内（都应是绝对路径）。
func withinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".."
}

// listDir 对应 Python 的 `list_dir`。
func (e *Executor) listDir(rel string) (map[string]any, error) {
	target, err := e.Resolve(rel)
	if err != nil {
		if errors.Is(err, ErrPathEscapes) {
			return map[string]any{"error": ErrPathEscapes.Error(), "count": 0, "entries": []any{}}, nil
		}
		return nil, err
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return map[string]any{"error": err.Error(), "count": 0, "entries": []any{}}, nil
	}
	out := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		item := map[string]any{
			"name":  entry.Name(),
			"path":  path.Join(filepath.ToSlash(rel), entry.Name()),
			"isDir": entry.IsDir(),
		}
		if info, statErr := entry.Info(); statErr == nil {
			item["size"] = info.Size()
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["name"].(string) < out[j]["name"].(string) })
	return map[string]any{
		"path":    filepath.ToSlash(rel),
		"count":   len(out),
		"entries": out,
	}, nil
}

// globFiles 对应 Python 的 `glob_files`。
//
// Go 的 `filepath.Match` 不支持 `**`，所以这里把 glob 翻成正则再遍历：
// `**` → 任意层级，`*` → 单层内任意字符，`?` → 单字符，`[...]` 原样保留。
func (e *Executor) globFiles(pattern, root string) (map[string]any, error) {
	base, err := e.Resolve(root)
	if err != nil {
		if errors.Is(err, ErrPathEscapes) {
			return map[string]any{"error": ErrPathEscapes.Error(), "count": 0, "files": []any{}}, nil
		}
		return nil, err
	}
	matcher, err := globToRegexp(pattern)
	if err != nil {
		return map[string]any{"error": err.Error(), "count": 0, "files": []any{}}, nil
	}

	matches := make([]map[string]any, 0, 32)
	walkErr := filepath.WalkDir(base, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			// 单个条目读不了就跳过：Python 侧同样不因一个坏链接失败。
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(base, current)
		if relErr != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		if !matcher.MatchString(slashRel) {
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil
		}
		matches = append(matches, map[string]any{
			"path": path.Join(filepath.ToSlash(root), slashRel),
			"size": info.Size(),
		})
		return nil
	})
	if walkErr != nil {
		return map[string]any{"error": walkErr.Error(), "count": 0, "files": []any{}}, nil
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i]["path"].(string) < matches[j]["path"].(string) })
	return map[string]any{"count": len(matches), "files": matches}, nil
}

// globToRegexp 把 glob 模式翻译成锚定正则。
func globToRegexp(pattern string) (*regexp.Regexp, error) {
	normalized := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(pattern)), "./")
	if normalized == "" {
		return nil, errors.New("空的 glob 模式")
	}
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(normalized); i++ {
		switch ch := normalized[i]; ch {
		case '*':
			if i+1 < len(normalized) && normalized[i+1] == '*' {
				// `**/` 吃掉任意目录层级；裸 `**` 视为任意字符。
				if i+2 < len(normalized) && normalized[i+2] == '/' {
					b.WriteString("(?:.*/)?")
					i += 2
				} else {
					b.WriteString(".*")
					i++
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '[':
			end := strings.IndexByte(normalized[i:], ']')
			if end < 0 {
				return nil, fmt.Errorf("glob 模式里的 [ 没有闭合：%s", pattern)
			}
			b.WriteString(normalized[i : i+end+1])
			i += end
		default:
			b.WriteString(regexp.QuoteMeta(string(ch)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// stringArg 取字符串参数，缺失或类型不对时用默认值。
func stringArg(args map[string]any, key, fallback string) string {
	if args == nil {
		return fallback
	}
	value, ok := args[key]
	if !ok || value == nil {
		return fallback
	}
	if text, ok := value.(string); ok {
		if strings.TrimSpace(text) == "" {
			return fallback
		}
		return text
	}
	return fallback
}

// intArg 取整数参数（JSON 解出来是 float64，也接受字符串）。
func intArg(args map[string]any, key string, fallback int) int {
	if args == nil {
		return fallback
	}
	value, ok := args[key]
	if !ok || value == nil {
		return fallback
	}
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	case int64:
		return int(typed)
	case string:
		parsed := 0
		if _, err := fmt.Sscanf(typed, "%d", &parsed); err == nil {
			return parsed
		}
	}
	return fallback
}

// boolArg 取布尔参数。
func boolArg(args map[string]any, key string, fallback bool) bool {
	if args == nil {
		return fallback
	}
	value, ok := args[key]
	if !ok || value == nil {
		return fallback
	}
	if flag, ok := value.(bool); ok {
		return flag
	}
	return fallback
}
