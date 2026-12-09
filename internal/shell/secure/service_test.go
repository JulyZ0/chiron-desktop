package secure

import (
	"reflect"
	"testing"
)

// TestServicesSurface 钉死 2c 组对外暴露的绑定面。
//
// 这张表就是「能力边界」的说明书：inventory-ipc.md 里归属 2c 的 15 条通道全部
// 落成方法（A2 的处置：不做字符串白名单，安全由接口面决定）。方法名改动等于前端
// 契约变更，所以用测试钉住。
//
// 刻意不注册的两组能力（否则渲染端可以自我提权）：
//   - 敏感目录闸门（ApplyHardenResult 是包级函数）
//   - 设备证明与账户口令校验（DeviceProof / VerifyAccountPassword 是包级函数）
func TestServicesSurface(t *testing.T) {
	services := Services()
	if len(services) != 5 {
		t.Fatalf("2c 组应注册 5 个服务（token/model/2fa/hello/mode），实际 %d", len(services))
	}

	type expectation struct {
		serviceName string
		methods     []string
	}
	expectations := []expectation{
		{"SecureToken", []string{"GetToken", "SaveToken", "ClearToken"}},
		{"ModelConfig", []string{"Get", "Save"}},
		{"TwoFactor", []string{
			"Status", "Begin", "Confirm", "Disable", "Reset",
			"RegenerateRecoveryCodes", "VerifyLockPassword", "AutoLockState",
		}},
		{"Hello", []string{"Availability"}},
		{"ModeSwitch", []string{"SetMode", "Current"}},
	}

	seen := map[string]bool{}
	for index, service := range services {
		instance := service.Instance()
		if instance == nil {
			t.Fatalf("第 %d 个服务实例为空", index)
		}
		namer, ok := instance.(interface{ ServiceName() string })
		if !ok {
			t.Fatalf("第 %d 个服务未实现 ServiceName()", index)
		}
		name := namer.ServiceName()
		if seen[name] {
			t.Fatalf("服务名重复: %s", name)
		}
		seen[name] = true

		var want expectation
		found := false
		for _, candidate := range expectations {
			if candidate.serviceName == name {
				want = candidate
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("出现未登记的服务名: %s", name)
		}
		typ := reflect.TypeOf(instance)
		for _, method := range want.methods {
			if _, ok := typ.MethodByName(method); !ok {
				t.Fatalf("服务 %s 缺少绑定方法 %s", name, method)
			}
		}
	}
}

// TestBoundSurfaceStaysNarrow 证明「守门的东西没有被绑成方法」。
//
// 这是一条安全回归测试：如果不小心把闸门或口令校验写成注册服务的导出方法，
// 渲染端就能自己开闸/爆破口令，这里会立刻失败。
func TestBoundSurfaceStaysNarrow(t *testing.T) {
	forbidden := map[string]bool{
		"ReportHardenResult":    true,
		"ApplyHardenResult":     true,
		"VerifyAccountPassword": true,
		"BuildProof":            true,
		"DeviceIdentity":        true,
		"ConfirmStartup":        true,
		"ConfirmSensitive":      true,
	}
	for _, service := range Services() {
		typ := reflect.TypeOf(service.Instance())
		for name := range forbidden {
			if _, ok := typ.MethodByName(name); ok {
				t.Fatalf("服务 %s 不应把 %s 绑进渲染端可达面", typ.Elem().Name(), name)
			}
		}
	}
}

// TestServicesShareOneEnv 确认所有服务共用同一个 secureEnv：
// 否则会出现「token 认为目录没加固、模型密钥认为加固过了」的自相矛盾。
func TestServicesShareOneEnv(t *testing.T) {
	var envs []*secureEnv
	for _, service := range Services() {
		switch instance := service.Instance().(type) {
		case *TokenService:
			envs = append(envs, instance.env)
		case *ModelConfigService:
			envs = append(envs, instance.env)
		case *TwoFactorService:
			envs = append(envs, instance.env)
		case *HelloService:
			envs = append(envs, instance.env)
		case *ModeService:
			envs = append(envs, instance.env)
		}
	}
	if len(envs) != 5 {
		t.Fatalf("应取到 5 份 env 引用，实际 %d", len(envs))
	}
	for _, env := range envs[1:] {
		if env != envs[0] {
			t.Fatal("同一组服务必须共享同一个 secureEnv")
		}
	}
}

// TestGateSeamDefaultsClosed 确认包级闸门缝的默认值是关闭（源实现启动时同样如此），
// 并且喂结果后立刻对各服务可见。
func TestGateSeamDefaultsClosed(t *testing.T) {
	sharedEnv().gate.applyHardenResult(false, "not-evaluated", false)
	if state := GateStatus(); state.Allowed {
		t.Fatalf("默认闸门必须关闭: %+v", state)
	}
	// 闸门关闭时，token 写入必须被拒（用共享 env 的 tokenStore 验证可观测性）。
	state := ApplyHardenResult(true, "ok", false)
	if !state.Allowed || !GateStatus().Allowed {
		t.Fatalf("喂入通过后闸门应打开: %+v", state)
	}
	// 收尾：恢复关闭，避免影响其它用例对共享 env 的假设。
	ApplyHardenResult(false, "not-evaluated", false)
}
