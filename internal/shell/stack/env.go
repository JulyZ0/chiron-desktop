package stack

// env.go：引擎开关（engine-env.cjs）与挂载依赖安装（mount-deps.cjs）。
//
// 两块都是「落盘 JSON + 有校验的外部命令」，逻辑量不大但都属于本地栈的环境准备，
// 按 02-shell.md 的落点表放在同一个文件里。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	endpoints "github.com/JulyZ0/chiron-desktop/internal/config/endpoints"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// ---------------------------------------------------------------------------
// engine-env.cjs
// ---------------------------------------------------------------------------

// EngineEnvFile 与 engine-env.cjs:6 一致。
const EngineEnvFile = "engine-env.json"

// EngineToggle 对应 ENGINE_TOGGLES 的一项，字段顺序与 TS 的 EngineEnvToggleSpec 一致。
type EngineToggle struct {
	Env     string `json:"env"`
	Type    string `json:"type"`
	Default bool   `json:"default"`
}

// EngineToggles 与 engine-env.cjs:8-19 一致（顺序即前端渲染顺序）。
var EngineToggles = []EngineToggle{
	{Env: "SUPERAGENT_TAKEOVER_ENABLED", Type: "boolean", Default: false},
	{Env: "MEMORY_DISTILL_ENABLED", Type: "boolean", Default: false},
}

func toggleSpec(name string) (EngineToggle, bool) {
	for _, spec := range EngineToggles {
		if spec.Env == name {
			return spec, true
		}
	}
	return EngineToggle{}, false
}

// normalizeEngineValue 对应 normalizeValue：只认 boolean，其余一律丢弃。
func normalizeEngineValue(kind string, value any) (bool, bool) {
	if kind != "boolean" {
		return false, false
	}
	switch typed := value.(type) {
	case bool:
		return typed, true
	case int:
		if typed == 1 {
			return true, true
		}
		if typed == 0 {
			return false, true
		}
	case int64:
		if typed == 1 {
			return true, true
		}
		if typed == 0 {
			return false, true
		}
	case float64:
		if typed == 1 {
			return true, true
		}
		if typed == 0 {
			return false, true
		}
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "1", "true", "on", "yes":
			return true, true
		case "0", "false", "off", "no":
			return false, true
		}
	}
	return false, false
}

// NormalizeToggles 对应 normalizeToggles：丢掉未知键与非法值。
func NormalizeToggles(raw map[string]any) map[string]bool {
	out := make(map[string]bool)
	for key, value := range raw {
		spec, ok := toggleSpec(key)
		if !ok {
			continue
		}
		normalized, ok := normalizeEngineValue(spec.Type, value)
		if !ok {
			continue
		}
		out[key] = normalized
	}
	return out
}

// NormalizeToggleBools 是 NormalizeToggles 的 bool 视图（前端传的就是 bool）。
func NormalizeToggleBools(raw map[string]bool) map[string]bool {
	out := make(map[string]bool)
	for key, value := range raw {
		spec, ok := toggleSpec(key)
		if !ok {
			continue
		}
		if spec.Type != "boolean" {
			continue
		}
		out[key] = value
	}
	return out
}

// TogglesToEnv 对应 togglesToEnv：true→"true"，false→"false"。
func TogglesToEnv(toggles map[string]bool) map[string]string {
	out := make(map[string]string, len(toggles))
	for name, value := range toggles {
		if value {
			out[name] = "true"
		} else {
			out[name] = "false"
		}
	}
	return out
}

// MergeIntoEnv 对应 mergeIntoEnv。
func MergeIntoEnv(baseEnv map[string]string, toggles map[string]bool) map[string]string {
	out := make(map[string]string, len(baseEnv)+len(toggles))
	for key, value := range baseEnv {
		out[key] = value
	}
	for key, value := range TogglesToEnv(toggles) {
		out[key] = value
	}
	return out
}

// EngineEnvPath 对应 engineEnvPath。
func EngineEnvPath(dataDir string) string {
	return filepath.Join(dataDir, EngineEnvFile)
}

// ReadEngineEnvSettings 对应 readEngineEnvSettings：读不到就当空设置。
func ReadEngineEnvSettings(dataDir string) map[string]bool {
	raw, err := os.ReadFile(EngineEnvPath(dataDir))
	if err != nil {
		return map[string]bool{}
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return map[string]bool{}
	}
	toggles, _ := parsed["toggles"].(map[string]any)
	return NormalizeToggles(toggles)
}

// WriteEngineEnvSettings 对应 writeEngineEnvSettings：只写规范化后的键，末尾带换行。
func WriteEngineEnvSettings(dataDir string, toggles map[string]bool) (map[string]bool, error) {
	normalized := NormalizeToggleBools(toggles)
	payload := map[string]any{"toggles": normalized}
	encoded, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	body := append(encoded, '\n')
	if err := os.WriteFile(EngineEnvPath(dataDir), body, 0o644); err != nil {
		return nil, err
	}
	return normalized, nil
}

// ---------------------------------------------------------------------------
// mount-deps.cjs
// ---------------------------------------------------------------------------

// MountDepKind 对应 MANIFEST 的 kind 字段。
type MountDepKind string

const (
	MountDepZip MountDepKind = "zip"
	MountDepMSI MountDepKind = "msi"
)

// MountDep 是 MANIFEST 的一项。
type MountDep struct {
	Version string
	Asset   string
	SHA256  string
	Size    int64
	URL     string
	Kind    MountDepKind
	Exe     string
}

// MountDepManifest 与 mount-deps.cjs:9-27 逐字一致（版本、哈希、大小都不改）。
var MountDepManifest = map[string]MountDep{
	"rclone": {
		Version: "1.76.0",
		Asset:   "rclone-v1.76.0-windows-amd64.zip",
		SHA256:  "8b4fd2737ade4e70c057ef4a49deb7cffe94b0fb9d7587c189d149823f21a1dc",
		Size:    32193987,
		URL:     endpoints.ReleaseURL("rclone/rclone", "v1.76.0", "rclone-v1.76.0-windows-amd64.zip"),
		Kind:    MountDepZip,
		Exe:     "rclone.exe",
	},
	"winfsp": {
		Version: "2.2.26323",
		Asset:   "winfsp-2.2.26323.msi",
		SHA256:  "36ce01f9eedbbe6842b7fb4bedc79d7d4f71983e8aceb6877b46a07b331c7e19",
		Size:    2220032,
		URL:     endpoints.ReleaseURL("winfsp/winfsp", "v2.2", "winfsp-2.2.26323.msi"),
		Kind:    MountDepMSI,
	},
}

// MountDepComponentStatus 对应 TS 的 MountDepComponentStatus。
type MountDepComponentStatus struct {
	Installed        bool   `json:"installed"`
	Version          string `json:"version"`
	InstalledVersion string `json:"installedVersion,omitempty"`
	Path             string `json:"path,omitempty"`
}

// MountDepsStatus 对应 TS 的 MountDepsStatus。
type MountDepsStatus struct {
	Platform  string                  `json:"platform"`
	Arch      string                  `json:"arch"`
	Supported bool                    `json:"supported"`
	DepsRoot  string                  `json:"depsRoot"`
	Rclone    MountDepComponentStatus `json:"rclone"`
	WinFSP    MountDepComponentStatus `json:"winfsp"`
}

// MountDepInstallResult 对应 TS 的 MountDepInstallResult。
type MountDepInstallResult struct {
	OK       bool   `json:"ok"`
	Already  bool   `json:"already,omitempty"`
	Launched bool   `json:"launched,omitempty"`
	Path     string `json:"path,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Message  string `json:"message,omitempty"`
}

// MountDepsOptions 把 electron 的 { app, net, shell, log } 依赖换成 Go 侧注入点。
type MountDepsOptions struct {
	UserDataDir string
	Platform    string
	Arch        string
	Logf        func(level, message string)
	Client      *http.Client
	OpenPath    func(path string) error
	// Run 覆盖外部命令执行（测试用）；返回是否成功与输出。
	Run func(ctx context.Context, name string, args []string, timeout time.Duration) (stdout, stderr string, ok bool)
}

// MountDeps 对应 createMountDeps 的返回对象。
type MountDeps struct {
	opt  MountDepsOptions
	busy sync.Map
}

// NewMountDeps 对应 createMountDeps。
func NewMountDeps(opt MountDepsOptions) *MountDeps {
	if opt.Platform == "" {
		opt.Platform = goosName()
	}
	if opt.Arch == "" {
		opt.Arch = archName()
	}
	if opt.Logf == nil {
		opt.Logf = func(string, string) {}
	}
	if opt.Client == nil {
		opt.Client = &http.Client{Timeout: 10 * time.Minute}
	}
	if opt.OpenPath == nil {
		opt.OpenPath = openPath
	}
	if opt.Run == nil {
		opt.Run = runRawCommand
	}
	return &MountDeps{opt: opt}
}

func (m *MountDeps) depsRoot() string {
	return filepath.Join(m.opt.UserDataDir, "deps")
}

func (m *MountDeps) targetDir(name string) string {
	return filepath.Join(m.depsRoot(), name, MountDepManifest[name].Version)
}

// Status 对应 status()。
func (m *MountDeps) Status(ctx context.Context) MountDepsStatus {
	ctx = orBackground(ctx)
	out := MountDepsStatus{
		Platform:  m.opt.Platform,
		Arch:      m.opt.Arch,
		Supported: m.opt.Platform == "win32" && m.opt.Arch == "x64",
		DepsRoot:  m.depsRoot(),
		Rclone:    MountDepComponentStatus{Version: MountDepManifest["rclone"].Version},
		WinFSP:    MountDepComponentStatus{Version: MountDepManifest["winfsp"].Version},
	}
	if !out.Supported {
		return out
	}
	exe := filepath.Join(m.targetDir("rclone"), MountDepManifest["rclone"].Exe)
	if info, err := os.Stat(exe); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		out.Rclone.Installed = true
		out.Rclone.Path = exe
	}
	if version := winFspInstalledVersion(ctx, m.opt.Run); version != "" {
		out.WinFSP.Installed = true
		out.WinFSP.InstalledVersion = version
	}
	return out
}

// Install 对应 install(name)：平台校验 → 去重 → 分派。
func (m *MountDeps) Install(ctx context.Context, name string) MountDepInstallResult {
	ctx = orBackground(ctx)
	if m.opt.Platform != "win32" || m.opt.Arch != "x64" {
		return MountDepInstallResult{
			Reason:  "unsupported-platform",
			Message: fmt.Sprintf("%s-%s is not supported", m.opt.Platform, m.opt.Arch),
		}
	}
	if _, ok := MountDepManifest[name]; !ok {
		return MountDepInstallResult{Reason: "unknown-dependency"}
	}
	if _, loaded := m.busy.LoadOrStore(name, true); loaded {
		return MountDepInstallResult{Reason: "busy"}
	}
	defer m.busy.Delete(name)

	var (
		result MountDepInstallResult
		err    error
	)
	switch name {
	case "rclone":
		result, err = m.installRclone(ctx)
	case "winfsp":
		result, err = m.installWinFSP(ctx)
	default:
		return MountDepInstallResult{Reason: "unknown-dependency"}
	}
	if err != nil {
		m.opt.Logf("warn", "install "+name+" failed: "+err.Error())
		return MountDepInstallResult{Reason: "failed", Message: err.Error()}
	}
	return result
}

func (m *MountDeps) downloadVerified(ctx context.Context, dep MountDep, dest string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", err
	}
	if _, err := os.Stat(dest); err == nil {
		digest, err := sha256File(dest)
		if err == nil && digest == dep.SHA256 {
			return dest, nil
		}
		m.opt.Logf("warn", "offline asset checksum mismatch for "+dep.Asset+"; re-downloading")
		_ = os.Remove(dest)
	}
	m.opt.Logf("info", "downloading "+dep.URL)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dep.URL, nil)
	if err != nil {
		return "", err
	}
	res, err := m.opt.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", fmt.Errorf("download %s failed: HTTP %d", dep.Asset, res.StatusCode)
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	actual := hex.EncodeToString(sum[:])
	if actual != dep.SHA256 {
		return "", fmt.Errorf("checksum mismatch for %s: expected %s, got %s", dep.Asset, dep.SHA256, actual)
	}
	if err := os.WriteFile(dest, body, 0o644); err != nil {
		return "", err
	}
	return dest, nil
}

func (m *MountDeps) installRclone(ctx context.Context) (MountDepInstallResult, error) {
	dep := MountDepManifest["rclone"]
	dir := m.targetDir("rclone")
	exe := filepath.Join(dir, dep.Exe)
	if _, err := os.Stat(exe); err == nil {
		return MountDepInstallResult{OK: true, Already: true, Path: exe}, nil
	}

	staging := filepath.Join(m.depsRoot(), "rclone", ".staging")
	zip := filepath.Join(staging, dep.Asset)
	unpack := filepath.Join(staging, "unpacked")
	_ = os.RemoveAll(staging)
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return MountDepInstallResult{}, err
	}
	if _, err := m.downloadVerified(ctx, dep, zip); err != nil {
		return MountDepInstallResult{}, err
	}

	_, _, ok := m.opt.Run(ctx, "tar", []string{"-xf", zip, "-C", unpack}, 120*time.Second)
	if !ok {
		if err := os.MkdirAll(unpack, 0o755); err != nil {
			return MountDepInstallResult{}, err
		}
		script := fmt.Sprintf("Expand-Archive -LiteralPath '%s' -DestinationPath '%s' -Force",
			strings.ReplaceAll(zip, "'", "''"), strings.ReplaceAll(unpack, "'", "''"))
		_, stderr, ok := m.opt.Run(ctx, "powershell", []string{"-NoProfile", "-Command", script}, 120*time.Second)
		if !ok {
			if strings.TrimSpace(stderr) == "" {
				stderr = "unknown"
			}
			return MountDepInstallResult{}, fmt.Errorf("extract failed: %s", strings.TrimSpace(stderr))
		}
	}

	found := findFile(unpack, dep.Exe)
	if found == "" {
		return MountDepInstallResult{}, fmt.Errorf("rclone.exe not found in archive")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return MountDepInstallResult{}, err
	}
	if err := copyTreeContents(filepath.Dir(found), dir); err != nil {
		return MountDepInstallResult{}, err
	}
	_ = os.RemoveAll(staging)
	return MountDepInstallResult{OK: true, Path: filepath.Join(dir, dep.Exe)}, nil
}

func (m *MountDeps) installWinFSP(ctx context.Context) (MountDepInstallResult, error) {
	dep := MountDepManifest["winfsp"]
	dest := filepath.Join(m.targetDir("winfsp"), dep.Asset)
	if _, err := m.downloadVerified(ctx, dep, dest); err != nil {
		return MountDepInstallResult{}, err
	}
	if err := m.opt.OpenPath(dest); err != nil {
		return MountDepInstallResult{Reason: "launch", Message: err.Error(), Path: dest}, nil
	}
	return MountDepInstallResult{OK: true, Launched: true, Path: dest}, nil
}

var uninstallRoots = []string{
	`HKLM\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`,
	`HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`,
}

var (
	winFspNamePattern    = regexp.MustCompile(`(?im)^\s*DisplayName\s+REG_\w+\s+(.+?)\s*$`)
	winFspVersionPattern = regexp.MustCompile(`(?im)^\s*DisplayVersion\s+REG_\w+\s+(.+?)\s*$`)
)

// ParseWinFspUninstall 对应 parseWinFspUninstall：从 reg query 输出里认 WinFsp。
func ParseWinFspUninstall(stdout string) (name, version string, ok bool) {
	match := winFspNamePattern.FindStringSubmatch(stdout)
	if match == nil {
		return "", "", false
	}
	name = strings.TrimSpace(match[1])
	if !strings.HasPrefix(strings.ToLower(name), "winfsp") {
		return "", "", false
	}
	if ver := winFspVersionPattern.FindStringSubmatch(stdout); ver != nil {
		version = strings.TrimSpace(ver[1])
	}
	return name, version, true
}

func findWinFspCandidateKeys(ctx context.Context, run func(context.Context, string, []string, time.Duration) (string, string, bool)) []string {
	keys := make([]string, 0, 4)
	for _, root := range uninstallRoots {
		stdout, _, ok := run(ctx, "reg", []string{"query", root, "/s", "/f", "WinFsp", "/d"}, 8*time.Second)
		if !ok {
			continue
		}
		for _, line := range strings.Split(stdout, "\n") {
			text := strings.TrimSpace(line)
			if strings.HasPrefix(strings.ToUpper(text), "HKEY_") && !containsString(keys, text) {
				keys = append(keys, text)
			}
		}
	}
	return keys
}

func winFspInstalledVersion(ctx context.Context, run func(context.Context, string, []string, time.Duration) (string, string, bool)) string {
	for _, key := range findWinFspCandidateKeys(ctx, run) {
		stdout, _, ok := run(ctx, "reg", []string{"query", key}, 5*time.Second)
		if !ok {
			continue
		}
		if _, version, found := ParseWinFspUninstall(stdout); found && version != "" {
			return version
		}
	}
	return ""
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// findFile 对应 findFile：深度优先找同名文件（大小写不敏感）。
func findFile(root, name string) string {
	stack := []string{root}
	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			full := filepath.Join(dir, entry.Name())
			if entry.IsDir() {
				stack = append(stack, full)
				continue
			}
			if strings.EqualFold(entry.Name(), name) {
				return full
			}
		}
	}
	return ""
}

// copyTreeContents 对应 fs.cp(src, dest, {recursive:true})：把 src 的内容并进 dest。
func copyTreeContents(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, entry := range entries {
		from := filepath.Join(src, entry.Name())
		to := filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			if err := copyTreeContents(from, to); err != nil {
				return err
			}
			continue
		}
		if err := copyFile(from, to); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	dst, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = dst.Close() }()
	if _, err := io.Copy(dst, src); err != nil {
		return err
	}
	return dst.Close()
}

func sha256File(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func runRawCommand(ctx context.Context, name string, args []string, timeout time.Duration) (string, string, bool) {
	runCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(runCtx, name, args...)
	hideWindow(cmd)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err == nil
}

// SortedToggleNames 给测试与日志用：稳定顺序遍历开关名。
func SortedToggleNames(toggles map[string]bool) []string {
	names := make([]string, 0, len(toggles))
	for name := range toggles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
