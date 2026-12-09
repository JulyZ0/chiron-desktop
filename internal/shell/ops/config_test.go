package ops

// config_test.go：配置往返、默认值合并顺序、落盘形状、地址探测。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestShapeDeviceSettingsDefaults(t *testing.T) {
	// 文件不存在：configExists=false → 不该报 needsMigration（那是升级场景）。
	settings := shapeDeviceSettings(map[string]any{}, false)
	if settings.Mode != NewInstallMode {
		t.Fatalf("缺省模式应为 %s，得到 %q", NewInstallMode, settings.Mode)
	}
	if settings.UI.Locale != "zh-CN" || settings.UI.Theme != "system" {
		t.Fatalf("ui 默认值不对：%+v", settings.UI)
	}
	if settings.NeedsModeChoice != true || settings.ModeChosen != false {
		t.Fatalf("未选模式的判定不对：%+v", settings)
	}
	if settings.NeedsMigration {
		t.Fatal("文件不存在时不该判定为「需要迁移」")
	}
	if settings.Shortcuts.QuickAsk != "" {
		t.Fatalf("未写过的快捷键应为空串（不是默认绑定）：%q", settings.Shortcuts.QuickAsk)
	}
}

func TestShapeDeviceSettingsLegacyCloud(t *testing.T) {
	// 文件存在 + 没有 mode + 有 apiUrl → 判定为旧云端安装。
	settings := shapeDeviceSettings(map[string]any{"apiUrl": "https://api.example.com"}, true)
	if !settings.NeedsMigration || !settings.Migration.LegacyCloudDetected {
		t.Fatalf("旧云端安装判定失败：%+v", settings)
	}
	// 非法 mode 会被当成「没选过」。
	invalid := shapeDeviceSettings(map[string]any{"mode": "weird"}, true)
	if invalid.ModeChosen || invalid.Mode != NewInstallMode {
		t.Fatalf("非法 mode 应回落到默认且 modeChosen=false：%+v", invalid)
	}
}

func TestConfigRoundTripPreservesUnknownKeys(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	dir, _ := env.userData()
	// 预置一个「未来版本」写的字段，落盘时必须保留。
	writeFile(t, dir, configFileName, `{"futureFlag":42,"ui":{"locale":"ja-JP","theme":"dark"}}`)

	store := newSettingsStore(env)
	settings, err := store.saveDeviceSettings(map[string]any{
		"apiUrl": "http://127.0.0.1:8080/",
		"ui":     map[string]any{"theme": "light"},
	})
	if err != nil {
		t.Fatalf("保存失败：%v", err)
	}
	if settings.APIURL != "http://127.0.0.1:8080" {
		t.Fatalf("apiUrl 应去掉尾部斜杠：%q", settings.APIURL)
	}
	if settings.UI.Theme != "light" {
		t.Fatalf("theme 未更新：%q", settings.UI.Theme)
	}
	// 关键：patch 没提 locale，默认值合并顺序不能把已有值冲掉。
	if settings.UI.Locale != "ja-JP" {
		t.Fatalf("locale 被冲掉了：%q", settings.UI.Locale)
	}

	raw, err := os.ReadFile(filepath.Join(dir, configFileName))
	if err != nil {
		t.Fatalf("读回配置失败：%v", err)
	}
	var disk map[string]any
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatalf("落盘 JSON 不合法：%v", err)
	}
	if disk["futureFlag"] != float64(42) {
		t.Fatalf("未知键未保留：%+v", disk)
	}
	if _, ok := disk["mode"]; ok {
		t.Fatalf("还没选模式时不该写 mode 键：%+v", disk)
	}
}

func TestSaveDeviceSettingsWriteShape(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	store := newSettingsStore(env)
	if _, err := store.saveMode(ModeCloud); err != nil {
		t.Fatalf("saveMode 失败：%v", err)
	}
	raw, err := os.ReadFile(mustPath(t, env))
	if err != nil {
		t.Fatalf("读回配置失败：%v", err)
	}
	var disk map[string]any
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatalf("落盘 JSON 不合法：%v", err)
	}
	if disk["mode"] != ModeCloud {
		t.Fatalf("mode 未写盘：%+v", disk)
	}
	migration, _ := disk["migration"].(map[string]any)
	if migration["modeChosenAt"] == "" || migration["modeChosenAt"] == nil {
		t.Fatalf("modeChosenAt 未写：%+v", migration)
	}
	if migration["legacyCloudDetected"] != false {
		t.Fatalf("切模式应清掉 legacyCloudDetected：%+v", migration)
	}
	// 落盘键集合必须与 toDiskShape 一致（不多不少）。
	for _, key := range []string{"mode", "apiUrl", "allowInsecure", "local", "ui", "migration", "setup", "shortcuts"} {
		if _, ok := disk[key]; !ok {
			t.Fatalf("落盘缺少键 %s：%+v", key, disk)
		}
	}
}

func TestSaveDeviceSettingsRejectsInvalidPatch(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	store := newSettingsStore(env)
	if _, err := store.saveDeviceSettings(map[string]any{"mode": "hybrid"}); err == nil {
		t.Fatal("非法模式必须报错，不能静默丢弃")
	}
	if _, err := store.saveDeviceSettings(map[string]any{"apiUrl": "ftp://example.com"}); err == nil {
		t.Fatal("非 http(s) 地址必须报错")
	}
	// 快捷键不合法是「整键不写」，不是报错（与源实现一致）。
	settings, err := store.saveDeviceSettings(map[string]any{
		"shortcuts": map[string]any{"quickAsk": "Ctrl"},
	})
	if err != nil {
		t.Fatalf("非法快捷键不该报错：%v", err)
	}
	if settings.Shortcuts.QuickAsk != "" {
		t.Fatalf("非法快捷键不该写盘：%q", settings.Shortcuts.QuickAsk)
	}
	// 合法快捷键会被规范化后写盘。
	settings, err = store.saveDeviceSettings(map[string]any{
		"shortcuts": map[string]any{"quickAsk": "ctrl+alt+space"},
	})
	if err != nil {
		t.Fatalf("合法快捷键保存失败：%v", err)
	}
	if settings.Shortcuts.QuickAsk != "Control+Alt+space" {
		t.Fatalf("快捷键未规范化：%q", settings.Shortcuts.QuickAsk)
	}
}

func TestConfigCorruptFileCountsAsExisting(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	dir, _ := env.userData()
	writeFile(t, dir, configFileName, "{ this is not json")
	settings := newSettingsStore(env).readDeviceSettings()
	// JSON 坏 → exists=true + data={} → needsMigration=true（源实现的分支差异）。
	if !settings.NeedsMigration {
		t.Fatalf("损坏的 config.json 应被当成「存在但没选模式」：%+v", settings)
	}
}

func TestResolveModeAndAPIURL(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	store := newSettingsStore(env)
	if _, err := store.saveDeviceSettings(map[string]any{
		"mode":   ModeCloud,
		"apiUrl": "https://api.example.com/base/",
	}); err != nil {
		t.Fatalf("预置配置失败：%v", err)
	}
	settings := store.readDeviceSettings()
	if got := store.resolveMode(settings); got != ModeCloud {
		t.Fatalf("模式应为 cloud：%q", got)
	}
	if got := store.resolveAPIURL(settings); got != "https://api.example.com/base" {
		t.Fatalf("cloud 模式应给出地址（保留路径）：%q", got)
	}

	t.Setenv(envDesktopMode, "LOCAL")
	if got := store.resolveMode(settings); got != ModeLocal {
		t.Fatalf("CHIRON_DESKTOP_MODE 应优先且大小写不敏感：%q", got)
	}
	if got := store.resolveAPIURL(settings); got != "" {
		t.Fatalf("非 cloud 模式必须返回空地址：%q", got)
	}

	t.Setenv(envDesktopMode, "cloud")
	t.Setenv(envAPIURL, "http://127.0.0.1:9000")
	if got := store.resolveAPIURL(settings); got != "http://127.0.0.1:9000" {
		t.Fatalf("CHIRON_API_URL 应优先：%q", got)
	}
	t.Setenv(envAPIURL, "not a url at all")
	if got := store.resolveAPIURL(settings); got != "" {
		t.Fatalf("坏地址必须回落空串：%q", got)
	}
}

func TestSaveAPIURLRejectsInsecureRemote(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	store := newSettingsStore(env)
	_, err := store.saveAPIURL("http://api.example.com", false)
	if err == nil {
		t.Fatal("远程明文地址必须被拒绝")
	}
	if reasonOf(err) != "insecure-scheme" {
		t.Fatalf("错误应带 reason=insecure-scheme，得到 %q", reasonOf(err))
	}
	saved, err := store.saveAPIURL("http://api.example.com", true)
	if err != nil || saved != "http://api.example.com" {
		t.Fatalf("显式允许明文时应保存成功：%q %v", saved, err)
	}
	if !store.readDeviceSettings().AllowInsecure {
		t.Fatal("allowInsecure 应一并落盘")
	}
}

func TestAPIURLPendingRoundTrip(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	store := newSettingsStore(env)
	if store.consumeAPIURLPending() {
		t.Fatal("初始状态不该有待确认地址")
	}
	if err := store.markAPIURLPending(true); err != nil {
		t.Fatalf("标记失败：%v", err)
	}
	if !store.consumeAPIURLPending() {
		t.Fatal("标记后应返回 true")
	}
	if store.consumeAPIURLPending() {
		t.Fatal("读完必须清掉标记")
	}
}

func TestClearMode(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	store := newSettingsStore(env)
	if _, err := store.saveMode(ModeCloud); err != nil {
		t.Fatalf("saveMode 失败：%v", err)
	}
	settings := store.clearMode()
	if settings.ModeChosen || settings.Mode != NewInstallMode {
		t.Fatalf("clearMode 后应回到未选状态：%+v", settings)
	}
	if settings.Migration.ModeChosenAt != "" {
		t.Fatalf("clearMode 应清空 modeChosenAt：%q", settings.Migration.ModeChosenAt)
	}
	raw, err := os.ReadFile(mustPath(t, env))
	if err != nil {
		t.Fatalf("读回配置失败：%v", err)
	}
	var disk map[string]any
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatalf("落盘 JSON 不合法：%v", err)
	}
	if _, ok := disk["mode"]; ok {
		t.Fatalf("clearMode 应从磁盘删掉 mode 键：%+v", disk)
	}
}

func TestProbe(t *testing.T) {
	healthy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/health" {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		writer.WriteHeader(http.StatusOK)
	}))
	defer healthy.Close()

	env := newTestEnv(t, "1.0.0", true)
	env.httpClient = healthy.Client()
	store := newSettingsStore(env)

	if err := store.probe(healthy.URL); err != nil {
		t.Fatalf("健康服务应探测通过：%v", err)
	}
	if err := store.probe(""); err == nil || !strings.Contains(err.Error(), "请先填写服务地址") {
		t.Fatalf("空地址应报「请先填写服务地址」：%v", err)
	}

	broken := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusBadGateway)
	}))
	defer broken.Close()
	env.httpClient = broken.Client()
	if err := store.probe(broken.URL); err == nil || !strings.Contains(err.Error(), "服务返回 502") {
		t.Fatalf("非 2xx 应报「服务返回 502」：%v", err)
	}

	slow := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond)
		writer.WriteHeader(http.StatusOK)
	}))
	defer slow.Close()
	env.httpClient = &http.Client{Timeout: 30 * time.Millisecond}
	if err := store.probe(slow.URL); err == nil || !strings.Contains(err.Error(), "连接超时（5 秒）") {
		t.Fatalf("超时应报「连接超时（5 秒）」：%v", err)
	}
}

func TestSetAPIURLClearsTokenOnOriginChange(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	dir, _ := env.userData()
	store := newSettingsStore(env)
	if _, err := store.saveDeviceSettings(map[string]any{
		"mode":   ModeCloud,
		"apiUrl": "https://old.example.com",
	}); err != nil {
		t.Fatalf("预置失败：%v", err)
	}
	tokenFile := writeFile(t, dir, tokenFileName, "encrypted-token")
	relaunched := 0
	env.relaunch = func() { relaunched++ }
	service := NewConfigService(env)

	if _, err := service.SetAPIURL("https://new.example.com", nil); err != nil {
		t.Fatalf("设置地址失败：%v", err)
	}
	if exists(tokenFile) {
		t.Fatal("服务地址切换后必须清掉旧登录凭据")
	}
	if relaunched != 1 {
		t.Fatalf("cloud 模式下应重启一次，实际 %d", relaunched)
	}

	// 同 origin（只是多了尾斜杠）不该清 token。
	tokenFile = writeFile(t, dir, tokenFileName, "encrypted-token")
	if _, err := service.SetAPIURL("https://new.example.com/", nil); err != nil {
		t.Fatalf("设置地址失败：%v", err)
	}
	if !exists(tokenFile) {
		t.Fatal("同 origin 不该清掉 token")
	}
}

func TestSetAPIURLSwitchesModeInLocalMode(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	switches := []string{}
	env.switchMode = func(mode string, skipAPIURLConfirm bool) error {
		switches = append(switches, mode)
		if !skipAPIURLConfirm {
			t.Fatal("set-api-url 切模式必须带 skipApiUrlConfirm")
		}
		return nil
	}
	service := NewConfigService(env)
	if _, err := service.SetAPIURL("https://api.example.com", nil); err != nil {
		t.Fatalf("设置地址失败：%v", err)
	}
	if len(switches) != 1 || switches[0] != ModeCloud {
		t.Fatalf("本地模式设地址后应切到 cloud，实际 %+v", switches)
	}
}

func TestConfigServiceGetDeviceSettings(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	service := NewConfigService(env)
	settings := service.GetDeviceSettings()
	if settings.Mode != NewInstallMode {
		t.Fatalf("首启应为本地模式：%+v", settings)
	}
	t.Setenv(envDesktopMode, ModeCloud)
	if got := service.GetDeviceSettings().Mode; got != ModeCloud {
		t.Fatalf("环境变量应覆盖运行时模式：%q", got)
	}
}

func mustPath(t *testing.T, env *opsEnv) string {
	t.Helper()
	dir, err := env.userData()
	if err != nil {
		t.Fatalf("取 userData 失败：%v", err)
	}
	return filepath.Join(dir, configFileName)
}
