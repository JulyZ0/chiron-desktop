package ops

// wipe_test.go：擦除的路径表、闸门、失败降级与残留补删。
//
// 重点不是「删得掉」，而是三件事：
//  1. 覆盖范围逐条对照 wipe-data.cjs，一条不少（只许多）；
//  2. 闸门不通过时**一个文件都不动**；
//  3. 本进程删不掉的路径会写进 wipe-pending.json，下次启动接着删。

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// wipeFixture 造出「擦除前」的完整目录树。
type wipeFixture struct {
	dir        string
	legacyDir  string
	webviewDir string
	paths      []string
}

func newWipeFixture(t *testing.T, env *opsEnv) wipeFixture {
	t.Helper()
	dir, err := env.userData()
	if err != nil {
		t.Fatalf("取 userData 失败：%v", err)
	}
	fixture := wipeFixture{dir: dir}
	// 目录型目标：local / updates / logs / Partitions/*。
	fixture.paths = append(fixture.paths,
		writeFile(t, dir, filepath.Join(localDataName, "pg", "data.bin"), "db"),
		writeFile(t, dir, filepath.Join(updatesDirName, "1.2.3", "setup.exe"), "installer"),
		writeFile(t, dir, filepath.Join(logsDirName, "main.log"), "log"),
		writeFile(t, dir, filepath.Join(partitionsDirName, "chiron-local", "Cookies"), "cookie"),
		writeFile(t, dir, filepath.Join(partitionsDirName, "chiron-cloud", "Cookies"), "cookie"),
	)
	// 文件型目标：源表 8 项 + 新增 2 项。
	for _, name := range []string{
		configFileName, tokenFileName, secretsFileName, deviceIDName,
		approvedRootsName, twoFactorJSONName, twoFactorBinName, deviceKeyName, runtimeStateName,
	} {
		fixture.paths = append(fixture.paths, writeFile(t, dir, name, "secret"))
	}
	// 旧目录名（迁移失败时残留）。
	fixture.legacyDir = filepath.Join(filepath.Dir(dir), legacyUserDataDirName)
	if err := os.MkdirAll(fixture.legacyDir, 0o755); err != nil {
		t.Fatalf("建旧目录失败：%v", err)
	}
	writeFile(t, fixture.legacyDir, "config.json", "old")
	// WebView2 用户数据目录。
	fixture.webviewDir = filepath.Join(t.TempDir(), "webview-profile")
	if err := os.MkdirAll(filepath.Join(fixture.webviewDir, "EBWebView"), 0o755); err != nil {
		t.Fatalf("建 webview 目录失败：%v", err)
	}
	writeFile(t, fixture.webviewDir, filepath.Join("EBWebView", "Local Storage", "state.ldb"), "ls")
	return fixture
}

func TestWipePathTableCoversSourceList(t *testing.T) {
	// wipe-data.cjs:65-93 的源表，逐条写死在这里当基线（改源表就要改这个测试）。
	sourceTable := []struct {
		label string
		name  string
	}{
		{"data", localDataName},
		{"settings", "config.json"},
		{"token", "token.bin"},
		{"secrets", "secrets.bin"},
		{"device-id", "device-id"},
		{"approved-roots", "approved-roots.json"},
		{"two-factor", "two-factor.json"},
		{"runtime-state", "runtime-state.json"},
		{"updates", "updates"},
	}
	covered := map[string]bool{}
	for _, target := range wipePathTable {
		covered[target.Name] = true
	}
	for _, want := range sourceTable {
		if !covered[want.name] {
			t.Fatalf("源表里的 %s:%s 没有出现在 wipePathTable 里", want.label, want.name)
		}
	}
	// 必须额外覆盖 Go 侧改名/新增的凭据，否则「擦除后凭据还在」。
	for _, name := range []string{"two-factor.bin", "device-key.pem"} {
		if !covered[name] {
			t.Fatalf("Go 侧凭据 %s 必须在擦除范围内（覆盖范围不许缩小）", name)
		}
	}
	// 分区与日志由流程单独处理，但它们也必须在总览里可见。
	summary := strings.Join(wipePathTableSummary(`C:\ud`), "\n")
	for _, want := range []string{
		"storage:",
		"partition:persist:chiron-local",
		"partition:persist:chiron-cloud",
		"logs:",
		"legacy-user-data:",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("擦除总览缺少 %q：\n%s", want, summary)
		}
	}
	// 分区名与 clearStorageData 的存储类型保持源实现原样。
	if strings.Join(clearStorages, ",") != "cookies,localstorage,indexdb,cachestorage,serviceworkers" {
		t.Fatalf("CLEAR_STORAGES 被改了：%v", clearStorages)
	}
	if strings.Join(defaultWipePartitions, ",") != "persist:chiron-local,persist:chiron-cloud" {
		t.Fatalf("分区列表被改了：%v", defaultWipePartitions)
	}
}

func TestWipeRefusedByGateTouchesNothing(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	env.confirm = refuseConfirm("needs-password", "未检测到可用的 Windows Hello")
	fixture := newWipeFixture(t, env)
	env.webviewDataPath = func() string { return fixture.webviewDir }
	relaunched := 0
	env.relaunch = func() { relaunched++ }

	result := NewMaintenanceService(env).WipeLocalData("")
	if result.OK {
		t.Fatal("闸门拒绝时必须返回 ok=false")
	}
	if result.Reason != "needs-password" || result.Message == "" {
		t.Fatalf("拒绝原因应原样透出：%+v", result)
	}
	if result.DataDir != filepath.Join(fixture.dir, localDataName) {
		t.Fatalf("拒绝时应回报数据目录（前端要显示它）：%q", result.DataDir)
	}
	for _, path := range fixture.paths {
		if !exists(path) {
			t.Fatalf("闸门拒绝后 %s 不该被删", path)
		}
	}
	if !exists(fixture.webviewDir) || !exists(fixture.legacyDir) {
		t.Fatal("闸门拒绝后不该动 webview 目录与旧目录")
	}
	if relaunched != 0 {
		t.Fatalf("闸门拒绝后不该重启（实际 %d 次）", relaunched)
	}
}

func TestWipeWithoutGateRefuses(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	env.confirm = nil // 模拟「闸门没接上」
	fixture := newWipeFixture(t, env)
	result := NewMaintenanceService(env).WipeLocalData("")
	if result.OK || result.Reason != "verification-unavailable" {
		t.Fatalf("没有闸门时必须拒绝：%+v", result)
	}
	if !exists(fixture.paths[0]) {
		t.Fatal("没有闸门时不该删任何东西")
	}
}

func TestWipeRefusesInCloudMode(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	// 注意顺序：fixture 会写一份占位的 config.json，模式必须在它之后写。
	fixture := newWipeFixture(t, env)
	if _, err := newSettingsStore(env).saveMode(ModeCloud); err != nil {
		t.Fatalf("预置模式失败：%v", err)
	}
	env.confirm = approveConfirm()
	result := NewMaintenanceService(env).WipeLocalData("")
	if result.OK || result.Reason != "not-local" {
		t.Fatalf("云端模式必须拒绝擦除：%+v", result)
	}
	if !exists(fixture.paths[0]) {
		t.Fatal("云端模式不该删任何东西")
	}
}

func TestWipeRemovesEverything(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	fixture := newWipeFixture(t, env)
	// 先写一份「本地模式」配置，让模式判定通过（在 fixture 之后，避免被占位配置覆盖）。
	if _, err := newSettingsStore(env).saveMode(ModeLocal); err != nil {
		t.Fatalf("预置模式失败：%v", err)
	}
	env.confirm = approveConfirm()
	env.webviewDataPath = func() string { return fixture.webviewDir }
	stopped := 0
	env.stopBackend = func() error { stopped++; return nil }
	relaunched := 0
	env.relaunch = func() { relaunched++ }

	result := NewMaintenanceService(env).WipeLocalData("")
	if !result.OK {
		t.Fatalf("擦除应当成功：%+v", result)
	}
	if stopped != 1 {
		t.Fatalf("应当停一次后端，实际 %d", stopped)
	}
	if !result.Relaunched || relaunched != 1 {
		t.Fatalf("擦除后应重启一次：cleaned=%v relaunched=%d", result.Cleaned, relaunched)
	}
	for _, path := range fixture.paths {
		if exists(path) {
			t.Fatalf("%s 应当被删除", path)
		}
	}
	if exists(fixture.webviewDir) {
		t.Fatal("webview 存储目录应当被删除")
	}
	if exists(fixture.legacyDir) {
		t.Fatal("旧 userData 目录应当被删除")
	}
	// cleaned 里的标签必须覆盖到每一类目标。
	joined := strings.Join(result.Cleaned, "\n")
	for _, label := range []string{
		"backend", "device-token", "storage:", "data:", "settings:", "token:", "secrets:",
		"device-id:", "approved-roots:", "two-factor:", "runtime-state:", "updates:",
		"logs:", "two-factor-bin:", "device-key:",
		"partition:persist:chiron-local:", "partition:persist:chiron-cloud:",
		"legacy-user-data:",
	} {
		if !strings.Contains(joined, label) {
			t.Fatalf("cleaned 缺少 %q：\n%s", label, joined)
		}
	}
	if len(result.Warnings) != 0 {
		t.Fatalf("干净环境下不该有警告：%v", result.Warnings)
	}
}

func TestWipeKeepsLogsWhenRequested(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	fixture := newWipeFixture(t, env)
	if _, err := newSettingsStore(env).saveMode(ModeLocal); err != nil {
		t.Fatalf("预置模式失败：%v", err)
	}
	env.confirm = approveConfirm()
	env.webviewDataPath = func() string { return fixture.webviewDir }
	t.Setenv("CHIRON_WIPE_KEEP_LOGS", "1")

	result := NewMaintenanceService(env).WipeLocalData("")
	if !result.OK {
		t.Fatalf("擦除应当成功：%+v", result)
	}
	if !exists(filepath.Join(fixture.dir, logsDirName, "main.log")) {
		t.Fatal("keepLogs 时日志必须保留")
	}
	if strings.Contains(strings.Join(result.Cleaned, "\n"), "logs:") {
		t.Fatal("keepLogs 时 cleaned 不该出现 logs")
	}
}

func TestWipeWarnsWhenWebviewPathUnknown(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	newWipeFixture(t, env)
	env.confirm = approveConfirm()
	env.webviewDataPath = func() string { return "" }

	result := NewMaintenanceService(env).WipeLocalData("")
	if !result.OK {
		t.Fatalf("擦除应当成功：%+v", result)
	}
	if !hasWarning(result.Warnings, "界面缓存未清理") {
		t.Fatalf("探不到 webview 目录必须给警告（源实现同款降级）：%v", result.Warnings)
	}
}

func TestWipeStopBackendFailureAborts(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	fixture := newWipeFixture(t, env)
	env.confirm = approveConfirm()
	env.stopBackend = func() error { return os.ErrPermission }

	result := NewMaintenanceService(env).WipeLocalData("")
	if result.OK || result.Reason != "wipe-failed" {
		t.Fatalf("停后端失败必须中止且不删任何东西：%+v", result)
	}
	if !strings.Contains(result.Message, "停止本地后端失败，未执行清空") {
		t.Fatalf("错误文案应对齐源实现：%q", result.Message)
	}
	for _, path := range fixture.paths {
		if !exists(path) {
			t.Fatalf("%s 不该在后端停机失败时被删", path)
		}
	}
}

func TestApplyPendingWipe(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	dir, _ := env.userData()
	leftover := writeFile(t, dir, filepath.Join("webview", "Cookies"), "cookie")
	keep := writeFile(t, dir, "keep.txt", "keep")

	marker := writeFile(t, dir, wipePendingFileName, `{"paths":["`+
		strings.ReplaceAll(filepath.Dir(leftover), `\`, `\\`)+`"]}`)
	service := NewMaintenanceService(env)
	if err := service.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("启动补删失败：%v", err)
	}
	if exists(filepath.Dir(leftover)) {
		t.Fatal("残留目录应被补删")
	}
	if exists(marker) {
		t.Fatal("补删成功后应删掉残留清单")
	}
	if !exists(keep) {
		t.Fatal("补删不该动清单以外的路径")
	}
}

func TestApplyPendingWipeNoMarker(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	service := NewMaintenanceService(env)
	if err := service.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("没有残留清单时不该报错：%v", err)
	}
}

func TestApplyPendingWipeKeepsUnremovablePaths(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	dir, _ := env.userData()
	impossible := makeUnremovableDir(t)
	encoded := `{"paths":["` + strings.ReplaceAll(impossible, `\`, `\\`) + `"]}`
	marker := writeFile(t, dir, wipePendingFileName, encoded)

	service := NewMaintenanceService(env)
	if err := service.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("补删失败不该返回错误：%v", err)
	}
	if !exists(marker) {
		t.Fatal("仍有删不掉的路径时应保留清单")
	}
	raw, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("读残留清单失败：%v", err)
	}
	if !strings.Contains(string(raw), "locked") {
		t.Fatalf("残留清单应写回原路径：%s", raw)
	}
}

func TestRemoveTargetRecordsFailure(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	service := NewMaintenanceService(env)
	impossible := makeUnremovableDir(t)

	result := WipeLocalDataResult{Cleaned: []string{}, Warnings: []string{}}
	pending := []string{}
	result = service.removeTarget(result, &pending, "settings", impossible, true)
	if len(result.Cleaned) != 0 || len(result.Warnings) != 1 {
		t.Fatalf("删不掉时应只进 warnings：%+v", result)
	}
	if len(pending) != 1 {
		t.Fatalf("删不掉的路径应排进残留清单：%v", pending)
	}
}

// makeUnremovableDir 造一个「本进程删不掉的目录」：把工作目录切进去。
//
// Windows 不允许删除正在被占用的目录（ERROR_SHARING_VIOLATION），
// 这与真实场景「WebView2 还占着 profile 目录」完全同类。清理时先切回来。
func makeUnremovableDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "locked")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	writeFile(t, dir, "locked.txt", "locked")
	previous, err := os.Getwd()
	if err != nil {
		t.Fatalf("取当前目录失败：%v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("切目录失败：%v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(previous)
		_ = os.RemoveAll(dir)
	})
	return dir
}

// hasWarning 判断 warnings 里是否有包含 needle 的条目。
func hasWarning(warnings []string, needle string) bool {
	for _, warning := range warnings {
		if strings.Contains(warning, needle) {
			return true
		}
	}
	return false
}
