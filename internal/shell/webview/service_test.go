package webview

// Service 与接线契约的测试：6 条 channel、无宿主时的降级返回值、scaleFor、EngineEnv。

import (
	"strings"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestServicesRegistersExactlyOne(t *testing.T) {
	services := Services()
	if len(services) != 1 {
		t.Fatalf("Services() 返回 %d 个, want 1", len(services))
	}
	instance, ok := services[0].Instance().(*Service)
	if !ok {
		t.Fatalf("Service 实例类型不对: %T", services[0].Instance())
	}
	if instance != defaultService {
		t.Fatal("Services() 必须返回包级单例，否则 WireOptions 会接错实例")
	}
	if defaultService.ServiceName() != "ChironBrowserView" {
		t.Fatalf("ServiceName = %q", defaultService.ServiceName())
	}
}

func TestChannelMapCoversInventory(t *testing.T) {
	channelMap := New().ChannelMap()
	want := []string{
		"desktop:browser-view-attach",
		"desktop:browser-view-set-bounds",
		"desktop:browser-view-set-visible",
		"desktop:browser-view-network-policy",
		"desktop:browser-view-detach",
		"desktop:browser-view-status",
	}
	if len(channelMap) != len(want) {
		t.Fatalf("台账 %d 条, want %d", len(channelMap), len(want))
	}
	for index, channel := range want {
		if channelMap[index].Channel != channel {
			t.Errorf("第 %d 条 = %q, want %q", index, channelMap[index].Channel, channel)
		}
		if channelMap[index].GoMethod == "" {
			t.Errorf("第 %d 条缺 GoMethod", index)
		}
	}
}

func TestServiceDegradesWithoutHost(t *testing.T) {
	service := New()
	if status := service.BrowserViewStatus(); status.Attached || status.WebContentsID != 0 || status.URL != "" {
		t.Fatalf("没有 host 时 Status 应为零值: %+v", status)
	}
	if service.BrowserViewSetBounds(Rect{Width: 1, Height: 1}) {
		t.Fatal("没有 host 时 SetBounds 必须返回 false")
	}
	if service.BrowserViewSetVisible(true) {
		t.Fatal("没有 host 时 SetVisible 必须返回 false")
	}
	if service.BrowserViewDetach() {
		t.Fatal("没有 host 时 Detach 必须返回 false")
	}
	if service.BrowserViewSetNetworkPolicy("offline") {
		t.Fatal("没有 host 时 SetNetworkPolicy 必须返回 false（但仍要记住策略）")
	}
	if service.lastNetworkPolicy != "offline" {
		t.Fatalf("策略没被记住: %q", service.lastNetworkPolicy)
	}
	// 空策略回落 inherit（main.cjs:567 的 String(policy || 'inherit')）。
	service.BrowserViewSetNetworkPolicy("")
	if service.lastNetworkPolicy != defaultNetworkPolicy {
		t.Fatalf("空策略应回落 %q, got %q", defaultNetworkPolicy, service.lastNetworkPolicy)
	}
}

func TestServiceAttachWithoutApplicationFails(t *testing.T) {
	service := New()
	// 测试进程里没有 application.Get()，Attach 必须明确报错而不是假装成功。
	if _, err := service.BrowserViewAttach(Rect{Width: 10, Height: 10}); err == nil {
		t.Fatal("没有 Wails 应用时 Attach 必须报错")
	}
	_ = service.ServiceShutdown()
}

func TestScaleForWithoutWindow(t *testing.T) {
	service := New()
	scale := service.scaleFor(nil)
	if scale.Zoom != 1 || scale.ScaleFactor != 1 {
		t.Fatalf("scale = %+v, want {1 1}", scale)
	}
}

func TestBrowserOpsFromService(t *testing.T) {
	service := New()
	ops := service.BrowserOps()
	if ops == nil {
		t.Fatal("BrowserOps 不应为 nil")
	}
	if ops.GetView() != nil {
		t.Fatal("没有 host 时 GetView 应返回 nil")
	}
	if ops.policy() != defaultNetworkPolicy {
		t.Fatalf("policy = %q", ops.policy())
	}
	// 没有视图时任何 op 都应报「视图不可用」而不是崩。
	if _, err := ops.Handle(BrowserRequest{Op: "get_state"}); err == nil ||
		!strings.Contains(err.Error(), "browser view is not available") {
		t.Fatalf("err = %v", err)
	}
}

func TestNewBrowserOpsStandalone(t *testing.T) {
	view := &fakeViewport{id: 11}
	ops := NewBrowserOps(func() Viewport { return view }, func() string { return "offline" })
	if ops.GetView() == nil {
		t.Fatal("GetView 应返回装配时给的视图")
	}
	if ops.policy() != "offline" {
		t.Fatalf("policy = %q", ops.policy())
	}
}

func TestWireOptionsChainsPreviousHandler(t *testing.T) {
	called := 0
	opts := &application.Options{
		RawMessageHandler: func(application.Window, string, *application.OriginInfo) { called++ },
	}
	WireOptions(opts)
	if opts.RawMessageHandler == nil {
		t.Fatal("WireOptions 必须装上 RawMessageHandler")
	}
	opts.RawMessageHandler(nil, rawResultPrefix+`{"id":"x","ok":true}`, nil)
	if called != 1 {
		t.Fatalf("原有 handler 被调用 %d 次, want 1", called)
	}
	// nil 入参不崩。
	WireOptions(nil)
}

func TestEngineEnvIncludesHighlightServer(t *testing.T) {
	service := New()
	service.cdpLookupTimeout = time.Millisecond // 别让 CDP 扫描拖慢测试
	env := service.EngineEnv()
	defer func() { _ = service.ServiceShutdown() }()

	url := env["CHIRON_BROWSER_HIGHLIGHT_URL"]
	token := env["CHIRON_BROWSER_HIGHLIGHT_TOKEN"]
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		t.Fatalf("高亮地址 = %q", url)
	}
	if len(token) != highlightTokenBytes*2 {
		t.Fatalf("token = %q", token)
	}
	// CDP 只有在 main.go 打开 AdditionalBrowserArgs 之后才会有值，这里不假定一定为空。
	if endpoint, ok := env["CHIRON_BROWSER_CDP_URL"]; ok && !strings.HasPrefix(endpoint, "http://127.0.0.1:") {
		t.Fatalf("CDP 地址格式不对: %q", endpoint)
	}
}

func TestServiceShutdownIsIdempotent(t *testing.T) {
	service := New()
	if _, _, err := service.EnsureHighlightServer(); err != nil {
		t.Fatalf("EnsureHighlightServer 失败: %v", err)
	}
	if err := service.ServiceShutdown(); err != nil {
		t.Fatalf("第一次 Shutdown 失败: %v", err)
	}
	if err := service.ServiceShutdown(); err != nil {
		t.Fatalf("第二次 Shutdown 失败: %v", err)
	}
}

func TestClearHighlightWithoutView(t *testing.T) {
	service := New()
	if err := service.ClearHighlight(); err == nil {
		t.Fatal("没有视图时 ClearHighlight 必须报错")
	}
}
