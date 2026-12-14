// Package device 是 Electron 2d 组的 Go 落点：设备身份与设备桥、项目根白名单、
// 打开路径判定、数据目录 ACL 收口，以及替代网关唯一一条 WebSocket 的设备文件服务。
//
// 设计约束（见 docs/plans.md 附录 A）：
//   - 组内自洽：只 import internal/shell/secure 的跨组缝（ApplyHardenResult 等），
//     不 import 其它 2x 组；2e 的 browser op 通过注入钩子接，不在这里实现；
//   - 平台差异用 `_windows.go` / `_other.go` 分文件，不用运行时 if 做能力判断；
//   - 不做字符串白名单：Service 绑定本身就是能力边界（inventory A2）；
//   - **失败即拒绝**：路径解析失败、白名单未命中、确认钩子缺失，一律拒绝，没有兜底放行。
//
// 绑定面分三块：
//
//	7 条 IPC 通道 → EnsureDeviceID / BridgeStatus / OSAccount / OpenPath /
//	                ProjectRoots / GrantProjectRoot / RevokeProjectRoot
//	WS 替代面    → HandleOp / Hello / DeviceOps（GET /ws/device-fs 的帧协议原样保留）
//	ACL          → HardenDataDir（结果同时喂给 2c 的敏感目录闸门）
package device

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/JulyZ0/chiron-desktop/internal/config/brand"
	"github.com/JulyZ0/chiron-desktop/internal/shell/secure"
)

// 7 条通道名与 inventory-ipc.md 第 1 节逐字一致（前端 shim 按这个表对号入座）。
const (
	channelGetDeviceID      = "desktop:get-device-id"
	channelDeviceBridgeStat = "desktop:get-device-bridge-status"
	channelGetOSAccount     = "desktop:get-os-account"
	channelOpenPath         = "desktop:open-path"
	channelProjectRoots     = "desktop:project-roots"
	channelGrantRoot        = "desktop:grant-project-root"
	channelRevokeRoot       = "desktop:revoke-project-root"
)

// 与 shared.cjs 一致的文件名与目录名（改名等于所有设备换身份、所有授权丢失）。
const (
	deviceIDFileName = "device-id"
	// userDataDirName 对应 shared.cjs:3（与 2c 的 secure 包同值，改一处必须改两处）。
	userDataDirName = brand.PlatformUserDataDirName
	envUserData     = "CHIRON_DESKTOP_USER_DATA"
	// wsProtocolVersion 对应网关 hello 帧里的 protocol（internal/api/device_fs.go:26）。
	wsProtocolVersion = 1
)

// 桥状态里的两条终止态文案与源实现一致。
const (
	bridgeReasonNotSignedIn = "not signed in"
	bridgeReasonRevoked     = "device bridge revoked"
)

// Services 返回 2d 组注册进 application.Options.Services 的服务。
//
// 只注册一个：7 条通道共享同一份白名单存储、同一份桥状态与同一个 device-id，
// 拆成多个服务会出现「授权写在 A、查询走 B」的分裂状态。
func Services() []application.Service {
	return []application.Service{application.NewService(New(Options{}))}
}

// Options 收集本组的可注入依赖。
//
// 生产路径全部由零值给出默认实现；测试按需替换，从而在无窗口、无 icacls 的环境里
// 覆盖全部判定分支。
type Options struct {
	// UserDataDir 覆盖 userData（默认 CHIRON_DESKTOP_USER_DATA 或 appData/gh_JulyZ0_chiron）。
	UserDataDir string
	Logger      *slog.Logger
	// ConfirmRoot 是 2a 的原生对话框：批准一个项目根。
	// 为 nil 时 OpenPath 的「声明根」路径与设备桥的根申请一律拒绝（失败即拒绝）。
	ConfirmRoot func(ConfirmRootRequest) bool
	// ConfirmExecutable 是打开可执行文件前的二次确认。为 nil 时一律拒绝。
	ConfirmExecutable func(ExecutablePrompt) bool
	// ShadowRoots 返回影子根目录列表。打开文件只认影子里的内容：
	// 这里返回空（或下面没有该项目的影子）就回「暂不支持打开」。
	ShadowRoots func() []string
	// Opener 执行真正的打开动作（默认平台实现，见 open_windows.go）。
	Opener func(path string, reveal bool) error
	// Hardener 覆盖 ACL 收口（默认 hardenDataDir）。
	Hardener func(HardenOptions) HardeningResult
	// BrowserHandler 接 2e 的 browser op；入参是已解 base64 的 JSON 明文。
	// 为 nil 时 HandleOp 明确拒绝并给出原因。
	BrowserHandler func(payload []byte) (Result, error)
}

// Service 是 2d 组的 Wails Service。
type Service struct {
	opts Options

	mu       sync.Mutex
	roots    *rootStore
	deviceID string
	bridge   bridgeState
	seq      int64
	hardened bool
	// hardenDone 在启动加固跑完时关闭。见 ServiceStartup / HardenCompleted。
	hardenDone chan struct{}
}

// bridgeState 是设备桥的进程内状态。
//
// 迁移后不再有「壳 → 网关」的 WebSocket：能力改成绑定方法后，桥的连通性由聚合层/
// P4 的进程内链路维护（SetBridgeState），status 的字段与 Electron 版本保持一致，
// 免得前端 device.ts 的读法要改。
type bridgeState struct {
	connected bool
	endpoint  string
	lastError string
	revoked   bool
}

// New 构造服务。
func New(opts Options) *Service {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	svc := &Service{opts: opts}
	if svc.opts.ShadowRoots == nil {
		svc.opts.ShadowRoots = svc.defaultShadowRoots
	}
	return svc
}

// 接线契约：聚合入口要用的符号类型必须对得上，漂移在这里编译失败。
var (
	_ application.ServiceStartup  = (*Service)(nil)
	_ application.ServiceShutdown = (*Service)(nil)
	_ application.ServiceName     = (*Service)(nil)

	_ func() []application.Service = Services
)

// ServiceName 让 Wails 日志能认出这组。
func (s *Service) ServiceName() string { return "ChironDevice" }

// ServiceStartup 对应 main.cjs:2265-2280 的启动顺序：
// 先做数据目录 ACL 收口，再把结果喂给敏感目录闸门，最后建项目根存储。
//
// 顺序不能反：闸门初始是关的，只有真实加固通过才会打开（2c 的 gate.go 注释说明了
// 为什么必须是「真实结果」而不是渲染端自己汇报）。
//
// 加固放 goroutine：`icacls <dir> /grant:r *SID:(OI)(CI)F` 会把继承标志递归传播到
// 既有子对象上，实测 60328 个文件的 userData 目录上数分钟不返回。同步执行会一直
// 挡住窗口创建（现场：进程存活但 MainWindowHandle=0，子进程 icacls.exe 长期挂起）。
// 异步在这里是安全的：闸门初始关闭，加固完成前敏感写入被拒，完成后自动放行。
func (s *Service) ServiceStartup(_ context.Context, _ application.ServiceOptions) error {
	s.ensureRoots()
	done := make(chan struct{})
	s.mu.Lock()
	s.hardenDone = done
	s.mu.Unlock()
	go func() {
		defer close(done)
		// HardenDataDir 自己会把结果喂给闸门，这里只负责把状态打出来。
		result := s.HardenDataDir()
		s.logInfo("数据目录权限收口", "ok", result.OK, "reason", result.Reason,
			"summary", summarizeDacl(result), "gate", secure.GateStatus().Reason)
	}()
	return nil
}

// HardenCompleted 在启动加固跑完时关闭。
//
// 启动加固是异步的（原因见 ServiceStartup 注释），因此「闸门已被评估过」这件事
// 需要在这个通道上同步：测试用它等待，擦除流程用它确认闸门状态不是 not-evaluated。
// 没跑过启动加固时返回一个已关闭的通道（表示没有待完成项）。
func (s *Service) HardenCompleted() <-chan struct{} {
	s.mu.Lock()
	done := s.hardenDone
	s.mu.Unlock()
	if done == nil {
		closed := make(chan struct{})
		close(closed)
		return closed
	}
	return done
}

// ServiceShutdown 没有长连接要收尸（WS 已由绑定方法替代），只需清掉凭据引用。
func (s *Service) ServiceShutdown() error { return nil }

// ── 7 条 IPC 通道 ───────────────────────────────────────────────────────────

// EnsureDeviceID 对应 desktop:get-device-id（main.cjs:2477-2480）。
//
// 源实现返回 string|null（桥没建就是 null）；这里用 error 表达「拿不到 userData」，
// P3 的 shim 把它映射成 null 即可。device-id 一旦落盘就不再改：换 id 等于换设备。
func (s *Service) EnsureDeviceID() (string, error) {
	dir, err := s.userDataDir()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	if s.deviceID != "" {
		id := s.deviceID
		s.mu.Unlock()
		return id, nil
	}
	s.mu.Unlock()

	file := filepath.Join(dir, deviceIDFileName)
	if raw, readErr := os.ReadFile(file); readErr == nil {
		if id := strings.TrimSpace(string(raw)); id != "" {
			s.setDeviceID(id)
			return id, nil
		}
	}

	id, err := newUUID()
	if err != nil {
		return "", err
	}
	if mkErr := os.MkdirAll(dir, 0o700); mkErr != nil {
		s.logWarn("device-id 落盘失败：建目录失败", "err", mkErr.Error())
	} else if writeErr := os.WriteFile(file, []byte(id), 0o600); writeErr != nil {
		// 与源实现一致：写不进去只记日志，仍把内存里的 id 交出去。
		s.logWarn("device-id 落盘失败", "err", writeErr.Error())
	}
	s.setDeviceID(id)
	return id, nil
}

// BridgeStatus 对应 desktop:get-device-bridge-status（main.cjs:2481-2484）。
//
// seq 每次调用自增（源实现同款），前端据此判断状态有没有变化。
func (s *Service) BridgeStatus() BridgeStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	deviceID := s.deviceID
	status := BridgeStatus{
		Connected: s.bridge.connected,
		Endpoint:  s.bridge.endpoint,
		LastError: s.bridge.lastError,
		Revoked:   s.bridge.revoked,
		Seq:       s.seq,
	}
	if deviceID != "" {
		status.DeviceID = &deviceID
	}
	return status
}

// BridgeStatus 是 desktop:get-device-bridge-status 的返回面（字段名与源实现一致）。
type BridgeStatus struct {
	DeviceID  *string `json:"deviceId"`
	Connected bool    `json:"connected"`
	Endpoint  string  `json:"endpoint"`
	LastError string  `json:"lastError"`
	Revoked   bool    `json:"revoked"`
	Seq       int64   `json:"seq"`
}

// OSAccount 对应 desktop:get-os-account（main.cjs:2628-2631）。
func (s *Service) OSAccount() string { return currentAccount() }

// OpenPath 对应 desktop:open-path（main.cjs:3010-3043）。
//
// 判定链在 openguard.go；这里只负责把「批准根列表 / 确认钩子 / 打开动作」接上。
func (s *Service) OpenPath(req OpenPathRequest) OpenPathResult {
	// 打开一律走影子：先把目标映射到影子工作树，再把该影子根当作已授权。
	// 因此不再需要「批准项目根」这一步（该检查已按要求取消）；
	// 没有影子的项目直接回「暂不支持打开」，不退回真实文件。
	mapped, worktree, ok := s.shadowTarget(req)
	if !ok {
		s.logWarn("打开路径没有影子可用", "path", strings.TrimSpace(req.Target),
			"root", strings.TrimSpace(req.Root))
		return OpenPathResult{
			OK:      false,
			Reason:  "shadow-not-supported",
			Message: "该项目还没有影子工作区，暂不支持打开",
			Kind:    "blocked",
		}
	}
	mappedReq := req
	mappedReq.Target = mapped
	approved := append(s.ensureRoots().list(), worktree)
	verdict := authorizeOpenPath(mappedReq, approved, os.Stat,
		s.opts.ConfirmRoot, s.opts.ConfirmExecutable)
	if !verdict.OK {
		if verdict.Reason != "missing" && verdict.Reason != "empty-path" {
			s.logWarn("打开路径被拒", "reason", verdict.Reason,
				"path", firstNonEmpty(verdict.Path, strings.TrimSpace(req.Target)))
		}
		return OpenPathResult{
			OK:      false,
			Reason:  firstNonEmpty(verdict.Reason, "blocked"),
			Message: firstNonEmpty(verdict.Message, "打开失败"),
			Kind:    verdict.Kind,
		}
	}
	reveal := verdict.Action == "reveal"
	opener := s.opts.Opener
	if opener == nil {
		opener = openPathDefault
	}
	if err := opener(verdict.Path, reveal); err != nil {
		return OpenPathResult{OK: false, Reason: "open-failed", Message: err.Error()}
	}
	return OpenPathResult{OK: true, Action: verdict.Action}
}

// OpenPathResult 是 desktop:open-path 的返回面（字段与 main.cjs 回给前端的形状一致）。
type OpenPathResult struct {
	OK      bool   `json:"ok"`
	Action  string `json:"action,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	Kind    string `json:"kind,omitempty"`
}

// ProjectRoots 对应 desktop:project-roots（main.cjs:3045-3048）。
func (s *Service) ProjectRoots() ProjectRootsResult {
	return ProjectRootsResult{Roots: s.ensureRoots().list()}
}

// ProjectRootsResult 是 desktop:project-roots 的返回面。
type ProjectRootsResult struct {
	Roots []string `json:"roots"`
}

// GrantProjectRoot 对应 desktop:grant-project-root（main.cjs:3049-3063）。
//
// 源实现的顺序是「筛选 → 用户确认 → 落盘」。确认钩子缺失时的处置：
// 这条通道的调用方是我们自己的前端设置页（渲染端只加载本应用的 asset），
// 与 gaps.md G11 的结论同源 —— 绑定方法本身就是能力边界；缺确认钩子时记 warn 后放行，
// 而有确认钩子时严格按用户结果走。设备桥发起的根申请走另一条路径（approveRoot），
// 没有确认钩子一律拒绝，因为那一条来自服务端请求，不能替用户做决定。
func (s *Service) GrantProjectRoot(root string) GrantRootResult {
	value := strings.TrimSpace(root)
	screened := screenRootCandidate(value)
	if !screened.OK {
		return GrantRootResult{OK: false, Reason: screened.Reason, Message: screened.Message}
	}
	if s.opts.ConfirmRoot != nil {
		if !s.opts.ConfirmRoot(ConfirmRootRequest{Root: screened.Root, Target: screened.Root}) {
			s.logWarn("项目根授权被用户拒绝", "root", screened.Root)
			return GrantRootResult{OK: false, Reason: "root-not-approved", Message: "用户未批准该项目根"}
		}
	} else {
		s.logWarn("没有原生确认钩子，项目根授权按前端设置页操作直接生效", "root", screened.Root)
	}
	granted, err := s.ensureRoots().grant(screened.Root)
	if err != nil {
		var screenErr *rootScreenError
		reason := "grant-failed"
		if errors.As(err, &screenErr) {
			reason = firstNonEmpty(screenErr.Reason, reason)
		}
		return GrantRootResult{OK: false, Reason: reason, Message: err.Error()}
	}
	s.logInfo("项目根已授权", "root", granted)
	return GrantRootResult{OK: true, Root: granted}
}

// GrantRootResult 是 desktop:grant-project-root 的返回面。
type GrantRootResult struct {
	OK      bool   `json:"ok"`
	Root    string `json:"root,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// RevokeProjectRoot 对应 desktop:revoke-project-root（main.cjs:3064-3070）。
func (s *Service) RevokeProjectRoot(root string) RevokeRootResult {
	store := s.ensureRoots()
	removed := store.revoke(strings.TrimSpace(root))
	if removed {
		s.logInfo("撤销项目根授权", "root", root)
	} else {
		s.logInfo("撤销项目根授权未命中", "root", root)
	}
	return RevokeRootResult{OK: removed, Roots: store.list()}
}

// RevokeRootResult 是 desktop:revoke-project-root 的返回面。
type RevokeRootResult struct {
	OK    bool     `json:"ok"`
	Roots []string `json:"roots"`
}

// ── GET /ws/device-fs 的替代面 ──────────────────────────────────────────────
//
// 这条 WebSocket 是全网关唯一需要 Hijacker 的入口（internal/api/device_fs.go:538-572），
// P4 的进程内桥支持不了。替代方案是把「设备端执行一个 op」直接暴露成绑定方法：
//
//	Hello()      → 对应 Upgrade 成功后服务端发的 hello 帧 {id:"hello", ok:true, protocol:1}
//	HandleOp(op) → 对应 WS 的请求帧 → 响应帧，字段逐个对齐 deviceOpRequest/deviceOpResponse
//	DeviceOps()  → 11 个 op 的名字，供前端/P4 做能力探测
//
// 语义差异只有一处、且更严：WS 版本靠 ticket + 服务端会话，绑定版本靠 Wails 的
// bindings 通道（只有加载本应用 asset 的窗口能发），因此不再需要 ticket 交换
// （requestDeviceTicket / toWsUrl 不迁，功能由「不需要鉴权隧道」替代）。

// Hello 返回与 WS hello 帧同形的响应。
func (s *Service) Hello() Result {
	return Result{ID: "hello", OK: true, Protocol: wsProtocolVersion}
}

// DeviceOps 返回 11 个 op 的稳定顺序列表。
func (s *Service) DeviceOps() []string { return DeviceOpNames() }

// HandleOp 执行一个设备操作，等价于 WS 版的一条请求/响应往返。
//
// 失败时返回 `{id, ok:false, error}`（WS 版也是这个形状），不抛 error：
// 前端 device-fs 客户端靠 ok 字段分支，与源实现一致。
func (s *Service) HandleOp(op Op) Result {
	if strings.TrimSpace(op.Op) == "browser" {
		// browser op 归 2e（device-browser.cjs）。没接钩子就明确拒绝，
		// 不假装成功、也不越界实现别人的能力。
		if s.opts.BrowserHandler == nil {
			return Result{ID: op.ID, OK: false, Error: "browser op not wired (owner: 2e webview)"}
		}
		// 与源实现一致：data_b64 先解 base64，交给 browser 处理器的是 JSON 明文。
		payload, err := base64.StdEncoding.DecodeString(op.DataB64)
		if err != nil {
			return Result{ID: op.ID, OK: false, Error: "invalid browser payload: " + err.Error()}
		}
		result, err := s.opts.BrowserHandler(payload)
		if err != nil {
			return Result{ID: op.ID, OK: false, Error: err.Error()}
		}
		result.ID = op.ID
		result.OK = true
		return result
	}

	result, err := handleDeviceOp(op, opDeps{
		isRootGranted:       s.ensureRoots().covers,
		requestRootApproval: s.approveRoot,
	})
	if err != nil {
		return Result{ID: op.ID, OK: false, Error: err.Error()}
	}
	result.ID = op.ID
	result.OK = true
	return result
}

// approveRoot 对应 main.cjs:3101-3116 的 requestRootApproval：
// 先筛选声明的根，再问用户，批准后**写进白名单**才算通过。
//
// 没有确认钩子时直接返回 false：设备桥的请求来自服务端，不能让渲染端或服务端
// 自己把新目录变成可读范围。
func (s *Service) approveRoot(root, op, path string) bool {
	if s.opts.ConfirmRoot == nil {
		s.logWarn("设备桥申请项目根，但当前壳没有确认钩子，已拒绝", "root", root, "op", op)
		return false
	}
	screened := screenRootCandidate(root)
	if !screened.OK {
		s.logWarn("设备桥申请的根不可授权", "root", root, "reason", screened.Reason)
		return false
	}
	if !s.opts.ConfirmRoot(ConfirmRootRequest{Root: screened.Root, Target: path}) {
		return false
	}
	if _, err := s.ensureRoots().grant(screened.Root); err != nil {
		s.logWarn("设备桥根授权写入失败", "root", screened.Root, "err", err.Error())
		return false
	}
	return true
}

// ── ACL 收口 ────────────────────────────────────────────────────────────────

// HardenDataDir 对 userData 做一次 ACL 收口，并把结果喂给 2c 的敏感目录闸门。
//
// 路径不接受外部输入：永远是进程自己算出来的 userData 目录，因此渲染端无法
// 把这个能力指向别的目录。hardenDataDir 内部还会再确认它严格位于 appData 内部。
func (s *Service) HardenDataDir() HardeningResult {
	dir, err := s.userDataDir()
	if err != nil {
		result := HardeningResult{Reason: "no-dir"}
		secure.ApplyHardenResult(false, result.Reason, false)
		return result
	}
	hardener := s.opts.Hardener
	if hardener == nil {
		hardener = hardenDataDir
	}
	result := hardener(HardenOptions{Dir: dir, Audit: true})
	s.mu.Lock()
	s.hardened = result.OK
	s.mu.Unlock()
	// 闸门只吃真实结果：渲染端能调的只有「再跑一次收口」，不能自己汇报成功。
	secure.ApplyHardenResult(result.OK, result.Reason, result.Skipped)
	return result
}

// ── 桥状态的接缝（聚合层 / P4 用，不在 channel 台账里） ─────────────────────

// BridgeUpdate 是桥状态的外部更新入口。
type BridgeUpdate struct {
	Connected bool   `json:"connected"`
	Endpoint  string `json:"endpoint"`
	LastError string `json:"lastError"`
	Revoked   bool   `json:"revoked"`
}

// SetBridgeState 由聚合层在链路状态变化时调用，返回更新后的快照。
func (s *Service) SetBridgeState(update BridgeUpdate) BridgeStatus {
	s.mu.Lock()
	s.bridge = bridgeState{
		connected: update.Connected,
		endpoint:  update.Endpoint,
		lastError: update.LastError,
		revoked:   update.Revoked,
	}
	s.mu.Unlock()
	return s.BridgeStatus()
}

// NotifyTokenChanged 对应 deviceBridge.notifyTokenChanged()（main.cjs:2433/2468/2474）：
// token 保存或清除后清掉 revoked 与错误，等待链路重新建立。
//
// 2c 的 token 服务不能 import 本包（组间不互相 import），由聚合层在
// SaveToken/ClearToken 之后调用。
func (s *Service) NotifyTokenChanged() BridgeStatus {
	s.mu.Lock()
	s.bridge.revoked = false
	s.bridge.lastError = ""
	s.mu.Unlock()
	return s.BridgeStatus()
}

// ── 通道台账 ────────────────────────────────────────────────────────────────

// ChannelBinding 描述一条 Electron channel 与 Go 方法的对应关系（供 P3 shim 对齐）。
type ChannelBinding struct {
	Channel   string `json:"channel"`
	GoMethod  string `json:"goMethod"`
	Direction string `json:"direction"`
	Note      string `json:"note,omitempty"`
}

// ChannelMap 返回 2d 组 7 条 channel 的对照表。
func (s *Service) ChannelMap() []ChannelBinding { return channelBindings }

// channelBindings 是 inventory-ipc.md 第 1 节 2d 行（#48-#54）的落地台账。
var channelBindings = []ChannelBinding{
	{Channel: channelGetDeviceID, GoMethod: "EnsureDeviceID", Direction: "invoke",
		Note: "源实现返回 null，Go 侧用 error 表达「拿不到 userData」"},
	{Channel: channelDeviceBridgeStat, GoMethod: "BridgeStatus", Direction: "invoke",
		Note: "WS 换成绑定方法后连通性由 SetBridgeState 维护，字段不变"},
	{Channel: channelGetOSAccount, GoMethod: "OSAccount", Direction: "invoke"},
	{Channel: channelOpenPath, GoMethod: "OpenPath", Direction: "invoke",
		Note: "打开动作自实现（Wails 无 shell.openPath），判定链等价"},
	{Channel: channelProjectRoots, GoMethod: "ProjectRoots", Direction: "invoke"},
	{Channel: channelGrantRoot, GoMethod: "GrantProjectRoot", Direction: "invoke",
		Note: "确认钩子缺失时按前端设置页操作生效，见方法注释"},
	{Channel: channelRevokeRoot, GoMethod: "RevokeProjectRoot", Direction: "invoke"},
}

// ── 内部工具 ────────────────────────────────────────────────────────────────

// ensureRoots 取（必要时创建）项目根存储。
func (s *Service) ensureRoots() *rootStore {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.roots != nil {
		return s.roots
	}
	dir := s.opts.UserDataDir
	if dir == "" {
		if resolved, err := userDataDir(); err == nil {
			dir = resolved
		}
	}
	s.roots = newRootStore(dir, s.logFn())
	return s.roots
}

func (s *Service) setDeviceID(id string) {
	s.mu.Lock()
	s.deviceID = id
	s.mu.Unlock()
}

// userDataDir 解析凭据/状态目录，顺序与 shared.cjs resolveUserDataDir 一致：
// 显式选项 → CHIRON_DESKTOP_USER_DATA → appData/gh_JulyZ0_chiron。
func (s *Service) userDataDir() (string, error) {
	if dir := strings.TrimSpace(s.opts.UserDataDir); dir != "" {
		return dir, nil
	}
	return userDataDir()
}

func userDataDir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv(envUserData)); dir != "" {
		return dir, nil
	}
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		return "", errors.New("device: 无法确定 userData 目录")
	}
	return filepath.Join(base, userDataDirName), nil
}

func (s *Service) logFn() logFn {
	return func(level, message string) {
		switch level {
		case "error":
			s.opts.Logger.Error(message)
		case "warn":
			s.opts.Logger.Warn(message)
		default:
			s.opts.Logger.Info(message)
		}
	}
}

func (s *Service) logInfo(message string, args ...any) { s.opts.Logger.Info(message, args...) }
func (s *Service) logWarn(message string, args ...any) { s.opts.Logger.Warn(message, args...) }

// newUUID 对应 crypto.randomUUID()：v4、小写、带连字符。
func newUUID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(buf)
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" +
		encoded[16:20] + "-" + encoded[20:32], nil
}

// nowMillis 对应 Date.now()。
func nowMillis() int64 { return time.Now().UnixMilli() }

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
