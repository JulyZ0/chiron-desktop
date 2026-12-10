package stack

// install.go：Python 运行时安装/校验，对应 runtime-install.cjs（896 行）。
//
// 附带把 runtime-install.cjs 依赖的两个小模块一并落地：
//   - dep-lock.cjs（锁文件校验、依赖源白名单、pip 供应链参数）→ 本文件下半部分
//   - shared.cjs 的 PIP_INDEX_MIRRORS → PipIndexMirrors
//
// 行为对齐点：阶段顺序（probing → creating-venv → installing-deps → verifying → ready）、
// 增量同步判据（依赖指纹 + 环境可导入）、venv 指针文件、pyvenv.cfg 改绑、
// 依赖源回退、取消与空闲超时的错误文本。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// RuntimePythonVersion 与 runtime-install.cjs:11 一致。
const RuntimePythonVersion = "3.14.4"

// 清单与指针文件名。
const (
	InstallManifestFile    = "install.json"
	InstallManifestVersion = 1
	VenvPointerFile        = "venv.current"
	venvCfgFile            = "pyvenv.cfg"
)

// 超时与上限，与 runtime-install.cjs:63-67 一致。
const (
	VenvTimeout        = 10 * time.Minute
	InstallTimeout     = 30 * time.Minute
	VerifyTimeout      = time.Minute
	InstallIdleTimeout = 90 * time.Second
)

// 阶段名，与 INSTALL_STAGES 一致。
var InstallStages = struct {
	Probing        string
	CreatingVenv   string
	InstallingDeps string
	SyncingDeps    string
	Verifying      string
	Ready          string
}{
	Probing:        "probing",
	CreatingVenv:   "creating-venv",
	InstallingDeps: "installing-deps",
	SyncingDeps:    "syncing-deps",
	Verifying:      "verifying",
	Ready:          "ready",
}

// RuntimeTarget 对应 RUNTIME_TARGETS 的一项。
type RuntimeTarget struct {
	ID         string
	RootName   string
	SourcesDir string
	Manifest   string
	Lock       string
	Label      string
	Entry      string
}

// RuntimeTargets 与 runtime-install.cjs:25-52 一致。
// runtimeTargetMeta 是安装目标相对组件表多出来的信息（清单文件、文案等）。
//
// 组件表（`PythonSideComponents`）回答"这个 Python 侧组件在哪个目录、
// 入口文件是什么"；这张表补上"装它要读哪个依赖清单、界面显示什么名字"。
// **两边按 ID 对齐**：组件表里没有的 ID 不会生成安装目标。
var runtimeTargetMeta = map[string]struct {
	RootName string
	Manifest string
	Lock     string
	Label    string
	Entry    string
}{
	"core":      {RootName: "runtime", Manifest: "pyproject.toml", Lock: "requirements.lock", Label: "本地核心", Entry: "launcher.py"},
	"pageindex": {RootName: "pageindex", Manifest: "requirements.txt", Label: "知识库索引服务", Entry: "search_api.py"},
}

// RuntimeTargets 由组件表推导：**删掉组件表里的 engine 一行后，安装目标自动消失**，
// 不会留下指向不存在目录的安装项。
var RuntimeTargets = buildRuntimeTargets(PythonSideComponents)

// buildRuntimeTargets 按组件表生成安装目标（纯函数，便于测试）。
func buildRuntimeTargets(components []PythonSideComponent) []RuntimeTarget {
	out := make([]RuntimeTarget, 0, len(components))
	for _, component := range components {
		meta, ok := runtimeTargetMeta[component.ID]
		if !ok {
			// 组件表里有、安装元信息里没有：说明新增组件忘了补元信息。
			// 直接跳过而不是带默认值塞进去——半成品安装项比没有更难查。
			continue
		}
		out = append(out, RuntimeTarget{
			ID:         component.ID,
			RootName:   meta.RootName,
			SourcesDir: component.SourceDir,
			Manifest:   meta.Manifest,
			Lock:       meta.Lock,
			Label:      meta.Label,
			Entry:      meta.Entry,
		})
	}
	return out
}

// ResolveTarget 对应 resolveTarget：空值取 core，未知值报错。
func ResolveTarget(id string) (RuntimeTarget, error) {
	key := strings.TrimSpace(id)
	if key == "" {
		key = "core"
	}
	for _, target := range RuntimeTargets {
		if target.ID == key {
			return target, nil
		}
	}
	names := make([]string, 0, len(RuntimeTargets))
	for _, target := range RuntimeTargets {
		names = append(names, target.ID)
	}
	return RuntimeTarget{}, fmt.Errorf("未知的安装目标：%s（可选：%s）", key, strings.Join(names, " / "))
}

// RuntimeRoot 对应 runtimeRoot：<userData>/local/<rootName>。
func RuntimeRoot(userDataDir, target string) string {
	spec, err := ResolveTarget(target)
	if err != nil {
		spec = RuntimeTargets[0]
	}
	return filepath.Join(userDataDir, "local", spec.RootName)
}

// VenvPointerPath 对应 venvPointerPath。
func VenvPointerPath(userDataDir, target string) string {
	return filepath.Join(RuntimeRoot(userDataDir, target), VenvPointerFile)
}

// ReadVenvPointer 对应 readVenvPointer：相对路径按 runtimeRoot 解析。
func ReadVenvPointer(userDataDir, target string) string {
	raw, err := os.ReadFile(VenvPointerPath(userDataDir, target))
	if err != nil {
		return ""
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return ""
	}
	if filepath.IsAbs(text) {
		return text
	}
	return filepath.Join(RuntimeRoot(userDataDir, target), text)
}

// WriteVenvPointer 对应 writeVenvPointer：写 basename，先 staging 再 rename。
func WriteVenvPointer(userDataDir, target, dir string) error {
	file := VenvPointerPath(userDataDir, target)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	staging := file + ".tmp"
	if err := os.WriteFile(staging, []byte(filepath.Base(dir)+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(staging, file)
}

// VenvDir 对应 venvDir：指针优先，否则 <runtimeRoot>/venv。
func VenvDir(userDataDir, target string) string {
	if pointed := ReadVenvPointer(userDataDir, target); pointed != "" {
		return pointed
	}
	return filepath.Join(RuntimeRoot(userDataDir, target), "venv")
}

// VenvPython 对应 venvPython。
func VenvPython(userDataDir, target string) string {
	base := VenvDir(userDataDir, target)
	if platformIsWindows() {
		return filepath.Join(base, "Scripts", "python.exe")
	}
	return filepath.Join(base, "bin", "python3")
}

// DownloadedUv 对应 downloadedUv：<runtimeRoot>/bin/uv(.exe)。
func DownloadedUv(userDataDir string) string {
	if strings.TrimSpace(userDataDir) == "" {
		return ""
	}
	exe := "uv"
	if platformIsWindows() {
		exe = "uv.exe"
	}
	candidate := filepath.Join(RuntimeRoot(userDataDir, "core"), "bin", exe)
	if fileExists(candidate) {
		return candidate
	}
	return ""
}

// BundledUv 对应 bundledUv：<resources>/uv/<platform>/uv(.exe)。
func BundledUv(resourcesDir string) string {
	if strings.TrimSpace(resourcesDir) == "" {
		return ""
	}
	exe := "uv"
	if platformIsWindows() {
		exe = "uv.exe"
	}
	candidate := filepath.Join(resourcesDir, "uv", platformKey(), exe)
	if fileExists(candidate) {
		return candidate
	}
	return ""
}

// BundledPython 对应 bundledPython。
func BundledPython(resourcesDir string) string {
	found := BundledRuntime(resourcesDir)
	if found.Dir == "" {
		return ""
	}
	return InterpreterUnderHome(HomeForRuntime(found.Dir))
}

// BundledRuntime 对应 bundledRuntime：在 python-runtime/<platform>/ 下找带解释器的
// cpython-X.Y.Z-* 目录。
func BundledRuntime(resourcesDir string) RuntimeDir {
	none := RuntimeDir{}
	if strings.TrimSpace(resourcesDir) == "" {
		return none
	}
	base := filepath.Join(resourcesDir, "python-runtime", platformKey())
	entries, err := os.ReadDir(base)
	if err != nil {
		return none
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(base, entry.Name())
		if !fileExists(InterpreterUnderHome(HomeForRuntime(dir))) {
			continue
		}
		version := ""
		if match := cpythonDirPattern.FindStringSubmatch(entry.Name()); match != nil {
			version = match[1]
		}
		return RuntimeDir{Dir: dir, Version: version}
	}
	return none
}

// RuntimeDir 是 bundledRuntime 的返回值。
type RuntimeDir struct {
	Dir     string `json:"dir"`
	Version string `json:"version"`
}

var cpythonDirPattern = regexp.MustCompile(`^cpython-(\d+\.\d+\.\d+)-`)

// HomeForRuntime 对应 homeForRuntime：Windows 是运行时目录本身，其它平台是 bin/。
func HomeForRuntime(runtimeDir string) string {
	if platformIsWindows() {
		return runtimeDir
	}
	return filepath.Join(runtimeDir, "bin")
}

// InterpreterUnderHome 对应 interpreterUnderHome。
func InterpreterUnderHome(homeDir string) string {
	if platformIsWindows() {
		return filepath.Join(homeDir, "python.exe")
	}
	return filepath.Join(homeDir, "python3")
}

// VenvCfg 是 pyvenv.cfg 的解析结果。
type VenvCfg struct {
	Home        string
	VersionInfo string
	File        string
	Text        string
}

var minorVersionPattern = regexp.MustCompile(`^(\d+)\.(\d+)`)

// MinorVersion 对应 minorVersion。
func MinorVersion(version string) string {
	match := minorVersionPattern.FindStringSubmatch(strings.TrimSpace(version))
	if match == nil {
		return ""
	}
	return match[1] + "." + match[2]
}

// ReadVenvCfg 对应 readVenvCfg：没有 home 行当作没有绑定文件。
func ReadVenvCfg(venvPath string) *VenvCfg {
	if strings.TrimSpace(venvPath) == "" {
		return nil
	}
	file := filepath.Join(venvPath, venvCfgFile)
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	text := string(raw)
	pick := func(key string) string {
		pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `[ \t]*=[ \t]*(.*)$`)
		if match := pattern.FindStringSubmatch(text); match != nil {
			return strings.TrimSpace(match[1])
		}
		return ""
	}
	home := pick("home")
	if home == "" {
		return nil
	}
	version := pick("version_info")
	if version == "" {
		version = pick("version")
	}
	return &VenvCfg{Home: home, VersionInfo: version, File: file, Text: text}
}

// RebindResult 对应 rebindVenvBinding 的返回对象。
type RebindResult struct {
	Rebound  bool     `json:"rebound"`
	Reason   string   `json:"reason"`
	Target   string   `json:"target,omitempty"`
	Venv     string   `json:"venv,omitempty"`
	From     string   `json:"from,omitempty"`
	To       string   `json:"to,omitempty"`
	Message  string   `json:"message,omitempty"`
	Relinked []string `json:"relinked,omitempty"`
}

// RebindOptions 对应 rebindVenvBinding 的入参。
type RebindOptions struct {
	Target       string
	UserDataDir  string
	VenvPath     string
	ResourcesDir string
}

// RebindVenvBinding 对应 rebindVenvBinding：解释器搬家后把 pyvenv.cfg 的 home 改到随包运行时，
// ABI（Python minor）不一致时不动手，交给重建。
func RebindVenvBinding(opt RebindOptions) RebindResult {
	spec, err := ResolveTarget(opt.Target)
	if err != nil {
		return RebindResult{Reason: "unknown-target", Message: err.Error()}
	}
	if strings.TrimSpace(opt.UserDataDir) == "" {
		return RebindResult{Reason: "no-user-data"}
	}
	venv := opt.VenvPath
	if venv == "" {
		venv = VenvDir(opt.UserDataDir, spec.ID)
	}

	cfg := ReadVenvCfg(venv)
	if cfg == nil {
		return RebindResult{Reason: "no-binding-file", Venv: venv}
	}
	if fileExists(InterpreterUnderHome(cfg.Home)) {
		return RebindResult{Reason: "binding-ok", Venv: venv}
	}

	built := BundledRuntime(opt.ResourcesDir)
	if built.Dir == "" {
		return RebindResult{Reason: "no-bundled-runtime", Venv: venv, From: cfg.Home}
	}
	venvMinor := MinorVersion(cfg.VersionInfo)
	runtimeMinor := MinorVersion(built.Version)
	if venvMinor == "" || runtimeMinor == "" || venvMinor != runtimeMinor {
		venvVersion := cfg.VersionInfo
		if venvVersion == "" {
			venvVersion = "未记录版本"
		}
		bundledVersion := built.Version
		if bundledVersion == "" {
			bundledVersion = "未记录版本"
		}
		return RebindResult{
			Reason: "version-mismatch",
			Venv:   venv,
			From:   cfg.Home,
			Message: fmt.Sprintf("这份 Python 环境是 %s 建的，当前安装包带的是 %s，"+
				"ABI 不一致，改绑这条路走不通，需要重建环境", venvVersion, bundledVersion),
		}
	}
	newHome := HomeForRuntime(built.Dir)

	homePattern := regexp.MustCompile(`(?m)^(home[ \t]*=[ \t]*).*$`)
	next := homePattern.ReplaceAllString(cfg.Text, "${1}"+regexpQuoteReplacement(newHome))
	if next == cfg.Text {
		return RebindResult{Reason: "write-failed", Venv: venv, From: cfg.Home, Message: "home 行没有被替换"}
	}
	staging := cfg.File + ".tmp"
	if err := os.WriteFile(staging, []byte(next), 0o644); err != nil {
		return RebindResult{Reason: "write-failed", Venv: venv, From: cfg.Home, Message: err.Error()}
	}
	if err := os.Rename(staging, cfg.File); err != nil {
		return RebindResult{Reason: "write-failed", Venv: venv, From: cfg.Home, Message: err.Error()}
	}
	relinked := []string{}
	if !platformIsWindows() {
		relinked = relinkPosixInterpreter(venv, built.Dir)
	}
	return RebindResult{
		Rebound:  true,
		Reason:   "rebound",
		Target:   spec.ID,
		Venv:     venv,
		From:     cfg.Home,
		To:       newHome,
		Relinked: relinked,
	}
}

// regexpQuoteReplacement 让 replace 里的路径不被当成 $1 之类的引用。
func regexpQuoteReplacement(text string) string {
	return strings.ReplaceAll(text, "$", "$$")
}

// relinkPosixInterpreter 对应 relinkPosixInterpreter（非 Windows 才有实际作用）。
func relinkPosixInterpreter(venvPath, runtimeDir string) []string {
	target := InterpreterUnderHome(HomeForRuntime(runtimeDir))
	if !fileExists(target) {
		return nil
	}
	relinked := make([]string, 0, 2)
	for _, name := range []string{"python3", "python"} {
		link := filepath.Join(venvPath, "bin", name)
		info, err := os.Lstat(link)
		if err != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		if _, err := os.Stat(link); err == nil {
			// 链接本身还能解析，说明目标还在，不重建。
			continue
		}
		if err := os.Remove(link); err != nil {
			continue
		}
		if err := os.Symlink(target, link); err != nil {
			continue
		}
		relinked = append(relinked, link)
	}
	return relinked
}

// ResolveUv 对应 resolveUv：随包 uv 优先，其次下载过的 uv。
func ResolveUv(userDataDir, resourcesDir string) string {
	if bundled := BundledUv(resourcesDir); bundled != "" {
		return bundled
	}
	return DownloadedUv(userDataDir)
}

// SourcesFor 对应 sourcesFor：<resources>/<sourcesDir>/app/<entry> 存在才算有源码。
func SourcesFor(target, resourcesDir string) string {
	if strings.TrimSpace(resourcesDir) == "" {
		return ""
	}
	spec, err := ResolveTarget(target)
	if err != nil {
		return ""
	}
	candidate := filepath.Join(resourcesDir, spec.SourcesDir)
	if fileExists(filepath.Join(candidate, "app", spec.Entry)) {
		return candidate
	}
	return ""
}

// CoreSources 对应 coreSources。
func CoreSources(resourcesDir string) string {
	return SourcesFor("core", resourcesDir)
}

// ManifestPath 对应 manifestPath。
func ManifestPath(userDataDir, target string) string {
	return filepath.Join(RuntimeRoot(userDataDir, target), InstallManifestFile)
}

// DependencyFingerprint 对应 dependencyFingerprint：Python 版本 + 清单正文的 sha256。
func DependencyFingerprint(sources, target string) string {
	spec, err := ResolveTarget(target)
	if err != nil {
		return ""
	}
	body, err := os.ReadFile(filepath.Join(sources, spec.Manifest))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(RuntimePythonVersion + "\x00" + string(body)))
	return hex.EncodeToString(sum[:])
}

// ReadManifest 对应 readManifest：版本不符当作没有清单。
func ReadManifest(userDataDir, target string) map[string]any {
	raw, err := os.ReadFile(ManifestPath(userDataDir, target))
	if err != nil {
		return nil
	}
	var parsed map[string]any
	if err := jsonUnmarshalMap(raw, &parsed); err != nil || parsed == nil {
		return nil
	}
	if intField(parsed["version"]) != InstallManifestVersion {
		return nil
	}
	return parsed
}

// WriteManifest 对应 writeManifest：写失败也返回 payload，不抛。
func WriteManifest(userDataDir string, fields map[string]any, target string) map[string]any {
	file := ManifestPath(userDataDir, target)
	payload := map[string]any{
		"version":       InstallManifestVersion,
		"pythonVersion": RuntimePythonVersion,
		"installedAt":   time.Now().UTC().Format(time.RFC3339Nano),
	}
	for key, value := range fields {
		payload[key] = value
	}
	encoded, err := marshalIndent(payload)
	if err != nil {
		return payload
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return payload
	}
	staging := file + ".tmp"
	if err := os.WriteFile(staging, append(encoded, '\n'), 0o644); err != nil {
		return payload
	}
	if err := os.Rename(staging, file); err != nil {
		return payload
	}
	return payload
}

// AssetRootFor 对应 assetRootFor。
func AssetRootFor(resourcesDir, sources string) string {
	if strings.TrimSpace(resourcesDir) != "" {
		return resourcesDir
	}
	if sources != "" {
		return filepath.Dir(sources)
	}
	return defaultResourcesDir()
}

// InspectOptions 对应 inspectRuntime 的入参。
type InspectOptions struct {
	Target       string
	UserDataDir  string
	ResourcesDir string
	// Sources 为 nil 时按 ResourcesDir 自动探测（与源文件 sources !== undefined 的分支一致）。
	Sources *string
	// Probe 覆盖默认探针（测试注入）。
	Probe func(ctx context.Context, python, cwd, label string) ProbeResult
}

// InspectResult 对应 inspectRuntime 的返回。
type InspectResult struct {
	Ready         bool         `json:"ready"`
	Reason        string       `json:"reason"`
	Message       string       `json:"message"`
	MissingModule string       `json:"missingModule,omitempty"`
	VenvPython    string       `json:"venvPython"`
	Target        string       `json:"target"`
	TargetLabel   string       `json:"targetLabel"`
	Binding       RebindResult `json:"binding"`
}

// InspectRuntime 对应 inspectRuntime：先改绑，再看解释器在不在，再跑探针。
func InspectRuntime(ctx context.Context, opt InspectOptions) InspectResult {
	spec, err := ResolveTarget(opt.Target)
	if err != nil {
		return InspectResult{Reason: "unknown-target", Message: err.Error(), Target: opt.Target}
	}
	sources := SourcesFor(spec.ID, opt.ResourcesDir)
	if opt.Sources != nil {
		sources = *opt.Sources
	}

	binding := RebindVenvBinding(RebindOptions{
		UserDataDir:  opt.UserDataDir,
		Target:       spec.ID,
		ResourcesDir: AssetRootFor(opt.ResourcesDir, sources),
	})

	python := ""
	if strings.TrimSpace(opt.UserDataDir) != "" {
		python = VenvPython(opt.UserDataDir, spec.ID)
	}
	base := InspectResult{VenvPython: python, Target: spec.ID, TargetLabel: spec.Label, Binding: binding}

	if python == "" || !fileExists(python) {
		base.Reason = "venv-missing"
		base.Message = fmt.Sprintf("尚未创建%s的 Python 环境（首次启动需要安装）", spec.Label)
		return base
	}
	if sources == "" {
		base.Reason = "sources-missing"
		base.Message = fmt.Sprintf("安装包内缺少 %s 源码，%s环境校验缺少依据", spec.SourcesDir, spec.Label)
		return base
	}

	probe := opt.Probe
	if probe == nil {
		probe = func(ctx context.Context, pythonPath, cwd, label string) ProbeResult {
			return ProbeRuntime(ctx, pythonPath, cwd, ProbeOptions{Timeout: VerifyTimeout})
		}
	}
	result := probe(ctx, python, sources, spec.Label)
	if result.OK {
		base.Ready = true
		base.Reason = "ok"
		return base
	}
	base.Reason = result.Reason
	base.MissingModule = result.MissingModule
	base.Message = result.Message
	return base
}

// StageInfo 是 onStage 回调的载荷，字段与 runtime-install.cjs 的阶段事件一致。
type StageInfo struct {
	Stage       string `json:"stage"`
	Message     string `json:"message"`
	Target      string `json:"target"`
	TargetLabel string `json:"targetLabel"`
}

// RunCommandOptions 对应 runCommand 的 options。
type RunCommandOptions struct {
	Ctx         context.Context
	Dir         string
	Env         map[string]string
	Timeout     time.Duration
	IdleTimeout time.Duration
	TailLimit   int
	OnLine      func(string)
}

// RunCommandResult 对应 runCommand resolve 出来的 { code, tail }。
type RunCommandResult struct {
	Code int
	Tail []string
}

// RunCommand 对应 runCommand：总超时 + 空闲超时 + 取消，三路都能收尾。
func RunCommand(ctx context.Context, command string, args []string, opt RunCommandOptions) (RunCommandResult, error) {
	base := filepath.Base(command)
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = InstallTimeout
	}
	idleTimeout := opt.IdleTimeout
	tailLimit := opt.TailLimit
	if tailLimit <= 0 {
		tailLimit = 40
	}
	if ctx == nil {
		ctx = context.Background()
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := exec.CommandContext(runCtx, command, args...)
	cmd.Dir = opt.Dir
	cmd.Env = MergeEnv(os.Environ(), opt.Env)
	hideWindow(cmd)

	var (
		mu        sync.Mutex
		tail      []string
		settled   bool
		failErr   error
		idleTimer *time.Timer
	)
	settle := func(err error) {
		mu.Lock()
		if settled {
			mu.Unlock()
			return
		}
		settled = true
		failErr = err
		if idleTimer != nil {
			idleTimer.Stop()
		}
		mu.Unlock()
		cancel()
	}
	tailSnapshot := func(n int) []string {
		mu.Lock()
		defer mu.Unlock()
		if n <= 0 || n > len(tail) {
			n = len(tail)
		}
		out := make([]string, n)
		copy(out, tail[len(tail)-n:])
		return out
	}
	// armIdle 重新计时：每收到一行输出就顺延一次（源文件的 armIdle）。
	armIdle := func() {
		mu.Lock()
		defer mu.Unlock()
		if idleTimeout <= 0 {
			return
		}
		if idleTimer != nil {
			idleTimer.Stop()
		}
		idleTimer = time.AfterFunc(idleTimeout, func() {
			seconds := int(idleTimeout / time.Second)
			last := tailSnapshot(5)
			message := fmt.Sprintf("%s 连续 %ds 没有任何输出，已判定为网络阻塞并中止", base, seconds)
			if len(last) > 0 {
				message += "\n\n最后的输出：\n" + strings.Join(last, "\n")
			}
			settle(&NetworkStalledError{Message: message, LastOutput: last})
		})
	}
	remember := func(line string) {
		mu.Lock()
		tail = append(tail, line)
		if len(tail) > tailLimit {
			tail = tail[1:]
		}
		mu.Unlock()
		armIdle()
		if opt.OnLine != nil {
			opt.OnLine(line)
		}
	}

	cmd.Stdout = &lineBuffer{onLine: remember}
	cmd.Stderr = &lineBuffer{onLine: remember}
	if err := cmd.Start(); err != nil {
		return RunCommandResult{}, fmt.Errorf("执行 %s 失败：%w", base, err)
	}

	timeoutTimer := time.AfterFunc(timeout, func() {
		settle(fmt.Errorf("%s 超时（%ds）", base, int(timeout/time.Second)))
	})
	defer timeoutTimer.Stop()

	armIdle() // 起点就开始算空闲

	waitErr := cmd.Wait()
	timeoutTimer.Stop()

	mu.Lock()
	alreadySettled := settled
	failure := failErr
	if idleTimer != nil {
		idleTimer.Stop()
	}
	mu.Unlock()

	if failure != nil {
		killTreeProcess(cmd)
		return RunCommandResult{}, failure
	}
	if ctx.Err() != nil {
		killTreeProcess(cmd)
		return RunCommandResult{}, fmt.Errorf("安装已被取消：%w", ctx.Err())
	}
	if alreadySettled {
		killTreeProcess(cmd)
		return RunCommandResult{}, errors.New("安装已被取消")
	}

	code := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = -1
		}
	}
	if code != 0 {
		first := ""
		if len(args) > 0 {
			first = args[0]
		}
		return RunCommandResult{}, fmt.Errorf("%s %s 失败（退出码 %d）：\n%s", base, first, code, strings.Join(tailSnapshot(0), "\n"))
	}
	return RunCommandResult{Code: code, Tail: tailSnapshot(0)}, nil
}

// NetworkStalledError 对应 runCommand 里 reason='network-stalled' 的错误。
type NetworkStalledError struct {
	Message    string
	LastOutput []string
}

func (e *NetworkStalledError) Error() string { return e.Message }

// Reason 给上层判断用，与源文件的 err.reason 对齐。
func (e *NetworkStalledError) Reason() string { return "network-stalled" }

func killTreeProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	proxy := &process{cmd: cmd, done: make(chan struct{})}
	killTree(proxy)
}

// RemoveVenvOptions 对应 removeVenv 的 options。
type RemoveVenvOptions struct {
	Retries      int
	RetryDelay   time.Duration
	OnFallback   func(from, to, moved string)
	Rm           func(path string) error
	Rename       func(from, to string) error
	RuntimeRootF func(userDataDir, target string) string
}

// RemoveVenv 对应 removeVenv：重试删除 → 改名成 .stale-* → 切到新目录并写指针。
func RemoveVenv(userDataDir, target string, opt RemoveVenvOptions) (string, error) {
	spec, err := ResolveTarget(target)
	if err != nil {
		return "", err
	}
	dir := VenvDir(userDataDir, spec.ID)
	if !fileExists(dir) {
		return dir, nil
	}
	rm := opt.Rm
	if rm == nil {
		rm = func(path string) error { return os.RemoveAll(path) }
	}
	rename := opt.Rename
	if rename == nil {
		rename = os.Rename
	}
	retries := opt.Retries
	if retries <= 0 {
		retries = 5
	}
	delay := opt.RetryDelay
	if delay <= 0 {
		delay = 400 * time.Millisecond
	}

	var lastErr error
	for attempt := 0; attempt < retries; attempt++ {
		if err := rm(dir); err == nil {
			return dir, nil
		} else {
			lastErr = err
		}
		time.Sleep(delay)
	}

	stamp := fmt.Sprintf("%d-%s", time.Now().UnixMilli(), randomHex(3))
	stale := dir + ".stale-" + stamp
	if err := rename(dir, stale); err == nil {
		if opt.OnFallback != nil {
			opt.OnFallback(dir, dir, stale)
		}
		return dir, nil
	} else {
		lastErr = err
	}

	fallback := filepath.Join(RuntimeRoot(userDataDir, spec.ID), "venv-"+stamp)
	if err := WriteVenvPointer(userDataDir, spec.ID, fallback); err != nil {
		reason := ""
		if lastErr != nil {
			reason = lastErr.Error()
		}
		return "", fmt.Errorf("清理旧的%s环境（%s）失败：%s；切换到新目录（%s）也失败：%s。"+
			"通常是某个进程仍占着该目录（安全软件扫描、上次没退干净的 core/引擎）。"+
			"关闭占用该目录的程序或在安全软件里放行后重试；重启电脑也能解决。",
			spec.Label, dir, reason, fallback, err.Error())
	}
	if opt.OnFallback != nil {
		opt.OnFallback(dir, fallback, "")
	}
	return fallback, nil
}

// EnsureOptions 对应 ensureRuntime 的入参。
type EnsureOptions struct {
	Target       string
	UserDataDir  string
	ResourcesDir string
	Sources      *string
	Force        bool
	IndexURL     string
	UVPath       string
	PythonPath   string
	Ctx          context.Context
	OnStage      func(StageInfo)
	OnLine       func(string)
	IdleTimeout  time.Duration
	// Probe 覆盖环境探针（源文件把 options 原样透给 inspectRuntime，这里保留同一能力）。
	Probe func(ctx context.Context, python, cwd, label string) ProbeResult
}

// EnsureResult 对应 ensureRuntime 的返回值。
type EnsureResult struct {
	OK          bool     `json:"ok"`
	VenvPython  string   `json:"venvPython"`
	Target      string   `json:"target"`
	Reinstalled bool     `json:"reinstalled"`
	Repaired    bool     `json:"repaired"`
	Stages      []string `json:"stages"`
	// Reason 只在「无需安装」这类短路路径上出现（dev / sources-missing）。
	Reason string `json:"reason,omitempty"`
}

// EnsureRuntime 对应 ensureRuntime：复用 → 增量同步 → 重建 三条路。
func EnsureRuntime(opt EnsureOptions) (EnsureResult, error) {
	spec, err := ResolveTarget(opt.Target)
	if err != nil {
		return EnsureResult{}, err
	}
	if strings.TrimSpace(opt.UserDataDir) == "" {
		return EnsureResult{}, errors.New("EnsureRuntime 需要 userDataPath")
	}
	ctx := opt.Ctx
	if ctx == nil {
		ctx = context.Background()
	}

	sources := SourcesFor(spec.ID, opt.ResourcesDir)
	if opt.Sources != nil {
		sources = *opt.Sources
	}
	if sources == "" {
		return EnsureResult{}, fmt.Errorf("安装包内缺少 %s 源码（resources/%s），%s环境无从准备。这是安装包不完整，请重新安装。",
			spec.SourcesDir, spec.SourcesDir, spec.Label)
	}

	onStage := opt.OnStage
	if onStage == nil {
		onStage = func(StageInfo) {}
	}
	notice := opt.OnLine
	if notice == nil {
		notice = func(string) {}
	}

	vpython := VenvPython(opt.UserDataDir, spec.ID)
	indexURL := strings.TrimSpace(opt.IndexURL)
	if indexURL == "" {
		indexURL = strings.TrimSpace(os.Getenv("CHIRON_PIP_INDEX_URL"))
	}
	fingerprint := DependencyFingerprint(sources, spec.ID)

	stages := make([]string, 0, 4)
	stage := func(id, message string) {
		stages = append(stages, id)
		onStage(StageInfo{Stage: id, Message: message, Target: spec.ID, TargetLabel: spec.Label})
	}

	onStage(StageInfo{
		Stage:       InstallStages.Probing,
		Message:     "检查" + spec.Label + "环境",
		Target:      spec.ID,
		TargetLabel: spec.Label,
	})

	assetRoot := AssetRootFor(opt.ResourcesDir, sources)
	binding := RebindVenvBinding(RebindOptions{
		UserDataDir: opt.UserDataDir, Target: spec.ID, ResourcesDir: assetRoot,
	})
	if binding.Rebound {
		message := fmt.Sprintf("%s环境的 Python 绑定已失效（原指向 %s），改绑到安装包自带的 %s",
			spec.Label, binding.From, binding.To)
		if len(binding.Relinked) > 0 {
			message += fmt.Sprintf("，重建解释器链接 %d 个", len(binding.Relinked))
		}
		notice(message)
	}

	inspect := func() InspectResult {
		sourcesValue := sources
		return InspectRuntime(ctx, InspectOptions{
			Target: spec.ID, UserDataDir: opt.UserDataDir, ResourcesDir: opt.ResourcesDir,
			Sources: &sourcesValue, Probe: opt.Probe,
		})
	}

	probeNote := ""
	trySync := false
	if !opt.Force && fileExists(vpython) {
		current := inspect()
		if current.Ready {
			if ReadManifest(opt.UserDataDir, spec.ID) == nil {
				WriteManifest(opt.UserDataDir, map[string]any{"dependencyFingerprint": fingerprint}, spec.ID)
			}
			stage(InstallStages.Ready, spec.Label+"环境就绪")
			return EnsureResult{
				OK: true, VenvPython: vpython, Target: spec.ID,
				Stages: []string{InstallStages.Ready},
			}, nil
		}
		probeNote = "（原状态：" + current.Message + "）"
		manifest := ReadManifest(opt.UserDataDir, spec.ID)
		recorded, _ := manifest["dependencyFingerprint"].(string)
		trySync = manifest != nil && fingerprint != "" && recorded == fingerprint
		if binding.Reason == "version-mismatch" {
			probeNote = "（" + binding.Message + "）"
			trySync = false
		}
		if !trySync && binding.Reason != "version-mismatch" {
			probeNote += "，依赖声明已变更或无安装记录，将重建"
		}
	}

	uv := strings.TrimSpace(opt.UVPath)
	if uv == "" {
		uv = ResolveUv(opt.UserDataDir, assetRoot)
	}
	if uv == "" {
		return EnsureResult{}, fmt.Errorf("安装包内缺少 uv（resources/uv），%s环境无从准备。这是安装包不完整，请重新安装。", spec.Label)
	}

	runUV := func(args []string, timeout time.Duration, label string) error {
		_, err := RunCommand(ctx, uv, args, RunCommandOptions{
			Timeout:     timeout,
			OnLine:      opt.OnLine,
			Env:         map[string]string{"UV_PYTHON_INSTALL_DIR": filepath.Join(RuntimeRoot(opt.UserDataDir, spec.ID), "python")},
			IdleTimeout: opt.IdleTimeout,
		})
		if err != nil {
			return fmt.Errorf("%s失败：%w", label, err)
		}
		return nil
	}

	installWithSources := func(label string, timeout time.Duration) error {
		lockText := ReadDepLock(sources, spec.ID)
		policy := InstallPolicy(lockText, strings.TrimSpace(os.Getenv("CHIRON_ALLOW_UNPINNED_DEPS")) == "1")
		if !policy.OK {
			return fmt.Errorf("%s 依赖安装被拒绝：%s", spec.Label, policy.Message)
		}
		if policy.Unpinned {
			notice("[runtime] " + label + "：" + policy.Message)
		}

		candidates := make([]string, 0, len(PipIndexMirrors)+1)
		for _, candidate := range IndexCandidates(indexURL) {
			if candidate == "" {
				candidates = append(candidates, candidate)
				continue
			}
			verdict := ApprovedIndexURL(candidate)
			if !verdict.OK {
				notice("[runtime] 跳过未批准的依赖源（" + verdict.Reason + "）：" + candidate)
				continue
			}
			candidates = append(candidates, candidate)
		}
		if len(candidates) == 0 {
			return fmt.Errorf("%s 没有可用的依赖源（全部未通过批准名单）", spec.Label)
		}

		tried := make([]string, 0, len(candidates))
		var lastErr error
		for _, candidate := range candidates {
			sourceName := "官方源"
			if candidate != "" {
				sourceName = candidate
				for _, mirror := range PipIndexMirrors {
					if mirror.URL == candidate {
						sourceName = mirror.Label
					}
				}
				notice("[runtime] " + label + "使用源：" + sourceName)
			} else {
				notice("[runtime] " + label + "使用源：PyPI 官方")
			}
			tried = append(tried, sourceName)
			err := runUV(PipInstallArgs(vpython, sources, candidate, spec.ID, policy), timeout, label)
			if err == nil {
				return nil
			}
			lastErr = err
			if ctx.Err() != nil {
				return err
			}
		}
		if lastErr == nil {
			lastErr = fmt.Errorf("%s失败", label)
		}
		return fmt.Errorf("%s\n已尝试的依赖源：%s", lastErr.Error(), strings.Join(tried, " → "))
	}

	if trySync {
		stage(InstallStages.SyncingDeps, "同步"+spec.Label+"依赖"+probeNote)
		if err := installWithSources("同步依赖", InstallTimeout); err == nil {
			stage(InstallStages.Verifying, "验证"+spec.Label+"环境")
			afterSync := inspect()
			if afterSync.Ready {
				WriteManifest(opt.UserDataDir, map[string]any{"dependencyFingerprint": fingerprint}, spec.ID)
				stage(InstallStages.Ready, spec.Label+"环境就绪")
				return EnsureResult{
					OK: true, VenvPython: vpython, Target: spec.ID,
					Repaired: true, Stages: stages,
				}, nil
			}
			probeNote = "（同步后仍不可用：" + afterSync.Message + "）"
		} else {
			probeNote = "（增量同步失败）"
		}
	}

	activeVenv, err := RemoveVenv(opt.UserDataDir, spec.ID, RemoveVenvOptions{
		OnFallback: func(from, to, moved string) {
			message := "[runtime] 旧" + spec.Label + "环境删不掉（" + from + "），"
			if moved != "" {
				message += "已移动到 " + moved
			} else {
				message += "已切换到新目录 " + to + "；旧目录会在重启后可清理"
			}
			notice(message)
		},
	})
	if err != nil {
		return EnsureResult{}, err
	}
	if activeVenv != VenvDir(opt.UserDataDir, spec.ID) {
		_ = WriteVenvPointer(opt.UserDataDir, spec.ID, activeVenv)
	}
	vpython = VenvPython(opt.UserDataDir, spec.ID)

	bundled := BundledPython(assetRoot)
	pythonArg := strings.TrimSpace(opt.PythonPath)
	if pythonArg == "" {
		pythonArg = bundled
	}
	if pythonArg == "" {
		// P7-1：安装包可以不带 Python 运行时，改为**首次用到时按需下载**
		// （清单在 resources/runtime-python/runtime-python.json）。
		// 这样「安装包不依赖 Python」与「知识库仍能用 Python 实现」可以并存。
		if manifest, ok := RuntimePythonManifestFor(assetRoot); ok {
			notice(fmt.Sprintf("未随包携带 Python 运行时，开始按需下载 %s（%s）", manifest.Version, manifest.Platform))
			exe, ensureErr := EnsureRuntimePython(ctx, EnsureRuntimePythonOptions{
				UserDataDir: opt.UserDataDir,
				Manifest:    manifest,
				OnProgress:  runtimePythonProgress(notice),
			})
			if ensureErr != nil {
				return EnsureResult{}, fmt.Errorf("按需下载 Python 运行时失败：%w", ensureErr)
			}
			pythonArg = exe
			notice("按需 Python 运行时已就绪：" + exe)
		}
	}
	if pythonArg == "" {
		return EnsureResult{}, fmt.Errorf(
			"安装包既没有 Python 运行时（resources/python-runtime/%s），也没有按需下载清单"+
				"（resources/runtime-python/runtime-python.json）。请重新安装，或补上其中一项。",
			platformKey())
	}

	stage(InstallStages.CreatingVenv,
		fmt.Sprintf("为%s创建 Python %s 环境%s", spec.Label, RuntimePythonVersion, probeNote))
	if err := runUV([]string{
		"venv",
		"--python", pythonArg,
		"--python-preference", "only-managed",
		VenvDir(opt.UserDataDir, spec.ID),
	}, VenvTimeout, "创建 Python 环境"); err != nil {
		return EnsureResult{}, err
	}

	if !fileExists(vpython) {
		return EnsureResult{}, fmt.Errorf("uv 报告建好了环境，但找不到解释器 %s。请重试；若反复出现请反馈此日志。", vpython)
	}

	stage(InstallStages.InstallingDeps, "安装"+spec.Label+"依赖")
	if err := installWithSources("安装依赖", InstallTimeout); err != nil {
		return EnsureResult{}, err
	}

	stage(InstallStages.Verifying, "验证"+spec.Label+"环境")
	verified := inspect()
	if !verified.Ready {
		return EnsureResult{}, fmt.Errorf("依赖装完了，但%s仍不可导入：%s\n这通常意味着 %s 里少了某个包。请把这段信息连同日志一起反馈。",
			spec.Label, verified.Message, spec.Manifest)
	}

	WriteManifest(opt.UserDataDir, map[string]any{"dependencyFingerprint": fingerprint}, spec.ID)
	stage(InstallStages.Ready, spec.Label+"环境就绪")
	return EnsureResult{
		OK: true, VenvPython: vpython, Target: spec.ID,
		Reinstalled: true, Stages: stages,
	}, nil
}

// ReadDepLock 对应 readDepLock。
func ReadDepLock(sources, target string) string {
	spec, err := ResolveTarget(target)
	if err != nil {
		return ""
	}
	lockName := spec.Lock
	if lockName == "" {
		lockName = "requirements.lock"
	}
	raw, err := os.ReadFile(filepath.Join(sources, lockName))
	if err != nil {
		return ""
	}
	return string(raw)
}

// PipInstallArgs 对应 pipInstallArgs。
func PipInstallArgs(vpython, sources, indexURL, target string, policy InstallPolicyResult) []string {
	spec, err := ResolveTarget(target)
	if err != nil {
		spec = RuntimeTargets[0]
	}
	manifestPath := filepath.Join(sources, spec.Manifest)
	lockName := spec.Lock
	if lockName == "" {
		lockName = "requirements.lock"
	}
	lockPath := filepath.Join(sources, lockName)
	sourcePath := manifestPath
	if policy.RequireHashes && fileExists(lockPath) {
		sourcePath = lockPath
	}
	args := []string{"pip", "install", "--python", vpython}
	return append(args, SupplyChainArgs(policy, sourcePath, indexURL)...)
}

// PipMirror 是 PIP_INDEX_MIRRORS 的一项。
type PipMirror struct {
	ID    string
	Label string
	URL   string
}

// PipIndexMirrors 与 shared.cjs 的 PIP_INDEX_MIRRORS 一致。
var PipIndexMirrors = []PipMirror{
	{ID: "tuna", Label: "清华 TUNA", URL: "https://pypi.tuna.tsinghua.edu.cn/simple"},
	{ID: "aliyun", Label: "阿里云", URL: "https://mirrors.aliyun.com/pypi/simple"},
}

// IndexCandidates 对应 indexCandidates：显式源就只用它，否则镜像列表 + 空（官方）。
func IndexCandidates(explicit string) []string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return []string{trimmed}
	}
	out := make([]string, 0, len(PipIndexMirrors)+1)
	for _, mirror := range PipIndexMirrors {
		out = append(out, mirror.URL)
	}
	return append(out, "")
}

// ---------------------------------------------------------------------------
// dep-lock.cjs
// ---------------------------------------------------------------------------

// ApprovedIndexes 与 dep-lock.cjs:3-7 一致。
var ApprovedIndexes = []string{
	"https://pypi.org/simple",
	"https://pypi.tuna.tsinghua.edu.cn/simple",
	"https://mirrors.aliyun.com/pypi/simple",
}

// IndexVerdict 是 approvedIndexUrl 的返回。
type IndexVerdict struct {
	OK     bool
	Reason string
	URL    string
}

// ApprovedIndexURL 对应 approvedIndexUrl：只有 https + 名单内主机才放行。
func ApprovedIndexURL(raw string) IndexVerdict {
	text := strings.TrimSpace(raw)
	if text == "" {
		return IndexVerdict{OK: true}
	}
	parsed, err := urlParse(text)
	if err != nil {
		return IndexVerdict{Reason: "unparsable-index-url"}
	}
	if parsed.scheme != "https" {
		return IndexVerdict{Reason: "index-not-https"}
	}
	host := strings.ToLower(parsed.host)
	allowed := false
	for _, approved := range ApprovedIndexes {
		if approvedParsed, err := urlParse(approved); err == nil && strings.ToLower(approvedParsed.host) == host {
			allowed = true
			break
		}
	}
	if !allowed {
		return IndexVerdict{Reason: "index-host-not-approved"}
	}
	return IndexVerdict{OK: true, URL: text}
}

// LockVerdict 是 inspectLock 的返回。
type LockVerdict struct {
	OK       bool
	Count    int
	Reason   string
	Packages []string
}

var (
	lockUnpinnedPattern = regexp.MustCompile(`[<>~]=`)
	lockPinnedPattern   = regexp.MustCompile(`==`)
	lockHashPattern     = regexp.MustCompile(`--hash=(sha256|sha512):[0-9a-fA-F]+`)
)

// InspectLock 对应 inspectLock：条目必须 `==` 固定且带 sha256/sha512 哈希。
func InspectLock(text string) LockVerdict {
	entries := make([]string, 0, 32)
	current := ""
	push := func() {
		if current != "" {
			entries = append(entries, current)
			current = ""
		}
	}
	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "-") && current != "" {
			current += " " + line
			continue
		}
		push()
		current = line
	}
	push()

	if len(entries) == 0 {
		return LockVerdict{Reason: "lock-empty"}
	}

	unpinned := make([]string, 0, 4)
	unhashed := make([]string, 0, 4)
	for _, entry := range entries {
		name := entry
		if idx := strings.IndexAny(entry, " \t#"); idx >= 0 {
			name = entry[:idx]
		}
		if !lockPinnedPattern.MatchString(entry) || lockUnpinnedPattern.MatchString(entry) {
			unpinned = append(unpinned, name)
		}
		if !lockHashPattern.MatchString(entry) {
			unhashed = append(unhashed, name)
		}
	}
	if len(unpinned) > 0 {
		return LockVerdict{Count: len(entries), Reason: "lock-not-pinned", Packages: unpinned}
	}
	if len(unhashed) > 0 {
		return LockVerdict{Count: len(entries), Reason: "lock-not-hashed", Packages: unhashed}
	}
	return LockVerdict{OK: true, Count: len(entries)}
}

// InstallPolicyResult 是 installPolicy 的返回。
type InstallPolicyResult struct {
	OK            bool
	Reason        string
	Message       string
	RequireHashes bool
	Unpinned      bool
	Packages      int
}

// InstallPolicy 对应 installPolicy：有锁用锁，没锁默认拒绝，除非显式放行。
func InstallPolicy(lockText string, allowUnpinned bool) InstallPolicyResult {
	if strings.TrimSpace(lockText) != "" {
		lock := InspectLock(lockText)
		if !lock.OK {
			suffix := ""
			if len(lock.Packages) > 0 {
				count := len(lock.Packages)
				if count > 3 {
					count = 3
				}
				suffix = "：" + strings.Join(lock.Packages[:count], ", ")
			}
			return InstallPolicyResult{
				Reason: lock.Reason,
				Message: "requirements.lock 不可信（" + lock.Reason + suffix +
					"）。依赖必须精确固定版本并带 sha256/sha512 哈希。",
			}
		}
		return InstallPolicyResult{OK: true, RequireHashes: true, Packages: lock.Count}
	}
	if !allowUnpinned {
		return InstallPolicyResult{
			Reason: "no-lock",
			Message: "缺少 requirements.lock：默认拒绝联网安装依赖（装进来的字节无从证明是哪一份）。" +
				"如需临时放行，请显式设置 CHIRON_ALLOW_UNPINNED_DEPS=1。",
		}
	}
	return InstallPolicyResult{
		OK:       true,
		Unpinned: true,
		Message:  "未启用哈希锁（CHIRON_ALLOW_UNPINNED_DEPS=1）：本次安装的依赖不可验证。",
	}
}

// SupplyChainArgs 对应 supplyChainArgs。
func SupplyChainArgs(policy InstallPolicyResult, lockPath, indexURL string) []string {
	args := make([]string, 0, 4)
	if policy.OK && policy.RequireHashes {
		args = append(args, "--require-hashes")
	}
	if lockPath != "" {
		args = append(args, "-r", lockPath)
	}
	if indexURL != "" {
		args = append(args, "--index-url", indexURL)
	}
	return args
}

// ---------------------------------------------------------------------------
// 小工具
// ---------------------------------------------------------------------------

type parsedURL struct {
	scheme string
	host   string
}

// urlParse 只取 host/scheme，避免把整条 URL 的凭据带进日志。
func urlParse(raw string) (parsedURL, error) {
	idx := strings.Index(raw, "://")
	if idx <= 0 {
		return parsedURL{}, errors.New("unparsable")
	}
	scheme := strings.ToLower(raw[:idx])
	rest := raw[idx+3:]
	if cut := strings.IndexAny(rest, "/?#"); cut >= 0 {
		rest = rest[:cut]
	}
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		rest = rest[at+1:]
	}
	host := rest
	if colon := strings.LastIndex(host, ":"); colon > 0 && !strings.Contains(host[colon:], "]") {
		host = host[:colon]
	}
	if host == "" {
		return parsedURL{}, errors.New("unparsable")
	}
	return parsedURL{scheme: scheme, host: host}, nil
}

func fileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

func randomHex(bytes int) string {
	buf := make([]byte, bytes)
	if _, err := randomRead(buf); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}
