package bridge

// registry_test.go：映射表的规模、悬空检测、与各组 ChannelMap() 的一致性、
// 以及对 preload 暴露面的覆盖。测试是白盒（同包），故意改坏条目走 buildWith。

import (
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/JulyZ0/chiron-desktop/internal/shell/api"
	"github.com/JulyZ0/chiron-desktop/internal/shell/device"
	"github.com/JulyZ0/chiron-desktop/internal/shell/ops"
	"github.com/JulyZ0/chiron-desktop/internal/shell/secure"
	"github.com/JulyZ0/chiron-desktop/internal/shell/stack"
	"github.com/JulyZ0/chiron-desktop/internal/shell/webview"
	"github.com/JulyZ0/chiron-desktop/internal/shell/window"
)

// services 复刻 cmd/chiron-desktop/main.go 的注册面（14 个服务，零值即可）。
func services() []application.Service {
	return []application.Service{
		application.NewService(&api.Probe{}),
		application.NewService(window.New()),
		application.NewService(&stack.Service{}),
		application.NewService(secure.NewTokenService(nil)),
		application.NewService(secure.NewModelConfigService(nil)),
		application.NewService(secure.NewTwoFactorService(nil)),
		application.NewService(secure.NewHelloService(nil)),
		application.NewService(secure.NewModeService(nil)),
		application.NewService(device.New(device.Options{})),
		application.NewService(webview.New()),
		application.NewService(&ops.UpdateService{}),
		application.NewService(&ops.DiagService{}),
		application.NewService(&ops.ConfigService{}),
		application.NewService(&ops.MaintenanceService{}),
	}
}

func mustRegistry(t *testing.T) *Registry {
	t.Helper()
	registry, err := New(services())
	if err != nil {
		t.Fatalf("registry 构建失败：%v", err)
	}
	return registry
}

func TestRegistryCoversAllChannels(t *testing.T) {
	registry := mustRegistry(t)
	if got := registry.Len(); got != 69 {
		t.Fatalf("通道条数 = %d，应为 69（inventory-ipc.md 第 1 节）", got)
	}

	var invoke, event int
	var events []string
	paths := map[string]bool{}
	for _, entry := range registry.Entries() {
		paths[entry.Path] = true
		switch entry.Dir {
		case Invoke:
			invoke++
			if entry.Method == "" || entry.Service == "" {
				t.Errorf("%s 没有解析出目标方法", entry.Channel)
			}
			if registry.FQN(entry.Channel) == "" {
				t.Errorf("%s 没有解析出 FQN", entry.Channel)
			}
		case Event:
			event++
			events = append(events, entry.Channel)
			if registry.FQN(entry.Channel) != "" {
				t.Errorf("%s 是事件，不该有绑定方法", entry.Channel)
			}
		default:
			t.Errorf("%s 的方向未知：%q", entry.Channel, entry.Dir)
		}
	}
	if invoke != 62 || event != 7 {
		t.Fatalf("invoke/event = %d/%d，应为 62/7", invoke, event)
	}
	// 事件名就是通道名，且这 7 条与 Go 侧 Emit 的名字逐字相同
	// （window 的 4 条由组台账核，stack 的 2 条由 eventProblems 核）。
	wantEvents := []string{
		channelWindowState, channelQuickAsk, channelQuickAskText, channelQuickAskReset,
		channelRuntimeStage, channelEngineCrash, channelAutoLock,
	}
	if !reflect.DeepEqual(sorted(events), sorted(wantEvents)) {
		t.Fatalf("事件通道 = %v，应为 %v", sorted(events), sorted(wantEvents))
	}
	if len(paths) != 69 {
		t.Fatalf("JS 方法路径去重后 = %d，应为 69（每条通道一个方法面）", len(paths))
	}
}

func TestRegistryDetectsDanglingMethod(t *testing.T) {
	// 选一条不由组台账掌管的通道（2c），否则会先撞上「与组台账不一致」。
	list := entries()
	entry := findEntry(t, list, channelGetToken)
	entry.Method = "NoSuchMethod"
	if _, err := buildWith(list, registeredTypes(t)); err == nil {
		t.Fatal("方法名悬空时应失败")
	} else if !strings.Contains(err.Error(), "悬空") {
		t.Fatalf("错误信息应指出悬空，实际：%v", err)
	}
}

func TestRegistryDetectsInternalMethod(t *testing.T) {
	list := entries()
	entry := findEntry(t, list, channelGetToken)
	entry.Method = "ServiceStartup"
	if _, err := buildWith(list, registeredTypes(t)); err == nil {
		t.Fatal("internalServiceMethods 里的名字不该能当绑定目标")
	}
}

func TestRegistryDetectsGroupDrift(t *testing.T) {
	// 组台账说 #2 是 ToggleMaximize，这里故意写成 Minimize：两边不一致要报错，
	// 而不是悄悄按其中一边走。
	list := entries()
	list[1].Method = "Minimize"
	err := errFrom(list, registeredTypes(t))
	if err == nil || !strings.Contains(err.Error(), "与组台账不一致") {
		t.Fatalf("应报组台账不一致，实际：%v", err)
	}
}

func TestRegistryDetectsChannelMissingFromBridge(t *testing.T) {
	// 少接一条 2a 的通道：反向检查必须发现。
	list := entries()[1:]
	err := errFrom(list, registeredTypes(t))
	if err == nil || !strings.Contains(err.Error(), "bridge 没接的通道") {
		t.Fatalf("应报漏接通道，实际：%v", err)
	}
}

func TestRegistryDetectsUnregisteredService(t *testing.T) {
	registered := registeredTypes(t)
	delete(registered, reflect.TypeOf(window.New()))
	err := errFrom(entries(), registered)
	if err == nil || !strings.Contains(err.Error(), "没有被注册") {
		t.Fatalf("服务未注册时应失败，实际：%v", err)
	}
}

func TestRegistryDetectsDuplicatePath(t *testing.T) {
	list := entries()
	list[1].Path = list[0].Path
	err := errFrom(list, registeredTypes(t))
	if err == nil || !strings.Contains(err.Error(), "JS 方法路径重复") {
		t.Fatalf("重复的 JS 路径应失败，实际：%v", err)
	}
}

// TestFQNMatchesWailsBindingNames 钉住 FQN 的拼法。
func TestFQNMatchesWailsBindingNames(t *testing.T) {
	registry := mustRegistry(t)
	// 期望值抄自 `wails3 generate bindings -names ./cmd/chiron-desktop` 的实际产物。
	cases := map[string]string{
		channelWindowMinimize: "github.com/JulyZ0/chiron-desktop/internal/shell/window.Service.Minimize",
		channelGetToken:       "github.com/JulyZ0/chiron-desktop/internal/shell/secure.TokenService.GetToken",
		channelUpdateStatus:   "github.com/JulyZ0/chiron-desktop/internal/shell/ops.UpdateService.UpdateStatus",
		channelOpenPath:       "github.com/JulyZ0/chiron-desktop/internal/shell/device.Service.OpenPath",
	}
	for channel, want := range cases {
		if got := registry.FQN(channel); got != want {
			t.Errorf("%s 的 FQN = %q，应为 %q", channel, got, want)
		}
	}
}

// TestProbePingResolves 是「绑定表里真有这个方法」的正向证据：FQN 与生成器一致，
// 且反射调用返回 P1 探针的固定值。
func TestProbePingResolves(t *testing.T) {
	const want = "github.com/JulyZ0/chiron-desktop/internal/shell/api.Probe.Ping"
	resolved, err := Resolve("api.Probe.Ping")
	if err != nil {
		t.Fatalf("Resolve 失败：%v", err)
	}
	if resolved.FQN != want {
		t.Fatalf("FQN = %q，应为 %q", resolved.FQN, want)
	}
	if resolved.Arity != 0 {
		t.Fatalf("Ping 的参数个数 = %d，应为 0", resolved.Arity)
	}
	out := reflect.ValueOf(&api.Probe{}).MethodByName("Ping").Call(nil)
	if len(out) != 1 || out[0].String() != "pong" {
		t.Fatalf("Probe.Ping 返回 %v，应为 pong", out)
	}
}

// TestPreloadSurfaceCovered 把「registry 的方法面 == preload 暴露的方法面」钉死。
//
// P5 会删掉 frontend-vue/electron/，所以文件不在时跳过 —— 那时这份对照已经完成任务。
func TestPreloadSurfaceCovered(t *testing.T) {
	const mainPreload = "../../../frontend-vue/electron/preload.cjs"
	const quickAskPreload = "../../../frontend-vue/electron/quick-ask-preload.cjs"
	sources := map[string]string{}
	for _, file := range []string{mainPreload, quickAskPreload} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Skipf("preload 不在了（P5 之后正常）：%v", err)
		}
		sources[file] = string(data)
	}

	// inventory-ipc.md 异常 A1：desktop:reset-two-factor 从未被任何 preload 暴露。
	const noPreloadSurface = channelResetTwoFactor

	registry := mustRegistry(t)
	var checked int
	for _, entry := range registry.Entries() {
		name := entry.Path
		if idx := strings.LastIndexByte(name, '.'); idx >= 0 {
			name = name[idx+1:]
		}
		found := false
		for _, source := range sources {
			if strings.Contains(source, name+":") {
				found = true
				break
			}
		}
		switch {
		case found:
			checked++
		case entry.Channel == noPreloadSurface:
		default:
			t.Errorf("%s 的方法 %q 在 preload 里找不到对应暴露（前端零改动会断）", entry.Channel, name)
		}
	}
	if checked < 60 {
		t.Fatalf("只匹配到 %d 个 preload 方法，明显偏少", checked)
	}
	t.Logf("registry 的 69 个方法里有 %d 个在 preload 源码里逐一命中", checked)
}

// findEntry 返回 list 里指定通道的副本指针（改它不影响 entries() 的原始返回值）。
func findEntry(t *testing.T, list []Entry, channel string) *Entry {
	t.Helper()
	for i := range list {
		if list[i].Channel == channel {
			return &list[i]
		}
	}
	t.Fatalf("表里没有通道 %s", channel)
	return nil
}

// errFrom 是「用坏的条目 + 指定注册面跑一遍 buildWith」的简写。
func errFrom(list []Entry, registered map[reflect.Type]bool) error {
	_, err := buildWith(list, registered)
	return err
}

// sorted 返回排好序的副本，用于集合比较。
func sorted(values []string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}

func registeredTypes(t *testing.T) map[reflect.Type]bool {
	t.Helper()
	out := map[reflect.Type]bool{}
	for _, service := range services() {
		out[reflect.TypeOf(service.Instance())] = true
	}
	return out
}
