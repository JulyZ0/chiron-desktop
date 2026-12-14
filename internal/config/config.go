// Package config 是 Chiron 唯一的配置入口。
//
// 设计要点：
//   - **集中但分组隔离**：具体字段住在语义子包（paths / netcfg / brand / endpoints），
//     本包只负责"按顺序合并 + 校验 + 给出最终只读 Settings"。
//   - **不做包级可变全局**：全局状态会引入 init 时序问题与测试污染
//     （本会话已多次遇到"零值服务导致路径退化"）。改为启动时 Load 一次，
//     把只读 Settings 显式注入各服务。
//   - 解析顺序（后者覆盖前者）：
//     内置默认 → config.toml → 环境变量 → 调用方显式传参
//
// 子包只依赖标准库；本包依赖子包与 toml 解析器，不反向被依赖。
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/config/limits"
	"github.com/JulyZ0/chiron-desktop/internal/config/netcfg"
	"github.com/JulyZ0/chiron-desktop/internal/config/paths"
	"github.com/JulyZ0/chiron-desktop/internal/config/toml"
)

// 环境变量名。集中在这里，避免各处字符串拼写漂移。
const (
	EnvConfigPath  = "CHIRON_CONFIG"
	EnvUserDataDir = "CHIRON_USER_DATA_DIR"
	EnvLocalPort   = "CHIRON_LOCAL_PORT"
	EnvGatewayHost = "CHIRON_GATEWAY_HOST"
)

// Settings 是合并后的只读配置。
type Settings struct {
	// Source 说明这次配置从哪来（"default" / 文件路径 / 文件+env），排障时直接可看。
	Source string
	Paths  paths.Paths
	Net    netcfg.Config
	// Limits 是本次加载解析出的限额（同时写入了 limits.Current）。
	Limits limits.Limits
}

// Options 是调用方给出的输入。
type Options struct {
	// UserDataDir 是已解析的用户数据根（必填：本包不猜平台路径）。
	UserDataDir string
	// ConfigPath 显式指定 config.toml；为空则按候选位置查找。
	ConfigPath string
	// Env 覆盖环境变量读取，便于测试；为 nil 时读真实环境。
	Env func(string) string
}

// Load 按既定顺序合并配置。
//
// 找不到配置文件是正常情况（全用默认值）；配置文件格式错误会返回错误——
// 静默忽略会让用户以为配置生效了。
func Load(opts Options) (Settings, error) {
	if strings.TrimSpace(opts.UserDataDir) == "" {
		return Settings{}, fmt.Errorf("config: 缺少 UserDataDir")
	}
	env := opts.Env
	if env == nil {
		env = os.Getenv
	}

	settings := Settings{
		Source: "default",
		Paths:  paths.Default(opts.UserDataDir),
		Net:    netcfg.Default(),
	}

	// 1) config.toml
	configPath, found := resolveConfigPath(opts, env)
	// parsedTables 提到外层：限额分组在 if 之后再合并（顺序：默认 → 文件 → 环境）。
	parsedTables := map[string]any{}
	if found {
		raw, err := os.ReadFile(configPath)
		if err != nil {
			return Settings{}, fmt.Errorf("config: 读取 %s 失败：%w", configPath, err)
		}
		parsed, err := toml.Parse(raw)
		if err != nil {
			return Settings{}, fmt.Errorf("config: 解析 %s 失败：%w", configPath, err)
		}
		settings.Paths.Apply(table(parsed, "paths"))
		settings.Net.Apply(table(parsed, "net"))
		settings.Source = configPath
		parsedTables = parsed
	}

	// 限额与保留策略：默认 → config.toml → 环境变量（顺序在此固定下来）。
	//
	// limits.Current 是启动期写一次、之后只读的导出值：业务包（internal/agent）
	// 在包初始化时就读取它，所以只能在这里覆盖，不能改成"每个请求查一次"。
	resolvedLimits := limits.Default()
	resolvedLimits.Apply(table(parsedTables, "limits"), table(parsedTables, "checkpoint"))
	resolvedLimits.ApplyEnv(env)
	limits.Current = resolvedLimits
	settings.Limits = resolvedLimits

	// 2) 环境变量（运维最常用的临时覆盖）
	if value := strings.TrimSpace(env(EnvUserDataDir)); value != "" {
		settings.Paths = paths.Default(value)
		settings.Source += "+env"
	}
	if value := strings.TrimSpace(env(EnvGatewayHost)); value != "" {
		settings.Net.Gateway = value
		settings.Source += "+env"
	}
	if value := strings.TrimSpace(env(EnvLocalPort)); value != "" {
		if port, err := strconv.Atoi(value); err == nil && port > 1024 && port < 65536 {
			settings.Net.PreferredPort = port
			settings.Source += "+env"
		}
	}

	// 3) 显式传参优先（调用方最清楚）
	if strings.TrimSpace(opts.UserDataDir) != "" && settings.Paths.UserDataDir == "" {
		settings.Paths = paths.Default(opts.UserDataDir)
	}
	return settings, nil
}

// resolveConfigPath 依次尝试：显式路径 → 环境变量 → 用户数据目录 → 可执行文件目录。
func resolveConfigPath(opts Options, env func(string) string) (string, bool) {
	candidates := []string{strings.TrimSpace(opts.ConfigPath), strings.TrimSpace(env(EnvConfigPath))}
	candidates = append(candidates,
		filepath.Join(opts.UserDataDir, "config.toml"),
	)
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "config.toml"))
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, true
		}
	}
	return "", false
}

// table 取出某个分组表；缺失或类型不符时返回空 map（用默认值）。
func table(root map[string]any, name string) map[string]any {
	raw, ok := root[name]
	if !ok {
		return map[string]any{}
	}
	value, ok := raw.(map[string]any)
	if !ok {
		return map[string]any{}
	}
	return value
}

// runtimeState 是运行态文件里本包关心的字段。
type runtimeState struct {
	GatewayPort int `json:"gatewayPort"`
	PGPort      int `json:"pgPort"`
	RedisPort   int `json:"redisPort"`
	PID         int `json:"pid"`
}

// readRuntimeState 读取运行态文件；文件不存在或损坏时返回零值。
func (s Settings) readRuntimeState() runtimeState {
	raw, err := os.ReadFile(s.Paths.RuntimeStateFile)
	if err != nil {
		return runtimeState{}
	}
	var state runtimeState
	if err := json.Unmarshal(raw, &state); err != nil {
		return runtimeState{}
	}
	return state
}

// RuntimeGatewayPort 返回**当前进程实际在监听**的网关端口。
//
// 为什么要读运行态而不是用配置里的 PreferredPort：首选端口被占用时会顺延，
// 真实端口只有监听器知道。前端地址必须用真实端口，否则会打到没人监听的端口上
// （历史故障：前端固定打 8080，网关在 18600，于是所有列表与健康面板全空）。
func (s Settings) RuntimeGatewayPort() (int, bool) {
	state := s.readRuntimeState()
	if state.GatewayPort > 0 {
		return state.GatewayPort, true
	}
	return 0, false
}

// LocalAPIBaseURL 返回前端应当使用的本机 API base URL。
//
// 运行态里还没有端口时返回空串：调用方应据此走进程内桥接或相对路径，
// 而**不是**回落到某个写死的默认端口。
func (s Settings) LocalAPIBaseURL() string {
	port, ok := s.RuntimeGatewayPort()
	if !ok {
		return ""
	}
	return s.Net.GatewayURL(port)
}
