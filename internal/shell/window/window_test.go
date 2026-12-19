package window

// 2a 组的可执行断言：不建应用、不开窗口，只测纯逻辑。
// 覆盖验收要求的四项：窗口状态往返、单实例判定、标题栏模式解析、快捷键绑定解析。

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// 窗口状态往返：saveState → loadState 字段全等，且磁盘格式与 window-state.cjs 一致。
func TestStateRoundTrip(t *testing.T) {
	file := stateFile(t.TempDir())
	if file == "" {
		t.Fatal("stateFile 返回空串")
	}

	x, y := 120, 340
	want := savedState{X: &x, Y: &y, Width: 1280, Height: 800, Maximized: true}
	if err := saveState(file, want); err != nil {
		t.Fatalf("saveState: %v", err)
	}

	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("读回落盘文件: %v", err)
	}
	// Electron 的 JSON.stringify(state) 就是这个形状（window-state.cjs:39）。
	const expected = `{"x":120,"y":340,"width":1280,"height":800,"maximized":true}`
	if string(raw) != expected {
		t.Fatalf("落盘格式 = %s，期望 %s", raw, expected)
	}
	if _, err := os.Stat(file + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("临时文件没有被 rename 掉：%v", err)
	}

	got := loadState(file)
	if got == nil {
		t.Fatal("loadState 返回 nil")
	}
	if got.X == nil || got.Y == nil || *got.X != x || *got.Y != y {
		t.Fatalf("x/y = %v/%v，期望 %d/%d", got.X, got.Y, x, y)
	}
	if got.Width != want.Width || got.Height != want.Height || got.Maximized != want.Maximized {
		t.Fatalf("往返后 = %+v，期望 %+v", got, want)
	}
}

// loadState 的拒绝条件对照 window-state.cjs:21-32。
func TestLoadStateRejectsBadInput(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		body string
	}{
		{"坏 JSON", "{"},
		{"数组", "[1,2,3]"},
		{"null", "null"},
		{"尺寸为 0", `{"width":0,"height":800}`},
		{"尺寸是小数", `{"width":1280.5,"height":800}`},
		{"缺宽度", `{"height":800}`},
	}
	for _, c := range cases {
		file := filepath.Join(dir, "case.json")
		if err := os.WriteFile(file, []byte(c.body), 0o644); err != nil {
			t.Fatalf("写测试文件: %v", err)
		}
		if got := loadState(file); got != nil {
			t.Errorf("%s：loadState 应返回 nil，实际 %+v", c.name, got)
		}
	}
	if got := loadState(""); got != nil {
		t.Errorf("空路径应返回 nil，实际 %+v", got)
	}

	// x/y 只有一个时按「未定位」处理（window-state.cjs:23 placed 判定）。
	file := filepath.Join(dir, "half.json")
	if err := os.WriteFile(file, []byte(`{"x":10,"width":800,"height":600}`), 0o644); err != nil {
		t.Fatalf("写测试文件: %v", err)
	}
	state := loadState(file)
	if state == nil {
		t.Fatal("半定位状态应可读")
	}
	if state.X != nil || state.Y != nil {
		t.Fatalf("半定位状态应丢掉 x/y，实际 %v/%v", state.X, state.Y)
	}
}

// grabbable：标题栏（40px 高的抓取框）必须完整落在某块屏内。
func TestGrabbable(t *testing.T) {
	area := screenArea{X: 0, Y: 0, Width: 1920, Height: 1080}

	x, y := 100, 100
	if got := grabbable(&savedState{X: &x, Y: &y, Width: 800, Height: 600}, []screenArea{area}); got == nil {
		t.Fatal("屏内的窗口应可抓取")
	}

	// 标题栏整个跑到屏幕上面：Electron 会把它当离屏，重新居中。
	offX, offY := 100, -500
	if got := grabbable(&savedState{X: &offX, Y: &offY, Width: 800, Height: 600}, []screenArea{area}); got != nil {
		t.Fatalf("标题栏离屏时应判定不可抓取，实际命中 %+v", got)
	}

	// 只剩 119px 宽露在屏内：低于 GRAB.width(120)。
	narrowX := 1920 - 119
	narrowY := 10
	if got := grabbable(&savedState{X: &narrowX, Y: &narrowY, Width: 800, Height: 600}, []screenArea{area}); got != nil {
		t.Fatalf("只剩 119px 时应判定不可抓取，实际命中 %+v", got)
	}

	// 没有 x/y 时直接不可抓取。
	if got := grabbable(&savedState{Width: 800, Height: 600}, []screenArea{area}); got != nil {
		t.Fatal("没有位置的状态不应可抓取")
	}
	if got := grabbable(nil, []screenArea{area}); got != nil {
		t.Fatal("nil 状态不应可抓取")
	}
}

// placement：window-state.cjs:58-81 的五条分支。
func TestPlacement(t *testing.T) {
	primary := screenArea{X: 0, Y: 0, Width: 1920, Height: 1040}
	fallback := screenArea{Width: defaultWindowWidth, Height: defaultWindowHeight}

	// 1) 没有保存过：拿 fallback，且不最大化。
	got := placement(nil, []screenArea{primary}, &primary, fallback, minWindowWidth, minWindowHeight)
	if got.Width != defaultWindowWidth || got.Height != defaultWindowHeight || got.Maximized || got.HasPosition {
		t.Fatalf("无状态时 = %+v", got)
	}

	// 2) 屏内位置正常：原样返回（被 min 钳住下界）。
	x, y := 200, 120
	got = placement(&savedState{X: &x, Y: &y, Width: 1280, Height: 800}, []screenArea{primary}, &primary, fallback, minWindowWidth, minWindowHeight)
	if !got.HasPosition || got.X != 200 || got.Y != 120 || got.Width != 1280 || got.Height != 800 {
		t.Fatalf("屏内状态 = %+v", got)
	}

	// 3) 尺寸小于最小尺寸：抬到最小尺寸。
	got = placement(&savedState{X: &x, Y: &y, Width: 400, Height: 300}, []screenArea{primary}, &primary, fallback, minWindowWidth, minWindowHeight)
	if got.Width != minWindowWidth || got.Height != minWindowHeight {
		t.Fatalf("小尺寸应抬到最小尺寸，实际 %+v", got)
	}

	// 4) 尺寸大于屏：收到屏宽。
	got = placement(&savedState{X: &x, Y: &y, Width: 4000, Height: 3000}, []screenArea{primary}, &primary, fallback, minWindowWidth, minWindowHeight)
	if got.Width != primary.Width || got.Height != primary.Height {
		t.Fatalf("超大尺寸应收到屏尺寸，实际 %+v", got)
	}

	// 5) 离屏但有保存尺寸：只给尺寸与最大化，不落 x/y（等价于回主屏居中）。
	offX, offY := 9000, 9000
	got = placement(&savedState{X: &offX, Y: &offY, Width: 1280, Height: 800, Maximized: true}, []screenArea{primary}, &primary, fallback, minWindowWidth, minWindowHeight)
	if got.HasPosition {
		t.Fatalf("离屏状态不应给出位置，实际 %+v", got)
	}
	if got.Width != 1280 || got.Height != 800 || !got.Maximized {
		t.Fatalf("离屏状态尺寸/最大化 = %+v", got)
	}

	// 6) 没有可用屏信息：回落 fallback，但保留最大化标记。
	got = placement(&savedState{X: &x, Y: &y, Width: 1280, Height: 800, Maximized: true}, nil, nil, fallback, minWindowWidth, minWindowHeight)
	if got.Width != defaultWindowWidth || !got.Maximized || got.HasPosition {
		t.Fatalf("无屏信息时 = %+v", got)
	}
}

// 标题栏模式解析：preload.cjs:31-33 + main.cjs:1613-1622。
func TestTitleBarModeParse(t *testing.T) {
	cases := []struct {
		argv   []string
		expect TitleBarMode
	}{
		{[]string{"--chiron-titlebar=custom"}, TitleBarCustom},
		{[]string{"--chiron-titlebar=inset"}, TitleBarInset},
		{[]string{"--chiron-titlebar=native"}, TitleBarNative},
		// 非法值落到 native（preload.cjs:33 只认 custom / inset）。
		{[]string{"--chiron-titlebar=bogus"}, TitleBarNative},
		{[]string{"--chiron-titlebar="}, TitleBarNative},
		{[]string{"--dev", "--chiron-titlebar=CUSTOM"}, TitleBarCustom},
	}
	for _, c := range cases {
		got, ok := titleBarModeFromArgs(c.argv)
		if !ok {
			t.Errorf("%v：应识别到参数", c.argv)
			continue
		}
		if got != c.expect {
			t.Errorf("%v = %q，期望 %q", c.argv, got, c.expect)
		}
	}
	if _, ok := titleBarModeFromArgs([]string{"--dev"}); ok {
		t.Fatal("没有参数时不应声称识别到")
	}
}

// 平台推导 + 参数/环境优先级。
func TestTitleBarModeResolution(t *testing.T) {
	t.Setenv(titleBarEnv, "")
	t.Setenv(nativeTitleBarEnv, "")

	derived := resolveTitleBarMode(nil, true)
	if runtime.GOOS == "darwin" {
		if derived != TitleBarNative {
			t.Fatalf("darwin 主窗口应推导为 native，实际 %q", derived)
		}
	} else if derived != TitleBarCustom {
		// P3 起非 darwin 主窗口默认自绘：Wails v3 的 frameless 窗口靠
		// --wails-draggable 触发原生拖动、靠 WS_THICKFRAME 做边缘缩放，
		// 顶栏不再依赖 Electron 时代的 shim。
		t.Fatalf("非 darwin 主窗口应推导为 custom，实际 %q", derived)
	}
	if aux := resolveTitleBarMode(nil, false); aux != TitleBarNative {
		t.Fatalf("辅助窗口应推导为 native，实际 %q", aux)
	}

	// 逃生阀：只把默认值压回 native，不覆盖明确表态。
	t.Setenv(nativeTitleBarEnv, "1")
	if got := resolveTitleBarMode(nil, true); got != TitleBarNative {
		t.Fatalf("CHIRON_NATIVE_TITLEBAR=1 应退回 native，实际 %q", got)
	}
	t.Setenv(nativeTitleBarEnv, "TRUE")
	if got := resolveTitleBarMode(nil, true); got != TitleBarNative {
		t.Fatalf("CHIRON_NATIVE_TITLEBAR 取值应大小写不敏感，实际 %q", got)
	}
	t.Setenv(nativeTitleBarEnv, "0")
	if got := resolveTitleBarMode(nil, true); got != derived {
		t.Fatalf("CHIRON_NATIVE_TITLEBAR=0 不应改变默认值，期望 %q，实际 %q", derived, got)
	}
	t.Setenv(nativeTitleBarEnv, "")
	t.Setenv(titleBarEnv, "custom")
	if got := resolveTitleBarMode(nil, true); got != TitleBarCustom {
		t.Fatalf("环境变量应优先生效，实际 %q", got)
	}
	t.Setenv(nativeTitleBarEnv, "1")
	if got := resolveTitleBarMode(nil, true); got != TitleBarCustom {
		t.Fatalf("明确表态（CHIRON_TITLEBAR）应优先于逃生阀，实际 %q", got)
	}
	if got := resolveTitleBarMode([]string{"--chiron-titlebar=custom"}, true); got != TitleBarCustom {
		t.Fatalf("argv 应优先于环境变量，实际 %q", got)
	}
}

// 快捷键绑定解析：global-shortcut.cjs:24-48。
func TestNormalizeBinding(t *testing.T) {
	cases := []struct {
		in     string
		bind   string
		ok     bool
		reason string
	}{
		{"CommandOrControl+Alt+Space", "CommandOrControl+Alt+Space", true, ""},
		// 键名大小写原样保留（原实现只归一化修饰键），Electron/Wails 的快捷键匹配
		// 都不区分键名大小写。
		{"cmdorctrl+alt+space", "CommandOrControl+Alt+space", true, ""},
		{"Ctrl + Shift + K", "Control+Shift+K", true, ""},
		{"cmd+Q", "Command+Q", true, ""},
		{"option+1", "Alt+1", true, ""},
		{"super+L", "Super+L", true, ""},
		{"meta+L", "Super+L", true, ""},
		{"altgr+E", "AltGr+E", true, ""},
		{"Control+Alt", "Control+Alt", true, ""}, // 末段被当成键名，与原实现一致
		{"   ", "", true, ""},
		{"", "", true, ""},
		{"Space", "", false, "no-modifier"},
		{"Ctrl+", "", false, "no-key"},
		{"Hyper+Space", "", false, "no-modifier"},
		{"Ctrl+Foo+Space", "", false, "no-modifier"},
	}
	for _, c := range cases {
		binding, ok, reason := normalizeBinding(c.in)
		if ok != c.ok || binding != c.bind || reason != c.reason {
			t.Errorf("normalizeBinding(%q) = (%q,%v,%q)，期望 (%q,%v,%q)",
				c.in, binding, ok, reason, c.bind, c.ok, c.reason)
		}
	}

	long := make([]byte, maxBindingLength+1)
	for i := range long {
		long[i] = 'A'
	}
	if _, ok, reason := normalizeBinding(string(long)); ok || reason != "too-long" {
		t.Fatalf("超长绑定应返回 too-long，实际 ok=%v reason=%q", ok, reason)
	}
}

// 加速键翻译：Electron 规范名 → Wails v3.1.0 的 keys.go modifierMap。
func TestWailsAccelerator(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"CommandOrControl+Alt+Space", "CmdOrCtrl+Alt+Space", true},
		{"Control+Shift+K", "Ctrl+Shift+K", true},
		{"Command+Q", "Command+Q", true},
		{"Alt+1", "Alt+1", true},
		{"Super+L", "Super+L", true},
		// Wails 没有 AltGr，翻译失败即不可用。
		{"AltGr+E", "", false},
	}
	for _, c := range cases {
		got, ok := wailsAccelerator(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("wailsAccelerator(%q) = (%q,%v)，期望 (%q,%v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

// 快捷键状态机在没有任何注册后端时（gs 为 nil）的分支。
func TestShortcutManagerWithoutBackend(t *testing.T) {
	manager := newShortcutManager(nil, nil, nil)

	// 空绑定：禁用态，不报错。
	state := manager.start("")
	if state.Status != "disabled" || state.Binding != "" || state.Error != "" {
		t.Fatalf("start(\"\") = %+v", state)
	}

	// 有绑定但没有注册后端：unavailable（Electron 的 register() 返回 false 的分支）。
	state = manager.apply("CommandOrControl+Alt+Space", true)
	if state.Status != "unavailable" || state.Binding != "CommandOrControl+Alt+Space" || state.Error != "unavailable" {
		t.Fatalf("apply 无后端 = %+v", state)
	}

	// 非法绑定：错误来自解析，状态保持不变。
	state = manager.apply("Space", true)
	if state.Error != "no-modifier" {
		t.Fatalf("非法绑定应报 no-modifier，实际 %+v", state)
	}

	// close 之后一律 quitting。
	manager.close()
	if state = manager.apply("Ctrl+Alt+Space", true); state.Error != "quitting" {
		t.Fatalf("close 后 = %+v", state)
	}
}

// 托盘角标文案：tray-badge.cjs:3-17。
func TestTrayBadge(t *testing.T) {
	cases := []struct {
		in   float64
		want int
	}{
		{-1, 0},
		{0, 0},
		{1.9, 1},
		{7, 7},
		{1000, 999},
	}
	for _, c := range cases {
		if got := normalizeUnread(c.in); got != c.want {
			t.Errorf("normalizeUnread(%v) = %d，期望 %d", c.in, got, c.want)
		}
	}
	if got := trayTooltip(0, "Chiron"); got != "Chiron" {
		t.Errorf("无未读 tooltip = %q", got)
	}
	if got := trayTooltip(3, "Chiron"); got != "Chiron · 3 条未读通知" {
		t.Errorf("有未读 tooltip = %q", got)
	}
	if got := showWindowLabel(0); got != "显示主窗口" {
		t.Errorf("无未读菜单 = %q", got)
	}
	if got := showWindowLabel(12); got != "显示主窗口（12 条未读）" {
		t.Errorf("有未读菜单 = %q", got)
	}
}

// 单实例与退出策略：shared.cjs:78-83 + main.cjs:2288-2290。
func TestQuitAndSecondInstancePolicy(t *testing.T) {
	cases := []struct {
		platform string
		startup  bool
		holding  int
		want     bool
	}{
		{"darwin", true, 0, false},
		{"windows", false, 0, false},
		{"windows", true, 1, false},
		{"windows", true, 0, true},
	}
	for _, c := range cases {
		if got := shouldQuitOnAllWindowsClosed(c.platform, c.startup, c.holding); got != c.want {
			t.Errorf("shouldQuitOnAllWindowsClosed(%q,%v,%d) = %v，期望 %v",
				c.platform, c.startup, c.holding, got, c.want)
		}
	}

	if got := secondInstancePlan(true, false); got != secondInstanceShow {
		t.Errorf("有主窗口应 show，实际 %v", got)
	}
	if got := secondInstancePlan(false, false); got != secondInstanceRecreate {
		t.Errorf("无主窗口应 recreate，实际 %v", got)
	}
	if got := secondInstancePlan(true, true); got != secondInstanceIgnore {
		t.Errorf("退出中应 ignore，实际 %v", got)
	}

	if got := relaunchWait(map[string]string{}); got != 0 {
		t.Errorf("普通启动不应等待，实际 %v", got)
	}
	if got := relaunchWait(map[string]string{relaunchEnv: "1"}); got != relaunchDelay {
		t.Errorf("重启拉起应等待 %v，实际 %v", relaunchDelay, got)
	}
}

// userData 目录名：shared.cjs:7-12 的 sanitize + 默认目录名。
func TestUserDataDirName(t *testing.T) {
	cases := map[string]string{
		"":             "",
		".":            "",
		"..":           "",
		"a/b":          "",
		`a\b`:          "",
		" chiron-dev ": "chiron-dev",
	}
	for in, want := range cases {
		if got := normalizeUserDataDirName(in); got != want {
			t.Errorf("normalizeUserDataDirName(%q) = %q，期望 %q", in, got, want)
		}
	}

	statePath := stateFile("/tmp/user-data")
	if statePath != filepath.Join("/tmp/user-data", stateFileName) {
		t.Errorf("stateFile = %q", statePath)
	}
	if stateFile("") != "" {
		t.Error("空 userData 应返回空路径")
	}
}

// 22 条 channel 的台账完整性：数量、去重、名字逐条对得上 inventory-ipc.md。
func TestChannelBindings(t *testing.T) {
	expected := []string{
		"desktop:window-minimize",
		"desktop:window-toggle-maximize",
		"desktop:window-close",
		"desktop:window-get-state",
		"desktop:window-state",
		"desktop:restart",
		"desktop:open-setup",
		"desktop:get-app-info",
		"desktop:copy-text",
		"desktop:pick-document",
		"desktop:pick-directory",
		"desktop:tray-unread",
		"desktop:notify-native",
		"desktop:get-global-shortcuts",
		"desktop:set-global-shortcut",
		"desktop:quick-ask-submit",
		"desktop:quick-ask-cancel",
		"desktop:quick-ask",
		"desktop:quick-ask-text",
		"desktop:quick-ask-reset",
		"desktop:voice-status",
		"desktop:voice-listen",
	}
	if len(channelBindings) != 22 {
		t.Fatalf("channel 台账应有 22 条，实际 %d", len(channelBindings))
	}
	seen := map[string]bool{}
	for _, binding := range channelBindings {
		seen[binding.Channel] = true
		if binding.GoMethod == "" {
			t.Errorf("%s 没有对应的 Go 方法", binding.Channel)
		}
		if binding.Direction != "invoke" && binding.Direction != "event" {
			t.Errorf("%s 的方向 %q 不合法", binding.Channel, binding.Direction)
		}
	}
	for _, channel := range expected {
		if !seen[channel] {
			t.Errorf("台账缺 %s", channel)
		}
	}

	var payload []ChannelBinding
	data, err := json.Marshal(New().ChannelMap())
	if err != nil {
		t.Fatalf("ChannelMap 不可序列化: %v", err)
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("ChannelMap JSON 往返失败: %v", err)
	}
	if len(payload) != len(channelBindings) {
		t.Fatalf("ChannelMap 往返条数 = %d", len(payload))
	}
}

// 接线烟测：Services() 能注册进 application.Options.Services，ServiceStartup 在没有
// 主窗口的进程里也不会 panic；所有绑定方法在「无窗口」时都返回可判定的失败而不是崩。
//
// 不建窗口、不 Run，所以跑得进来（P1 的 skeleton_test.go 用的是同一手法）。
func TestServiceStartupWithoutWindow(t *testing.T) {
	services := Services()
	if len(services) != 1 {
		t.Fatalf("Services() 应返回 1 个 Service，实际 %d", len(services))
	}
	svc, ok := services[0].Instance().(*Service)
	if !ok {
		t.Fatalf("Services()[0] 的类型是 %T，期望 *Service", services[0].Instance())
	}

	application.New(application.Options{
		Name:     "chiron-window-test",
		Services: services,
	})

	if err := svc.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("ServiceStartup: %v", err)
	}

	if info := svc.AppInfo(); info.Version == "" {
		t.Fatal("AppInfo.Version 不应为空")
	}
	if _, err := svc.GetWindowState(); err == nil {
		t.Fatal("没有主窗口时 GetWindowState 应报错")
	}
	if got := svc.Minimize(); got {
		t.Fatal("没有主窗口时 Minimize 应返回 false")
	}
	if got := svc.CloseWindow(); got {
		t.Fatal("没有主窗口时 CloseWindow 应返回 false")
	}
	// setup.html 现在随 vite 构建进 dist（frontend-vue/public/），所以这里不再是降级路径。
	// 没有 Wails app 实例时仍要给出确定结果而不是 panic。
	got := svc.OpenSetup()
	if got.OK && got.Reason != "" {
		t.Fatalf("OpenSetup 成功时不应带 reason，实际 %+v", got)
	}
	if !got.OK && got.Reason == "" {
		t.Fatalf("OpenSetup 失败时必须给 reason，实际 %+v", got)
	}
	// 正文为空的通知直接丢弃（main.cjs:2595），不会去起 PowerShell。
	svc.NotifyNative(NotifyPayload{Title: "", Body: ""})

	// 非 Windows / 无后端时，快捷键状态必须是确定的字符串而不是空的。
	state := svc.GetGlobalShortcuts()
	if state.Status == "" {
		t.Fatalf("GetGlobalShortcuts 状态为空：%+v", state)
	}
	state = svc.SetGlobalShortcut(ShortcutPayload{})
	if state.Error == "" && state.Status == "registered" {
		t.Fatalf("binding 为 nil 时不应注册成功：%+v", state)
	}

	if err := svc.ServiceShutdown(); err != nil {
		t.Fatalf("ServiceShutdown: %v", err)
	}
}

// 绑定面证据：台账里每个 invoke 通道对应的 Go 方法都真的在 Wails 绑定表里，
// 事件类通道则只出现在 EmitEvent 侧（不占绑定名）。
func TestBoundMethodsRegistered(t *testing.T) {
	application.New(application.Options{Name: "chiron-window-bindings-test"})

	bindings := application.NewBindings(nil, nil)
	if err := bindings.Add(Services()[0]); err != nil {
		t.Fatalf("Add: %v", err)
	}

	const pkgPath = "github.com/JulyZ0/chiron-desktop/internal/shell/window.Service."
	checked := 0
	for _, binding := range channelBindings {
		if binding.Direction != "invoke" {
			continue
		}
		method := bindings.Get(&application.CallOptions{MethodName: pkgPath + binding.GoMethod})
		if method == nil {
			t.Errorf("%s → %s 不在绑定表里", binding.Channel, binding.GoMethod)
			continue
		}
		checked++
	}
	if checked != 18 {
		t.Fatalf("invoke 类通道应有 18 条，实际校验 %d", checked)
	}

	// 反向确认：事件类通道不是绑定方法（它们是 EmitEvent 的事件名）。
	for _, name := range []string{"EmitEvent", "ServiceStartup", "ServiceShutdown", "ServiceName", "ChannelMap"} {
		method := bindings.Get(&application.CallOptions{MethodName: pkgPath + name})
		switch name {
		case "ChannelMap":
			if method == nil {
				t.Errorf("ChannelMap 应可绑定")
			}
		default:
			if method != nil {
				t.Errorf("%s 不应出现在绑定表里", name)
			}
		}
	}
}

// 主窗口选项：名称/尺寸/最小尺寸/标题栏模式都落到 Wails 的窗口选项上。
func TestMainWindowOptions(t *testing.T) {
	t.Setenv("CHIRON_DESKTOP_USER_DATA", t.TempDir())

	t.Setenv(titleBarEnv, "custom")
	frameless := MainWindowOptions()
	if frameless.Name != mainWindowName || frameless.Title != "Chiron" {
		t.Fatalf("Name/Title = %q/%q", frameless.Name, frameless.Title)
	}
	if frameless.Width != defaultWindowWidth || frameless.Height != defaultWindowHeight {
		t.Fatalf("默认尺寸 = %d×%d，期望 %d×%d",
			frameless.Width, frameless.Height, defaultWindowWidth, defaultWindowHeight)
	}
	if frameless.MinWidth != minWindowWidth || frameless.MinHeight != minWindowHeight {
		t.Fatalf("最小尺寸 = %d×%d", frameless.MinWidth, frameless.MinHeight)
	}
	if !frameless.Frameless {
		t.Fatal("TitleBarCustom 时窗口必须 Frameless")
	}

	t.Setenv(titleBarEnv, "native")
	if nativeOpts := MainWindowOptions(); nativeOpts.Frameless {
		t.Fatal("TitleBarNative 时窗口不应 Frameless")
	}
}

// 通知文本按字符截断，不切半个中文。
func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("中文", 120); got != "中文" {
		t.Fatalf("短文本不应被截断，实际 %q", got)
	}
	got := truncateRunes("一二三四五", 3)
	if got != "一二三" {
		t.Fatalf("截断结果 = %q，期望 一二三", got)
	}
}
