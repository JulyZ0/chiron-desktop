package secure

import (
	"strings"
	"testing"
)

// TestGateDefaultsClosed 覆盖闸门初始状态：默认关闭、reason=not-evaluated。
func TestGateDefaultsClosed(t *testing.T) {
	gate := newSensitiveGate(discardLogger())
	if state := gate.snapshot(); state.Allowed || state.Reason != "not-evaluated" {
		t.Fatalf("闸门初始必须关闭: %+v", state)
	}
	refusal := gate.refusal("token")
	if refusal.OK || refusal.Reason != gateReason {
		t.Fatalf("拒绝面不对: %+v", refusal)
	}
	if !strings.Contains(refusal.Message, "not-evaluated") || !strings.Contains(refusal.Message, "token") {
		t.Fatalf("拒绝文案应包含原因与对象: %q", refusal.Message)
	}
}

// TestGateApplyHardenResult 覆盖加固结果的两种走向。
func TestGateApplyHardenResult(t *testing.T) {
	gate := newSensitiveGate(discardLogger())
	if state := gate.applyHardenResult(true, "", false); !state.Allowed || state.Reason != "ok" {
		t.Fatalf("通过时 reason 应补成 ok: %+v", state)
	}
	if !gate.isAllowed() {
		t.Fatal("通过后闸门应打开")
	}
	state := gate.applyHardenResult(false, "", true)
	if state.Allowed || state.Reason != "unknown" || !state.Skipped {
		t.Fatalf("未通过时必须保持关闭并记录 skipped: %+v", state)
	}
	if gate.isAllowed() {
		t.Fatal("未通过后闸门必须重新关闭")
	}
}

// TestClearStoragesParity 钉死清理范围与 mode-switch.cjs CLEAR_STORAGES 一致。
func TestClearStoragesParity(t *testing.T) {
	want := []string{"cookies", "localstorage", "indexdb", "cachestorage", "serviceworkers"}
	if len(clearStorages) != len(want) {
		t.Fatalf("清理范围条数不对: %v", clearStorages)
	}
	for index, item := range want {
		if clearStorages[index] != item {
			t.Fatalf("清理范围第 %d 项 = %q，期望 %q", index, clearStorages[index], item)
		}
	}
	if partitionPrefix != "persist:chiron-" || partitionLocal != "persist:chiron-local" {
		t.Fatalf("分区名与 shared.cjs 不一致: %s / %s", partitionPrefix, partitionLocal)
	}
}

// TestModeSwitchSkipsSameMode 覆盖「已是目标模式」的短路。
func TestModeSwitchSkipsSameMode(t *testing.T) {
	harness := newTestEnv(t)
	harness.writeConfig(t, `{"mode":"local"}`)
	service := NewModeService(harness.env)
	result, err := service.SetMode("local", ModeSwitchOptions{})
	if err != nil {
		t.Fatalf("同模式不应报错: %v", err)
	}
	if !result.Skipped || result.From != "local" || result.To != "local" {
		t.Fatalf("同模式应 skipped: %+v", result)
	}
}

// TestModeSwitchToCloud 覆盖 local → cloud：清 token、写模式、要求确认服务地址。
func TestModeSwitchToCloud(t *testing.T) {
	harness := newTestEnv(t)
	harness.writeConfig(t, `{"mode":"local","apiUrl":"https://api.example.com"}`)
	// 放一份 token 进去，验证切换会清除。
	store := &tokenStore{env: harness.env}
	if !store.writeToken("cloud-token", "https://api.example.com") {
		t.Fatal("准备 token 失败")
	}
	relaunched := 0
	harness.env.relaunch = func() { relaunched++ }

	result, err := NewModeService(harness.env).SetMode("cloud", ModeSwitchOptions{})
	if err != nil {
		t.Fatalf("切换失败: %v", err)
	}
	if !result.NeedsAPIURL {
		t.Fatal("切到 cloud 应要求确认服务地址")
	}
	if !result.Restarted || relaunched != 1 {
		t.Fatalf("应重启且 relaunch 被调用一次: %+v / %d", result, relaunched)
	}
	if harness.exists(tokenFileName) {
		t.Fatal("切换模式必须清掉云端 token")
	}
	if !contains(result.Cleaned, "cloud-token") {
		t.Fatalf("cleaned 应记录 cloud-token: %v", result.Cleaned)
	}
	// 分区清理在 Wails 侧没有等价物（G8），必须记 warning 而不是假装清过。
	if !hasWarningContaining(result.Warnings, "会话分区") {
		t.Fatalf("应记录会话分区清理缺口: %v", result.Warnings)
	}
	settings := harness.env.readDeviceSettings()
	if settings.mode != "cloud" || !settings.pendingAPIURL {
		t.Fatalf("配置落盘不对: %+v", settings)
	}
}

// TestModeSwitchWithStorageHook 覆盖注入了分区清理时的行为（等价路径）。
func TestModeSwitchWithStorageHook(t *testing.T) {
	harness := newTestEnv(t)
	harness.writeConfig(t, `{"mode":"cloud","apiUrl":"https://api.example.com"}`)
	var cleared []string
	harness.env.clearStorage = func(partition string) error {
		cleared = append(cleared, partition)
		return nil
	}
	harness.env.relaunch = func() {}

	result, err := NewModeService(harness.env).SetMode("local", ModeSwitchOptions{})
	if err != nil {
		t.Fatalf("切换失败: %v", err)
	}
	if len(cleared) != 1 || cleared[0] != partitionLocal {
		t.Fatalf("应按 local 分区清理一次: %v", cleared)
	}
	if !contains(result.Cleaned, "storage:"+partitionLocal) {
		t.Fatalf("cleaned 应记录分区: %v", result.Cleaned)
	}
	if result.NeedsAPIURL {
		t.Fatal("切到 local 不需要确认服务地址")
	}
}

// TestModeSwitchDeleteLocalData 覆盖删除本地数据。
func TestModeSwitchDeleteLocalData(t *testing.T) {
	harness := newTestEnv(t)
	harness.writeConfig(t, `{"mode":"local"}`)
	localDir := harness.dir + string('/') + localDataDirName
	if err := writeFileAt(localDir+"/session.json", []byte("{}")); err != nil {
		t.Fatalf("准备本地数据失败: %v", err)
	}
	harness.env.relaunch = func() {}

	result, err := NewModeService(harness.env).SetMode("cloud", ModeSwitchOptions{
		DeleteLocalData:   true,
		SkipAPIURLConfirm: true,
	})
	if err != nil {
		t.Fatalf("切换失败: %v", err)
	}
	if !result.DeletedLocalData {
		t.Fatal("应记录已删除本地数据")
	}
	if _, err := readFileAt(localDir + "/session.json"); err == nil {
		t.Fatal("本地数据目录应被删除")
	}
	if result.NeedsAPIURL {
		t.Fatal("skipApiUrlConfirm 时应不再要求确认")
	}
}

// TestModeSwitchNeverRestartsWithoutHook 覆盖没有重启入口时的降级：记 warning。
func TestModeSwitchNeverRestartsWithoutHook(t *testing.T) {
	harness := newTestEnv(t)
	harness.writeConfig(t, `{"mode":"local"}`)
	harness.env.relaunch = nil

	result, err := NewModeService(harness.env).SetMode("cloud", ModeSwitchOptions{})
	if err != nil {
		t.Fatalf("切换失败: %v", err)
	}
	if result.Restarted {
		t.Fatal("没有重启入口时不能声称已重启")
	}
	if !hasWarningContaining(result.Warnings, "手动重启") {
		t.Fatalf("应提示需要手动重启: %v", result.Warnings)
	}
}

// TestModeSwitchInvalidMode 覆盖非法模式：直接报错，不动配置。
func TestModeSwitchInvalidMode(t *testing.T) {
	harness := newTestEnv(t)
	harness.writeConfig(t, `{"mode":"local"}`)
	if _, err := NewModeService(harness.env).SetMode("hybrid", ModeSwitchOptions{}); err == nil {
		t.Fatal("非法模式必须报错")
	}
	if mode := harness.env.readDeviceSettings().mode; mode != "local" {
		t.Fatalf("报错时不应改配置: %q", mode)
	}
}

// TestModeSwitchRollsBackOnFailure 覆盖写盘失败：返回错误且带上回滚结果。
func TestModeSwitchRollsBackOnFailure(t *testing.T) {
	harness := newTestEnv(t)
	harness.writeConfig(t, `{"mode":"local"}`)
	// 把一个普通文件当成 userData 目录，任何写配置都会失败。
	blocked := harness.dir + "/blocked-file"
	if err := writeFileAt(blocked, []byte("not a directory")); err != nil {
		t.Fatalf("准备阻断物失败: %v", err)
	}
	harness.env.dir = func() (string, error) { return blocked, nil }

	result, err := NewModeService(harness.env).SetMode("cloud", ModeSwitchOptions{})
	if err == nil {
		t.Fatalf("写盘失败必须报错，实际 %+v", result)
	}
	var modeErr *modeSwitchError
	if !asModeSwitchError(err, &modeErr) {
		t.Fatalf("错误类型应可判定为 modeSwitchError: %v", err)
	}
	if modeErr.Mode != "local" {
		t.Fatalf("错误应带上原模式: %+v", modeErr)
	}
	if modeErr.RolledBack {
		t.Fatal("回滚同样失败时必须如实报告 rolledBack=false")
	}
	if !strings.Contains(err.Error(), "切换运行模式失败") {
		t.Fatalf("错误文案应与源实现一致: %v", err)
	}
}

// TestModeSwitchStopsBackend 覆盖 stopBackend 注入：切换前必须按旧模式停后端。
func TestModeSwitchStopsBackend(t *testing.T) {
	harness := newTestEnv(t)
	harness.writeConfig(t, `{"mode":"local"}`)
	var stopped []string
	harness.env.stopBackend = func(mode string) error {
		stopped = append(stopped, mode)
		return nil
	}
	if _, err := NewModeService(harness.env).SetMode("cloud", ModeSwitchOptions{}); err != nil {
		t.Fatalf("切换失败: %v", err)
	}
	if len(stopped) != 1 || stopped[0] != "local" {
		t.Fatalf("应按旧模式停一次后端: %v", stopped)
	}
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func hasWarningContaining(warnings []string, needle string) bool {
	for _, warning := range warnings {
		if strings.Contains(warning, needle) {
			return true
		}
	}
	return false
}

func asModeSwitchError(err error, target **modeSwitchError) bool {
	if typed, ok := err.(*modeSwitchError); ok {
		*target = typed
		return true
	}
	return false
}
