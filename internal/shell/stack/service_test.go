package stack

// service_test.go：10 条 IPC 通道在 Go 侧的返回形状与事件出口。

import (
	"context"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type capturedEvent struct {
	name    string
	payload any
}

func newTestService(t *testing.T) (*Service, *[]capturedEvent) {
	t.Helper()
	events := make([]capturedEvent, 0, 4)
	service := &Service{
		dataDir: t.TempDir(),
		emit: func(name string, payload any) {
			events = append(events, capturedEvent{name: name, payload: payload})
		},
	}
	return service, &events
}

func TestServicesRegistration(t *testing.T) {
	services := Services()
	if len(services) != 1 {
		t.Fatalf("本组只应注册一个 Service：%d", len(services))
	}
	if _, ok := services[0].Instance().(*Service); !ok {
		t.Fatalf("注册的实例类型不对：%T", services[0].Instance())
	}
	service := &Service{}
	if service.ServiceName() != "Stack" {
		t.Fatalf("服务名不对：%s", service.ServiceName())
	}
}

func TestEngineEnvSettingsChannels(t *testing.T) {
	service, _ := newTestService(t)

	got := service.GetEngineEnvSettings()
	if got["ok"] != true {
		t.Fatalf("get 返回不对：%+v", got)
	}
	if got["dataDir"] != service.LocalDataDir() {
		t.Fatalf("dataDir 返回不对：%+v", got["dataDir"])
	}
	toggles, ok := got["toggles"].([]EngineToggle)
	if !ok || len(toggles) != len(EngineToggles) {
		t.Fatalf("toggles 规格不对：%+v", got["toggles"])
	}
	if values, ok := got["values"].(map[string]bool); !ok || len(values) != 0 {
		t.Fatalf("初始 values 应当为空 map：%+v", got["values"])
	}

	saved := service.SaveEngineEnvSettings(map[string]bool{
		"SUPERAGENT_TAKEOVER_ENABLED": true,
		"UNKNOWN":                     true,
	})
	if saved["ok"] != true {
		t.Fatalf("save 返回不对：%+v", saved)
	}
	values, ok := saved["values"].(map[string]bool)
	if !ok || !values["SUPERAGENT_TAKEOVER_ENABLED"] || len(values) != 1 {
		t.Fatalf("保存结果不对：%+v", saved["values"])
	}

	got = service.GetEngineEnvSettings()
	if values := got["values"].(map[string]bool); !values["SUPERAGENT_TAKEOVER_ENABLED"] {
		t.Fatalf("读回的设置不对：%+v", values)
	}
}

func TestSaveEngineEnvSettingsFailure(t *testing.T) {
	service := &Service{dataDir: string([]byte{0})}
	// Windows 上 NUL 是非法字符，写盘必然失败：这里只验证错误分支的形状。
	result := service.SaveEngineEnvSettings(map[string]bool{"MEMORY_DISTILL_ENABLED": true})
	if result["ok"] == true {
		t.Skip("该平台上写盘居然成功了，跳过失败分支断言")
	}
	if result["reason"] != "write-failed" || result["message"] == nil {
		t.Fatalf("失败分支字段不对：%+v", result)
	}
}

func TestRuntimeInstallControl(t *testing.T) {
	service, events := newTestService(t)

	result := service.CancelRuntimeInstall()
	if result["ok"] != false || result["reason"] != "not-running" {
		t.Fatalf("没在安装时取消应当 not-running：%+v", result)
	}
	if len(*events) != 0 {
		t.Fatalf("not-running 不该发事件：%+v", *events)
	}

	ctx, _ := service.control.Reset()
	result = service.CancelRuntimeInstall()
	if result["ok"] != true {
		t.Fatalf("运行中取消应当成功：%+v", result)
	}
	if err := ctx.Err(); err == nil {
		t.Fatal("取消后 context 应当已结束")
	}
	if len(*events) != 1 {
		t.Fatalf("取消应当发一条 runtime-stage：%+v", *events)
	}
	if (*events)[0].name != RuntimeStageEvent {
		t.Fatalf("事件名不对：%s", (*events)[0].name)
	}
	payload := (*events)[0].payload.(map[string]any)
	if payload["stage"] != "cancelled" || payload["failed"] != true || payload["retryableWithMirror"] != true {
		t.Fatalf("取消事件载荷不对：%+v", payload)
	}
}

func TestRuntimeMirrorRetry(t *testing.T) {
	service, _ := newTestService(t)
	ctx, _ := service.control.Reset()

	result := service.RetryRuntimeInstallWithMirror()
	if result["ok"] != true {
		t.Fatalf("切镜像应当成功：%+v", result)
	}
	mirror, ok := result["mirror"].(map[string]any)
	if !ok || mirror["url"] != PipIndexMirrors[0].URL {
		t.Fatalf("镜像信息不对：%+v", result["mirror"])
	}
	if service.control.IndexURL() != PipIndexMirrors[0].URL {
		t.Fatalf("控制器的镜像源没更新：%s", service.control.IndexURL())
	}
	if err := ctx.Err(); err == nil {
		t.Fatal("切镜像会中断当前安装，context 应当已结束")
	}
}

func TestRestartComponentGuards(t *testing.T) {
	service, _ := newTestService(t)

	result := service.RestartComponent("bogus")
	if result["ok"] != false || result["reason"] != "unknown-component" {
		t.Fatalf("未知组件应当被拒：%+v", result)
	}
	result = service.RestartComponent("")
	if result["ok"] != false || result["reason"] != "unknown-component" {
		t.Fatalf("空组件名应当被拒：%+v", result)
	}
	result = service.RestartComponent("engine")
	if result["ok"] != false || result["reason"] != "unsupported" {
		t.Fatalf("栈没起来时重启组件应当 unsupported：%+v", result)
	}
}

func TestMountDepsStatusShape(t *testing.T) {
	service, _ := newTestService(t)
	status := service.MountDepsStatus()
	for _, key := range []string{"platform", "arch", "supported", "depsRoot", "rclone", "winfsp"} {
		if _, ok := status[key]; !ok {
			t.Fatalf("状态缺字段 %s：%+v", key, status)
		}
	}
	install := service.InstallMountDep("bogus")
	if install["ok"] == true || install["reason"] != "unknown-dependency" {
		t.Fatalf("未知依赖应当被拒：%+v", install)
	}
}

func TestStartLocalBackendWithoutLauncher(t *testing.T) {
	// 没有随包源码也没有开发态源码时，StartLocalBackend 自己解析出「运行时不可用」。
	// **显式隔离环境**：把 ResourcesDir / RepoRoot 都指到空目录，
	// 否则本机装了 python 又有 desktop-local 源码时，这一路会真的把栈拉起来——
	// 测试就变成"取决于机器状态"，绿的时候也没在测它想测的东西。
	empty := t.TempDir()
	service := &Service{dataDir: t.TempDir(), emit: func(string, any) {}}
	result := service.StartLocalBackend(StartOptions{
		DataDir:      t.TempDir(),
		ResourcesDir: empty,
		RepoRoot:     empty,
	})
	if result["ok"] != false {
		t.Fatalf("没有引导器时应当失败：%+v", result)
	}
	if result["reason"] != "runtime-unavailable" {
		t.Fatalf("失败原因不对：%+v", result)
	}
}

func TestLocalDataDirDefaults(t *testing.T) {
	t.Setenv("CHIRON_DESKTOP_LOCAL_DATA_DIR", "D:\\chiron-test-data")
	service := &Service{}
	if got := service.LocalDataDir(); got != "D:\\chiron-test-data" {
		t.Fatalf("环境变量没被采纳：%s", got)
	}
}

func TestServiceShutdownWithoutStack(t *testing.T) {
	service, _ := newTestService(t)
	if err := service.ServiceShutdown(); err != nil {
		t.Fatalf("没有栈时关闭应当无害：%v", err)
	}
	if err := service.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("启动钩子不该报错：%v", err)
	}
}

// TestServiceBindsIntoWails：本组的 Service 能被 Wails 的绑定表接住，并且经绑定调用
// 走到真实方法（与 P1 对 Probe 的验证方式一致：证明 Services() 可以被主控直接注册）。
func TestServiceBindsIntoWails(t *testing.T) {
	service := &Service{dataDir: t.TempDir(), emit: func(string, any) {}}
	application.New(application.Options{
		Name:     "chiron-desktop-stack-test",
		Services: []application.Service{application.NewService(service)},
	})

	bindings := application.NewBindings(nil, nil)
	if err := bindings.Add(application.NewService(service)); err != nil {
		t.Fatalf("绑定 Service 失败：%v", err)
	}

	method := bindings.Get(&application.CallOptions{
		MethodName: "github.com/JulyZ0/chiron-desktop/internal/shell/stack.Service.GetEngineEnvSettings",
	})
	if method == nil {
		t.Fatal("绑定表里没有 GetEngineEnvSettings")
	}
	got, err := method.Call(context.Background(), nil)
	if err != nil {
		t.Fatalf("经绑定调用失败：%v", err)
	}
	payload, ok := got.(map[string]any)
	if !ok || payload["ok"] != true {
		t.Fatalf("绑定调用返回不对：%#v", got)
	}

	// 带参数的通道也要能绑定（这里只验证绑定存在，不真装依赖）。
	if bindings.Get(&application.CallOptions{
		MethodName: "github.com/JulyZ0/chiron-desktop/internal/shell/stack.Service.InstallMountDep",
	}) == nil {
		t.Fatal("绑定表里没有 InstallMountDep")
	}
}
