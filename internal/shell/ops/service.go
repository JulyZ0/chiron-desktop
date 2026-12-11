// Package ops 是 P2 2f 组：更新与诊断。
//
// 迁移对象（frontend-vue/electron/，只读）：
//
//	update-check.cjs      166 行 → update.go（semver / latest.yml / 发布挑选 / 更新作业）
//	update-manifest.cjs   152 行 → manifest.go（清单校验、摘要、签名、启动闸门）
//	shell-diagnostics.cjs  82 行 → diag.go（显卡特性快照、进程内存行）
//	wipe-data.cjs         118 行 → wipe.go（销毁式擦除的路径表与流程）
//	config.cjs            358 行 → config.go（设备设置读写、合并顺序、地址探测）
//	defaults.cjs           63 行 → defaults.go（本地栈常量与端口冲突识别）
//	plugin-host.cjs       163 行 → pluginhost.go（插件资产宿主与隔离边界）
//	captcha-csp.cjs        62 行 → policy.go（验证码来源 CSP）
//	api-url-policy.cjs     49 行 → policy.go（服务地址分级）
//
// inference-proxy.cjs（395 行）不迁：全目录无 require、无通道指向，是死模块（inventory A4）。
// ipc-guard.cjs 归本组但**不照抄**：Go 侧不做字符串白名单，Service 绑定面就是能力边界
// （02-shell.md「P1 盘点带回的修正」A2）。
//
// 设计约束：
//   - 组内自洽：不 import 其它 2x 包，唯一的例外是 2c 提供的擦除确认闸门
//     secure.ConfirmSensitiveAction（02-shell.md 的跨组缝，刻意不是绑定方法）。
//   - 跨组能力（停机、清 token、改模式、重放窗口）一律走注入钩子，默认实现可运行，
//     聚合层（cmd/chiron-desktop）可替换。不在这里 import 2a/2b/2c/2d/2e。
//   - 平台差异用 `_windows.go` / `_other.go` 分文件，不用运行时 if 判能力。
//   - destructive 操作（擦除）覆盖范围只许扩不许缩，且必须先过确认闸门。
package ops

import (
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/JulyZ0/chiron-desktop/internal/shell/secure"
)

const (
	// probeTimeout 对应 config.cjs:323 的 5000ms AbortController 超时。
	probeTimeout = 5 * time.Second
	// updateHTTPTimeout 对应 main.cjs:1869。
	updateHTTPTimeout = 15 * time.Second
	// updateDownloadTimeout 对应 main.cjs:1870（30 分钟）。
	updateDownloadTimeout = 30 * time.Minute

	// userDataDirName 对应 shared.cjs:3；与 2c 的 secure/datadir.go 同源。
	// 这里按 config.cjs 的口径独立解析，避免跨组 import。
	userDataDirName = "gh_JulyZ0_chiron"

	envUserData        = "CHIRON_DESKTOP_USER_DATA"
	envUserDataDirName = "CHIRON_DESKTOP_USER_DATA_DIR_NAME"
	envDesktopMode     = "CHIRON_DESKTOP_MODE"
	envAPIURL          = "CHIRON_API_URL"
	envAppVersion      = "CHIRON_DESKTOP_VERSION"
	envDevServerURL    = "FRONTEND_DEVSERVER_URL"
)

// processMetric 是「一条进程内存行」的原始输入。
//
// Electron 这一层来自 app.getAppMetrics()（Chromium 的 ProcessMetric 结构）；
// Wails 没有等价物（inventory G12），由 diag_* 自己采集，字段语义按 Electron 对齐：
// type 是 Chromium 的进程类型枚举名，memory 是 KB。
type processMetric struct {
	Type   string         `json:"type"`
	Memory processMemInfo `json:"memory"`
}

type processMemInfo struct {
	WorkingSetSize float64 `json:"workingSetSize"`
	PrivateBytes   float64 `json:"privateBytes"`
}

// opsEnv 收集本组的可注入依赖。
//
// 生产路径全部由 defaultEnv() 给默认实现；测试直接构造结构体换成替身，
// 因此配置读写、擦除路径表、更新作业都能在没有 Wails 运行时、没有网络的环境里被覆盖。
//
// 钩子分两类：
//   - 「跨组缝」（stopBackend / webviewDataPath / switchMode）：聚合入口用
//     Configure(Options{...}) 注入；不注入就用下面的兜底实现，行为与未接线时等价。
//   - 其余字段由 defaultEnv() 固定，测试直接改结构体。
//
// 并发：钩子字段用 hooksMu 保护，服务在请求期读取时走 stopBackendHook /
// webviewDataPathHook / switchModeHook 三个访问器，避免 Configure 与作业 goroutine 竞争。
type opsEnv struct {
	log *slog.Logger
	now func() time.Time
	// dir 返回 userData 目录；生产用 userDataDir()，测试换成 tempdir。
	dir func() (string, error)
	// httpClient 只有 probe 用（5s 总超时）；更新链路自带 context 超时。
	httpClient *http.Client
	version    func() string
	packaged   func() bool

	hooksMu sync.RWMutex
	// ── 跨组缝（聚合层可替换，默认实现见下） ─────────────────────────────────
	// stopBackend 对应 wipeOptions.stopBackend（2b 的本地栈停机）。
	stopBackend func() error
	// webviewDataPath 返回 WebView2 用户数据目录；空串表示探不到。
	webviewDataPath func() string
	// switchMode 对应 applyModeSwitch：2c 的 ModeService.SetMode 才是完整实现。
	switchMode func(mode string, skipAPIURLConfirm bool) error

	// ── 以下由 defaultEnv() 固定（不对外开放注入） ───────────────────────────
	// relaunch 对应 app.relaunch() + app.exit(0)。
	relaunch func()
	// openPath 对应 shell.openPath：把安装包交给系统外壳执行。
	openPath func(path string) error
	// processMetrics 采集进程内存行；G12 的自采实现按平台分文件。
	processMetrics func() ([]processMetric, error)
	// confirm 是擦除前的身份确认闸门（2c 的 secure.ConfirmSensitiveAction）。
	// 抽成字段是为了让擦除流程能在没有 Windows Hello / 账户口令的环境里被测试；
	// 生产路径固定指向 secure 的包级函数，不允许换成「直接放行」的实现。
	confirm func(message, password string) secure.HelloConfirmResult
}

// Options 是聚合入口（cmd/chiron-desktop）注入的跨组能力。
//
// 每个字段都可以留空：nil 表示「保持现状」，不会把兜底实现抹掉，因此
// 一次性只接其中一两项也不会让其余能力退化。
type Options struct {
	// StopBackend 接 2b 的本地栈停机（擦除前必须停住 PG/Redis/网关/引擎）。
	StopBackend func() error
	// WebviewDataPath 返回 WebView2 用户数据目录（擦除时要清界面缓存）。
	WebviewDataPath func() string
	// SwitchMode 接 2c 的 ModeService.SetMode（set-api-url 后切到云端模式）。
	// skipAPIURLConfirm=true 表示「地址刚由调用方自己确认过，不要再弹确认」。
	SwitchMode func(mode string, skipAPIURLConfirm bool) error
}

// Configure 把聚合层的能力注入本组。
//
// 调用时机：必须在 application.New（即 Services()）之前——与其它组的启动装配同阶段。
// 服务持有的是同一个 *opsEnv，请求期通过访问器读取，因此晚于 Services() 调用也能生效；
// 但请在启动早期一次性注入，不要在运行期反复改。
//
// 未注入（或某个字段留空）时与未接线的默认行为完全一致。
func Configure(options Options) {
	env := sharedEnv()
	env.hooksMu.Lock()
	defer env.hooksMu.Unlock()
	if options.StopBackend != nil {
		env.stopBackend = options.StopBackend
	}
	if options.WebviewDataPath != nil {
		env.webviewDataPath = options.WebviewDataPath
	}
	if options.SwitchMode != nil {
		env.switchMode = options.SwitchMode
	}
}

// CurrentOptions 返回当前生效的钩子（排障与测试用；nil 表示走兜底）。
func CurrentOptions() Options {
	env := sharedEnv()
	env.hooksMu.RLock()
	defer env.hooksMu.RUnlock()
	return Options{
		StopBackend:     env.stopBackend,
		WebviewDataPath: env.webviewDataPath,
		SwitchMode:      env.switchMode,
	}
}

// stopBackendHook / webviewDataPathHook / switchModeHook 是钩子的并发安全读口。
func (e *opsEnv) stopBackendHook() func() error {
	e.hooksMu.RLock()
	defer e.hooksMu.RUnlock()
	return e.stopBackend
}

func (e *opsEnv) webviewDataPathHook() func() string {
	e.hooksMu.RLock()
	defer e.hooksMu.RUnlock()
	return e.webviewDataPath
}

func (e *opsEnv) switchModeHook() func(mode string, skipAPIURLConfirm bool) error {
	e.hooksMu.RLock()
	defer e.hooksMu.RUnlock()
	return e.switchMode
}

func defaultEnv() *opsEnv {
	log := slog.Default()
	env := &opsEnv{
		log:             log,
		now:             time.Now,
		dir:             userDataDir,
		httpClient:      &http.Client{Timeout: probeTimeout},
		version:         appVersion,
		packaged:        isPackaged,
		stopBackend:     nil, // 没有注入就不停机：与源实现的 `typeof stopBackend === 'function'` 判定一致
		webviewDataPath: defaultWebviewDataPath,
		relaunch:        defaultRelaunch,
		openPath:        shellOpen,
		processMetrics:  collectProcessMetrics,
		confirm:         secure.ConfirmSensitiveAction,
	}
	env.switchMode = env.defaultSwitchMode
	return env
}

// Services 返回 2f 组注册进 application.Options.Services 的全部服务。
//
// 9 条通道的分组（inventory-ipc.md 第 1 节 #61-#69）：
//
//	desktop:check-update           → UpdateService.CheckUpdate
//	desktop:install-update         → UpdateService.InstallUpdate
//	desktop:update-status          → UpdateService.UpdateStatus
//	desktop:shell-graphics         → DiagService.Graphics
//	desktop:shell-process-memory   → DiagService.ProcessMemory
//	desktop:get-device-settings    → ConfigService.GetDeviceSettings
//	desktop:test-api-url           → ConfigService.TestAPIURL
//	desktop:set-api-url            → ConfigService.SetAPIURL
//	desktop:wipe-local-data        → MaintenanceService.WipeLocalData
//
// plugin-host / policy / defaults 没有通道，只作为包级能力与 http.Handler 暴露给 P4 的
// asset 中间件，不注册服务。
func Services() []application.Service {
	env := sharedEnv()
	return []application.Service{
		application.NewService(NewUpdateService(env)),
		application.NewService(NewDiagService(env)),
		application.NewService(NewConfigService(env)),
		application.NewService(NewMaintenanceService(env)),
	}
}

// sharedEnv 是本进程唯一的 opsEnv：Services() 与包级缝共用同一份状态
// （userData 目录、更新作业都必须是单实例，否则两个作业会互相覆盖 state.json）。
var (
	sharedOnce sync.Once
	shared     *opsEnv
)

func sharedEnv() *opsEnv {
	sharedOnce.Do(func() { shared = defaultEnv() })
	return shared
}

// userData 返回本进程的配置/数据目录；测试可整体替换（见 opsEnv.dir）。
func (e *opsEnv) userData() (string, error) {
	if e.dir != nil {
		return e.dir()
	}
	return userDataDir()
}

func (e *opsEnv) nowTime() time.Time {
	if e.now == nil {
		return time.Now()
	}
	return e.now()
}

// ── 目录解析（config.cjs:59-70 + shared.cjs resolveUserDataDir 的口径） ──────

// appDataDir 等价 Electron 的 app.getPath('appData')。
func appDataDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(dir) == "" {
		return "", errNoUserDataDir
	}
	return strings.TrimSpace(dir), nil
}

// normalizeUserDataDirName 对应 shared.cjs normalizeUserDataDirName。
func normalizeUserDataDirName(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" || value == "." || value == ".." {
		return ""
	}
	if strings.ContainsAny(value, `/\`) {
		return ""
	}
	return value
}

// isPathInside 对应 shared.cjs isPathInside：只认绝对路径，且 child 必须在 parent 内。
func isPathInside(parent, child string) bool {
	p := strings.TrimSpace(parent)
	c := strings.TrimSpace(child)
	if p == "" || c == "" {
		return false
	}
	if !filepath.IsAbs(p) || !filepath.IsAbs(c) {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(p), filepath.Clean(c))
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

// userDataDir 对应 config.cjs:59-66 的 userDataDir：
// CHIRON_DESKTOP_USER_DATA 优先（必须落在 appData 之内），否则 appData + 目录名。
func userDataDir() (string, error) {
	appData, err := appDataDir()
	if err != nil {
		return "", err
	}
	if override := strings.TrimSpace(os.Getenv(envUserData)); override != "" && isPathInside(appData, override) {
		return override, nil
	}
	name := normalizeUserDataDirName(os.Getenv(envUserDataDirName))
	if name == "" {
		name = userDataDirName
	}
	return filepath.Join(appData, name), nil
}

// ── 版本与打包态（app.getVersion / app.isPackaged） ─────────────────────────

// appVersion 抄自 window/app.go:410 的口径：构建信息 > CHIRON_DESKTOP_VERSION > dev。
//
// 与 2a 的 appVersion 重复一份是因为组间不互相 import；两处必须保持一致，
// 否则「检查更新」拿到的 current 与「关于」页显示的版本会不同。
func appVersion() string {
	if version := strings.TrimSpace(os.Getenv(envAppVersion)); version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		if version := strings.TrimSpace(info.Main.Version); version != "" && version != "(devel)" {
			return version
		}
	}
	return "dev"
}

// isPackaged 用「有没有 dev server」近似 app.isPackaged，与 2a 的判据同源。
func isPackaged() bool {
	return strings.TrimSpace(os.Getenv(envDevServerURL)) == ""
}

// ── 更新/擦除共用的原子写 ───────────────────────────────────────────────────

// atomicWriteJSON 对应 main.cjs:2013-2016 的「写 .tmp 再 rename」。
func atomicWriteFile(file string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, file); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// defaultSwitchMode 是 switchMode 钩子的兜底实现。
//
// 源实现的 applyModeSwitch（mode-switch.cjs）还会停后端、清旧模式会话分区、
// 清 token；那属于 2c 的 ModeService.SetMode。这里只做「写模式 + 重启」保证
// set-api-url 后进程会以 cloud 模式起来，其余由聚合层换成 2c 的实现。
func (e *opsEnv) defaultSwitchMode(mode string, skipAPIURLConfirm bool) error {
	store := newSettingsStore(e)
	if _, err := store.saveMode(mode); err != nil {
		return err
	}
	if err := store.markAPIURLPending(mode == ModeCloud && !skipAPIURLConfirm); err != nil {
		return err
	}
	if e.relaunch != nil {
		e.relaunch()
	}
	return nil
}

// ── 平台与 Wails 运行时的窄封装（测试友好） ─────────────────────────────────

// lazyApplication 返回当前 Wails 应用实例；未创建（或测试环境）时返回 nil。
func lazyApplication() *application.App {
	return application.Get()
}

// selfExecutable 返回当前可执行文件的绝对路径。
func selfExecutable() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, evalErr := filepath.EvalSymlinks(executable); evalErr == nil {
		return resolved, nil
	}
	return executable, nil
}

// isDir 判断路径是否存在且是目录。
func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// defaultRelaunch 对应 app.relaunch() + app.exit(0)：
// 起一个新进程再让当前应用退出（与 2c secure/service.go 的 defaultRelaunch 同形）。
func defaultRelaunch() {
	executable, err := selfExecutable()
	if err != nil {
		slog.Warn("重启失败：取不到可执行文件路径", "err", err.Error())
		return
	}
	// #nosec G204 G702 —— 参数是本进程自己的 argv，不做外部拼接。
	cmd := exec.Command(executable, os.Args[1:]...)
	if err := cmd.Start(); err != nil {
		slog.Warn("重启失败：拉起新进程失败", "err", err.Error())
		return
	}
	if app := lazyApplication(); app != nil {
		go app.Quit()
	}
}
