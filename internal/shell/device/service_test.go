package device

// service_test.go 覆盖绑定面：7 条 IPC 通道、WS 替代方法（HandleOp/Hello/DeviceOps）、
// 通道台账的完整性，以及 ACL 结果 → 2c 敏感目录闸门的跨组缝。

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/JulyZ0/chiron-desktop/internal/isolation"
	"github.com/JulyZ0/chiron-desktop/internal/shell/secure"
)

func newTestService(t *testing.T, opts Options) *Service {
	t.Helper()
	if opts.UserDataDir == "" {
		opts.UserDataDir = t.TempDir()
	}
	return New(opts)
}

// desktop:get-device-id：首次生成、落盘 0600、再次调用幂等。
func TestEnsureDeviceID(t *testing.T) {
	dir := t.TempDir()
	svc := newTestService(t, Options{UserDataDir: dir})

	first, err := svc.EnsureDeviceID()
	if err != nil {
		t.Fatalf("EnsureDeviceID: %v", err)
	}
	if len(first) != 36 || strings.Count(first, "-") != 4 {
		t.Fatalf("device-id 形状不对：%q", first)
	}
	raw, err := os.ReadFile(filepath.Join(dir, deviceIDFileName))
	if err != nil {
		t.Fatalf("device-id 没有落盘：%v", err)
	}
	if strings.TrimSpace(string(raw)) != first {
		t.Fatalf("落盘内容 %q 与返回值 %q 不一致", raw, first)
	}
	second, err := svc.EnsureDeviceID()
	if err != nil || second != first {
		t.Fatalf("重复调用必须返回同一个 id：%q vs %q err=%v", second, first, err)
	}

	// 新实例（模拟重启）必须读到同一个 id，而不是生成新的。
	reopened := newTestService(t, Options{UserDataDir: dir})
	again, err := reopened.EnsureDeviceID()
	if err != nil || again != first {
		t.Fatalf("重启后 device-id 漂移：%q vs %q", again, first)
	}
}

// desktop:get-device-bridge-status：seq 自增、deviceId 在拿到之前是 null。
func TestBridgeStatus(t *testing.T) {
	svc := newTestService(t, Options{})

	first := svc.BridgeStatus()
	if first.DeviceID != nil {
		t.Fatalf("未取 device-id 时应当是 null，得到 %v", *first.DeviceID)
	}
	if first.Connected || first.Revoked || first.LastError != "" || first.Endpoint != "" {
		t.Fatalf("初始状态不对：%+v", first)
	}
	second := svc.BridgeStatus()
	if second.Seq != first.Seq+1 {
		t.Fatalf("seq 必须自增：%d → %d", first.Seq, second.Seq)
	}

	id, err := svc.EnsureDeviceID()
	if err != nil {
		t.Fatal(err)
	}
	if status := svc.BridgeStatus(); status.DeviceID == nil || *status.DeviceID != id {
		t.Fatalf("拿到 id 之后应当回填：%+v", status)
	}

	up := svc.SetBridgeState(BridgeUpdate{Connected: true, Endpoint: "http://127.0.0.1:8080"})
	if !up.Connected || up.Endpoint == "" {
		t.Fatalf("SetBridgeState 未生效：%+v", up)
	}
	// 撤销态只能由令牌变更清掉（对应 notifyTokenChanged）。
	svc.SetBridgeState(BridgeUpdate{Connected: false, Revoked: true, LastError: bridgeReasonRevoked})
	reset := svc.NotifyTokenChanged()
	if reset.Revoked || reset.LastError != "" {
		t.Fatalf("NotifyTokenChanged 必须清掉撤销态：%+v", reset)
	}
}

// desktop:get-os-account。
func TestOSAccount(t *testing.T) {
	svc := newTestService(t, Options{})
	if got, want := svc.OSAccount(), currentAccount(); got != want {
		t.Fatalf("OSAccount()=%q，期望 %q", got, want)
	}
}

// desktop:project-roots / grant / revoke 三连。
func TestProjectRootsChannels(t *testing.T) {
	svc := newTestService(t, Options{})
	root := t.TempDir()

	if got := svc.ProjectRoots(); len(got.Roots) != 0 {
		t.Fatalf("初始应为空：%v", got.Roots)
	}
	if got := svc.GrantProjectRoot("relative/path"); got.OK || got.Reason != "root-not-absolute" {
		t.Fatalf("相对路径必须拒绝：%+v", got)
	}
	granted := svc.GrantProjectRoot(root)
	if !granted.OK || compareKey(granted.Root) != compareKey(canonicalizeDir(root)) {
		t.Fatalf("授权失败：%+v", granted)
	}
	if got := svc.ProjectRoots(); len(got.Roots) != 1 {
		t.Fatalf("授权后应当有 1 条：%v", got.Roots)
	}
	// 重复授权不新增。
	if again := svc.GrantProjectRoot(root); !again.OK {
		t.Fatalf("重复授权应当成功：%+v", again)
	}
	if got := svc.ProjectRoots(); len(got.Roots) != 1 {
		t.Fatalf("重复授权后仍应只有 1 条：%v", got.Roots)
	}
	if missing := svc.GrantProjectRoot(filepath.Join(t.TempDir(), "nope")); missing.OK || missing.Reason != "root-missing" {
		t.Fatalf("不存在的目录必须拒绝：%+v", missing)
	}

	revoked := svc.RevokeProjectRoot(root)
	if !revoked.OK || len(revoked.Roots) != 0 {
		t.Fatalf("撤销失败：%+v", revoked)
	}
	if again := svc.RevokeProjectRoot(root); again.OK {
		t.Fatalf("重复撤销应当返回 ok=false：%+v", again)
	}
}

// 有确认钩子时必须尊重用户拒绝（对应 confirmProjectRootApproval）。
func TestGrantProjectRootHonoursConfirmation(t *testing.T) {
	svc := newTestService(t, Options{ConfirmRoot: func(ConfirmRootRequest) bool { return false }})
	got := svc.GrantProjectRoot(t.TempDir())
	if got.OK || got.Reason != "root-not-approved" {
		t.Fatalf("用户拒绝时不能授权：%+v", got)
	}
}

// desktop:open-path：一律打开影子里的内容；没有影子就明确说不支持。
//
// 项目根审批已被取消（用户明确要求）：这里刻意**不**调用 GrantProjectRoot，
// 仍然必须能打开——只要该项目有影子工作树。
func TestOpenPathChannel(t *testing.T) {
	var opened []string
	var revealed []string
	shadowRoot := t.TempDir()
	svc := newTestService(t, Options{
		UserDataDir: t.TempDir(),
		ShadowRoots: func() []string { return []string{shadowRoot} },
		Opener: func(path string, reveal bool) error {
			if reveal {
				revealed = append(revealed, path)
			} else {
				opened = append(opened, path)
			}
			return nil
		},
		ConfirmExecutable: func(ExecutablePrompt) bool { return true },
	})

	root := t.TempDir()
	doc := filepath.Join(root, "note.md")
	if err := os.WriteFile(doc, []byte("真实根里是旧内容"), 0o600); err != nil {
		t.Fatal(err)
	}
	worktree := isolation.ShadowWorktree(shadowRoot, root)
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	shadowDoc := filepath.Join(worktree, "note.md")
	if err := os.WriteFile(shadowDoc, []byte("影子里的内容"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := svc.OpenPath(OpenPathRequest{Target: doc, Root: root}); !got.OK || got.Action != "open" {
		t.Fatalf("有影子时应当打开：%+v", got)
	}
	if len(opened) != 1 || compareKey(opened[0]) != compareKey(canonicalizeDir(shadowDoc)) {
		t.Fatalf("opener 应收到影子路径 %q，实际 %v", shadowDoc, opened)
	}
	if got := svc.OpenPath(OpenPathRequest{Target: doc, Root: root, Reveal: true}); !got.OK || got.Action != "reveal" {
		t.Fatalf("reveal 应当直通：%+v", got)
	}
	if len(revealed) != 1 {
		t.Fatalf("revealed=%v", revealed)
	}

	// 没有影子的项目：明确不支持，且绝不退回去打开真实文件。
	noShadow := newTestService(t, Options{
		UserDataDir: t.TempDir(),
		ShadowRoots: func() []string { return []string{t.TempDir()} },
		Opener:      func(string, bool) error { opened = append(opened, "LEAK"); return nil },
	})
	if got := noShadow.OpenPath(OpenPathRequest{Target: doc, Root: root}); got.OK || got.Reason != "shadow-not-supported" {
		t.Fatalf("无影子时必须拒绝：%+v", got)
	}
	if len(opened) != 1 {
		t.Fatalf("无影子时不该调用 opener：%v", opened)
	}

	// 声明根之外的路径同样不成立（映射不出影子内的相对路径）。
	if got := noShadow.OpenPath(OpenPathRequest{Target: doc}); got.OK {
		t.Fatalf("没有声明根不该打开：%+v", got)
	}

	// opener 失败要转成 open-failed。
	failing := newTestService(t, Options{
		UserDataDir: t.TempDir(),
		ShadowRoots: func() []string { return []string{shadowRoot} },
		Opener:      func(string, bool) error { return os.ErrPermission },
	})
	if got := failing.OpenPath(OpenPathRequest{Target: doc, Root: root}); got.OK || got.Reason != "open-failed" {
		t.Fatalf("得到 %+v", got)
	}
}

// WS 替代面：hello / op 列表 / 帧往返 / 失败形状 / browser op 归属。
func TestHandleOpReplacesWebSocket(t *testing.T) {
	svc := newTestService(t, Options{})

	hello := svc.Hello()
	if !hello.OK || hello.ID != "hello" || hello.Protocol != wsProtocolVersion {
		t.Fatalf("hello 帧与 WS 版不一致：%+v", hello)
	}

	ops := svc.DeviceOps()
	if len(ops) != deviceOpsCount {
		t.Fatalf("op 数量=%d，期望 %d：%v", len(ops), deviceOpsCount, ops)
	}
	for i := 1; i < len(ops); i++ {
		if ops[i-1] >= ops[i] {
			t.Fatalf("op 列表必须稳定排序：%v", ops)
		}
	}

	// 未知 op：形状是 {id, ok:false, error}，不抛异常。
	unknown := svc.HandleOp(Op{ID: "7", Op: "format"})
	if unknown.OK || unknown.ID != "7" || !strings.Contains(unknown.Error, "unsupported op") {
		t.Fatalf("得到 %+v", unknown)
	}

	// browser op 归 2e：没接钩子就明确拒绝。
	if got := svc.HandleOp(Op{ID: "8", Op: "browser", DataB64: "e30="}); got.OK ||
		!strings.Contains(got.Error, "2e") {
		t.Fatalf("browser op 未接线时必须明确拒绝：%+v", got)
	}
	// 接了钩子就转发（入参是解过 base64 的 JSON 明文），并回填请求 id。
	wired := newTestService(t, Options{
		BrowserHandler: func(payload []byte) (Result, error) {
			if string(payload) != "{}" {
				t.Errorf("钩子收到 %q，期望 {}（base64 已解码）", payload)
			}
			return Result{Entries: []Entry{{Name: "page"}}}, nil
		},
	})
	if got := wired.HandleOp(Op{ID: "9", Op: "browser", DataB64: "e30="}); !got.OK || got.ID != "9" {
		t.Fatalf("得到 %+v", got)
	}

	// 未授权的根：拒绝（与 device-fs.cjs ensureRootApproved 一致）。
	root := t.TempDir()
	denied := svc.HandleOp(Op{ID: "10", Op: "list", Root: root, Path: root})
	if denied.OK || denied.Error != "root not granted" {
		t.Fatalf("得到 %+v", denied)
	}
	// 授权之后同一请求应当成功，且 id 回填、ok=true。
	if got := svc.GrantProjectRoot(root); !got.OK {
		t.Fatal(got.Message)
	}
	ok := svc.HandleOp(Op{ID: "11", Op: "list", Root: root, Path: root})
	if !ok.OK || ok.ID != "11" {
		t.Fatalf("得到 %+v", ok)
	}

	// 越界路径必须拒绝并带上原因。
	if got := svc.HandleOp(Op{Op: "stat", Root: root, Path: filepath.Join(root, "..", "x")}); got.OK ||
		got.Error != "path outside project root" {
		t.Fatalf("越界必须拒绝：%+v", got)
	}
}

// 设备桥发起的根申请：没有确认钩子一律拒绝；有钩子且批准则落盘并放行。
func TestHandleOpRootApproval(t *testing.T) {
	root := t.TempDir()
	noHook := newTestService(t, Options{})
	if got := noHook.HandleOp(Op{Op: "list", Root: root, Path: root}); got.OK {
		t.Fatal("没有确认钩子时设备桥不得自授权")
	}

	asked := 0
	withHook := newTestService(t, Options{ConfirmRoot: func(ConfirmRootRequest) bool {
		asked++
		return true
	}})
	if got := withHook.HandleOp(Op{Op: "list", Root: root, Path: root}); !got.OK {
		t.Fatalf("批准后应当放行：%+v", got)
	}
	if asked != 1 {
		t.Fatalf("应当询问一次，实际 %d", asked)
	}
	if roots := withHook.ProjectRoots().Roots; len(roots) != 1 {
		t.Fatalf("批准后必须落盘到白名单：%v", roots)
	}
}

// ACL 结果喂给 2c 的闸门：这是本组唯一一条跨组缝，必须真的生效。
func TestServiceStartupFeedsSensitiveGate(t *testing.T) {
	failing := newTestService(t, Options{
		Hardener: func(HardenOptions) HardeningResult {
			return HardeningResult{Reason: "outside-allowed-root"}
		},
	})
	if err := failing.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	<-failing.HardenCompleted()
	closed := secure.GateStatus()
	if closed.Allowed || closed.Reason != "outside-allowed-root" {
		t.Fatalf("加固失败时闸门必须关闭：%+v", closed)
	}

	passing := newTestService(t, Options{
		Hardener: func(opts HardenOptions) HardeningResult {
			if !opts.Audit {
				t.Error("启动时的收口必须带 audit:true（与 main.cjs:2268 一致）")
			}
			if filepath.Base(opts.Dir) == "" {
				t.Error("收口目录不能为空")
			}
			return HardeningResult{OK: true, DACL: &DACLSummary{Entries: []DACLEntry{{Principal: "x"}}}}
		},
	})
	if err := passing.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	<-passing.HardenCompleted()
	opened := secure.GateStatus()
	if !opened.Allowed {
		t.Fatalf("加固通过时闸门必须打开：%+v", opened)
	}
}

// 通道台账：7 条 channel 逐条对应到真实存在的导出方法（P3 的 shim 按表对齐）。
func TestChannelMapIsExecutable(t *testing.T) {
	svc := newTestService(t, Options{})
	table := svc.ChannelMap()
	if len(table) != 7 {
		t.Fatalf("2d 应当有 7 条 channel，实际 %d", len(table))
	}
	want := map[string]bool{
		channelGetDeviceID: true, channelDeviceBridgeStat: true, channelGetOSAccount: true,
		channelOpenPath: true, channelProjectRoots: true, channelGrantRoot: true, channelRevokeRoot: true,
	}
	serviceType := reflect.TypeOf(svc)
	for _, entry := range table {
		if !want[entry.Channel] {
			t.Errorf("不认识的 channel：%s", entry.Channel)
		}
		delete(want, entry.Channel)
		if entry.Direction != "invoke" {
			t.Errorf("%s 的 direction=%q，2d 没有 M→R 通道", entry.Channel, entry.Direction)
		}
		if _, ok := serviceType.MethodByName(entry.GoMethod); !ok {
			t.Errorf("%s 映射到不存在的方法 %s", entry.Channel, entry.GoMethod)
		}
	}
	if len(want) != 0 {
		t.Fatalf("台账缺条目：%v", want)
	}
}

// 绑定面落地：服务能被 Wails 的绑定表接住，方法名按 FQN 可解析（P4/P3 的实际调用路径）。
func TestServiceBindsIntoWailsBindings(t *testing.T) {
	application.New(application.Options{
		Name:     "chiron-device-test",
		Services: Services(),
	})
	bindings := application.NewBindings(nil, nil)
	if err := bindings.Add(application.NewService(New(Options{UserDataDir: t.TempDir()}))); err != nil {
		t.Fatalf("Add: %v", err)
	}

	const pkgPath = "github.com/JulyZ0/chiron-desktop/internal/shell/device"
	for _, method := range []string{
		"EnsureDeviceID", "BridgeStatus", "OSAccount", "OpenPath",
		"ProjectRoots", "GrantProjectRoot", "RevokeProjectRoot",
		"HandleOp", "Hello", "DeviceOps", "HardenDataDir",
	} {
		fqn := pkgPath + ".Service." + method
		if got := bindings.Get(&application.CallOptions{MethodName: fqn}); got == nil {
			t.Fatalf("绑定表里没有 %s", fqn)
		}
	}
}
