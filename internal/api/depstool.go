package api

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
)

// 这一层是 `python-engine/app/api/deps.py` 的「运行工具」部分：
// 找到 uv / pip、按白名单拼环境、把子进程的 stdout/stderr 收成一行行
// 内存文本、按上限截断、脱敏。
//
// 与 Python 的差别只在**解释器从哪来**：Python 侧 `sys.executable` 是它自己，
// Go 侧必须自己解析（CHIRON_PYTHON → 随包 venv → PATH），见 ResolveDepsPython。
const (
	// DepsListTimeout 是列包的超时。
	DepsListTimeout = 30 * time.Second
	// DepsInstallTimeout 是安装的超时。
	DepsInstallTimeout = 300 * time.Second
	// DepsUninstallTimeout 是卸载的超时。
	DepsUninstallTimeout = 120 * time.Second
	// DepsRestoreInstallTimeout 是恢复快照时批量安装的超时。
	DepsRestoreInstallTimeout = 900 * time.Second
	// DepsConflictCheckTimeout 是 `pip check` 的超时。
	DepsConflictCheckTimeout = 30 * time.Second
	// DepsMaxConflictOutputChars 是冲突输出的保留长度。
	DepsMaxConflictOutputChars = 4000
	// DepsOutputTailChars 是错误响应里附带的输出尾部长度。
	DepsOutputTailChars = 2000
	// DepsPythonExeEnv 是指定解释器的环境变量。
	//
	// **名字与 `internal/shell/stack` 的 CoreEnvNames.Python 一致**：
	// 随包 venv 与开发态共用同一个变量，避免两套配置。
	DepsPythonExeEnv = "CHIRON_PYTHON"
	// DepsVenvPointerFile 是 venv 指向文件（与 stack 的 VenvPointerFile 一致）。
	DepsVenvPointerFile = "venv.current"
)

// DepsTool 是包管理工具。
//
// 对应 `PackageTool`。`Kind` 取 uv / pip / metadata 之一。
type DepsTool struct {
	Kind   string
	Path   string
	Reason string
}

// CanMutate 判断这个工具能不能改环境。
//
// 对应 `PackageTool.can_mutate`：只有 uv 与 pip 能装/卸，
// metadata 是只读的标准库元数据。
func (t DepsTool) CanMutate() bool {
	return t.Kind == DepsToolUV || t.Kind == DepsToolPip
}

// DepsPipEnvAllow 是传给子进程的环境变量白名单。
//
// 对应 `_PIP_ENV_ALLOW`。**白名单而不是黑名单**：pip 子进程会读
// `PIP_*` / `UV_*`（镜像源、证书、缓存）与代理变量，其余一概不传——
// 环境里可能有 JWT 密钥、数据库口令，它们没有理由出现在 pip 的参数
// 环境里。
var DepsPipEnvAllow = map[string]struct{}{
	"PATH": {}, "HOME": {}, "USERPROFILE": {}, "TEMP": {}, "TMP": {},
	"SYSTEMROOT": {}, "SYSTEMDRIVE": {}, "WINDIR": {}, "APPDATA": {},
	"LOCALAPPDATA": {}, "PROGRAMDATA": {}, "PATHEXT": {}, "COMSPEC": {},
	"VIRTUAL_ENV": {}, "SSL_CERT_FILE": {}, "SSL_CERT_DIR": {},
	"REQUESTS_CA_BUNDLE": {}, "CURL_CA_BUNDLE": {},
	"HTTP_PROXY": {}, "HTTPS_PROXY": {}, "NO_PROXY": {},
	"http_proxy": {}, "https_proxy": {}, "no_proxy": {},
}

// DepsPipEnv 组装子进程的环境。
//
// 对应 `_pip_env`。四个固定值各自解决一个具体问题：
//
//	PIP_DISABLE_PIP_VERSION_CHECK=1  否则 stderr 会有版本提示，混进输出
//	PIP_NO_INPUT=1                   不能因为等输入挂住
//	PIP_PROGRESS_BAR=off             进度条是 `\r` 刷新的，会把日志搅乱
//	PYTHONUNBUFFERED=1               否则行回调要等到进程退出才拿到
func DepsPipEnv() []string {
	out := make([]string, 0, len(os.Environ()))
	for _, entry := range os.Environ() {
		key := entry
		if idx := strings.IndexByte(entry, '='); idx >= 0 {
			key = entry[:idx]
		}
		if _, ok := DepsPipEnvAllow[key]; ok {
			out = append(out, entry)
			continue
		}
		if strings.HasPrefix(key, "PIP_") || strings.HasPrefix(key, "UV_") {
			out = append(out, entry)
		}
	}
	out = append(out,
		"PIP_DISABLE_PIP_VERSION_CHECK=1",
		"PIP_NO_INPUT=1",
		"PIP_PROGRESS_BAR=off",
		"PYTHONUNBUFFERED=1",
	)
	return out
}

// DepsURLUserinfoPattern 匹配 URL 里的 userinfo。
//
// 对应 `_URL_USERINFO_RE`：`https://user:token@host` 里的
// `user:token@` 换掉。pip 的错误输出会把索引源 URL 原样打出来，
// 而镜像源常在 URL 里带凭据。
var DepsURLUserinfoPattern = regexp.MustCompile(
	`([A-Za-z][A-Za-z0-9+.\-]*://)[^/\s:@]+(?::[^/\s@]*)?@`)

// RedactDepsOutput 把输出里的 URL 凭据换成 `***`。
func RedactDepsOutput(text string) string {
	if text == "" {
		return ""
	}
	return DepsURLUserinfoPattern.ReplaceAllString(text, "${1}***@")
}

// DepsProcessRequest 是一次子进程调用。
type DepsProcessRequest struct {
	Command []string
	Timeout time.Duration
	Label   string
	// OnLine 收到**已脱敏**的一行（含行尾换行符，与 Python 的
	// `readline` 一致）。它会被同步调用，调用方不该在里面做慢事。
	OnLine func(string)
}

// RunDepsProcess 跑一个子进程并把输出收成 DepsPipResult。
//
// 对应 `_run_process`。**五处与 Python 逐行对应**：
//
//  1. stdin 接空设备（不能继承终端，否则等待输入）
//  2. stderr 并进 stdout（否则两份输出会交错丢行）
//  3. 逐行回调 + 累计到 64KB 后**只标记截断**，继续回调
//  4. 超时 → `Kill` + `returncode = -9`（与 Python 的 `-9` 一致）
//  5. 启动失败 → `returncode = -1` 且把原因写进 output
//
// 截断的那一支有个 Python 侧也有的细节：**超限之后仍然继续回调**，
// 只是不再累计。作业日志需要完整的实时进度，而响应里的 output
// 有 64KB 上限。
func RunDepsProcess(ctx context.Context, req DepsProcessRequest) DepsPipResult {
	label := strings.TrimSpace(req.Label)
	if label == "" {
		label = "pip"
	}
	if len(req.Command) == 0 {
		return DepsPipResult{ReturnCode: -1, Output: "failed to start " + label + ": empty command"}
	}

	reader, writer, err := os.Pipe()
	if err != nil {
		return DepsPipResult{
			ReturnCode: -1,
			Output:     fmt.Sprintf("failed to start %s: %v", label, err),
		}
	}

	cmd := exec.Command(req.Command[0], req.Command[1:]...)
	cmd.Env = DepsPipEnv()
	cmd.Stdin = nil
	cmd.Stdout = writer
	cmd.Stderr = writer
	if err := cmd.Start(); err != nil {
		_ = writer.Close()
		_ = reader.Close()
		return DepsPipResult{
			ReturnCode: -1,
			Output:     fmt.Sprintf("failed to start %s: %v", label, err),
		}
	}
	// 父进程必须放掉写端，否则子进程退出后读端等不到 EOF。
	_ = writer.Close()

	var (
		mu        sync.Mutex
		collected strings.Builder
		bytes     int
		truncated bool
		timedOut  bool
	)

	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buffered := bufio.NewReaderSize(reader, 64*1024)
		for {
			raw, readErr := buffered.ReadBytes('\n')
			if len(raw) > 0 {
				text := RedactDepsOutput(string(raw))
				if req.OnLine != nil {
					req.OnLine(text)
				}
				mu.Lock()
				if bytes < DepsMaxOutputBytes {
					collected.WriteString(text)
					bytes += len(raw)
				} else if !truncated {
					truncated = true
				}
				mu.Unlock()
			}
			if readErr != nil {
				return
			}
		}
	}()

	kill := func() { _ = cmd.Process.Kill() }
	timer := time.AfterFunc(req.Timeout, func() {
		mu.Lock()
		timedOut = true
		mu.Unlock()
		kill()
	})
	var cancelWatch func() bool
	if ctx != nil {
		cancelWatch = context.AfterFunc(ctx, kill)
	}

	waitErr := cmd.Wait()
	timer.Stop()
	if cancelWatch != nil {
		cancelWatch()
	}
	<-readDone
	_ = reader.Close()

	mu.Lock()
	output := collected.String()
	wasTruncated := truncated
	wasTimedOut := timedOut
	mu.Unlock()

	returnCode := 0
	if cmd.ProcessState != nil {
		returnCode = cmd.ProcessState.ExitCode()
	}
	if wasTimedOut {
		returnCode = -9
	} else if waitErr != nil && returnCode == 0 {
		returnCode = -1
	}
	if wasTruncated {
		output += "\n… (output truncated)\n"
	}
	return DepsPipResult{
		OK:         returnCode == 0 && !wasTimedOut,
		ReturnCode: returnCode,
		Output:     output,
		TimedOut:   wasTimedOut,
		Truncated:  wasTruncated,
	}
}

// ResolveDepsUVBin 找一个可用的 uv。
//
// 对应 `resolve_uv_bin` + `uv_candidates` 的次序：
// 显式环境变量 → 随包 resources/uv → PATH。
//
// 随包那一段直接复用 `config.UVBin()`（那里已经处理了
// `resources/uv/<platform>/uv`、`resources/uv/uv` 与通配子目录）。
func ResolveDepsUVBin() string {
	if explicit := strings.TrimSpace(os.Getenv(DepsUVBinEnv)); explicit != "" && depsFileExists(explicit) {
		return explicit
	}
	if bundled := config.UVBin(); bundled != "" {
		return bundled
	}
	for _, name := range []string{"uv", "uv.exe"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}

// DepsDataRoot 返回依赖快照的根数据目录。
//
// 对应 `data_root`。**次序与两侧的配置对齐**：
//
//	CHIRON_DATA_DIR  Go 网关的数据目录（本地模式的实际值）
//	DATA_DIR         python 引擎的 settings.data_dir
//	<cwd>/data       python 侧的缺省
//
// 前两个都认是刻意的：切到进程内之后，快照目录不该因为「读哪个变量」
// 而悄悄搬家，那会让已有的快照文件看不见。
func DepsDataRoot() string {
	for _, key := range []string{"CHIRON_DATA_DIR", "DATA_DIR"} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return depsExpandHome(value)
		}
	}
	workDir, err := os.Getwd()
	if err != nil {
		workDir = "."
	}
	return filepath.Join(workDir, "data")
}

// DepsEngineVenvDir 返回随包引擎 venv 的目录。
//
// 与 `internal/shell/stack.VenvDir` 同一套规则（`venv.current` 指向
// 真正的 venv，没有指向文件时用 `<data>/local/engine/venv`）。
//
// **这里没有 import stack**：那个包拉着 Wails 的运行时依赖，
// 为了拼两个路径把它引进 handler 层不值。
func DepsEngineVenvDir(dataRoot string) string {
	root := filepath.Join(dataRoot, "local", "engine")
	pointer := filepath.Join(root, DepsVenvPointerFile)
	if raw, err := os.ReadFile(pointer); err == nil {
		if text := strings.TrimSpace(string(raw)); text != "" {
			if filepath.IsAbs(text) {
				return text
			}
			return filepath.Join(root, text)
		}
	}
	return filepath.Join(root, "venv")
}

// ResolveDepsPython 找一个解释器。
//
// 次序：
//
//	CHIRON_PYTHON                显式指定（与引擎启动用的同一个变量）
//	随包引擎 venv                 本地模式的实际情况
//	PATH 上的 python3 / python   开发态
//
// **找不到返回空串**，由调用方降级到 metadata 工具——那正是
// `resolve_package_tool` 的第三档行为。
func ResolveDepsPython() string {
	if explicit := strings.TrimSpace(os.Getenv(DepsPythonExeEnv)); explicit != "" && depsFileExists(explicit) {
		return explicit
	}
	venv := DepsEngineVenvDir(DepsDataRoot())
	candidates := []string{filepath.Join(venv, "Scripts", "python.exe"), filepath.Join(venv, "bin", "python3")}
	for _, candidate := range candidates {
		if depsFileExists(candidate) {
			return candidate
		}
	}
	for _, name := range []string{"python3", "python", "python.exe"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}

// depsSitePackagesDirs 推测一个解释器的 site-packages 目录。
//
// 对应 Python 侧隐含的 `sys.path`：venv 有 `pyvenv.cfg`，包在
// `<venv>/Lib/site-packages`（Windows）或
// `<venv>/lib/pythonX.Y/site-packages`（POSIX）。
//
// **只做静态推测，不启动解释器**：这个方法会被「列包」的降级路径调用，
// 而降级路径的存在意义正是「工具不可用」，此时再开子进程就是自相矛盾。
func depsSitePackagesDirs(pythonExe string) []string {
	if strings.TrimSpace(pythonExe) == "" {
		return nil
	}
	dirs := make([]string, 0, 4)
	seen := map[string]struct{}{}
	add := func(path string) {
		if path == "" {
			return
		}
		key := strings.ToLower(path)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		dirs = append(dirs, path)
	}

	exeDir := filepath.Dir(pythonExe)
	// Windows venv：<venv>/Scripts/python.exe → <venv>/Lib/site-packages
	add(filepath.Join(exeDir, "..", "Lib", "site-packages"))
	// POSIX venv：<venv>/bin/python3 → <venv>/lib/pythonX.Y/site-packages
	add(filepath.Join(exeDir, "..", "lib", "site-packages"))
	entryParents := []string{
		filepath.Join(exeDir, "..", "lib"),
		filepath.Join(exeDir, "lib"),
	}
	for _, parent := range entryParents {
		entries, err := os.ReadDir(parent)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "python3") {
				continue
			}
			add(filepath.Join(parent, entry.Name(), "site-packages"))
		}
	}
	// 非 venv 的解释器：Windows 装在 <base>/Lib/site-packages，
	// POSIX 装在 <base>/lib/pythonX.Y/site-packages。
	add(filepath.Join(exeDir, "Lib", "site-packages"))
	add(filepath.Join(exeDir, "lib", "site-packages"))

	out := dirs[:0]
	for _, dir := range dirs {
		if depsDirExists(dir) {
			out = append(out, dir)
		}
	}
	return out
}

// DepsPipModuleAvailable 判断解释器里有没有 pip 模块。
//
// 对应 `pip_module_available`（那里是 `importlib.util.find_spec("pip")`）。
// **静态检查**：在 site-packages 里找 `pip/__init__.py`。
func DepsPipModuleAvailable(pythonExe string) bool {
	for _, dir := range depsSitePackagesDirs(pythonExe) {
		if depsFileExists(filepath.Join(dir, "pip", "__init__.py")) {
			return true
		}
		if depsDirExists(filepath.Join(dir, "pip")) {
			return true
		}
	}
	return false
}

// ResolveDepsPackageTool 决定用哪个工具。
//
// 对应 `resolve_package_tool`。三档的判定次序是能力从强到弱：
// uv（能装能卸能列）→ pip（同样能装能卸）→ metadata（只读）。
//
// `Reason` 要写清**检查过哪些位置**：用户看到「uv 找不到」时，
// 下一句总是「我在哪找过了」。
func ResolveDepsPackageTool() DepsTool {
	if uv := ResolveDepsUVBin(); uv != "" {
		return DepsTool{Kind: DepsToolUV, Path: uv, Reason: "found uv at " + uv}
	}
	missingUV := fmt.Sprintf("uv not found (checked %s, %s, PATH, runtime dir)",
		DepsUVBinEnv, DepsResourcesDirEnv)
	python := ResolveDepsPython()
	if python != "" && DepsPipModuleAvailable(python) {
		return DepsTool{Kind: DepsToolPip, Path: python,
			Reason: missingUV + "; falling back to python -m pip"}
	}
	detail := "no python interpreter found (checked " + DepsPythonExeEnv + ", bundled venv, PATH)"
	if python != "" {
		detail = "python -m pip is unavailable (no pip module in " + python + ")"
	}
	return DepsTool{Kind: DepsToolMetadata, Reason: missingUV + "; " + detail}
}

// BuildDepsUVCommand 构造 uv 命令。
//
// 对应 `build_uv_command`。**`--python` 必须显式给**：uv 默认挑
// 它自己认为合适的解释器，而这里要改的是**引擎那一个**环境。
func BuildDepsUVCommand(action string, operands []string, uvBin, pythonExe string) []string {
	base := []string{uvBin, "pip", action, "--python", pythonExe}
	if action == "list" {
		return append(base, "--format", "json")
	}
	return append(base, operands...)
}

// BuildDepsPipCommand 构造 `python -m pip` 命令。
//
// 对应 `build_pip_command`。
func BuildDepsPipCommand(pythonExe string, args []string) []string {
	return append([]string{pythonExe, "-m", "pip"}, args...)
}

// DepsToolRun 是一次工具调用的结果。
//
// 对应 `ToolRun`：`Ran` 为假表示工具不可用，`SkippedReason` 说明原因。
type DepsToolRun struct {
	Tool          DepsTool
	Result        *DepsPipResult
	SkippedReason string
}

// Ran 判断是否真的跑了工具。
func (r DepsToolRun) Ran() bool { return r.Result != nil }

// depsResolveTool / depsRunTool 是**测试接缝**。
//
// 生产路径上它们就是 `ResolveDepsPackageTool` 与 `RunDepsTool` 本身；
// 测试把它们换成假的工具，就能在不装 uv、不碰真实环境的前提下
// 验证九个端点的分支（正常/降级/失败/超时/复用/冲突）。
//
// 之所以放在变量而不是接口上：调用点有六处，包一层接口会让
// 「工具来自哪里」这件事在多一个抽象层之后更难看清。
var (
	depsResolveTool = ResolveDepsPackageTool
	depsRunTool     = RunDepsTool
)

// RunDepsTool 按工具种类跑一次动作。
//
// 对应 `_run_tool`。**list 与 mutation 的跳过文案不同**：
// 只读工具下「列包」是可以用元数据顶上的（提示怎么说），
// 而「装/卸」是真不可用（另一套提示）。
func RunDepsTool(
	ctx context.Context,
	action string,
	operands []string,
	timeout time.Duration,
	onLine func(string),
) DepsToolRun {
	tool := depsResolveTool()
	ops := append([]string(nil), operands...)

	if tool.Kind == DepsToolUV {
		python := ResolveDepsPython()
		if python == "" {
			// uv 需要一个 `--python` 目标；没有解释器就当作不可用，
			// 与 Python 侧「sys.executable 永远存在」的差异点，写在这里。
			return DepsToolRun{Tool: tool, SkippedReason: DepsNoMutationToolMessage}
		}
		result := RunDepsProcess(ctx, DepsProcessRequest{
			Command: BuildDepsUVCommand(action, ops, tool.Path, python),
			Timeout: timeout,
			Label:   "uv",
			OnLine:  onLine,
		})
		return DepsToolRun{Tool: tool, Result: &result}
	}

	if tool.Kind == DepsToolPip {
		python := ResolveDepsPython()
		if python == "" {
			return DepsToolRun{Tool: tool, SkippedReason: DepsNoMutationToolMessage}
		}
		result := RunDepsProcess(ctx, DepsProcessRequest{
			Command: BuildDepsPipCommand(python, BuildDepsPipActionCommand(action, ops)),
			Timeout: timeout,
			Label:   "pip",
			OnLine:  onLine,
		})
		return DepsToolRun{Tool: tool, Result: &result}
	}

	reason := DepsNoMutationToolMessage
	if action == "list" {
		reason = DepsReadOnlyToolHint
	}
	return DepsToolRun{Tool: tool, SkippedReason: reason}
}

// DepsPythonVersion 返回解释器版本号（形如 `3.12.4`）。
//
// 对应 `sys.version.split()[0]`。三条路，从便宜到贵：
//
//  1. 从 site-packages 的 `pythonX.Y` 目录名推
//  2. 跑一次 `--version`（结果缓存，解释器不会中途换版本）
//  3. 都失败就空串
func DepsPythonVersion(pythonExe string) string {
	if strings.TrimSpace(pythonExe) == "" {
		return ""
	}
	depsVersionMu.Lock()
	cached, ok := depsVersionCache[pythonExe]
	depsVersionMu.Unlock()
	if ok {
		return cached
	}

	version := depsVersionFromLayout(pythonExe)
	if version == "" {
		result := RunDepsProcess(context.Background(), DepsProcessRequest{
			Command: []string{pythonExe, "-c", "import sys;print(sys.version.split()[0])"},
			Timeout: 5 * time.Second,
			Label:   "python",
		})
		if result.OK {
			for _, line := range strings.Split(result.Output, "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed != "" && trimmed[0] >= '0' && trimmed[0] <= '9' {
					version = trimmed
					break
				}
			}
		}
	}

	depsVersionMu.Lock()
	depsVersionCache[pythonExe] = version
	depsVersionMu.Unlock()
	return version
}

var (
	depsVersionMu    sync.Mutex
	depsVersionCache = map[string]string{}
)

// depsVersionFromLayout 从 site-packages 的目录名推版本。
//
// `<venv>/lib/python3.12/site-packages` → `3.12`。
// **只有两段版本号**，`sys.version.split()[0]` 是三段——所以推出来的值
// 只作兜底，`run -c` 那条路才是精确的。
func depsVersionFromLayout(pythonExe string) string {
	for _, dir := range depsSitePackagesDirs(pythonExe) {
		clean := filepath.ToSlash(filepath.Dir(dir))
		segments := strings.Split(clean, "/")
		for idx := len(segments) - 1; idx >= 0; idx-- {
			segment := segments[idx]
			if !strings.HasPrefix(segment, "python") {
				continue
			}
			rest := strings.TrimPrefix(segment, "python")
			if rest == "" || rest[0] < '0' || rest[0] > '9' {
				continue
			}
			return rest
		}
	}
	return ""
}

// ListDepsMetadataPackages 用标准库元数据列已安装的包。
//
// 对应 `list_metadata_packages`（那里是 `importlib.metadata.distributions()`）。
// Go 侧读 `<site-packages>/*.dist-info/METADATA` 与 `*.egg-info/PKG-INFO`
// 的 `Name:` / `Version:` 头。
//
// **按小写名去重并保留首次出现的写法**、**按小写名排序**、**截断 2000**，
// 三条与 `parse_pip_list` 一致——降级路径与正常路径的排序必须相同，
// 否则同一个环境在两种工具下看到两种顺序。
//
// 单个损坏的 dist-info 只跳过它自己（Python 侧 `except: continue` 同一语义）。
func ListDepsMetadataPackages(pythonExe string) []DepsPackage {
	byName := map[string]DepsPackage{}
	for _, dir := range depsSitePackagesDirs(pythonExe) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() {
				names = append(names, entry.Name())
			}
		}
		sort.Strings(names)
		for _, name := range names {
			metaPath := ""
			switch {
			case strings.HasSuffix(strings.ToLower(name), ".dist-info"):
				metaPath = filepath.Join(dir, name, "METADATA")
			case strings.HasSuffix(strings.ToLower(name), ".egg-info"):
				metaPath = filepath.Join(dir, name, "PKG-INFO")
			default:
				continue
			}
			pkgName, pkgVersion := depsReadMetadata(metaPath)
			if pkgName == "" || pkgVersion == "" {
				continue
			}
			lowered := strings.ToLower(pkgName)
			if _, exists := byName[lowered]; exists {
				continue
			}
			byName[lowered] = DepsPackage{Name: pkgName, Version: pkgVersion}
		}
	}

	keys := make([]string, 0, len(byName))
	for key := range byName {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	out := make([]DepsPackage, 0, len(keys))
	for _, key := range keys {
		if len(out) >= DepsMaxPackages {
			break
		}
		out = append(out, byName[key])
	}
	return out
}

// depsReadMetadata 从一个 METADATA/PKG-INFO 里取 Name 与 Version。
//
// 只读到第一个空行为止（头部区），`Header: value` 允许折行
// （以空白开头的续行）——续行只影响 Summary 一类的长字段，
// 这里只关心 Name / Version，遇到续行直接跳过。
func depsReadMetadata(path string) (string, string) {
	file, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer func() { _ = file.Close() }()

	var (
		name    string
		version string
	)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			break
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "name":
			if name == "" {
				name = strings.TrimSpace(value)
			}
		case "version":
			if version == "" {
				version = strings.TrimSpace(value)
			}
		}
		if name != "" && version != "" {
			return name, version
		}
	}
	return name, version
}

// DepsTail 返回文本末尾的 n 个字符（按 rune 计）。
func DepsTail(text string, n int) string {
	if n <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= n {
		return text
	}
	return string(runes[len(runes)-n:])
}

// depsTailBytes 返回文本末尾的 n 个字节，用于输出截断。
//
// Python 侧用的是字符切片（`result.output[-2000:]`），对 ASCII 一致，
// 对 CJK 会短一些；这里按字节切，差别只在很少见的超长 CJK 输出上。
func depsTailBytes(text string, n int) string {
	if n <= 0 || len(text) <= n {
		return text
	}
	return text[len(text)-n:]
}

func depsFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func depsDirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// depsExpandHome 展开 `~` 前缀。
//
// 对应 `Path(...).expanduser()`：配置里写 `~/chiron` 是常见写法，
// 不展开就会在当前目录下建一个名叫 `~` 的目录。
func depsExpandHome(raw string) string {
	if raw == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return raw
	}
	if strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, raw[2:])
		}
	}
	return raw
}
