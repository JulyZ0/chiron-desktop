package window

// 全局快捷键：frontend-vue/electron/global-shortcut.cjs(141 行) 的 Go 对等实现。
// 逐函数对照：normalizeBinding / createGlobalShortcut 的 start/read/apply/close 状态机。
//
// 底层用 Wails 的 GlobalShortcutManager（pkg/application/global_shortcut_manager.go:100
// Register / :186 Unregister），Electron 的 globalShortcut 与该接口语义一一对应。

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	// defaultBinding 抄自 global-shortcut.cjs:3。
	defaultBinding = "CommandOrControl+Alt+Space"
	// maxBindingLength 抄自 global-shortcut.cjs:5。
	maxBindingLength = 128
)

// shortcutModifierWords 抄自 global-shortcut.cjs:7-20（顺序不变，判定用大小写无关匹配）。
var shortcutModifierWords = []string{
	"CommandOrControl",
	"CmdOrCtrl",
	"Command",
	"Cmd",
	"Control",
	"Ctrl",
	"Alt",
	"Option",
	"AltGr",
	"Shift",
	"Super",
	"Meta",
}

// ShortcutState 是 global-shortcut.cjs 的状态结构，字段名沿用原实现（前端直接读）。
type ShortcutState struct {
	Binding string `json:"binding"`
	Status  string `json:"status"`
	Error   string `json:"error"`
}

// isModifierWord 对应 global-shortcut.cjs:22 的 modifierPattern（大小写无关整词匹配）。
func isModifierWord(part string) bool {
	for _, word := range shortcutModifierWords {
		if strings.EqualFold(word, part) {
			return true
		}
	}
	return false
}

// canonicalModifier 对应 global-shortcut.cjs:37-46 的归一化映射。
func canonicalModifier(part string) string {
	switch strings.ToLower(part) {
	case "cmdorctrl", "commandorcontrol":
		return "CommandOrControl"
	case "cmd", "command":
		return "Command"
	case "ctrl", "control":
		return "Control"
	case "option", "alt":
		return "Alt"
	case "super", "meta":
		return "Super"
	case "altgr":
		return "AltGr"
	default:
		return "Shift"
	}
}

// normalizeBinding 对应 global-shortcut.cjs:24-48。
// 返回 (binding, ok, reason)：ok 为假时 reason 是 not-a-string / too-long / no-key / no-modifier。
func normalizeBinding(value string) (string, bool, string) {
	if len(value) > maxBindingLength {
		return "", false, "too-long"
	}
	binding := strings.Join(strings.Fields(value), "")
	if binding == "" {
		return "", true, ""
	}
	parts := strings.Split(binding, "+")
	key := parts[len(parts)-1]
	if key == "" {
		return "", false, "no-key"
	}
	modifiers := parts[:len(parts)-1]
	if len(modifiers) == 0 {
		return "", false, "no-modifier"
	}
	canonical := make([]string, 0, len(modifiers)+1)
	for _, part := range modifiers {
		if !isModifierWord(part) {
			return "", false, "no-modifier"
		}
		canonical = append(canonical, canonicalModifier(part))
	}
	return strings.Join(append(canonical, key), "+"), true, ""
}

// wailsAccelerator 把 Electron 的规范名翻译成 Wails 认可的加速键写法。
//
// Wails v3.1.0 的 modifierMap（pkg/application/keys.go）只认
// cmdorctrl / cmd / command / ctrl / optionoralt / alt / option / shift / super，
// 不认 Electron 的 CommandOrControl / Control / AltGr。两侧状态机都保留 Electron 的
// 规范名（前端读的是它），只在真正调 OS 时翻译。
//
// AltGr 在 Wails 侧无等价物，翻译失败即视为不可用（Electron 允许但本平台用不上）。
func wailsAccelerator(binding string) (string, bool) {
	parts := strings.Split(binding, "+")
	out := make([]string, 0, len(parts))
	for index, part := range parts {
		if index == len(parts)-1 {
			out = append(out, part)
			continue
		}
		switch strings.ToLower(part) {
		case "commandorcontrol", "cmdorctrl":
			out = append(out, "CmdOrCtrl")
		case "command", "cmd":
			out = append(out, "Command")
		case "control", "ctrl":
			out = append(out, "Ctrl")
		case "alt", "option", "optionoralt":
			out = append(out, "Alt")
		case "shift":
			out = append(out, "Shift")
		case "super", "meta":
			out = append(out, "Super")
		default:
			return "", false
		}
	}
	return strings.Join(out, "+"), true
}

// shortcutManager 对应 global-shortcut.cjs:50-133 的 createGlobalShortcut。
type shortcutManager struct {
	gs    *application.GlobalShortcutManager
	press func()
	save  func(string) error

	mu     sync.Mutex
	state  ShortcutState
	closed bool
}

func newShortcutManager(gs *application.GlobalShortcutManager, save func(string) error, press func()) *shortcutManager {
	return &shortcutManager{
		gs:    gs,
		press: press,
		save:  save,
		state: ShortcutState{Status: "disabled"},
	}
}

// release 对应 global-shortcut.cjs:54-61。
func (m *shortcutManager) release() {
	if m.state.Status != "registered" || m.state.Binding == "" || m.gs == nil {
		return
	}
	accelerator, ok := wailsAccelerator(m.state.Binding)
	if !ok {
		return
	}
	if err := m.gs.Unregister(accelerator); err != nil {
		slog.Warn("注销全局快捷键失败", "binding", m.state.Binding, "err", err)
	}
}

// register 对应 global-shortcut.cjs:63-69。
//
// Electron 的 register() 返回布尔（false → unavailable）并可能抛错（→ invalid）；
// Wails 只回一个 error，因此按错误来源区分：加速键写法不被接受 → invalid，
// 其它（已被占用、平台拒绝）→ unavailable。
func (m *shortcutManager) register(binding string) string {
	if m.gs == nil {
		return "unavailable"
	}
	accelerator, ok := wailsAccelerator(binding)
	if !ok {
		slog.Warn("加速键写法在 Wails 侧无等价物", "binding", binding)
		return "invalid"
	}
	press := m.press
	if press == nil {
		press = func() {}
	}
	if err := m.gs.Register(accelerator, press); err != nil {
		slog.Warn("注册全局快捷键失败", "binding", binding, "accelerator", accelerator, "err", err)
		if strings.Contains(err.Error(), "invalid") || strings.Contains(err.Error(), "not a valid") {
			return "invalid"
		}
		return "unavailable"
	}
	return ""
}

// start 对应 global-shortcut.cjs:114-120。
func (m *shortcutManager) start(binding string) ShortcutState {
	result := m.apply(binding, false)
	if result.Error != "" {
		m.mu.Lock()
		status := result.Status
		if status == "disabled" {
			status = result.Error
		}
		m.state = ShortcutState{Binding: firstNonEmpty(result.Binding, binding), Status: status, Error: result.Error}
		result = m.state
		m.mu.Unlock()
	}
	return result
}

// read 对应 global-shortcut.cjs:121-123。
func (m *shortcutManager) read() ShortcutState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// apply 对应 global-shortcut.cjs:71-111 的状态机（persist=true 是公开 apply）。
func (m *shortcutManager) apply(value string, persist bool) ShortcutState {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		out := m.state
		out.Error = "quitting"
		return out
	}

	next, ok, reason := normalizeBinding(value)
	if !ok {
		out := m.state
		out.Error = reason
		return out
	}

	previous := m.state
	if next == previous.Binding && previous.Status == "registered" {
		return previous
	}

	m.release()

	if next != "" {
		if failure := m.register(next); failure != "" {
			if previous.Status == "registered" && previous.Binding != "" {
				if restored := m.register(previous.Binding); restored == "" {
					m.state = previous
				} else {
					m.state = ShortcutState{Binding: next, Status: restored, Error: restored}
				}
			} else {
				m.state = ShortcutState{Binding: next, Status: failure, Error: failure}
			}
			return m.state
		}
	}

	if persist {
		if err := m.saveBinding(next); err != nil {
			if next != "" {
				m.releaseBinding(next)
			}
			if previous.Status == "registered" && previous.Binding != "" {
				m.register(previous.Binding)
			}
			m.state = previous
			m.state.Error = "save"
			return m.state
		}
	}

	status := "disabled"
	if next != "" {
		status = "registered"
	}
	m.state = ShortcutState{Binding: next, Status: status}
	return m.state
}

// saveBinding 是 global-shortcut.cjs:99-107 里 save?.(next) 的落点：写回 config.json 的
// shortcuts.quickAsk（main.cjs:277 saveDeviceSettings({shortcuts:{quickAsk}})，config.cjs:71）。
func (m *shortcutManager) saveBinding(binding string) error {
	if m.save == nil {
		return nil
	}
	return m.save(binding)
}

// releaseBinding 去掉刚注册的绑定（保存失败时的回滚，global-shortcut.cjs:102）。
func (m *shortcutManager) releaseBinding(binding string) {
	if m.gs == nil || binding == "" {
		return
	}
	accelerator, ok := wailsAccelerator(binding)
	if !ok {
		return
	}
	_ = m.gs.Unregister(accelerator)
}

// close 对应 global-shortcut.cjs:127-131。
func (m *shortcutManager) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	m.release()
	if m.state.Status == "registered" {
		m.state.Status = "disabled"
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// persistQuickAskBinding 是 saveDeviceSettings({shortcuts:{quickAsk}}) 的最小实现：
// 保留 config.json 里的其余键，只改 shortcuts.quickAsk。
func persistQuickAskBinding(binding string) error {
	data := readConfigObject()
	shortcuts, _ := data["shortcuts"].(map[string]any)
	if shortcuts == nil {
		shortcuts = map[string]any{}
	}
	shortcuts["quickAsk"] = binding
	data["shortcuts"] = shortcuts
	if err := writeConfigObject(data); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	return nil
}
