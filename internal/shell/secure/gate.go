// gate.go 迁移两件事：敏感目录闸门（sensitive-store-gate.cjs）与运行模式切换
// （mode-switch.cjs）。
//
// 闸门的语义是「默认拒绝」：初始 allowed=false / reason=not-evaluated，只有
// 目录加固真的通过（ok=true）才允许写 token 与模型密钥。源实现也是这样启动的
// （main.cjs:132 建闸门，:2272 才喂结果），顺序不能反。
//
// 这里顺带把 config.json 的最小读写面（mode / apiUrl / pendingApiUrl）收进来：
// 完整的设备设置归 2f（config.cjs → ops/config.go），2c 只动它需要的三个键，
// 并且保留文件里的其它键，不覆盖别人写的内容。
package secure

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// gateReason 对应 sensitive-store-gate.cjs GATE_REASON。
const gateReason = "data-dir-acl-failed"

// clearStorages 对应 mode-switch.cjs CLEAR_STORAGES：描述源实现清理的范围。
// Wails 侧由注入的 clearStorage 按同一范围执行（没有注入就记 warning，不假装清过）。
var clearStorages = []string{"cookies", "localstorage", "indexdb", "cachestorage", "serviceworkers"}

// partitionPrefix 对应 shared.cjs PARTITION_PREFIX；partitionFor 恒返回 local 分区。
const (
	partitionPrefix = "persist:chiron-"
	partitionLocal  = partitionPrefix + "local"
)

// modeLabels 对应 config.cjs MODE_LABELS。
var modeLabels = map[string]string{"local": "本地模式", "cloud": "云端模式"}

// ── 敏感目录闸门 ────────────────────────────────────────────────────────────

// GateState 是闸门的对外快照。
type GateState struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"`
	Skipped bool   `json:"skipped"`
}

// GateRefusal 对应 sensitive-store-gate.cjs refusal()。
type GateRefusal struct {
	OK      bool   `json:"ok"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

type sensitiveGate struct {
	mu    sync.Mutex
	state GateState
	log   logger
}

// logger 只暴露本包用到的四个级别，避免把 slog 的具体类型钉死在所有文件里。
type logger interface {
	Debug(msg string, args ...any)
	Info(msg string, args ...any)
	Warn(msg string, args ...any)
	Error(msg string, args ...any)
}

func newSensitiveGate(log logger) *sensitiveGate {
	return &sensitiveGate{
		state: GateState{Allowed: false, Reason: "not-evaluated"},
		log:   log,
	}
}

// applyHardenResult 对应 sensitive-store-gate.cjs applyHardenResult。
func (g *sensitiveGate) applyHardenResult(ok bool, reason string, skipped bool) GateState {
	if reason == "" {
		if ok {
			reason = "ok"
		} else {
			reason = "unknown"
		}
	}
	g.mu.Lock()
	g.state = GateState{Allowed: ok, Reason: reason, Skipped: skipped}
	state := g.state
	g.mu.Unlock()
	if !ok {
		suffix := ""
		if skipped {
			suffix = ", skipped"
		}
		g.log.Error("敏感目录加固未通过，拒绝写入 token/secret", "reason", reason, "detail", suffix)
	}
	return state
}

func (g *sensitiveGate) isAllowed() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.state.Allowed
}

func (g *sensitiveGate) snapshot() GateState {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.state
}

func (g *sensitiveGate) refusal(kind string) GateRefusal {
	what := kind
	if what == "" {
		what = "secret"
	}
	state := g.snapshot()
	return GateRefusal{
		OK:      false,
		Reason:  gateReason,
		Message: fmt.Sprintf("敏感数据目录加固未通过（%s），已拒绝写入 %s", state.Reason, what),
	}
}

// ── 闸门的外部缝（不进 Wails 绑定面） ──────────────────────────────────────

// ApplyHardenResult 把目录加固结果喂给闸门，返回最新状态。
//
// 为什么是包级函数而不是绑定方法：Wails 会把注册服务的**所有**导出方法暴露给渲染端，
// 一旦把「喂加固结果」绑上去，前端就能自己把闸门打开（ReportHardenResult(true)），
// 等于把信任边界交给被守的一方。因此这条缝只给调用方（2d 或 main.go 的聚合逻辑）用，
// 渲染端拿不到。
//
// 目录加固属于 2d（data-dir-acl.cjs → internal/shell/device）：组间不互相 import，
// 由聚合层把结果转进来。在收到第一次回报之前闸门保持关闭，与 Electron 的启动顺序一致。
func ApplyHardenResult(ok bool, reason string, skipped bool) GateState {
	return sharedEnv().gate.applyHardenResult(ok, reason, skipped)
}

// GateStatus 返回当前闸门状态（进程内只读视图，不含凭据）。
func GateStatus() GateState { return sharedEnv().gate.snapshot() }

// ── config.json 的最小读写面 ────────────────────────────────────────────────

// deviceSettings 是 config.cjs readDeviceSettings 里本组用得到的字段子集。
type deviceSettings struct {
	mode          string
	modeChosen    bool
	apiURL        string
	pendingAPIURL bool
	exists        bool
}

func (e *secureEnv) configFile() (string, error) { return e.credentialPath(configFileName) }

// readConfigObject 对应 config.cjs readConfigFile：读不到/解析失败都退化成「空配置」，
// 第二返回值表示文件是否存在（供 needsMigration 判断用）。
func (e *secureEnv) readConfigObject() (map[string]any, bool) {
	file, err := e.configFile()
	if err != nil {
		return map[string]any{}, false
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return map[string]any{}, false
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		// 语法错误：文件存在但内容坏掉，源实现返回 {exists:true, data:{}}。
		return map[string]any{}, true
	}
	object, ok := parsed.(map[string]any)
	if !ok {
		return map[string]any{}, true
	}
	return object, true
}

func (e *secureEnv) writeConfigObject(disk map[string]any) error {
	file, err := e.configFile()
	if err != nil {
		return err
	}
	payload, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return err
	}
	// config.json 里没有凭据；权限沿用源实现（Node 默认 0666 & umask），不额外放宽。
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return os.WriteFile(file, payload, 0o600)
}

func shapeDeviceSettings(disk map[string]any, exists bool) deviceSettings {
	declared := ""
	if raw, ok := disk["mode"].(string); ok {
		declared = strings.TrimSpace(strings.ToLower(raw))
	}
	if declared != "local" && declared != "cloud" {
		declared = ""
	}
	apiURL := ""
	if raw, ok := disk["apiUrl"].(string); ok {
		apiURL = raw
	}
	pending := false
	if setup, ok := disk["setup"].(map[string]any); ok {
		if flag, ok := setup["pendingApiUrl"].(bool); ok {
			pending = flag
		}
	}
	mode := declared
	if mode == "" {
		mode = "local"
	}
	return deviceSettings{
		mode:          mode,
		modeChosen:    declared != "",
		apiURL:        apiURL,
		pendingAPIURL: pending,
		exists:        exists,
	}
}

func (e *secureEnv) readDeviceSettings() deviceSettings {
	disk, exists := e.readConfigObject()
	return shapeDeviceSettings(disk, exists)
}

// resolveMode 对应 config.cjs resolveMode：环境变量优先，其次配置文件，最后 local。
func resolveMode(settings deviceSettings) string {
	fromEnv := strings.TrimSpace(strings.ToLower(os.Getenv(envDesktopMode)))
	if fromEnv == "local" || fromEnv == "cloud" {
		return fromEnv
	}
	return settings.mode
}

// resolveCurrentMode 是本进程当下生效的模式。
func (e *secureEnv) resolveCurrentMode() string { return resolveMode(e.readDeviceSettings()) }

// resolveAPIURL 对应 config.cjs resolveApiUrl：非 cloud 模式恒为空。
func (e *secureEnv) resolveAPIURL() string {
	settings := e.readDeviceSettings()
	if resolveMode(settings) != "cloud" {
		return ""
	}
	if fromEnv := strings.TrimSpace(os.Getenv(envAPIURL)); fromEnv != "" {
		return normalizeAPIURL(fromEnv)
	}
	return normalizeAPIURL(settings.apiURL)
}

// normalizeAPIURL 对应 config.cjs normalizeApiUrl：去尾部斜杠、校验 http(s)。
func normalizeAPIURL(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return ""
	}
	if !strings.Contains(trimmed, "://") {
		return ""
	}
	if normalizeOrigin(trimmed) == "" {
		return ""
	}
	return trimmed
}

// cloudTokenOrigin 对应 main.cjs currentCloudTokenOrigin：
// 只有 cloud 模式才给出期望 origin，其余情况返回空串（等于「没有可信 origin」）。
func (e *secureEnv) cloudTokenOrigin() string {
	if e.resolveCurrentMode() != "cloud" {
		return ""
	}
	return normalizeOrigin(e.resolveAPIURL())
}

// normalizeMode 对应 config.cjs normalizeMode：非 local/cloud 直接报错。
func normalizeMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode != "local" && mode != "cloud" {
		return "", fmt.Errorf("运行模式只能是 local / cloud，收到 %q", raw)
	}
	return mode, nil
}

// saveMode 对应 config.cjs saveMode：写 mode 并刷新 migration 字段。
func (e *secureEnv) saveMode(mode string) error {
	next, err := normalizeMode(mode)
	if err != nil {
		return err
	}
	disk, _ := e.readConfigObject()
	disk["mode"] = next
	migration, _ := disk["migration"].(map[string]any)
	if migration == nil {
		migration = map[string]any{}
	}
	migration["legacyCloudDetected"] = false
	migration["modeChosenAt"] = isoMillis(nowUTC())
	disk["migration"] = migration
	return e.writeConfigObject(disk)
}

// clearMode 对应 config.cjs clearMode：删掉 mode 并清空 modeChosenAt。
func (e *secureEnv) clearMode() error {
	disk, _ := e.readConfigObject()
	delete(disk, "mode")
	migration, _ := disk["migration"].(map[string]any)
	if migration == nil {
		migration = map[string]any{}
	}
	migration["modeChosenAt"] = ""
	disk["migration"] = migration
	return e.writeConfigObject(disk)
}

// markAPIURLPending 对应 config.cjs markApiUrlPending。
func (e *secureEnv) markAPIURLPending(pending bool) error {
	disk, _ := e.readConfigObject()
	setup, _ := disk["setup"].(map[string]any)
	if setup == nil {
		setup = map[string]any{}
	}
	setup["pendingApiUrl"] = pending
	disk["setup"] = setup
	return e.writeConfigObject(disk)
}

// ── set-mode ────────────────────────────────────────────────────────────────

// ModeSwitchOptions 对应 preload `setMode(mode, opts)` 的第二个参数。
type ModeSwitchOptions struct {
	DeleteLocalData   bool `json:"deleteLocalData"`
	SkipAPIURLConfirm bool `json:"skipApiUrlConfirm"`
}

// ModeSwitchResult 对应 mode-switch.cjs switchMode 的返回对象。
type ModeSwitchResult struct {
	From             string   `json:"from"`
	To               string   `json:"to"`
	Cleaned          []string `json:"cleaned"`
	Warnings         []string `json:"warnings"`
	DeletedLocalData bool     `json:"deletedLocalData"`
	Restarted        bool     `json:"restarted"`
	Skipped          bool     `json:"skipped"`
	NeedsAPIURL      bool     `json:"needsApiUrl"`
}

// modeSwitchError 对应源实现抛出的 Error（带 mode / rolledBack 语义）。
type modeSwitchError struct {
	Detail     string
	Mode       string
	RolledBack bool
	ConfigPath string
}

func (e *modeSwitchError) Error() string {
	hint := fmt.Sprintf("仍停留在%s", labelOf(e.Mode))
	if !e.RolledBack {
		hint = fmt.Sprintf("模式配置可能已损坏，请检查 %s", e.ConfigPath)
	}
	return fmt.Sprintf("切换运行模式失败：%s（%s）", e.Detail, hint)
}

// safeConfigPath 对应 mode-switch.cjs safeConfigPath：拿不到路径就退化成文件名。
func safeConfigPath(env *secureEnv) string {
	if file, err := env.configFile(); err == nil {
		return file
	}
	return configFileName
}

func labelOf(mode string) string {
	if label, ok := modeLabels[mode]; ok {
		return label
	}
	return mode
}

// ModeService 迁移 `desktop:set-mode`。
//
// 与源实现的已知差异（能力缺口，不是偷懒）：
//   - Electron 清的是 session 分区（cookies/localstorage/…）；Wails 没有分区概念
//     （inventory G8），因此清理动作走注入的 clearStorage；没有注入时记 warning，
//     不假装清理过。敏感凭据本身（token.bin）仍然真实清除。
//   - 重启由注入的 relaunch 完成；没有注入时记 warning，保留「模式已保存、需手动重启」。
type ModeService struct {
	env *secureEnv
}

// NewModeService 构造模式切换服务。
func NewModeService(env *secureEnv) *ModeService { return &ModeService{env: env} }

// ServiceName 覆盖 Wails 服务名。
func (s *ModeService) ServiceName() string { return "ModeSwitch" }

// Current 返回当前生效模式（不含任何凭据信息）。
func (s *ModeService) Current() string { return s.env.resolveCurrentMode() }

// SetMode 对应 `desktop:set-mode`。
//
// 任一步失败都会回滚 mode 配置并返回 error：模式改了一半就启动是更糟的状态。
func (s *ModeService) SetMode(nextMode string, opts ModeSwitchOptions) (ModeSwitchResult, error) {
	next, err := normalizeMode(nextMode)
	if err != nil {
		return ModeSwitchResult{}, err
	}
	settings := s.env.readDeviceSettings()
	previous := settings.mode
	result := ModeSwitchResult{
		From:     previous,
		To:       next,
		Cleaned:  []string{},
		Warnings: []string{},
	}
	if previous == next {
		result.Skipped = true
		s.env.log.Warn("切换模式被跳过：已经是目标模式", "mode", next)
		return result, nil
	}

	if err := s.apply(next, opts, settings, &result); err != nil {
		rolledBack := rollbackMode(s.env, settings)
		s.env.log.Error("切换运行模式失败", "detail", err.Error())
		return ModeSwitchResult{}, &modeSwitchError{
			Detail:     err.Error(),
			Mode:       previous,
			RolledBack: rolledBack,
			ConfigPath: safeConfigPath(s.env),
		}
	}

	// 源实现 options.restart !== false 时重启；preload 不传该参数，所以恒定重启。
	if s.env.relaunch == nil {
		result.Warnings = append(result.Warnings, "当前壳未提供重启入口，模式已保存，需要手动重启才能生效")
	} else {
		s.env.relaunch()
		result.Restarted = true
	}
	return result, nil
}

func (s *ModeService) apply(next string, opts ModeSwitchOptions, settings deviceSettings, result *ModeSwitchResult) error {
	// 1) 停掉旧模式的后端。
	if s.env.stopBackend != nil {
		if err := s.env.stopBackend(settings.mode); err != nil {
			return err
		}
		result.Cleaned = append(result.Cleaned, "backend")
	}
	// 2) 清理旧模式的浏览器存储（缺口见方法注释）。
	s.clearPartition(settings.mode, result)
	// 3) 清云端 token。
	s.clearCloudToken(result)
	// 4) 可选删除本地数据。
	if opts.DeleteLocalData {
		s.removeLocalData(result)
	}
	// 5) 落盘新模式。
	if err := s.env.saveMode(next); err != nil {
		return err
	}
	// 6) 云端必须重新确认服务地址。
	confirm := next == "cloud" && !opts.SkipAPIURLConfirm
	if err := s.env.markAPIURLPending(confirm); err != nil {
		return err
	}
	result.NeedsAPIURL = confirm
	return nil
}

func (s *ModeService) clearPartition(mode string, result *ModeSwitchResult) {
	// partitionFor(mode) 在源实现里恒等于 local 分区（shared.cjs:74 `void mode`），
	// 因此这里也只用常量，不按模式分支。
	partition := partitionLocal
	_ = mode
	if s.env.clearStorage == nil {
		result.Warnings = append(result.Warnings,
			fmt.Sprintf("当前壳没有会话分区（%s），旧模式的浏览器存储未清理；需要由 WebView2 数据目录清理接管", partition))
		return
	}
	if err := s.env.clearStorage(partition); err != nil {
		result.Warnings = append(result.Warnings,
			fmt.Sprintf("清理会话分区 %s 失败：%v", partition, err))
		return
	}
	result.Cleaned = append(result.Cleaned, "storage:"+partition)
}

func (s *ModeService) clearCloudToken(result *ModeSwitchResult) {
	tokens := &tokenStore{env: s.env}
	if !tokens.clearToken() {
		result.Warnings = append(result.Warnings, "云端 token 清除失败（系统凭据库不可用），下次登录会重新写入")
		s.env.log.Warn("清除云端 token 返回失败")
		return
	}
	result.Cleaned = append(result.Cleaned, "cloud-token")
}

func (s *ModeService) removeLocalData(result *ModeSwitchResult) {
	dir, err := s.env.userData()
	if err != nil || dir == "" {
		result.Warnings = append(result.Warnings, "拿不到 userData 目录，本地数据未删除")
		return
	}
	target := filepath.Join(dir, localDataDirName)
	if err := os.RemoveAll(target); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("删除本地数据失败：%v", err))
		s.env.log.Warn("删除本地数据失败", "err", err.Error())
		return
	}
	result.DeletedLocalData = true
	result.Cleaned = append(result.Cleaned, "data:"+target)
	s.env.log.Warn("已删除本地数据目录", "path", target)
}

// rollbackMode 对应 mode-switch.cjs rollback。
func rollbackMode(env *secureEnv, previous deviceSettings) bool {
	var err error
	if previous.modeChosen {
		err = env.saveMode(previous.mode)
	} else {
		err = env.clearMode()
	}
	return err == nil
}

// ── 时间格式 ────────────────────────────────────────────────────────────────

// isoMillis 复刻 `new Date().toISOString()`：毫秒精度、UTC、Z 结尾。
func isoMillis(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func nowUTC() time.Time { return time.Now() }
