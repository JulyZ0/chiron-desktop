// Package secure 是 Electron 2c 组的 Go 落点：凭据、令牌、双因子、系统生物识别、
// 设备身份、敏感目录闸门与运行模式切换。
//
// 设计约束（来自 docs/plans/02-shell.md 与 inventory-ipc.md）：
//   - 组内自洽：不 import 其它 shell 包；跨组需要的缝通过导出方法交给聚合层
//   - 平台差异用 `_windows.go` / `_other.go` 分文件，不用运行时 if 做能力判断
//   - 不做字符串白名单：Service 绑定本身就是能力边界（inventory A2）
//   - 失败一律显式返回，不存在「校验失败即放行」
//
// 日志纪律：任何路径都不打印 token、密钥、TOTP 种子、恢复码原文。
// 需要定位时只打 reason 码与文件名。
package secure

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// helloVerifier 抽象 Windows Hello 的两个动作。
type helloVerifier interface {
	CheckAvailability() (string, error)
	RequestVerification(message string) (string, error)
}

// secureEnv 收集本组的可注入依赖。
//
// 生产路径全部由 defaultEnv() 给默认实现；测试直接构造结构体换成替身，
// 因此 TOTP/凭据/降级路径都能在没有 Windows、没有 PowerShell 的环境里被覆盖。
type secureEnv struct {
	box     secretBox
	probe   probeSecretBox
	gate    *sensitiveGate
	log     logger
	clock   func() time.Time
	account accountVerifier
	hello   helloVerifier
	session sessionProbe
	// dir 返回凭据目录；生产用 userDataDir()，测试换成 tempdir。
	dir func() (string, error)
	// goos 覆盖平台判断；空串表示用 runtime.GOOS。
	goos string

	// emit 对应 Electron 的 webContents.send：Wails 侧走 EventManager。
	emit func(name string, data any)
	// relaunch 对应 app.relaunch() + app.exit(0)。
	relaunch func()
	// clearStorage 对应 session.fromPartition(...).clearStorageData(...)：
	// Wails 没有分区会话（inventory G8），由聚合层决定接到哪里。
	clearStorage func(partition string) error
	// stopBackend 对应 switchMode 的 options.stopBackend（2b 的本地栈）。
	stopBackend func(mode string) error
}

func defaultEnv() *secureEnv {
	log := slog.Default()
	return &secureEnv{
		box:      newDefaultSecretBox(),
		gate:     newSensitiveGate(log),
		log:      log,
		clock:    time.Now,
		account:  newAccountVerifier(),
		hello:    newHelloVerifier(),
		session:  newSessionProbe(),
		emit:     defaultEmit,
		relaunch: defaultRelaunch,
	}
}

// secretBoxReady 是一次性探测结果（缓存），供各处判断「能不能加密落盘」。
func (e *secureEnv) secretBoxReady() bool { return e.probe.probeOnce(e.box) }

func (e *secureEnv) nowSeconds() int64 {
	if e.clock == nil {
		return time.Now().Unix()
	}
	return e.clock().Unix()
}

func (e *secureEnv) currentAccount() string { return currentAccount() }

// platform 返回平台标识；测试可以替换，从而覆盖「非 Windows 降级」分支。
func (e *secureEnv) platform() string {
	if e.goos != "" {
		return e.goos
	}
	return runtime.GOOS
}

// Services 返回 2c 组注册进 application.Options.Services 的全部服务。
//
// 只注册「inventory-ipc.md 里真有一条通道」的服务，每个服务一个实例、共享同一份
// secureEnv：闸门状态与加密后端探测结果必须一致，否则会出现「token 说目录加固没过、
// 模型密钥说过了」这种自相矛盾。
//
// 刻意不注册的两块（否则等于把信任边界交给渲染端）：
//   - 敏感目录闸门：见 ApplyHardenResult / GateStatus 的注释；
//   - 设备身份与账户口令校验：见 DeviceIdentityInfo / BuildDeviceProof /
//     VerifyAccountPassword 的注释。账户口令校验如果被绑成方法，就绕过了
//     verify-lock-password 的模式判定与第二因素，变成一个裸的密码爆破口。
func Services() []application.Service {
	env := sharedEnv()
	return []application.Service{
		application.NewService(NewTokenService(env)),
		application.NewService(NewModelConfigService(env)),
		application.NewService(NewTwoFactorService(env)),
		application.NewService(NewHelloService(env)),
		application.NewService(NewModeService(env)),
	}
}

// sharedEnv 是本进程唯一的 secureEnv：Services() 与各包级缝共用同一份状态。
var (
	sharedOnce sync.Once
	shared     *secureEnv
)

func sharedEnv() *secureEnv {
	sharedOnce.Do(func() { shared = defaultEnv() })
	return shared
}

// ServiceStartup 起自动锁定探测。
//
// 源实现在 app ready 时就注册 powerMonitor 监听，之后每次事件才查模式与 2FA 状态；
// 这里同样「先起探测、条件判定放在事件发生时」，所以启动时第二因素还没启用也不影响。
func (s *TwoFactorService) ServiceStartup(_ context.Context, _ application.ServiceOptions) error {
	watcher := newAutolockWatcher(s.env.session, s.handleAutoLockEvent)
	if watcher.Start() {
		s.setWatcher(watcher)
	}
	return nil
}

// ServiceShutdown 停探测，避免退出阶段往已销毁的 EventManager 发事件。
func (s *TwoFactorService) ServiceShutdown() error {
	s.setWatcher(nil)
	return nil
}

func (s *TwoFactorService) setWatcher(watcher *autolockWatcher) {
	s.watcherMu.Lock()
	previous := s.watcher
	s.watcher = watcher
	s.watcherMu.Unlock()
	if previous != nil {
		previous.Stop()
	}
}

func (s *TwoFactorService) currentWatcher() *autolockWatcher {
	s.watcherMu.Lock()
	defer s.watcherMu.Unlock()
	return s.watcher
}

// defaultEmit 走 Wails 的进程级事件广播。
//
// G2 记录的口径：Wails EventManager.Emit 是广播，不是按窗口派发；
// auto-lock 的语义本来就是「所有窗口都要锁屏」，因此广播是等价的。
func defaultEmit(name string, data any) {
	app := application.Get()
	if app == nil || app.Event == nil {
		return
	}
	app.Event.Emit(name, data)
}

// defaultRelaunch 起一个新进程再退出自己，对应 app.relaunch() + app.exit(0)。
func defaultRelaunch() {
	executable, err := os.Executable()
	if err != nil {
		slog.Warn("模式切换后无法重启：取不到可执行文件路径", "err", err.Error())
		return
	}
	// #nosec G204 —— 参数是本进程自己的 argv，不做外部拼接。
	cmd := exec.Command(executable, os.Args[1:]...)
	if err := cmd.Start(); err != nil {
		slog.Warn("模式切换后无法重启：拉起新进程失败", "err", err.Error())
		return
	}
	if app := application.Get(); app != nil {
		go app.Quit()
	}
}
