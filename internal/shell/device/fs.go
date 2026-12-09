// fs.go 迁移 device-fs.cjs 的文件操作面：路径解析、11 个 op、git 沙箱。
//
// 这一层是「设备桥」的执行端：远端网关（或 P4 的进程内桥）把 op 发过来，这里在
// 本机执行并回一个结构完全一样的响应。迁移时守住四条：
//
//  1. 白名单失败即拒绝：所有 op（canonicalize 之外）都必须先过 resolveInsideRoot，
//     它返回空串就报 "path outside project root"，没有「文件不存在就放行」的分支；
//  2. 越界一律拒：`..`、符号链接逃逸、UNC、盘符切换在 resolveInsideRoot 里一次性挡掉，
//     比较前全部过 canonicalizeDir（8.3 短名 / 大小写 / verbatim 前缀）；
//  3. 有界：读 8MiB、列 500 条、镜像 5000 文件 / 200MiB、git 输出 8MiB、git 超时 30s；
//  4. git 走参数白名单 + 干净环境：不做 shell 拼接，禁用 hooks / fsmonitor / pager /
//     external diff / textconv / ssh / credential helper / 所有协议。
package device

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// 与 device-fs.cjs 逐项一致的限额。
const (
	maxReadBytes     int64 = 8 << 20
	defaultReadBytes int64 = 65536
	maxListEntries         = 500
	maxMirrorFiles         = 5000
	maxMirrorBytes   int64 = 200 << 20
	maxGitOutput     int64 = 8 << 20
	maxGitStderr     int64 = 64 << 10

	defaultGitTimeout = 30 * time.Second
	minGitTimeout     = time.Second
	maxGitTimeout     = 120 * time.Second

	// deviceOpsCount 是 DEVICE_OPS 的条数，供对账用。
	deviceOpsCount = 11
)

// noiseDirs 对应 device-fs.cjs NOISE_DIRS：镜像遍历时整棵跳过。
var noiseDirs = map[string]struct{}{
	"node_modules": {}, "dist": {}, "build": {}, "target": {}, "__pycache__": {},
	"vendor": {}, ".next": {}, "coverage": {},
}

// deviceOps 对应 device-fs.cjs DEVICE_OPS。
var deviceOps = map[string]struct{}{
	"canonicalize": {}, "stat": {}, "list": {}, "read": {}, "mkdir": {}, "remove": {},
	"rename": {}, "git": {}, "hash": {}, "walk": {}, "write": {},
}

// DeviceOpNames 返回 11 个 op 的稳定顺序列表（P4 的对账与前端能力探测用）。
func DeviceOpNames() []string {
	out := make([]string, 0, len(deviceOps))
	for name := range deviceOps {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// isMirrorSecretFile 对应 device-fs.cjs isMirrorSecretFile：镜像/遍历时永不外传的秘密文件。
func isMirrorSecretFile(name string) bool {
	lower := strings.ToLower(name)
	if lower == ".env" || strings.HasPrefix(lower, ".env.") {
		return true
	}
	switch lower {
	case ".npmrc", ".netrc":
		return true
	}
	for _, prefix := range []string{"id_rsa", "id_ed25519", "id_ecdsa", "id_dsa", "credentials"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	for _, suffix := range []string{
		".pem", ".key", ".p12", ".pfx", ".keystore", ".jks", ".ppk", ".kdbx",
	} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

// ── 路径解析 ────────────────────────────────────────────────────────────────

// realpathStrict 对应 device-fs.cjs realpathStrict：解析失败返回空串（绝不退回原值）。
func realpathStrict(p string) string {
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return ""
	}
	return stripWindowsVerbatim(resolved)
}

// canonicalRootKey 对应 device-fs.cjs canonicalRootKey：跨平台稳定的根比较键。
//
// UNC 的 `//server/share` 经 posix.normalize 会被压成一个 `/`，源实现补回去；
// 这里同样处理，避免两台不同主机被认成同一个根。
func canonicalRootKey(input string) string {
	p := strings.TrimSpace(input)
	if p == "" {
		return ""
	}
	resolved := realpathStrict(p)
	if resolved == "" {
		abs, err := filepath.Abs(p)
		if err != nil {
			return ""
		}
		resolved = abs
	}
	p = stripWindowsVerbatim(resolved)
	isUnc := isUncPath(p)
	q := strings.ReplaceAll(p, `\`, "/")
	q = cleanPosix(q)
	if isUnc && !strings.HasPrefix(q, "//") {
		q = "/" + q
	}
	if caseInsensitiveFS() {
		q = strings.ToLower(q)
	}
	return q
}

// cleanPosix 是 path.posix.normalize 的最小实现：逐段折叠 . 与 ..，保留前导 //。
func cleanPosix(value string) string {
	prefix := ""
	rest := value
	if strings.HasPrefix(rest, "//") {
		prefix = "//"
		rest = strings.TrimLeft(rest, "/")
	} else {
		rest = strings.TrimLeft(rest, "/")
	}
	segments := make([]string, 0, 8)
	for _, segment := range strings.Split(rest, "/") {
		switch segment {
		case "", ".":
			continue
		case "..":
			if len(segments) > 0 && segments[len(segments)-1] != ".." {
				segments = segments[:len(segments)-1]
				continue
			}
			segments = append(segments, "..")
		default:
			segments = append(segments, segment)
		}
	}
	out := prefix + strings.Join(segments, "/")
	if out == "" {
		return "."
	}
	return out
}

// canonicalCandidate 对应 device-fs.cjs canonicalCandidate：
//
// 从目标往上找到第一个「真实存在且能解析」的祖先，逐段接回不存在的那部分。
// 这样既能把符号链接展开（逃逸会因此暴露），又允许创建尚不存在的文件/目录。
// 尾段里出现空串、`.`、`..` 或再次出现绝对路径，一律判失败。
func canonicalCandidate(input string) (string, bool) {
	raw := stripWindowsVerbatim(strings.TrimSpace(input))
	if raw == "" || !filepath.IsAbs(raw) {
		return "", false
	}
	probe := filepath.Clean(raw)
	tail := make([]string, 0, 4)
	base := realpathStrict(probe)
	for base == "" {
		parent := filepath.Dir(probe)
		if parent == probe {
			return "", false
		}
		tail = append([]string{filepath.Base(probe)}, tail...)
		probe = parent
		base = realpathStrict(probe)
	}
	for _, segment := range tail {
		if segment == "" || segment == "." || segment == ".." || filepath.IsAbs(segment) {
			return "", false
		}
	}
	if len(tail) == 0 {
		return base, true
	}
	joined := base
	for _, segment := range tail {
		joined = filepath.Join(joined, segment)
	}
	return joined, true
}

// resolveInsideRoot 对应 device-fs.cjs resolveInsideRoot，是本组的安全核心。
//
// 返回空串表示「不许访问」，调用方必须直接报错。所有拒绝条件：
//   - 目标为空 / 非绝对路径
//   - 目标或根是 UNC
//   - 根解析不出真实路径（或根存在但不是目录）
//   - 目标解析失败
//   - 规范化后的目标不在规范化后的根内部（`..`、符号链接逃逸、盘符切换都在这里落网）
func resolveInsideRoot(root, target string) string {
	rawTarget := stripWindowsVerbatim(strings.TrimSpace(target))
	if rawTarget == "" || !filepath.IsAbs(rawTarget) {
		return ""
	}
	if isUncPath(rawTarget) || isUncPath(strings.TrimSpace(root)) {
		return ""
	}
	rootPath, ok := canonicalCandidate(root)
	if !ok {
		return ""
	}
	if info, err := os.Stat(rootPath); err == nil && !info.IsDir() {
		return ""
	}
	targetPath, ok := canonicalCandidate(rawTarget)
	if !ok {
		return ""
	}
	if !isWithin(rootPath, targetPath) {
		return ""
	}
	return targetPath
}

// ensureInside 是 resolveInsideRoot 的别名，保留源实现的两个名字。
func ensureInside(root, target string) string { return resolveInsideRoot(root, target) }

// ── 摘要 ────────────────────────────────────────────────────────────────────

// sha256File 对应 device-fs.cjs sha256File：流式读，避免大文件占内存。
func sha256File(abs string) (string, error) {
	file, err := os.Open(abs)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// sha256FileOrEmpty 对应 device-fs.cjs sha256FileOrEmpty：不存在视为空摘要。
func sha256FileOrEmpty(abs string) (string, error) {
	hash, err := sha256File(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return hash, nil
}

// ── git 沙箱 ────────────────────────────────────────────────────────────────

// gitServerPrefix 对应 DEVICE_GIT_SERVER_PREFIX：网关可能带上来的前缀，校验时容忍但不执行。
var gitServerPrefix = []string{
	"--no-optional-locks",
	"-c", "core.quotepath=false",
	"-c", "core.fsmonitor=false",
	"-c", "core.alternateRefsCommand=",
	"-c", "diff.external=",
	"-c", "core.pager=cat",
}

// gitCommandShapes 对应 DEVICE_GIT_COMMANDS：允许的完整参数形状（白名单，不是黑名单）。
var gitCommandShapes = map[string][][]string{
	"rev-parse": {
		{"rev-parse", "--is-inside-work-tree"},
		{"rev-parse", "--show-toplevel"},
		{"rev-parse", "--short", "HEAD"},
		{"rev-parse", "--short=8", "HEAD"},
		{"rev-parse", "--abbrev-ref", "HEAD"},
	},
	"status": {
		{"status", "--porcelain=v1", "-z"},
		{"status", "--porcelain=v1", "-z", "--untracked-files=normal"},
	},
	"symbolic-ref": {{"symbolic-ref", "--short", "-q", "HEAD"}},
	"init":         {{"init", "-q"}},
}

// gitSafeConfig 对应 DEVICE_GIT_SAFE_CONFIG：把能执行外部程序的配置项全部钉死。
var gitSafeConfig = [][2]string{
	{"core.hooksPath", gitNullDevice()},
	{"core.fsmonitor", "false"},
	{"core.pager", "cat"},
	{"core.quotepath", "false"},
	{"core.alternateRefsCommand", ""},
	{"credential.helper", ""},
	{"diff.external", ""},
	{"commit.gpgSign", "false"},
	{"tag.gpgSign", "false"},
	{"log.showSignature", "false"},
	{"gpg.program", ""},
	{"core.sshCommand", ""},
	{"core.gitProxy", ""},
	{"core.askPass", ""},
	{"protocol.allow", "never"},
	{"protocol.file.allow", "never"},
	{"protocol.ext.allow", "never"},
}

// gitEnvKeys 对应 DEVICE_GIT_ENV_KEYS：只放行系统必需变量，其余（含凭据）一概不传。
var gitEnvKeys = map[string]struct{}{
	"PATH": {}, "PATHEXT": {}, "SYSTEMROOT": {}, "SYSTEMDRIVE": {}, "WINDIR": {},
	"COMSPEC": {}, "TEMP": {}, "TMP": {}, "TMPDIR": {},
}

// gitNullDevice 对应 `process.platform === 'win32' ? 'NUL' : os.devNull`。
func gitNullDevice() string {
	if hostWindows {
		return "NUL"
	}
	return os.DevNull
}

// sameArgs 对应 device-fs.cjs sameArgs。
func sameArgs(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

// validateDeviceGitArgs 对应 device-fs.cjs validateDeviceGitArgs。
//
// 只认形状白名单：命令名必须在表里，且整串参数与某个形状完全一致。
// 因此 `status --short`、`rev-parse --git-dir`、`-c core.sshCommand=...` 之类一律被拒。
func validateDeviceGitArgs(args []string) ([]string, error) {
	if len(args) == 0 || len(args) > 64 {
		return nil, errors.New("invalid git args")
	}
	for _, arg := range args {
		if len(arg) > 2048 || strings.ContainsRune(arg, '\x00') {
			return nil, errors.New("invalid git args")
		}
	}
	commandArgs := args
	if len(args) >= len(gitServerPrefix) && sameArgs(args[:len(gitServerPrefix)], gitServerPrefix) {
		commandArgs = args[len(gitServerPrefix):]
	}
	if len(commandArgs) == 0 {
		return nil, errors.New("invalid git args")
	}
	shapes, ok := gitCommandShapes[commandArgs[0]]
	if !ok {
		return nil, errors.New("invalid git args: disallowed git command or option")
	}
	for _, shape := range shapes {
		if sameArgs(commandArgs, shape) {
			return commandArgs, nil
		}
	}
	return nil, errors.New("invalid git args: disallowed git command or option")
}

// deviceGitEnvironment 对应 device-fs.cjs deviceGitEnvironment。
func deviceGitEnvironment(cwd string) []string {
	env := make([]string, 0, len(gitEnvKeys)+12)
	for _, entry := range os.Environ() {
		cut := strings.Index(entry, "=")
		if cut <= 0 {
			continue
		}
		key := entry[:cut]
		if _, ok := gitEnvKeys[strings.ToUpper(key)]; ok {
			env = append(env, entry)
		}
	}
	extra := map[string]string{
		"GIT_CEILING_DIRECTORIES": filepath.Dir(filepath.Clean(cwd)),
		"GIT_CONFIG_NOSYSTEM":     "1",
		"GIT_CONFIG_GLOBAL":       gitNullDevice(),
		"GIT_TERMINAL_PROMPT":     "0",
		"GIT_PAGER":               "cat",
		"PAGER":                   "cat",
		"GIT_OPTIONAL_LOCKS":      "0",
		"GIT_ALLOW_PROTOCOL":      "",
		"GIT_PROTOCOL_FROM_USER":  "0",
		"LC_ALL":                  "C",
		"LANG":                    "C",
	}
	keys := make([]string, 0, len(extra))
	for key := range extra {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		env = append(env, key+"="+extra[key])
	}
	return env
}

// deviceGitPrefix 对应 device-fs.cjs deviceGitPrefix。
func deviceGitPrefix() []string {
	prefix := make([]string, 0, 2+2*len(gitSafeConfig))
	prefix = append(prefix, "--no-pager", "--no-optional-locks")
	for _, pair := range gitSafeConfig {
		prefix = append(prefix, "-c", pair[0]+"="+pair[1])
	}
	return prefix
}

// deviceGitConfigOverrides 对应 device-fs.cjs deviceGitConfigOverrides：
// 从 `git config --includes --null --list` 的结果里找出会在 diff/checkout 时
// 拉起外部程序的配置（filter.*.clean/smudge/process、diff.*.textconv/command、
// alias.*、pager.*），逐条覆盖成空值。
func deviceGitConfigOverrides(stdout string) ([]string, error) {
	filters := map[string]struct{}{}
	diffDrivers := map[string]struct{}{}
	aliases := map[string]struct{}{}
	pagers := map[string]struct{}{}

	for _, entry := range strings.Split(stdout, "\x00") {
		if entry == "" {
			continue
		}
		separator := strings.Index(entry, "\n")
		if separator <= 0 {
			return nil, errors.New("malformed git configuration listing")
		}
		key := entry[:separator]
		lowered := strings.ToLower(key)
		attribute := lowered[strings.LastIndex(lowered, ".")+1:]
		switch {
		case strings.HasPrefix(lowered, "filter.") &&
			(attribute == "clean" || attribute == "smudge" || attribute == "process"):
			driver := key[len("filter.") : len(key)-(len(attribute)+1)]
			if driver == "" {
				return nil, errors.New("malformed git filter configuration")
			}
			filters[driver] = struct{}{}
		case strings.HasPrefix(lowered, "diff.") && (attribute == "textconv" || attribute == "command"):
			driver := key[len("diff.") : len(key)-(len(attribute)+1)]
			if driver == "" {
				return nil, errors.New("malformed git diff configuration")
			}
			diffDrivers[driver] = struct{}{}
		case strings.HasPrefix(lowered, "alias.") && len(lowered) > len("alias."):
			name := key[len("alias."):]
			if name == "" {
				return nil, errors.New("malformed git alias configuration")
			}
			aliases[name] = struct{}{}
		case strings.HasPrefix(lowered, "pager.") && len(lowered) > len("pager."):
			name := key[len("pager."):]
			if name == "" {
				return nil, errors.New("malformed git pager configuration")
			}
			pagers[name] = struct{}{}
		}
	}

	overrides := make([]string, 0, 4)
	for _, driver := range sortedKeys(filters) {
		for _, attribute := range []string{"clean", "smudge", "process"} {
			overrides = append(overrides, "-c", "filter."+driver+"."+attribute+"=")
		}
		overrides = append(overrides, "-c", "filter."+driver+".required=false")
	}
	for _, driver := range sortedKeys(diffDrivers) {
		overrides = append(overrides, "-c", "diff."+driver+".textconv=", "-c", "diff."+driver+".command=")
	}
	for _, name := range sortedKeys(aliases) {
		overrides = append(overrides, "-c", "alias."+name+"=")
	}
	for _, name := range sortedKeys(pagers) {
		overrides = append(overrides, "-c", "pager."+name+"=cat")
	}
	return overrides, nil
}

func sortedKeys(values map[string]struct{}) []string {
	out := make([]string, 0, len(values))
	for key := range values {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// gitResult 对应 runGitProcess 的 resolve 值。
type gitResult struct {
	Code      int
	Stdout    string
	Stderr    string
	Truncated bool
}

// limitedBuffer 是带截断标志的输出缓冲（对应源实现的 stdoutBytes 累加逻辑）。
type limitedBuffer struct {
	buf       []byte
	limit     int64
	truncated bool
}

func (b *limitedBuffer) Write(chunk []byte) (int, error) {
	if int64(len(b.buf)) >= b.limit {
		b.truncated = true
		return len(chunk), nil
	}
	remaining := b.limit - int64(len(b.buf))
	if int64(len(chunk)) > remaining {
		b.buf = append(b.buf, chunk[:remaining]...)
		b.truncated = true
		return len(chunk), nil
	}
	b.buf = append(b.buf, chunk...)
	return len(chunk), nil
}

// gitRunner 抽象「跑一次 git」，测试注入替身即可覆盖超时/失败分支。
type gitRunner func(cwd string, args []string, timeout time.Duration) gitResult

// runGitProcess 对应 device-fs.cjs runGitProcess。
//
// 与源实现的差别：超时只杀 git 自身进程，不做整棵进程树回收（proc-tree 属 2b）。
// 风险已被配置项压到最低 —— hooks、fsmonitor、pager、external diff、textconv、
// ssh、credential helper 与所有网络协议全部关掉，正常路径下 git 不会再拉子进程。
func runGitProcess(cwd string, args []string, timeout time.Duration) gitResult {
	if _, err := exec.LookPath("git"); err != nil {
		return gitResult{Code: 127, Stderr: "git not found"}
	}
	// #nosec G204 —— args 已过 validateDeviceGitArgs 的形状白名单。
	cmd := exec.Command("git", args...)
	cmd.Dir = cwd
	cmd.Env = deviceGitEnvironment(cwd)
	hideConsoleWindow(cmd)

	stdout := &limitedBuffer{limit: maxGitOutput}
	stderr := &limitedBuffer{limit: maxGitStderr}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		message := err.Error()
		if errors.Is(err, exec.ErrNotFound) {
			return gitResult{Code: 127, Stderr: "git not found"}
		}
		return gitResult{Code: -1, Stderr: message}
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var waitErr error
	select {
	case waitErr = <-done:
	case <-timer.C:
		_ = cmd.Process.Kill()
		<-done
		return gitResult{
			Code:      -1,
			Stdout:    string(stdout.buf),
			Stderr:    string(stderr.buf) + fmt.Sprintf("git timeout after %dms", timeout.Milliseconds()),
			Truncated: stdout.truncated,
		}
	}

	result := gitResult{Stdout: string(stdout.buf), Stderr: string(stderr.buf), Truncated: stdout.truncated}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			result.Code = exitErr.ExitCode()
			return result
		}
		result.Code = -1
		result.Stderr += waitErr.Error()
		return result
	}
	result.Code = 0
	return result
}

// runDeviceGit 对应 device-fs.cjs runDeviceGit：先探配置、再按覆盖跑真正的命令。
func runDeviceGit(cwd string, args []string, timeout time.Duration, runner gitRunner) gitResult {
	commandArgs, err := validateDeviceGitArgs(args)
	if err != nil {
		return gitResult{Code: -1, Stderr: err.Error()}
	}
	if runner == nil {
		runner = runGitProcess
	}
	prefix := deviceGitPrefix()
	deadline := time.Now().Add(timeout)

	probeArgs := append(append([]string{}, prefix...), "config", "--includes", "--null", "--list")
	probeTimeout := timeout
	if probeTimeout > 10*time.Second {
		probeTimeout = 10 * time.Second
	}
	probe := runner(cwd, probeArgs, probeTimeout)
	if probe.Code == 127 && probe.Stderr == "git not found" {
		return probe
	}
	if probe.Code != 0 || probe.Truncated {
		detail := strings.TrimSpace(probe.Stderr)
		if detail == "" {
			detail = fmt.Sprintf("exit %d", probe.Code)
		}
		return gitResult{
			Code:   -1,
			Stderr: "git repository configuration probe failed: " + detail,
		}
	}
	overrides, err := deviceGitConfigOverrides(probe.Stdout)
	if err != nil {
		return gitResult{
			Code:   -1,
			Stderr: "git repository configuration probe failed: " + err.Error(),
		}
	}

	finalArgs := make([]string, 0, len(prefix)+len(overrides)+len(commandArgs))
	finalArgs = append(finalArgs, prefix...)
	finalArgs = append(finalArgs, overrides...)
	finalArgs = append(finalArgs, commandArgs...)
	remaining := time.Until(deadline)
	if remaining < time.Millisecond {
		remaining = time.Millisecond
	}
	return runner(cwd, finalArgs, remaining)
}

// ── 协议面（替代 GET /ws/device-fs 的帧格式） ────────────────────────────────

// Op 是设备操作的请求帧。
//
// 字段与 internal/api/device_fs.go 的 deviceOpRequest 逐项对齐（连 json 名都一样），
// 这样 P4 的进程内桥可以把同一份结构直接递进来，前端 device-fs 客户端也不用改字段名。
type Op struct {
	ID           string   `json:"id,omitempty"`
	Op           string   `json:"op"`
	Root         string   `json:"root,omitempty"`
	Path         string   `json:"path,omitempty"`
	To           string   `json:"to,omitempty"`
	MaxBytes     int64    `json:"max_bytes,omitempty"`
	Offset       int64    `json:"offset,omitempty"`
	DataB64      string   `json:"data_b64,omitempty"`
	ExpectedHash string   `json:"expected_hash,omitempty"`
	Args         []string `json:"args,omitempty"`
	TimeoutMS    int64    `json:"timeout_ms,omitempty"`
}

// Result 是设备操作的响应帧，对应 internal/api/device_fs.go 的 deviceOpResponse。
//
// 空值字段用 omitempty：`code: 0` 之类会被省略，与 Wails 生成的 TS 类型一致，
// 也与 api 包 decoder 的容忍度对齐（decoder 不看 omitempty）。
type Result struct {
	ID        string    `json:"id,omitempty"`
	OK        bool      `json:"ok"`
	Error     string    `json:"error,omitempty"`
	Protocol  int       `json:"protocol,omitempty"`
	RootKey   string    `json:"root_key,omitempty"`
	CleanPath string    `json:"clean_path,omitempty"`
	Exists    bool      `json:"exists,omitempty"`
	IsDir     bool      `json:"is_dir,omitempty"`
	Stat      *StatInfo `json:"stat,omitempty"`
	DataB64   string    `json:"data_b64,omitempty"`
	Truncated bool      `json:"truncated,omitempty"`
	Entries   []Entry   `json:"entries,omitempty"`
	Hash      string    `json:"hash,omitempty"`
	Code      int       `json:"code,omitempty"`
	Stdout    string    `json:"stdout,omitempty"`
	Stderr    string    `json:"stderr,omitempty"`
}

// StatInfo 对应 device-fs.cjs stat 分支里的 stat 对象。
type StatInfo struct {
	Size  int64  `json:"size"`
	IsDir bool   `json:"is_dir"`
	Mode  string `json:"mode,omitempty"`
}

// Entry 对应 list / walk 的条目（list 恒给 size:0，与源实现一致）。
type Entry struct {
	Name  string `json:"name"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size"`
}

// opDeps 是一次 op 执行的可注入依赖。
type opDeps struct {
	// isRootGranted 判断候选根是否已在白名单里（对应 main.cjs:3100）。
	isRootGranted func(string) bool
	// requestRootApproval 在未授权时请求用户批准，成功应当**先落盘**再返回 true。
	requestRootApproval func(root, op, path string) bool
	// gitRunner 覆盖 git 执行器（测试用）。
	gitRunner gitRunner
}

// handleDeviceOp 迁移 device-fs.cjs handleDeviceOp。
//
// 返回 Result 里的 OK 字段由调用方决定（成功置 true），与源实现「抛错 = ok:false」等价：
// 这里用 error 表达失败原因，调用方翻译成 `{ok:false, error}`。
func handleDeviceOp(msg Op, deps opDeps) (Result, error) {
	op := strings.TrimSpace(msg.Op)
	if _, ok := deviceOps[op]; !ok {
		return Result{}, fmt.Errorf("unsupported op: %s", op)
	}
	if err := ensureRootApproved(msg, op, deps); err != nil {
		return Result{}, err
	}

	rawPath := strings.TrimSpace(msg.Path)
	if op == "canonicalize" {
		if rawPath == "" || !filepath.IsAbs(rawPath) {
			return Result{}, errors.New("path must be absolute")
		}
		if isUncPath(rawPath) {
			return Result{}, errors.New("unc path rejected")
		}
		clean := realpathStrict(rawPath)
		if clean == "" {
			abs, err := filepath.Abs(rawPath)
			if err != nil {
				return Result{}, err
			}
			clean = stripWindowsVerbatim(abs)
		}
		info, statErr := os.Stat(clean)
		exists := statErr == nil
		return Result{
			CleanPath: clean,
			RootKey:   canonicalRootKey(clean),
			Exists:    exists,
			IsDir:     exists && info.IsDir(),
		}, nil
	}

	root := msg.Root
	abs := ensureInside(root, rawPath)
	if abs == "" {
		return Result{}, errors.New("path outside project root")
	}

	switch op {
	case "stat":
		info, err := os.Stat(abs)
		if err != nil {
			return Result{}, err
		}
		mode := "other"
		switch {
		case info.Mode().IsRegular():
			mode = "regular"
		case info.IsDir():
			mode = "dir"
		}
		return Result{
			Stat:  &StatInfo{Size: info.Size(), IsDir: info.IsDir(), Mode: mode},
			IsDir: info.IsDir(),
		}, nil

	case "list":
		items, err := os.ReadDir(abs)
		if err != nil {
			return Result{}, err
		}
		truncated := len(items) > maxListEntries
		if truncated {
			items = items[:maxListEntries]
		}
		entries := make([]Entry, 0, len(items))
		for _, item := range items {
			entries = append(entries, Entry{Name: item.Name(), IsDir: item.IsDir(), Size: 0})
		}
		return Result{Entries: entries, Truncated: truncated}, nil

	case "read":
		maxBytes := msg.MaxBytes
		if maxBytes == 0 {
			maxBytes = defaultReadBytes
		}
		if maxBytes < 1 {
			maxBytes = 1
		}
		if maxBytes > maxReadBytes {
			maxBytes = maxReadBytes
		}
		offset := msg.Offset
		if offset < 0 {
			offset = 0
		}
		file, err := os.Open(abs)
		if err != nil {
			return Result{}, err
		}
		defer func() { _ = file.Close() }()
		buf := make([]byte, maxBytes+1)
		read, readErr := file.ReadAt(buf, offset)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return Result{}, readErr
		}
		truncated := int64(read) > maxBytes
		length := int64(read)
		if length > maxBytes {
			length = maxBytes
		}
		return Result{
			DataB64:   base64.StdEncoding.EncodeToString(buf[:length]),
			Truncated: truncated,
		}, nil

	case "mkdir":
		if err := os.MkdirAll(abs, 0o777); err != nil {
			return Result{}, err
		}
		return Result{}, nil

	case "remove":
		info, err := os.Lstat(abs)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return Result{}, nil
			}
			return Result{}, err
		}
		expected := strings.ToLower(strings.TrimSpace(msg.ExpectedHash))
		if expected != "" && !info.IsDir() {
			current, hashErr := sha256File(abs)
			if hashErr != nil {
				return Result{}, hashErr
			}
			if current != expected {
				return Result{}, errors.New("conflict")
			}
		}
		if info.IsDir() {
			if err := os.RemoveAll(abs); err != nil {
				return Result{}, err
			}
		} else if err := os.Remove(abs); err != nil {
			return Result{}, err
		}
		return Result{}, nil

	case "rename":
		to := ensureInside(root, msg.To)
		if to == "" {
			return Result{}, errors.New("path outside project root")
		}
		if err := os.Rename(abs, to); err != nil {
			return Result{}, err
		}
		return Result{}, nil

	case "git":
		timeout := defaultGitTimeout
		if msg.TimeoutMS != 0 {
			timeout = time.Duration(msg.TimeoutMS) * time.Millisecond
		}
		if timeout < minGitTimeout {
			timeout = minGitTimeout
		}
		if timeout > maxGitTimeout {
			timeout = maxGitTimeout
		}
		if _, err := validateDeviceGitArgs(msg.Args); err != nil {
			return Result{}, err
		}
		result := runDeviceGit(abs, msg.Args, timeout, deps.gitRunner)
		return Result{
			Code:      result.Code,
			Stdout:    result.Stdout,
			Stderr:    result.Stderr,
			Truncated: result.Truncated,
		}, nil

	case "hash":
		hash, err := sha256File(abs)
		if err != nil {
			return Result{}, err
		}
		return Result{Hash: hash}, nil

	case "walk":
		return walkRoot(root)

	case "write":
		data, err := base64.StdEncoding.DecodeString(msg.DataB64)
		if err != nil {
			return Result{}, err
		}
		expected := strings.ToLower(strings.TrimSpace(msg.ExpectedHash))
		existing, err := sha256FileOrEmpty(abs)
		if err != nil {
			return Result{}, err
		}
		if expected != "" && existing != expected {
			return Result{}, errors.New("conflict")
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o777); err != nil {
			return Result{}, err
		}
		tmp := abs + ".chiron-tmp-" + fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
		if err := os.WriteFile(tmp, data, 0o644); err != nil {
			return Result{}, err
		}
		if err := os.Rename(tmp, abs); err != nil {
			_ = os.Remove(tmp)
			return Result{}, err
		}
		hash, err := sha256File(abs)
		if err != nil {
			return Result{}, err
		}
		return Result{Hash: hash}, nil
	}

	return Result{}, fmt.Errorf("unsupported op: %s", op)
}

// ensureRootApproved 对应 device-fs.cjs ensureRootApproved。
//
// 两道判断：消息里带的 root（以及 canonicalize 的 path）必须在白名单里，
// 否则请求用户批准并在批准后**先落盘再放行**。没有批准钩子、批准失败、
// 或者批准后白名单里仍然没有它，一律返回错误。
func ensureRootApproved(msg Op, op string, deps opDeps) error {
	if deps.isRootGranted == nil {
		return nil
	}
	candidates := make([]string, 0, 2)
	if root := strings.TrimSpace(msg.Root); root != "" {
		candidates = append(candidates, root)
	}
	if op == "canonicalize" {
		if path := strings.TrimSpace(msg.Path); path != "" {
			candidates = append(candidates, path)
		}
	}
	for _, candidate := range candidates {
		if deps.isRootGranted(candidate) {
			continue
		}
		approved := false
		if deps.requestRootApproval != nil {
			approved = deps.requestRootApproval(candidate, op, strings.TrimSpace(msg.Path))
		}
		if !approved || !deps.isRootGranted(candidate) {
			return errors.New("root not granted")
		}
	}
	return nil
}

// walkRoot 对应 device-fs.cjs walk 分支：给镜像用的文件清单。
//
// 跳过 .git / .ssh / noise 目录与秘密文件；文件数或总字节触顶即置 truncated 并停止。
// 与源实现一致，`bytes` 在阈值判断之前累加，因此可能多算一个文件。
func walkRoot(root string) (Result, error) {
	rootAbs := realpathStrict(root)
	if rootAbs == "" {
		return Result{}, errors.New("path outside project root")
	}
	files := make([]Entry, 0, 64)
	var bytes int64
	truncated := false
	stack := []string{""}
	for len(stack) > 0 {
		rel := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		dirAbs := rootAbs
		if rel != "" {
			dirAbs = filepath.Join(rootAbs, filepath.FromSlash(rel))
		}
		items, err := os.ReadDir(dirAbs)
		if err != nil {
			continue
		}
		for _, item := range items {
			name := item.Name()
			if name == ".git" || (item.IsDir() && name == ".ssh") ||
				(!item.IsDir() && isMirrorSecretFile(name)) {
				continue
			}
			childRel := name
			if rel != "" {
				childRel = rel + "/" + name
			}
			if item.IsDir() {
				if _, noise := noiseDirs[name]; noise {
					continue
				}
				stack = append(stack, childRel)
				continue
			}
			if !item.Type().IsRegular() {
				continue
			}
			info, statErr := os.Stat(filepath.Join(rootAbs, filepath.FromSlash(childRel)))
			if statErr != nil {
				continue
			}
			bytes += info.Size()
			if len(files) >= maxMirrorFiles || bytes > maxMirrorBytes {
				truncated = true
				break
			}
			files = append(files, Entry{Name: childRel, IsDir: false, Size: info.Size()})
		}
		if truncated {
			break
		}
	}
	return Result{Entries: files, Truncated: truncated}, nil
}
