package tools

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
	"github.com/JulyZ0/chiron-desktop/internal/isolation"
)

// -------------------- 代码 / 文件组 --------------------

func (e *Executor) execCodeTool(ctx context.Context, name string, args map[string]any) map[string]any {
	switch name {
	case "execute_python":
		return e.execPython(ctx, args)
	case "run_code":
		return e.execRunCode(ctx, args)
	case "replace_in_files":
		return e.execReplaceInFiles(args)
	case "outline_file":
		return e.execOutlineFile(args)
	case "persistent_shell":
		return e.execPersistentShell(ctx, args)
	}
	return toolError("unknown code tool: %s", name)
}

// sandboxedEnvironment 组装子进程环境（与 execute_command 同一套净化规则）。
func (e *Executor) sandboxedEnvironment(extra map[string]string) map[string]string {
	tmp := filepath.Join(e.Root, ".tmp")
	_ = os.MkdirAll(tmp, 0o755)
	env := SandboxedEnv(EnvOptions{
		BaseEnv:       environMap(),
		Workspace:     e.Root,
		TmpDir:        tmp,
		NetworkPolicy: ResolveNetworkPolicy(e.NetworkPolicy != "", e.NetworkPolicy),
	})
	for key, value := range extra {
		env[key] = value
	}
	return env
}

// sandboxRun 是 isolation.RunSandboxed 的统一入口。
func (e *Executor) sandboxRun(ctx context.Context, argv []string, cwd string, env map[string]string, timeoutSeconds int) isolation.SandboxRunResult {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return isolation.SandboxRunResult{SpawnError: err.Error()}
		}
	}
	return isolation.RunSandboxed(isolation.SandboxRunOptions{
		Argv:       argv,
		Cwd:        cwd,
		Env:        env,
		Timeout:    time.Duration(timeoutSeconds) * time.Second,
		MaxOutput:  1 << 20,
		Level:      e.SandboxLevel,
		AllowWrite: e.SandboxAllowWrite,
	})
}

// sandboxRunPython 以低完整性级别运行 Python。
//
// Python 通常装在用户目录（scoop/venv），AppContainer 读不到解释器自带的
// DLL 与标准库，进程会在初始化阶段直接 0xC0000135。低完整性保留读取、
// 限制写入，是这个场景的正确下限；RunSandboxed 仍会在探测失败时显式降级。
func (e *Executor) sandboxRunPython(ctx context.Context, argv []string, cwd string, env map[string]string, timeoutSeconds int) isolation.SandboxRunResult {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return isolation.SandboxRunResult{SpawnError: err.Error()}
		}
	}
	return isolation.RunSandboxed(isolation.SandboxRunOptions{
		Argv:       argv,
		Cwd:        cwd,
		Env:        env,
		Timeout:    time.Duration(timeoutSeconds) * time.Second,
		MaxOutput:  1 << 20,
		Level:      isolation.LevelLowIL,
		AllowWrite: e.SandboxAllowWrite,
	})
}

// findPython 返回可用的 Python 解释器。
func findPython() (string, string) {
	for _, candidate := range []string{"python", "python3", "py"} {
		resolved, err := exec.LookPath(candidate)
		if err != nil {
			continue
		}
		// 跟随 scoop/venv 的 shim：shim 自己可能找不到解释器自带的
		// DLL 与标准库，沙箱子进程会以 0xC0000135 退出。
		if output, runErr := execwin.Hide(exec.Command(resolved, "-c", "import sys; print(sys.executable)")).Output(); runErr == nil {
			real := strings.TrimSpace(string(output))
			if info, statErr := os.Stat(real); statErr == nil && !info.IsDir() {
				return real, candidate
			}
		}
		return resolved, candidate
	}
	return "", ""
}

// resolveInterpreter 优先用受管运行时；没有绑定时回落系统 PATH。
func (e *Executor) resolveInterpreter(ctx context.Context, kind string) (string, string, string) {
	if e.Interpreters != nil {
		if path, source, ok := e.Interpreters.ResolveInterpreter(ctx, e.Root, kind); ok && strings.TrimSpace(path) != "" {
			return path, source, "managed"
		}
	}
	if kind == "python" {
		if path, name := findPython(); path != "" {
			return path, name, "system"
		}
	}
	return "", "", ""
}

// randomToken 生成临时文件名后缀。
func randomToken() string {
	var buffer [8]byte
	if _, err := rand.Read(buffer[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buffer[:])
}

// execPython 执行一段 Python 代码。
func (e *Executor) execPython(ctx context.Context, args map[string]any) map[string]any {
	code := maybeDecodeBase64Code(stringArg(args, "code", ""))
	if strings.TrimSpace(code) == "" {
		return toolError("code is required")
	}
	interpreter, interpreterName, interpreterSource := e.resolveInterpreter(ctx, "python")
	if interpreter == "" {
		return toolError("execute_python unavailable: no python interpreter found in PATH")
	}
	dir := filepath.Join(e.Root, ".chiron", "tmp", "python")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return toolError("prepare python workspace failed: %v", err)
	}
	script := filepath.Join(dir, "run-"+randomToken()+".py")
	if err := os.WriteFile(script, []byte(code), 0o600); err != nil {
		return toolError("write script failed: %v", err)
	}
	defer func() { _ = os.Remove(script) }()

	timeout := clampInt(intArg(args, "timeout", 60), 1, 300)
	env, runtimeSummary, envErr := e.commandEnvironment(nil)
	if envErr != nil {
		return map[string]any{"error": "runtime unavailable: " + envErr.Error(), "runtime_required": true}
	}
	run := e.sandboxRunPython(ctx, []string{interpreter, script}, e.Root, env, timeout)
	if !run.Started() {
		return map[string]any{"error": run.SpawnError, "interpreter": interpreterName}
	}
	exitCode := 0
	if run.ExitCode != nil {
		exitCode = *run.ExitCode
	}
	result := map[string]any{
		"exit_code":          exitCode,
		"stdout":             run.Stdout,
		"stderr":             run.Stderr,
		"interpreter":        interpreterName,
		"interpreter_source": interpreterSource,
		"truncated":          len(run.Stdout) >= 1<<20 || len(run.Stderr) >= 1<<20,
	}
	if runtimeSummary != nil {
		result["runtime"] = runtimeSummary
	}
	if exitCode == 124 {
		result["error"] = "timeout"
		result["timeout"] = timeout
	}
	return result
}

// execReplaceInFiles 批量查找替换。
func (e *Executor) execReplaceInFiles(args map[string]any) map[string]any {
	rootRel := stringArg(args, "path", ".")
	old := stringArg(args, "old", stringArg(args, "pattern", ""))
	if old == "" {
		return toolError("old is required")
	}
	replacement := stringArg(args, "new", stringArg(args, "replacement", ""))
	useRegex := boolArg(args, "regex", false)
	dryRun := boolArg(args, "dry_run", true)
	maxFiles := clampInt(intArg(args, "max_files", 200), 1, 2000)
	globPattern := stringArg(args, "glob", "*")

	var matcher *regexp.Regexp
	if useRegex {
		compiled, err := regexp.Compile(old)
		if err != nil {
			return toolError("invalid regex: %v", err)
		}
		matcher = compiled
	}

	searchRoot, err := e.Resolve(rootRel)
	if err != nil {
		return toolError("path escapes sandbox: %s", rootRel)
	}
	if info, statErr := os.Stat(searchRoot); statErr != nil || !info.IsDir() {
		return toolError("path is not a directory: %s", rootRel)
	}

	type fileHit struct {
		Path         string   `json:"path"`
		Replacements int      `json:"replacements"`
		Preview      []string `json:"preview,omitempty"`
		Written      bool     `json:"written,omitempty"`
		Error        string   `json:"error,omitempty"`
	}
	matches := make([]fileHit, 0, 8)
	scanned := 0

	walkErr := filepath.WalkDir(searchRoot, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() {
			if isSkippedDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if len(matches) >= maxFiles {
			return fs.SkipAll
		}
		rel, relErr := filepath.Rel(e.Root, current)
		if relErr != nil {
			return nil
		}
		if !matchFileGlob(globPattern, rel) {
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil || info.Size() > 2*1024*1024 {
			return nil
		}
		data, readErr := os.ReadFile(current)
		if readErr != nil || bytes.IndexByte(data, 0) >= 0 {
			return nil
		}
		text := string(data)
		count := 0
		updated := text
		if matcher != nil {
			count = len(matcher.FindAllStringIndex(text, -1))
			if count > 0 && !dryRun {
				updated = matcher.ReplaceAllString(text, replacement)
			}
		} else {
			count = strings.Count(text, old)
			if count > 0 && !dryRun {
				updated = strings.ReplaceAll(text, old, replacement)
			}
		}
		if count == 0 {
			return nil
		}
		scanned++
		hit := fileHit{Path: filepath.ToSlash(rel), Replacements: count}
		if dryRun {
			hit.Preview = previewMatches(text, old, matcher, 3)
		} else {
			if writeErr := os.WriteFile(current, []byte(updated), info.Mode().Perm()); writeErr != nil {
				hit.Error = writeErr.Error()
			} else {
				hit.Written = true
			}
		}
		matches = append(matches, hit)
		return nil
	})
	if walkErr != nil && walkErr != fs.SkipAll {
		return toolError("search failed: %v", walkErr)
	}

	changed := 0
	for _, hit := range matches {
		if hit.Written {
			changed++
		}
	}
	return map[string]any{
		"old":           old,
		"new":           replacement,
		"regex":         useRegex,
		"glob":          globPattern,
		"dry_run":       dryRun,
		"files_scanned": scanned,
		"files_changed": changed,
		"files":         matches,
		"note":          "dry_run=true 只预览；确认后以 dry_run=false 再调用一次。",
		"max_files_hit": len(matches) >= maxFiles,
	}
}

// isSkippedDir 返回批量替换时跳过的目录。
func isSkippedDir(name string) bool {
	switch name {
	case ".git", ".hg", ".svn", "node_modules", ".chiron", "vendor", "dist", "build", "target", ".next", ".venv", "__pycache__":
		return true
	}
	return false
}

// matchFileGlob 匹配相对路径（支持 `**/` 前缀）。
func matchFileGlob(pattern, rel string) bool {
	if pattern == "" || pattern == "*" || pattern == "**/*" {
		return true
	}
	rel = filepath.ToSlash(rel)
	if strings.HasPrefix(pattern, "**/") {
		if ok, _ := path.Match(strings.TrimPrefix(pattern, "**/"), rel); ok {
			return true
		}
	}
	if ok, _ := path.Match(pattern, rel); ok {
		return true
	}
	ok, _ := path.Match(pattern, path.Base(rel))
	return ok
}

// previewMatches 返回匹配所在行的预览。
func previewMatches(text, literal string, matcher *regexp.Regexp, max int) []string {
	lines := strings.Split(text, "\n")
	preview := make([]string, 0, max)
	for index, line := range lines {
		hit := strings.Contains(line, literal)
		if matcher != nil {
			hit = matcher.MatchString(line)
		}
		if !hit {
			continue
		}
		preview = append(preview, fmt.Sprintf("%d: %s", index+1, strings.TrimRight(line, "\r")))
		if len(preview) >= max {
			break
		}
	}
	return preview
}

// -------------------- outline_file --------------------

type outlineRule struct {
	Kind string
	Re   *regexp.Regexp
}

type outlineDefinition struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

// outlineRulesFor 按扩展名返回定义规则。
func outlineRulesFor(ext string) ([]outlineRule, string, bool) {
	switch ext {
	case ".go":
		return []outlineRule{
			{"function", regexp.MustCompile(`^\s*func\s+(?:\([^)]*\)\s*)?([A-Za-z_]\w*)`)},
			{"type", regexp.MustCompile(`^\s*type\s+([A-Za-z_]\w*)\s`)},
			{"const", regexp.MustCompile(`^\s*const\s+([A-Za-z_]\w*)`)},
			{"var", regexp.MustCompile(`^\s*var\s+([A-Za-z_]\w*)`)},
		}, "go", false
	case ".py":
		return []outlineRule{
			{"function", regexp.MustCompile(`^\s*(?:async\s+)?def\s+([A-Za-z_]\w*)`)},
			{"class", regexp.MustCompile(`^\s*class\s+([A-Za-z_]\w*)`)},
		}, "python", false
	case ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx":
		return []outlineRule{
			{"function", regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s+([A-Za-z_$][\w$]*)`)},
			{"class", regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:abstract\s+)?class\s+([A-Za-z_$][\w$]*)`)},
			{"type", regexp.MustCompile(`^\s*(?:export\s+)?(?:interface|type|enum)\s+([A-Za-z_$][\w$]*)`)},
			{"variable", regexp.MustCompile(`^\s*(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*=`)},
		}, "typescript", false
	case ".rs":
		return []outlineRule{
			{"function", regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?fn\s+([A-Za-z_]\w*)`)},
			{"type", regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:struct|enum|trait|type)\s+([A-Za-z_]\w*)`)},
			{"impl", regexp.MustCompile(`^\s*impl(?:<[^>]*>)?\s+([A-Za-z_]\w*)`)},
		}, "rust", false
	case ".java", ".kt", ".kts", ".cs", ".scala":
		return []outlineRule{
			{"class", regexp.MustCompile(`^\s*(?:public|private|protected|internal|static|final|abstract|sealed|data|open|override|virtual|async|\s)*class\s+(\w+)`)},
			{"type", regexp.MustCompile(`^\s*(?:public|private|protected|internal|static|final|abstract|sealed|data|open|override|virtual|async|\s)*(?:interface|enum|record|struct)\s+(\w+)`)},
			{"function", regexp.MustCompile(`^\s*(?:public|private|protected|internal|static|final|abstract|sealed|data|open|override|virtual|async|suspend|\s)*(?:fun\s+)?(\w+)\s*\([^;]*$`)},
		}, "jvm", false
	default:
		return []outlineRule{
			{"definition", regexp.MustCompile(`^\s*(?:func|def|class|function|fn|struct|interface|type|enum)\s+([A-Za-z_]\w*)`)},
		}, "generic", true
	}
}

// execOutlineFile 返回源码文件的结构化索引。
func (e *Executor) execOutlineFile(args map[string]any) map[string]any {
	rel := stringArg(args, "path", stringArg(args, "file", ""))
	if rel == "" {
		return toolError("path is required")
	}
	target, err := e.Resolve(rel)
	if err != nil {
		return toolError("path escapes sandbox: %s", rel)
	}
	info, statErr := os.Stat(target)
	if statErr != nil || info.IsDir() {
		return toolError("file not found: %s", rel)
	}
	if info.Size() > 2*1024*1024 {
		return toolError("file too large for outline (>2MB): %s", rel)
	}
	data, readErr := os.ReadFile(target)
	if readErr != nil {
		return toolError("read failed: %v", readErr)
	}
	lines := strings.Split(string(data), "\n")
	rules, language, fallback := outlineRulesFor(strings.ToLower(filepath.Ext(target)))

	definitions := make([]outlineDefinition, 0, 64)
	seen := make(map[string]bool, 64)
	for index, line := range lines {
		for _, rule := range rules {
			match := rule.Re.FindStringSubmatch(line)
			if len(match) != 2 {
				continue
			}
			name := match[1]
			key := fmt.Sprintf("%s:%s:%d", rule.Kind, name, index+1)
			if seen[key] {
				continue
			}
			seen[key] = true
			definitions = append(definitions, outlineDefinition{
				Kind: rule.Kind,
				Name: name,
				Line: index + 1,
				Text: strings.TrimRight(line, "\r"),
			})
			break
		}
	}
	sort.SliceStable(definitions, func(i, j int) bool { return definitions[i].Line < definitions[j].Line })
	return map[string]any{
		"path":        filepath.ToSlash(rel),
		"language":    language,
		"fallback":    fallback,
		"count":       len(definitions),
		"definitions": definitions,
		"note":        "用 read_file(path, offset=<line-1>) 读取定义附近内容。",
	}
}

// -------------------- persistent_shell --------------------

// shellState 是一次会话内的持久 shell 状态。
type shellState struct {
	cwd string
	env map[string]string
}

// execPersistentShell 在共享 cwd/env 的 shell 中执行命令。
//
// 实现方式是「Go 侧维护状态 + 每条命令用 /c 执行」：Windows 的 cmd /K
// 输出含提示符，无法可靠切分命令边界；维护 cwd/env 已能覆盖 cd、export、
// venv 激活后的 PATH 这类真实需求，且每次执行都可控、可超时。
func (e *Executor) execPersistentShell(ctx context.Context, args map[string]any) map[string]any {
	command := strings.TrimSpace(stringArg(args, "command", ""))
	if command == "" {
		return toolError("command is required")
	}
	session := stringArg(args, "session_id", e.resultSessionID())

	e.shellMu.Lock()
	if e.shells == nil {
		e.shells = make(map[string]*shellState)
	}
	state := e.shells[session]
	if state == nil {
		state = &shellState{cwd: e.Root, env: map[string]string{}}
		e.shells[session] = state
	}
	if boolArg(args, "reset", false) {
		state.cwd = e.Root
		state.env = map[string]string{}
	}
	e.shellMu.Unlock()

	if handled, result := e.execShellBuiltin(state, command); handled {
		return result
	}

	e.shellMu.Lock()
	cwd := state.cwd
	extra := make(map[string]string, len(state.env))
	for key, value := range state.env {
		extra[key] = value
	}
	e.shellMu.Unlock()

	timeout := clampInt(intArg(args, "timeout", 120), 1, 600)
	name, shellArgs := shellCommand(command)
	run := e.sandboxRun(ctx, append([]string{name}, shellArgs...), cwd, e.sandboxedEnvironment(extra), timeout)
	if !run.Started() {
		return map[string]any{"error": run.SpawnError, "cwd": cwd}
	}
	exitCode := 0
	if run.ExitCode != nil {
		exitCode = *run.ExitCode
	}
	result := map[string]any{
		"exit_code": exitCode,
		"output":    strings.TrimRight(run.Stdout+run.Stderr, "\r\n"),
		"cwd":       cwd,
		"truncated": len(run.Stdout) >= 1<<20 || len(run.Stderr) >= 1<<20,
	}
	if exitCode == 124 {
		result["error"] = "timeout"
		result["timeout"] = timeout
	}
	return result
}

// execShellBuiltin 处理需要持久化的内建命令。
func (e *Executor) execShellBuiltin(state *shellState, command string) (bool, map[string]any) {
	lower := strings.ToLower(command)
	if lower == "pwd" || lower == "cd" || strings.HasPrefix(lower, "cd ") {
		if lower == "pwd" {
			e.shellMu.Lock()
			cwd := state.cwd
			e.shellMu.Unlock()
			return true, map[string]any{"output": cwd, "exit_code": 0, "cwd": cwd}
		}
		target := strings.TrimSpace(command[len("cd"):])
		target = strings.Trim(target, "\"'")
		if target == "" {
			target = "."
		}
		resolved, err := e.resolveFrom(state.cwd, target)
		if err != nil {
			return true, toolError("cd: path escapes sandbox: %s", target)
		}
		info, statErr := os.Stat(resolved)
		if statErr != nil || !info.IsDir() {
			return true, toolError("cd: not a directory: %s", target)
		}
		e.shellMu.Lock()
		state.cwd = resolved
		e.shellMu.Unlock()
		return true, map[string]any{"output": "", "exit_code": 0, "cwd": resolved}
	}

	for _, prefix := range []string{"export ", "set "} {
		if !strings.HasPrefix(lower, prefix) {
			continue
		}
		assignment := strings.TrimSpace(command[len(prefix):])
		key, value, ok := strings.Cut(assignment, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.Trim(strings.TrimSpace(value), "\"'")
		if key == "" {
			return true, toolError("invalid assignment: %s", assignment)
		}
		e.shellMu.Lock()
		state.env[key] = value
		e.shellMu.Unlock()
		return true, map[string]any{"output": key + "=" + value, "exit_code": 0}
	}

	if strings.HasPrefix(lower, "unset ") {
		key := strings.TrimSpace(command[len("unset "):])
		e.shellMu.Lock()
		delete(state.env, key)
		e.shellMu.Unlock()
		return true, map[string]any{"output": "", "exit_code": 0}
	}

	if lower == "env" {
		e.shellMu.Lock()
		env := make(map[string]string, len(state.env))
		for key, value := range state.env {
			env[key] = value
		}
		e.shellMu.Unlock()
		encoded := make([]string, 0, len(env))
		for key, value := range env {
			encoded = append(encoded, key+"="+value)
		}
		sort.Strings(encoded)
		return true, map[string]any{"output": strings.Join(encoded, "\n"), "exit_code": 0}
	}
	return false, nil
}

// -------------------- run_code --------------------

// run_code 的 Python 侧通过本地 HTTP 桥回调 Go 执行器：沙箱进程不能
// 交互读写 stdin（RunSandboxed 是一次性收集），但可以访问 loopback。
const (
	runCodeToolsURLEnv   = "CHIRON_RUN_CODE_URL"
	runCodeToolsTokenEnv = "CHIRON_RUN_CODE_TOKEN"
)

// runCodeAllowedTools 是桥内允许的工具：只读查询，避免绕过工具审批。
var runCodeAllowedTools = map[string]bool{
	"read_file": true, "list_files": true, "glob_files": true,
	"grep_files": true, "file_exists": true, "outline_file": true,
	"read_image": true, "read_tool_result": true, "read_archive": true,
	"tool_search": true, "kb_list": true, "kb_search": true,
	"memory_search": true, "recall": true, "skill_list": true,
}

// maybeDecodeBase64Code 兼容 catalog 注释里的「code 以 base64 传入」。
//
// 只在整段文本没有源码常见字符、且解码结果可打印时替换，避免把
// 恰好是合法 base64 的短源码误判。
func maybeDecodeBase64Code(code string) string {
	trimmed := strings.TrimSpace(code)
	if len(trimmed) < 16 || strings.ContainsAny(trimmed, " \n\t(){}[];:'\"") {
		return code
	}
	decoded, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil || len(decoded) == 0 || !utf8.Valid(decoded) {
		return code
	}
	sample := decoded
	if len(sample) > 512 {
		sample = sample[:512]
	}
	printable := 0
	for _, b := range sample {
		if b == '\n' || b == '\r' || b == '\t' || (b >= 32 && b < 127) || b >= 128 {
			printable++
		}
	}
	if printable*100 < len(sample)*90 {
		return code
	}
	return string(decoded)
}

func (e *Executor) execRunCode(ctx context.Context, args map[string]any) map[string]any {
	if strings.EqualFold(stringArg(args, "language", "python"), "shell") {
		command := stringArg(args, "code", "")
		result, err := e.executeCommand(command, intArg(args, "timeout", 60))
		if err != nil {
			return toolError("%v", err)
		}
		return result
	}
	code := stringArg(args, "code", "")
	if err := ValidateRunCodeInput(code); err != nil {
		return toolError("%v", err)
	}
	interpreter, interpreterName, interpreterSource := e.resolveInterpreter(ctx, "python")
	if interpreter == "" {
		unavailable := UnavailableRunCodeResult()
		return map[string]any{"ok": false, "error": unavailable.Message, "logs": unavailable.Logs}
	}
	timeout := ClampRunCodeTimeout(intArg(args, "timeout", 60))

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		unavailable := UnavailableRunCodeResult()
		return map[string]any{"ok": false, "error": unavailable.Message}
	}
	token := randomToken()
	var calls atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("/tool", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("X-Chiron-Token") != token {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var request struct {
			Name string         `json:"name"`
			Args map[string]any `json:"args"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&request); err != nil {
			writeRunCodeJSON(w, map[string]any{"error": "invalid tool request: " + err.Error()})
			return
		}
		if !runCodeAllowedTools[request.Name] {
			writeRunCodeJSON(w, map[string]any{"error": fmt.Sprintf("tool %q is not allowed inside run_code", request.Name)})
			return
		}
		calls.Add(1)
		result, callErr := e.ExecuteContext(r.Context(), request.Name, request.Args)
		if callErr != nil {
			writeRunCodeJSON(w, map[string]any{"error": callErr.Error()})
			return
		}
		writeRunCodeJSON(w, map[string]any{"result": result})
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Close() }()

	dir := filepath.Join(e.Root, ".chiron", "tmp", "run-code")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return toolError("cannot create run_code tmp dir: %v", err)
	}
	script := filepath.Join(dir, "run-"+randomToken()+".py")
	if err := os.WriteFile(script, []byte(runCodeBootstrap(code)), 0o600); err != nil {
		return toolError("cannot write run_code script: %v", err)
	}
	defer func() { _ = os.Remove(script) }()

	env, runtimeSummary, envErr := e.commandEnvironment(map[string]string{
		runCodeToolsURLEnv:   "http://" + listener.Addr().String() + "/tool",
		runCodeToolsTokenEnv: token,
	})
	if envErr != nil {
		return map[string]any{"ok": false, "error": "runtime unavailable: " + envErr.Error(), "runtime_required": true}
	}
	run := e.sandboxRunPython(ctx, []string{interpreter, "-u", script}, e.Root, env, timeout)
	if !run.Started() {
		unavailable := UnavailableRunCodeResult()
		return map[string]any{"ok": false, "error": unavailable.Message, "logs": run.SpawnError}
	}
	exitCode := 0
	if run.ExitCode != nil {
		exitCode = *run.ExitCode
	}
	logs := TruncateRunCodeLogs(run.Stdout + run.Stderr)
	outcome := FinalizeRunCodeResult(&RunCodeSubprocessResult{
		IsError: exitCode != 0,
		Message: strings.TrimSpace(run.Stderr),
		Logs:    logs,
	})
	payload := map[string]any{
		"ok":                 !outcome.IsError,
		"exit_code":          exitCode,
		"logs":               logs,
		"stdout":             run.Stdout,
		"stderr":             run.Stderr,
		"tool_calls":         calls.Load(),
		"language":           "python",
		"interpreter":        interpreterName,
		"interpreter_source": interpreterSource,
		"timeout":            timeout,
	}
	if runtimeSummary != nil {
		payload["runtime"] = runtimeSummary
	}
	if outcome.IsError {
		payload["error"] = outcome.Message
		if exitCode == 124 {
			payload["error"] = "timeout"
			payload["timeout"] = timeout
		}
	}
	return payload
}

func writeRunCodeJSON(w http.ResponseWriter, value map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func runCodeBootstrap(code string) string {
	normalized := strings.ReplaceAll(code, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	var body strings.Builder
	for _, line := range lines {
		body.WriteString("    ")
		body.WriteString(line)
		body.WriteString("\n")
	}
	return `import asyncio
import json
import os
import urllib.request

_URL = os.environ.get("CHIRON_RUN_CODE_URL")
_TOKEN = os.environ.get("CHIRON_RUN_CODE_TOKEN")
_OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def _tool(name, **kwargs):
    request = urllib.request.Request(
        _URL,
        data=json.dumps({"name": name, "args": kwargs}).encode("utf-8"),
        headers={"Content-Type": "application/json", "X-Chiron-Token": _TOKEN},
        method="POST",
    )
    with _OPENER.open(request, timeout=120) as response:
        payload = json.loads(response.read().decode("utf-8"))
    if payload.get("error"):
        raise RuntimeError(payload["error"])
    return payload.get("result")


class _Tools:
    def __getattr__(self, name):
        return lambda **kwargs: _tool(name, **kwargs)

    def call(self, name, **kwargs):
        return _tool(name, **kwargs)


tools = _Tools()


async def _main():
` + body.String() + `
if __name__ == "__main__":
    asyncio.run(_main())
`
}
