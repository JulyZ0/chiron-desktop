package ops

// config.go 迁移 config.cjs（358 行）与它依赖的 defaults/global-shortcut 片段。
//
// 三条通道：
//
//	desktop:get-device-settings → ConfigService.GetDeviceSettings
//	desktop:test-api-url        → ConfigService.TestAPIURL
//	desktop:set-api-url         → ConfigService.SetAPIURL（跨 2f/2c，主承载在 config.cjs）
//
// 三个必须照抄的细节（写错就等于用户丢配置）：
//
//  1. 默认值合并顺序：先 shape（补默认、纠正类型）→ 再 sanitizePatch（校验 patch）
//     → 再 mergeDeep（patch 覆盖 shaped 结果，undefined 跳过）→ 再 toDiskShape（落盘形状）
//     → 最后按「未选模式就删掉 mode 键」的规则决定 mode 是否写盘。反了这个顺序，
//     patch 里的空串会把已有的 ui.locale 冲掉。
//  2. 读取容错：文件不存在 → exists=false；JSON 坏 → exists=true 但 data={}。
//     后者决定 needsMigration/legacyCloudDetected 的判定，不能合并成同一条分支。
//  3. 落盘保留未知键：只覆盖 KNOWN_KEYS，其余原样写回，避免未来版本写的字段被旧代码抹掉。
//
// 主动加固（与源实现的差异，行为对外不可观测）：config.json 用「写 .tmp 再 rename」落盘，
// 源实现是 writeFileSync 原地截断。半截文件的容错两条路径都在，但原子写能杜绝
// 「写到一半断电 → 配置全丢」这种真实损失。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// ModeLocal / ModeCloud 对应 config.cjs:13 的 MODES。
	ModeLocal = "local"
	ModeCloud = "cloud"
	// NewInstallMode 对应 NEW_INSTALL_MODE。
	NewInstallMode = ModeLocal

	configFileName = "config.json"

	// defaultQuickAskBinding 抄自 global-shortcut.cjs:3；只用于默认值，
	// 真正的校验逻辑见 normalizeBindingValue。
	defaultQuickAskBinding = "CommandOrControl+Alt+Space"
)

// Modes 对应 config.cjs:13。
var Modes = []string{ModeLocal, ModeCloud}

// ModeLabels 对应 MODE_LABELS。
var ModeLabels = map[string]string{ModeLocal: "本地模式", ModeCloud: "云端模式"}

// errNoUserDataDir 表示既没有 CHIRON_DESKTOP_USER_DATA，也拿不到 appData。
var errNoUserDataDir = errors.New("ops: 无法确定 userData 目录")

// DeviceLocal / DeviceUI / DeviceMigration / DeviceSetup / DeviceShortcuts
// 是 DeviceSettings 的嵌套块，字段名必须与 shapeDeviceSettings 的返回面一致。
type DeviceLocal struct {
	DataDir       string `json:"dataDir"`
	LastStartedAt string `json:"lastStartedAt"`
}

type DeviceUI struct {
	Locale string `json:"locale"`
	Theme  string `json:"theme"`
}

type DeviceMigration struct {
	LegacyCloudDetected bool   `json:"legacyCloudDetected"`
	ModeChosenAt        string `json:"modeChosenAt"`
}

type DeviceSetup struct {
	PendingAPIURL bool `json:"pendingApiUrl"`
}

type DeviceShortcuts struct {
	QuickAsk string `json:"quickAsk"`
}

// DeviceSettings 是 shapeDeviceSettings 的返回面。
//
// 前端 `src/stores/device.ts` 的 DeviceSettings 只读其中一部分，多出来的
// needsMigration / needsModeChoice / modeChosen / setup / shortcuts 由设置页与
// 首启流程使用，一个都不能省。
type DeviceSettings struct {
	Mode            string          `json:"mode"`
	APIURL          string          `json:"apiUrl"`
	AllowInsecure   bool            `json:"allowInsecure"`
	Local           DeviceLocal     `json:"local"`
	UI              DeviceUI        `json:"ui"`
	Migration       DeviceMigration `json:"migration"`
	Setup           DeviceSetup     `json:"setup"`
	Shortcuts       DeviceShortcuts `json:"shortcuts"`
	NeedsMigration  bool            `json:"needsMigration"`
	NeedsModeChoice bool            `json:"needsModeChoice"`
	ModeChosen      bool            `json:"modeChosen"`
}

// DefaultDeviceSettings 对应 DEFAULT_DEVICE_SETTINGS。
var DefaultDeviceSettings = DeviceSettings{
	Mode:          NewInstallMode,
	APIURL:        "",
	AllowInsecure: false,
	Local:         DeviceLocal{},
	UI:            DeviceUI{Locale: "zh-CN", Theme: "system"},
	Migration:     DeviceMigration{},
	Setup:         DeviceSetup{},
	Shortcuts:     DeviceShortcuts{QuickAsk: defaultQuickAskBinding},
}

// knownKeys 对应 KNOWN_KEYS：写入时只覆盖这些键，其余原样保留。
var knownKeys = map[string]bool{
	"mode":           true,
	"apiUrl":         true,
	"allowInsecure":  true,
	"local":          true,
	"ui":             true,
	"migration":      true,
	"setup":          true,
	"shortcuts":      true,
	"needsMigration": true,
	"modeChosen":     true,
}

// reasonError 携带源实现 err.reason 的语义（saveApiUrl 会把它挂到 Error 上）。
type reasonError struct {
	Reason  string
	Message string
}

func (e *reasonError) Error() string { return e.Message }

// reasonOf 取出错误里的 reason 码，没有就返回空串。
func reasonOf(err error) string {
	var target *reasonError
	if errors.As(err, &target) {
		return target.Reason
	}
	return ""
}

// asString 对应 config.cjs:28 的 asString：非字符串一律当空串。
func asString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// asObject 对应 isPlainObject 的取用侧：非对象返回空 map。
func asObject(value any) map[string]any {
	if object, ok := value.(map[string]any); ok && object != nil {
		return object
	}
	return map[string]any{}
}

// normalizeAPIURLValue 对应 config.cjs:36 的 normalizeApiUrl：
// 去空白、去尾部斜杠、必须能解析且是 http(s)，返回**带路径**的串（不取 origin）。
func normalizeAPIURLValue(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", errors.New("地址格式不正确，需要形如 http://127.0.0.1:8080")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", errors.New("只支持 http:// 或 https://")
	}
	return trimmed, nil
}

// jsString 对应 JS 的 `String(value || ”)`：sanitizePatch 里的 apiUrl 用的是
// normalizeApiUrl，而它拿到的是 String(...) 的结果——数字 123 会变成 "123" 再解析失败，
// 这与 shapeDeviceSettings 里 asString 的「非字符串即空串」不是同一条口径。
func jsString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return fmt.Sprint(value)
	}
}

// normalizeModeValue 对应 config.cjs:51 的 normalizeMode。
func normalizeModeValue(raw any) (string, error) {
	text := ""
	if raw != nil {
		text = strings.ToLower(strings.TrimSpace(fmt.Sprint(raw)))
	}
	for _, mode := range Modes {
		if mode == text {
			return text, nil
		}
	}
	return "", fmt.Errorf("运行模式只能是 %s，收到 %s", strings.Join(Modes, " / "), jsonValue(raw))
}

// jsonValue 近似 JSON.stringify：用于错误文案里的回显。
func jsonValue(value any) string {
	if value == nil {
		return "null"
	}
	if text, ok := value.(string); ok {
		return fmt.Sprintf("%q", text)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(encoded)
}

// shapeDeviceSettings 对应 config.cjs:93 的 shapeDeviceSettings：
// 补默认值、纠正类型，并推出 needsMigration / needsModeChoice / modeChosen。
func shapeDeviceSettings(raw map[string]any, configExists bool) DeviceSettings {
	src := raw
	if src == nil {
		src = map[string]any{}
	}
	declaredMode := ""
	if mode, err := normalizeModeValue(src["mode"]); err == nil {
		declaredMode = mode
	}
	apiURL := asString(src["apiUrl"])
	local := asObject(src["local"])
	ui := asObject(src["ui"])
	migration := asObject(src["migration"])
	setup := asObject(src["setup"])
	shortcuts := asObject(src["shortcuts"])

	modeChosen := declaredMode != ""
	needsMigration := configExists && !modeChosen
	needsModeChoice := !modeChosen
	legacyCloudDetected := truthy(migration["legacyCloudDetected"]) || (needsMigration && apiURL != "")

	out := DeviceSettings{
		Mode:          declaredMode,
		APIURL:        apiURL,
		AllowInsecure: src["allowInsecure"] == true,
		Local: DeviceLocal{
			DataDir:       asString(local["dataDir"]),
			LastStartedAt: asString(local["lastStartedAt"]),
		},
		UI: DeviceUI{
			Locale: firstNonEmptyString(asString(ui["locale"]), DefaultDeviceSettings.UI.Locale),
			Theme:  firstNonEmptyString(asString(ui["theme"]), DefaultDeviceSettings.UI.Theme),
		},
		Migration: DeviceMigration{
			LegacyCloudDetected: legacyCloudDetected,
			ModeChosenAt:        asString(migration["modeChosenAt"]),
		},
		Setup:           DeviceSetup{PendingAPIURL: truthy(setup["pendingApiUrl"])},
		Shortcuts:       DeviceShortcuts{QuickAsk: asString(shortcuts["quickAsk"])},
		NeedsMigration:  needsMigration,
		NeedsModeChoice: needsModeChoice,
		ModeChosen:      modeChosen,
	}
	if out.Mode == "" {
		out.Mode = NewInstallMode
	}
	return out
}

// truthy 对应 JS 的 Boolean(value)（只覆盖 JSON 里可能出现的类型）。
func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case float64:
		return typed != 0
	case map[string]any:
		return true
	case []any:
		return true
	default:
		return true
	}
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// mergeDeep 对应 config.cjs:139 的 mergeDeep：只递归普通对象，其余直接覆盖，
// undefined（Go 里等于键不存在）跳过。
func mergeDeep(base, patch map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(patch))
	for key, value := range base {
		out[key] = value
	}
	for key, value := range patch {
		if value == nil {
			continue
		}
		if nested, ok := value.(map[string]any); ok {
			out[key] = mergeDeep(asObject(out[key]), nested)
			continue
		}
		out[key] = value
	}
	return out
}

// sanitizePatch 对应 config.cjs:149 的 sanitizePatch：只认 KNOWN_KEYS，
// 值不合法时**抛错**（源实现 normalizeMode / normalizeApiUrl 都是 throw），
// 而不是静默丢弃——静默丢弃会让「保存失败」看起来像成功。
func sanitizePatch(patch map[string]any) (map[string]any, error) {
	src := patch
	if src == nil {
		src = map[string]any{}
	}
	out := map[string]any{}
	if value, ok := src["mode"]; ok {
		mode, err := normalizeModeValue(value)
		if err != nil {
			return nil, err
		}
		out["mode"] = mode
	}
	if value, ok := src["apiUrl"]; ok {
		apiURL, err := normalizeAPIURLValue(jsString(value))
		if err != nil {
			return nil, err
		}
		out["apiUrl"] = apiURL
	}
	if value, ok := src["allowInsecure"]; ok {
		out["allowInsecure"] = value == true
	}
	if value, ok := src["local"]; ok {
		local := asObject(value)
		block := map[string]any{}
		for _, key := range []string{"dataDir", "lastStartedAt"} {
			if raw, present := local[key]; present {
				block[key] = asString(raw)
			}
		}
		out["local"] = block
	}
	if value, ok := src["ui"]; ok {
		ui := asObject(value)
		block := map[string]any{}
		for _, key := range []string{"locale", "theme"} {
			if raw, present := ui[key]; present {
				block[key] = asString(raw)
			}
		}
		out["ui"] = block
	}
	if value, ok := src["migration"]; ok {
		migration := asObject(value)
		block := map[string]any{}
		if raw, present := migration["legacyCloudDetected"]; present {
			block["legacyCloudDetected"] = truthy(raw)
		}
		if raw, present := migration["modeChosenAt"]; present {
			block["modeChosenAt"] = asString(raw)
		}
		out["migration"] = block
	}
	if value, ok := src["setup"]; ok {
		setup := asObject(value)
		block := map[string]any{}
		if raw, present := setup["pendingApiUrl"]; present {
			block["pendingApiUrl"] = truthy(raw)
		}
		out["setup"] = block
	}
	if value, ok := src["shortcuts"]; ok {
		shortcuts := asObject(value)
		block := map[string]any{}
		if raw, present := shortcuts["quickAsk"]; present {
			// 源实现：normalizeBinding 不通过就整键不写（保留旧值），不抛错。
			if binding, ok := normalizeBindingValue(asString(raw)); ok {
				block["quickAsk"] = binding
			}
		}
		out["shortcuts"] = block
	}
	return out, nil
}

// toDiskShape 对应 config.cjs:195 的 toDiskShape：落盘形状（mode 必须是合法值）。
func toDiskShape(settings map[string]any) (map[string]any, error) {
	local := asObject(settings["local"])
	ui := asObject(settings["ui"])
	migration := asObject(settings["migration"])
	setup := asObject(settings["setup"])
	shortcuts := asObject(settings["shortcuts"])
	mode, err := normalizeModeValue(settings["mode"])
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"mode":          mode,
		"apiUrl":        asString(settings["apiUrl"]),
		"allowInsecure": settings["allowInsecure"] == true,
		"local": map[string]any{
			"dataDir":       asString(local["dataDir"]),
			"lastStartedAt": asString(local["lastStartedAt"]),
		},
		"ui": map[string]any{
			"locale": firstNonEmptyString(asString(ui["locale"]), DefaultDeviceSettings.UI.Locale),
			"theme":  firstNonEmptyString(asString(ui["theme"]), DefaultDeviceSettings.UI.Theme),
		},
		"migration": map[string]any{
			"legacyCloudDetected": truthy(migration["legacyCloudDetected"]),
			"modeChosenAt":        asString(migration["modeChosenAt"]),
		},
		"setup":     map[string]any{"pendingApiUrl": truthy(setup["pendingApiUrl"])},
		"shortcuts": map[string]any{"quickAsk": asString(shortcuts["quickAsk"])},
	}, nil
}

// settingsToMap 把 shaped 结果转回 map，供 mergeDeep 使用（含派生布尔量，
// 因为源实现的 `!next.modeChosen` 判定读的就是 shaped 结果）。
func settingsToMap(settings DeviceSettings) map[string]any {
	return map[string]any{
		"mode":          settings.Mode,
		"apiUrl":        settings.APIURL,
		"allowInsecure": settings.AllowInsecure,
		"local": map[string]any{
			"dataDir":       settings.Local.DataDir,
			"lastStartedAt": settings.Local.LastStartedAt,
		},
		"ui": map[string]any{
			"locale": settings.UI.Locale,
			"theme":  settings.UI.Theme,
		},
		"migration": map[string]any{
			"legacyCloudDetected": settings.Migration.LegacyCloudDetected,
			"modeChosenAt":        settings.Migration.ModeChosenAt,
		},
		"setup":          map[string]any{"pendingApiUrl": settings.Setup.PendingAPIURL},
		"shortcuts":      map[string]any{"quickAsk": settings.Shortcuts.QuickAsk},
		"needsMigration": settings.NeedsMigration,
		"modeChosen":     settings.ModeChosen,
	}
}

// ── 快捷键归一化（global-shortcut.cjs:24 的等价子集） ───────────────────────
//
// 为什么在这里重复一份：02-shell.md 规定组间不互相 import，2a 的 normalizeBinding
// 是包内非导出函数。只有 config 的 sanitizePatch 需要「校验 + 归一化后写回」，
// 因此这里保留完整规则（长度、修饰键、规范化大小写），与 2a 逐条对齐。

const maxBindingLength = 128

var modifierWords = []string{
	"commandorcontrol", "cmdorctrl", "command", "cmd", "control", "ctrl",
	"alt", "option", "altgr", "shift", "super", "meta",
}

// normalizeBindingValue 对应 global-shortcut.cjs normalizeBinding。
// 返回 (归一化串, 是否合法)；空串是合法值（表示禁用）。
func normalizeBindingValue(value string) (string, bool) {
	if len(value) > maxBindingLength {
		return "", false
	}
	binding := strings.Join(strings.Fields(value), "")
	if binding == "" {
		return "", true
	}
	parts := strings.Split(binding, "+")
	key := parts[len(parts)-1]
	if key == "" {
		return "", false
	}
	modifiers := parts[:len(parts)-1]
	if len(modifiers) == 0 {
		return "", false
	}
	canonical := make([]string, 0, len(modifiers))
	for _, part := range modifiers {
		name, ok := canonicalModifier(part)
		if !ok {
			return "", false
		}
		canonical = append(canonical, name)
	}
	return strings.Join(append(canonical, key), "+"), true
}

// canonicalModifier 对应 global-shortcut.cjs:37 的 canonical 映射。
func canonicalModifier(part string) (string, bool) {
	matched := false
	for _, word := range modifierWords {
		if strings.EqualFold(part, word) {
			matched = true
			break
		}
	}
	if !matched {
		return "", false
	}
	switch strings.ToLower(part) {
	case "cmdorctrl", "commandorcontrol":
		return "CommandOrControl", true
	case "cmd", "command":
		return "Command", true
	case "ctrl", "control":
		return "Control", true
	case "option", "alt":
		return "Alt", true
	case "super", "meta":
		return "Super", true
	case "altgr":
		return "AltGr", true
	default:
		return "Shift", true
	}
}

// ── 设置仓储 ────────────────────────────────────────────────────────────────

// settingsStore 是 config.cjs 的读写内核，持有 opsEnv（目录 + 时钟 + HTTP）。
type settingsStore struct {
	env *opsEnv
}

func newSettingsStore(env *opsEnv) *settingsStore { return &settingsStore{env: env} }

// path 对应 configPath。
func (s *settingsStore) path() (string, error) {
	dir, err := s.env.userData()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, configFileName), nil
}

// readFile 对应 readConfigFile：三种容错分支必须分开。
func (s *settingsStore) readFile() (map[string]any, bool) {
	file, err := s.path()
	if err != nil {
		return map[string]any{}, false
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return map[string]any{}, false
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		// 源实现：语法错误 → exists=true 但 data={}（这会触发 needsMigration 判定）。
		return map[string]any{}, true
	}
	object, ok := parsed.(map[string]any)
	if !ok {
		return map[string]any{}, true
	}
	return object, true
}

// read 对应 readConfig。
func (s *settingsStore) read() map[string]any {
	data, _ := s.readFile()
	return data
}

// write 对应 writeConfig，但落盘改成原子写（见文件头）。
func (s *settingsStore) write(data map[string]any) error {
	file, err := s.path()
	if err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(file, encoded, 0o600)
}

// readDeviceSettings 对应 readDeviceSettings。
func (s *settingsStore) readDeviceSettings() DeviceSettings {
	data, exists := s.readFile()
	return shapeDeviceSettings(data, exists)
}

// resolveMode 对应 resolveMode：CHIRON_DESKTOP_MODE 优先。
func (s *settingsStore) resolveMode(settings DeviceSettings) string {
	if fromEnv := strings.ToLower(strings.TrimSpace(os.Getenv(envDesktopMode))); fromEnv != "" {
		for _, mode := range Modes {
			if mode == fromEnv {
				return fromEnv
			}
		}
	}
	if mode, err := normalizeModeValue(settings.Mode); err == nil {
		return mode
	}
	return NewInstallMode
}

// readRuntimeDeviceSettings 对应 readRuntimeDeviceSettings（通道 #63）。
func (s *settingsStore) readRuntimeDeviceSettings() DeviceSettings {
	settings := s.readDeviceSettings()
	settings.Mode = s.resolveMode(settings)
	return settings
}

// resolveAPIURL 对应 resolveApiUrl：非 cloud 模式一律空串；CHIRON_API_URL 优先。
func (s *settingsStore) resolveAPIURL(settings DeviceSettings) string {
	if s.resolveMode(settings) != ModeCloud {
		return ""
	}
	if fromEnv := strings.TrimSpace(os.Getenv(envAPIURL)); fromEnv != "" {
		if apiURL, err := normalizeAPIURLValue(fromEnv); err == nil {
			return apiURL
		}
		return ""
	}
	if apiURL, err := normalizeAPIURLValue(settings.APIURL); err == nil {
		return apiURL
	}
	return ""
}

// saveDeviceSettings 对应 saveDeviceSettings（config.cjs:232）。
func (s *settingsStore) saveDeviceSettings(patch map[string]any) (DeviceSettings, error) {
	data, _ := s.readFile()
	current := shapeDeviceSettings(data, true)
	cleaned, err := sanitizePatch(patch)
	if err != nil {
		return DeviceSettings{}, err
	}
	next := mergeDeep(settingsToMap(current), cleaned)

	disk := map[string]any{}
	for key, value := range data {
		if !knownKeys[key] {
			disk[key] = value
		}
	}
	shape, err := toDiskShape(next)
	if err != nil {
		return DeviceSettings{}, err
	}
	// 源实现：还没选模式、且这次 patch 也没给 mode，就干脆不写 mode 键。
	if !truthy(next["modeChosen"]) {
		if _, cameFromPatch := cleaned["mode"]; !cameFromPatch {
			delete(shape, "mode")
		}
	}
	for key, value := range shape {
		disk[key] = value
	}
	if err := s.write(disk); err != nil {
		return DeviceSettings{}, err
	}
	return shapeDeviceSettings(disk, true), nil
}

// saveMode 对应 saveMode：写模式并记录切换时间、清掉迁移标记。
func (s *settingsStore) saveMode(mode string) (string, error) {
	nextMode, err := normalizeModeValue(mode)
	if err != nil {
		return "", err
	}
	settings, err := s.saveDeviceSettings(map[string]any{
		"mode": nextMode,
		"migration": map[string]any{
			"legacyCloudDetected": false,
			"modeChosenAt":        s.env.nowTime().UTC().Format("2006-01-02T15:04:05.000Z"),
		},
	})
	if err != nil {
		return "", err
	}
	return settings.Mode, nil
}

// clearMode 对应 clearMode：删掉 mode 键并清空 modeChosenAt。
func (s *settingsStore) clearMode() DeviceSettings {
	data, _ := s.readFile()
	disk := make(map[string]any, len(data))
	for key, value := range data {
		disk[key] = value
	}
	delete(disk, "mode")
	migration := asObject(disk["migration"])
	copied := make(map[string]any, len(migration))
	for key, value := range migration {
		copied[key] = value
	}
	copied["modeChosenAt"] = ""
	disk["migration"] = copied
	_ = s.write(disk)
	return s.readDeviceSettings()
}

// saveAPIURL 对应 saveApiUrl：策略先过（api-url-policy），再落盘。
func (s *settingsStore) saveAPIURL(raw string, allowInsecure bool) (string, error) {
	verdict := classifyAPIURL(raw, allowInsecure)
	if !verdict.OK {
		return "", &reasonError{Reason: verdict.Reason, Message: verdict.Message}
	}
	settings, err := s.saveDeviceSettings(map[string]any{
		"apiUrl":        verdict.URL,
		"allowInsecure": allowInsecure,
	})
	if err != nil {
		return "", err
	}
	return settings.APIURL, nil
}

// markAPIURLPending 对应 markApiUrlPending。
func (s *settingsStore) markAPIURLPending(pending bool) error {
	settings, err := s.saveDeviceSettings(map[string]any{
		"setup": map[string]any{"pendingApiUrl": pending},
	})
	if err != nil {
		return err
	}
	_ = settings
	return nil
}

// consumeAPIURLPending 对应 consumeApiUrlPending：读过一次就清标记。
func (s *settingsStore) consumeAPIURLPending() bool {
	if !s.readDeviceSettings().Setup.PendingAPIURL {
		return false
	}
	_ = s.markAPIURLPending(false)
	return true
}

// tokenOrigin 对应 token-origin.cjs normalizeOrigin 的**比较用途子集**：
// 只用来判断「服务地址换了没有」，因此统一成 protocol://host:port。
func tokenOrigin(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	parsed, err := url.Parse(text)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return ""
	}
	port := parsed.Port()
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return scheme + "://" + net.JoinHostPort(host, port)
}

// clearDeviceToken 等价 2c 的 token-store.clearToken()：删掉 token.bin。
//
// 源实现的 tokenStore.clearToken 就是 fs.rm(token.bin)（token-store.cjs），
// 所以这里直接删文件，不需要 import 2c。
func (s *settingsStore) clearDeviceToken() bool {
	dir, err := s.env.userData()
	if err != nil {
		return false
	}
	return removeFileIfExists(filepath.Join(dir, tokenFileName))
}

// probe 对应 config.cjs:319 的 probe：GET <base>/health，5 秒超时。
func (s *settingsStore) probe(apiURL string) error {
	base, err := normalizeAPIURLValue(apiURL)
	if err != nil {
		return err
	}
	if base == "" {
		return errors.New("请先填写服务地址")
	}
	client := s.env.httpClient
	if client == nil {
		client = &http.Client{Timeout: probeTimeout}
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/health", nil)
	if err != nil {
		return errors.New("连接失败")
	}
	response, err := client.Do(request)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || isTimeoutError(err) {
			return errors.New("连接超时（5 秒）")
		}
		return errors.New(messageOr(err.Error(), "连接失败"))
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		_ = response.Body.Close()
	}()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("服务返回 %d", response.StatusCode)
	}
	return nil
}

func isTimeoutError(err error) bool {
	var netErr net.Error
	if errors.As(err, &netErr) {
		return netErr.Timeout()
	}
	return false
}

func messageOr(message, fallback string) string {
	if strings.TrimSpace(message) == "" {
		return fallback
	}
	return message
}

// removeFileIfExists 对应 fs.promises.rm(path, {force:true})：不存在也算成功。
func removeFileIfExists(file string) bool {
	if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false
	}
	return true
}

// ── ConfigService（3 条通道） ───────────────────────────────────────────────

// SetAPIURLOptions 对应 `desktop:set-api-url` 的第二个参数。
type SetAPIURLOptions struct {
	AllowInsecure bool `json:"allowInsecure"`
}

// ConfigService 迁移通道 #61/#62/#63。
type ConfigService struct {
	env   *opsEnv
	store *settingsStore
}

// NewConfigService 构造配置服务。
func NewConfigService(env *opsEnv) *ConfigService {
	return &ConfigService{env: env, store: newSettingsStore(env)}
}

// ServiceName 覆盖 Wails 服务名。
func (s *ConfigService) ServiceName() string { return "OpsConfig" }

// GetDeviceSettings 对应 `desktop:get-device-settings`（main.cjs:2494）。
func (s *ConfigService) GetDeviceSettings() DeviceSettings {
	return s.store.readRuntimeDeviceSettings()
}

// TestAPIURL 对应 `desktop:test-api-url`（main.cjs:2409）：成功返回 true，失败返回错误。
func (s *ConfigService) TestAPIURL(apiURL string) (bool, error) {
	if err := s.store.probe(apiURL); err != nil {
		return false, err
	}
	return true, nil
}

// SetAPIURL 对应 `desktop:set-api-url`（main.cjs:2426）。
//
// 顺序照抄源实现：先记旧 origin → 落盘新地址 → origin 变了就清 token →
// cloud 模式下重启，否则切到 cloud（切模式本体属 2c，走注入钩子）。
func (s *ConfigService) SetAPIURL(apiURL string, options *SetAPIURLOptions) (bool, error) {
	allowInsecure := options != nil && options.AllowInsecure
	before := tokenOrigin(s.store.readDeviceSettings().APIURL)
	if _, err := s.store.saveAPIURL(apiURL, allowInsecure); err != nil {
		return false, err
	}
	after := tokenOrigin(s.store.readDeviceSettings().APIURL)
	if before != after {
		if !s.store.clearDeviceToken() {
			s.env.log.Warn("服务地址已切换，但旧登录凭据清除失败", "before", before, "after", after)
		} else {
			s.env.log.Info("服务地址已切换，已清除旧登录凭据", "before", before, "after", after)
		}
	}
	if s.store.resolveMode(s.store.readDeviceSettings()) == ModeCloud {
		if s.env.relaunch != nil {
			s.env.relaunch()
		}
		return true, nil
	}
	if switchMode := s.env.switchModeHook(); switchMode != nil {
		if err := switchMode(ModeCloud, true); err != nil {
			return false, err
		}
	}
	return true, nil
}
