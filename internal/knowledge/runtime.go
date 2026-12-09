package knowledge

import (
	"strings"
	"sync"
)

// 知识库服务的运行模式。对应 runtime.py:10-11。
const (
	// ModeLocal 表示用本地内置的索引服务。
	ModeLocal = "local"
	// ModeRemote 表示用外部服务。
	ModeRemote = "remote"
)

// Modes 是全部合法模式。
var Modes = []string{ModeLocal, ModeRemote}

// 运行时的其他常量。对应 runtime.py:120-124。
const (
	// SettingsChangedChannel 是配置变更的广播频道。
	SettingsChangedChannel = "chiron:settings:changed"
	// KnowledgeCategory 是设置分类名。
	KnowledgeCategory = "knowledge"
	// ReconnectDelaySeconds 是断线重连的间隔。
	ReconnectDelaySeconds = 5.0
)

// NormalizeMode 归一化模式字符串，未知时退到 local。
//
// 对应 normalize_mode。退到 local 而不是报错：本地模式是安全的默认值，
// 配错 mode 不该让知识库整个不可用。
func NormalizeMode(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	if IsKnownMode(value) {
		return value
	}
	return ModeLocal
}

// IsKnownMode 判断模式是否合法。
func IsKnownMode(raw string) bool {
	value := strings.ToLower(strings.TrimSpace(raw))
	for _, mode := range Modes {
		if value == mode {
			return true
		}
	}
	return false
}

// Runtime 是知识库服务的运行时状态。对应 runtime.py 的模块级状态。
//
// 用结构体而不是包级变量：测试要能并发跑，包级可变状态会让测试互相干扰。
type Runtime struct {
	mu sync.RWMutex
	// BootstrapURL 是启动时从配置读到的默认服务地址。
	BootstrapURL string
	// currentMode 是当前模式。
	currentMode string
	// currentURL 是当前生效的服务地址。
	currentURL string
}

// NewRuntime 返回运行时状态。
//
// bootstrapURL 是启动配置里的默认地址，切换模式时用来回退。
func NewRuntime(bootstrapURL string) *Runtime {
	trimmed := strings.TrimRight(strings.TrimSpace(bootstrapURL), "/")
	return &Runtime{
		BootstrapURL: trimmed,
		currentMode:  ModeLocal,
		currentURL:   trimmed,
	}
}

// BootstrapURLOf 返回启动配置的地址。
func (r *Runtime) BootstrapURLOf() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.BootstrapURL
}

// CurrentURL 返回当前生效的服务地址。
func (r *Runtime) CurrentURL() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.currentURL
}

// CurrentMode 返回当前模式。
func (r *Runtime) CurrentMode() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.currentMode
}

// resolveURL 按模式决定服务地址。
//
// 对应 _resolve。local 模式回到 bootstrap 地址，
// remote 模式用配置里给的外部地址。
func (r *Runtime) resolveURL(mode, serviceURL string) string {
	if mode == ModeLocal {
		return r.BootstrapURL
	}
	return strings.TrimRight(strings.TrimSpace(serviceURL), "/")
}

// Apply 应用一份配置。
//
// 对应 apply。返回 true 表示配置被接受。
//
// 三种拒绝情形都是「保持现状」而不是「切到默认」：
//   - 配置为空
//   - 模式未知
//   - remote 模式但没给地址
//
// 保持现状的理由：这些是配置错误，不是「用户想改成默认」。
// 切到默认会让运行中的知识库突然换地址。
func (r *Runtime) Apply(config map[string]any) bool {
	if len(config) == 0 {
		return false
	}

	rawMode := toString(config["mode"])
	if !IsKnownMode(rawMode) {
		return false
	}

	mode := NormalizeMode(rawMode)
	serviceURL := toString(config["service_url"])
	if mode == ModeRemote && strings.TrimSpace(serviceURL) == "" {
		return false
	}

	url := r.resolveURL(mode, serviceURL)

	r.mu.Lock()
	defer r.mu.Unlock()
	r.currentMode = mode
	r.currentURL = url
	return true
}

// RuntimeState 是运行时的对外状态。对应 state 的返回。
type RuntimeState struct {
	Mode           string `json:"mode"`
	ServiceURL     string `json:"service_url"`
	BootstrapURL   string `json:"bootstrap_url"`
	UsingBootstrap bool   `json:"using_bootstrap"`
}

// State 返回运行时的对外状态。
//
// 对应 state。UsingBootstrap 让前端能显示「当前用的是内置服务」——
// 用户配了外部地址但没生效时，这个字段是唯一能看出端倪的地方。
func (r *Runtime) State() RuntimeState {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return RuntimeState{
		Mode:           r.currentMode,
		ServiceURL:     r.currentURL,
		BootstrapURL:   r.BootstrapURL,
		UsingBootstrap: r.BootstrapURL != "" && r.currentURL == r.BootstrapURL,
	}
}
