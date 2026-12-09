package ops

// service_test.go：9 条通道 → Go 方法的对照表、Services() 的注册面、defaults.cjs 的常量。

import (
	"reflect"
	"strings"
	"testing"
)

// channelMapping 是交付验收里「9 个 channel 逐个对照到 Go 方法」的机器可读版本。
type channelMapping struct {
	Channel string
	Service any
	Method  string
}

func channelMappings() []channelMapping {
	update := &UpdateService{}
	diag := &DiagService{}
	config := &ConfigService{}
	maintenance := &MaintenanceService{}
	return []channelMapping{
		{"desktop:check-update", update, "CheckUpdate"},
		{"desktop:install-update", update, "InstallUpdate"},
		{"desktop:update-status", update, "UpdateStatus"},
		{"desktop:shell-graphics", diag, "Graphics"},
		{"desktop:shell-process-memory", diag, "ProcessMemory"},
		{"desktop:get-device-settings", config, "GetDeviceSettings"},
		{"desktop:test-api-url", config, "TestAPIURL"},
		{"desktop:set-api-url", config, "SetAPIURL"},
		{"desktop:wipe-local-data", maintenance, "WipeLocalData"},
	}
}

func TestChannelMapping(t *testing.T) {
	mappings := channelMappings()
	if len(mappings) != 9 {
		t.Fatalf("2f 应当有 9 条通道，实际 %d", len(mappings))
	}
	seen := map[string]bool{}
	for _, mapping := range mappings {
		if seen[mapping.Channel] {
			t.Fatalf("通道重复：%s", mapping.Channel)
		}
		seen[mapping.Channel] = true
		if !strings.HasPrefix(mapping.Channel, "desktop:") {
			t.Fatalf("通道名应以 desktop: 开头：%s", mapping.Channel)
		}
		value := reflect.ValueOf(mapping.Service)
		method := value.MethodByName(mapping.Method)
		if !method.IsValid() {
			t.Fatalf("通道 %s 指向的方法 %s 不存在", mapping.Channel, mapping.Method)
		}
		// 绑定方法必须有返回值（Wails 只绑定返回结果的方法；纯副作用方法不可用）。
		if method.Type().NumOut() == 0 {
			t.Fatalf("方法 %s 必须有返回值，否则前端拿不到结果", mapping.Method)
		}
		if method.Type().NumIn() > 2 {
			t.Fatalf("方法 %s 的入参过多（%d），与通道调用面不符", mapping.Method, method.Type().NumIn())
		}
	}
	// 9 条通道分在 4 个服务上：更新 3、诊断 2、配置 3、维护 1。
	counts := map[string]int{}
	for _, mapping := range mappings {
		counts[reflect.TypeOf(mapping.Service).Elem().Name()]++
	}
	want := map[string]int{
		"UpdateService":      3,
		"DiagService":        2,
		"ConfigService":      3,
		"MaintenanceService": 1,
	}
	for name, count := range want {
		if counts[name] != count {
			t.Fatalf("%s 应有 %d 条通道，实际 %d", name, count, counts[name])
		}
	}
}

func TestServiceNames(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	names := map[string]string{
		NewUpdateService(env).ServiceName():      "OpsUpdate",
		NewDiagService(env).ServiceName():        "OpsDiagnostics",
		NewConfigService(env).ServiceName():      "OpsConfig",
		NewMaintenanceService(env).ServiceName(): "OpsMaintenance",
	}
	for name, want := range names {
		if name != want {
			t.Fatalf("服务名应为 %q，得到 %q", want, name)
		}
	}
}

func TestServicesRegistered(t *testing.T) {
	services := Services()
	if len(services) != 4 {
		t.Fatalf("2f 应注册 4 个服务，实际 %d", len(services))
	}
}

// TestConfigureInjectsHooks 验证聚合层注入入口：注入后服务立刻按新钩子行事，
// 且未注入的字段保持原兜底（Configure 不整体覆盖）。
func TestConfigureInjectsHooks(t *testing.T) {
	env := sharedEnv()
	env.hooksMu.Lock()
	saved := struct {
		stop func() error
		web  func() string
		sw   func(string, bool) error
	}{env.stopBackend, env.webviewDataPath, env.switchMode}
	env.hooksMu.Unlock()
	t.Cleanup(func() {
		env.hooksMu.Lock()
		env.stopBackend = saved.stop
		env.webviewDataPath = saved.web
		env.switchMode = saved.sw
		env.hooksMu.Unlock()
	})

	stopped := 0
	switched := ""
	Configure(Options{
		StopBackend:     func() error { stopped++; return nil },
		WebviewDataPath: func() string { return `C:\fake-webview` },
		SwitchMode: func(mode string, skipAPIURLConfirm bool) error {
			switched = mode
			if !skipAPIURLConfirm {
				t.Error("set-api-url 切模式必须带 skipAPIURLConfirm")
			}
			return nil
		},
	})

	current := CurrentOptions()
	if current.StopBackend == nil || current.WebviewDataPath == nil || current.SwitchMode == nil {
		t.Fatalf("三个钩子都该被注入：%+v", current)
	}
	if got := current.WebviewDataPath(); got != `C:\fake-webview` {
		t.Fatalf("webview 路径钩子未生效：%q", got)
	}

	// 配置服务：本地模式设地址 → 走注入的 switchMode。
	config := &ConfigService{env: env, store: newSettingsStore(env)}
	if _, err := config.SetAPIURL("https://api.example.com", nil); err != nil {
		t.Fatalf("设置地址失败：%v", err)
	}
	if switched != ModeCloud {
		t.Fatalf("注入的 switchMode 没被调用：%q", switched)
	}

	// 擦除：走注入的 stopBackend（闸门与模式判定在 WipeLocalData 里，这里只看钩子调用）。
	env.hooksMu.Lock()
	env.stopBackend = current.StopBackend
	env.hooksMu.Unlock()
	stop := env.stopBackendHook()
	if stop == nil {
		t.Fatal("stopBackendHook 应返回注入的实现")
	}
	if err := stop(); err != nil || stopped != 1 {
		t.Fatalf("停机钩子调用失败：err=%v stopped=%d", err, stopped)
	}
}

// TestConfigureIgnoresNilFields 验证「只接一两项也不会把其余能力抹掉」。
func TestConfigureIgnoresNilFields(t *testing.T) {
	env := sharedEnv()
	env.hooksMu.Lock()
	saved := struct {
		stop func() error
		web  func() string
		sw   func(string, bool) error
	}{env.stopBackend, env.webviewDataPath, env.switchMode}
	env.hooksMu.Unlock()
	t.Cleanup(func() {
		env.hooksMu.Lock()
		env.stopBackend = saved.stop
		env.webviewDataPath = saved.web
		env.switchMode = saved.sw
		env.hooksMu.Unlock()
	})

	before := CurrentOptions()
	Configure(Options{}) // 全 nil
	after := CurrentOptions()
	if (before.SwitchMode == nil) != (after.SwitchMode == nil) {
		t.Fatal("全 nil 注入不该改动已有钩子")
	}
	if after.SwitchMode == nil {
		t.Fatal("switchMode 的兜底实现不该被清空")
	}
	if after.StopBackend != nil {
		t.Fatal("StopBackend 默认应为 nil（未注入就不停机）")
	}
	if after.WebviewDataPath == nil {
		t.Fatal("WebviewDataPath 的兜底探测不该被清空")
	}
}

func TestDefaultEnvHooks(t *testing.T) {
	env := defaultEnv()
	if env.log == nil || env.now == nil || env.dir == nil || env.httpClient == nil {
		t.Fatal("默认 env 的基础依赖不能为空")
	}
	if env.version == nil || env.packaged == nil {
		t.Fatal("版本/打包态探测不能为空")
	}
	if env.processMetrics == nil || env.openPath == nil || env.relaunch == nil {
		t.Fatal("平台能力钩子不能为空")
	}
	// 闸门必须默认接在 2c 的实现上（不是「放行」）。
	if env.confirm == nil {
		t.Fatal("身份确认闸门必须默认可用")
	}
	result := env.confirm("测试", "")
	if result.OK {
		t.Fatal("空口令 + 无 Hello 的确认不该通过（哪怕平台不支持也必须是拒绝）")
	}
	if env.switchMode == nil {
		t.Fatal("模式切换钩子必须有兜底实现")
	}
}

func TestAppVersionAndPackaged(t *testing.T) {
	t.Setenv(envAppVersion, "9.9.9")
	if got := appVersion(); got != "9.9.9" {
		t.Fatalf("CHIRON_DESKTOP_VERSION 应优先：%q", got)
	}
	t.Setenv(envAppVersion, "")
	if got := appVersion(); got == "" {
		t.Fatal("版本不能为空（最差也要是 dev）")
	}
	t.Setenv(envDevServerURL, "http://localhost:5173")
	if isPackaged() {
		t.Fatal("有 dev server 时应判定为未打包")
	}
	t.Setenv(envDevServerURL, "")
	if !isPackaged() {
		t.Fatal("没有 dev server 时应判定为已打包")
	}
}

func TestUserDataDirOverride(t *testing.T) {
	appData, err := appDataDir()
	if err != nil {
		t.Skipf("当前环境没有 appData：%v", err)
	}
	// 越过 appData 的 override 必须被忽略（与 shared.resolveUserDataDir 的隔离约束一致）。
	t.Setenv(envUserData, `C:\Windows\System32\evil`)
	t.Setenv(envUserDataDirName, "")
	dir, err := userDataDir()
	if err != nil {
		t.Fatalf("解析 userData 失败：%v", err)
	}
	if strings.Contains(dir, "evil") {
		t.Fatalf("appData 之外的 override 必须被忽略：%q", dir)
	}
	if !isPathInside(appData, dir) {
		t.Fatalf("userData 必须落在 appData 内：%q", dir)
	}
	// 落在 appData 内的 override 生效。
	inside := appData + string([]rune{}) + "\\chiron-ops-test"
	t.Setenv(envUserData, inside)
	dir, err = userDataDir()
	if err != nil || dir != inside {
		t.Fatalf("appData 内的 override 应生效：%q %v", dir, err)
	}
}

func TestTokenOrigin(t *testing.T) {
	cases := map[string]string{
		"https://api.example.com":        "https://api.example.com:443",
		"https://api.example.com:8443/x": "https://api.example.com:8443",
		"http://127.0.0.1:8080":          "http://127.0.0.1:8080",
		"http://localhost":               "http://localhost:80",
		"":                               "",
		"not a url":                      "",
		"ftp://example.com":              "",
	}
	for raw, want := range cases {
		if got := tokenOrigin(raw); got != want {
			t.Fatalf("tokenOrigin(%q) = %q，期望 %q", raw, got, want)
		}
	}
}

func TestNormalizeBindingValue(t *testing.T) {
	cases := []struct {
		input string
		want  string
		ok    bool
	}{
		{"", "", true},
		{"CommandOrControl+Alt+Space", "CommandOrControl+Alt+Space", true},
		{"cmdorctrl+alt+space", "CommandOrControl+Alt+space", true},
		{"Ctrl+Shift+K", "Control+Shift+K", true},
		{"Super+K", "Super+K", true},
		{"Meta+K", "Super+K", true},
		{"Option+K", "Alt+K", true},
		{"AltGr+K", "AltGr+K", true},
		{"Ctrl", "", false},
		{"K", "", false},
		{"Ctrl++K", "", false},
	}
	for _, testCase := range cases {
		got, ok := normalizeBindingValue(testCase.input)
		if ok != testCase.ok || got != testCase.want {
			t.Fatalf("normalizeBindingValue(%q) = (%q,%v)，期望 (%q,%v)",
				testCase.input, got, ok, testCase.want, testCase.ok)
		}
	}
	// 超长绑定直接拒绝。
	long := strings.Repeat("a", maxBindingLength+1)
	if _, ok := normalizeBindingValue(long); ok {
		t.Fatal("超过长度上限的绑定必须拒绝")
	}
}

func TestIsPortConflict(t *testing.T) {
	conflicts := []string{
		"Error: address already in use",
		"EADDRINUSE",
		"listen tcp 127.0.0.1:8080: bind: Only one usage of each socket address",
		"port is already allocated",
		"could not bind to port",
		"ANOTHER SERVER MIGHT BE RUNNING",
	}
	for _, text := range conflicts {
		if !IsPortConflict(text) {
			t.Fatalf("%q 应判为端口冲突", text)
		}
	}
	for _, text := range []string{"", "connection refused", "healthy"} {
		if IsPortConflict(text) {
			t.Fatalf("%q 不该判为端口冲突", text)
		}
	}
}

func TestDefaultsParity(t *testing.T) {
	// 这些常量与 defaults.cjs 必须逐值一致（2b 也保留了一份，两边都得对）。
	if DefaultHost != "127.0.0.1" || DefaultCorePort != 0 {
		t.Fatalf("主机/端口常量不对：%s %d", DefaultHost, DefaultCorePort)
	}
	if DefaultHealthPath != "/healthz" || DefaultReadyPath != "/readyz" {
		t.Fatalf("探活路径不对：%s %s", DefaultHealthPath, DefaultReadyPath)
	}
	if strings.Join(ComponentNames, ",") != "core,pageindex,langextract" {
		t.Fatalf("组件顺序不对：%v", ComponentNames)
	}
	if CorePortAttempts != 3 || CoreHealthTimeoutMS != 30000 || CoreReadyTimeoutMS != 20000 {
		t.Fatal("重试与超时常量不对")
	}
	if CoreComponentsPath != "/v1/components" || CoreInstallTimeoutMS != 120000 {
		t.Fatal("组件接口常量不对")
	}
	if len(PortConflictPatterns) != 11 {
		t.Fatalf("端口冲突模式应有 11 条，实际 %d", len(PortConflictPatterns))
	}
}
