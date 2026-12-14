package providers

import (
	"os"
	"strings"

	configproviders "github.com/JulyZ0/chiron-desktop/internal/config/providers"
)

// Preset 是一个 provider 的预设配置。
//
// 对应 catalog.py 的 FALLBACK_CATALOG 条目。字段与源实现一一对应。
type Preset struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Kind 决定用哪个协议实现：openai 或 anthropic。
	Kind string `json:"kind"`
	// BaseURL 是默认端点，可被覆盖链空过。
	BaseURL string `json:"base_url"`
	// APIKeyEnv 是这个 provider 惯用的环境变量名。
	APIKeyEnv string `json:"api_key_env"`
	// ModelPrefixes 用于从模型名反查 provider。
	ModelPrefixes []string `json:"model_prefixes"`
	Cost          float64  `json:"cost"`
	Quality       float64  `json:"quality"`
	// RequiresKey 为 false 的是本地服务（Ollama / vLLM / LM Studio）。
	RequiresKey bool `json:"requires_key"`
	// ModelDiscovery 表示可以从该端点拉模型列表。
	ModelDiscovery bool `json:"model_discovery"`
}

// FallbackCatalog 是内置的 provider 预设。对应 FALLBACK_CATALOG。
//
// 远端配置（settings.llm_provider_catalog）优先，这份是兜底：
// 远端没下发某个 provider 时仍能工作。
// FallbackCatalog 是内置的 provider 预置目录，来自**唯一数据源**
// internal/config/providers/providers.toml（与 internal/api 共用同一份）。
//
// 迁移说明：此前这里是约 280 行 Go 字面量，与 internal/api 的同名目录各写一遍；
// 改一处不改另一处就会分叉。现在两边都读数据文件，新增/修改 provider 不再改 Go。
var FallbackCatalog = mustLoadCatalog()

// mustLoadCatalog 把数据文件映射成本包的 Preset（字段是数据文件的子集）。
func mustLoadCatalog() []Preset {
	presets, err := configproviders.Load()
	if err != nil {
		panic("providers: 加载 provider 目录失败（internal/config/providers/providers.toml）：" + err.Error())
	}
	catalog := make([]Preset, 0, len(presets))
	for _, preset := range presets {
		catalog = append(catalog, Preset{
			ID:             preset.ID,
			Label:          preset.Label,
			Kind:           preset.Kind,
			BaseURL:        preset.BaseURL,
			APIKeyEnv:      preset.APIKeyEnv,
			ModelPrefixes:  preset.ModelPrefixes,
			Cost:           preset.Cost,
			Quality:        preset.Quality,
			RequiresKey:    preset.RequiresKey,
			ModelDiscovery: preset.ModelDiscovery,
		})
	}
	return catalog
}

// CatalogSettings 是 provider 配置的读取来源。
//
// 对应 catalog.py 里对 app.config.settings 的多次访问。Go 侧把需要的字段
// 集中成一个结构，避免为了读一个字符串而依赖整个配置层。
type CatalogSettings struct {
	// Remote 是从服务端下发的 provider 目录，优先于内置预设。
	Remote []map[string]any
	// Overrides 是 provider_overrides：形如 {"openai_base_url": "..."}。
	Overrides map[string]string
	// Fields 是 per-provider 的配置字段：形如 {"openai_api_key": "..."}。
	Fields map[string]string
	// LegacyBaseURL / LegacyAPIKey 是早期版本的单 provider 配置。
	// 只在 openai 上兜底，否则升级后的存量配置会失效。
	LegacyBaseURL string
	LegacyAPIKey  string
}

// ProviderCatalog 合并远端配置与内置预设。
//
// 对应 provider_catalog。远端优先，内置补齐：远端没下发的 provider
// 仍然可用，这样新增 provider 只需改客户端，不必等后端。
func ProviderCatalog(settings CatalogSettings) []Preset {
	byID := map[string]Preset{}
	order := make([]string, 0, len(settings.Remote)+len(FallbackCatalog))

	// 先放远端（保持下发顺序）
	for _, raw := range settings.Remote {
		preset, ok := presetFromMap(raw)
		if !ok {
			continue
		}
		if _, exists := byID[preset.ID]; !exists {
			order = append(order, preset.ID)
		}
		byID[preset.ID] = preset
	}
	// 内置补齐（不覆盖远端）
	for _, preset := range FallbackCatalog {
		if _, exists := byID[preset.ID]; exists {
			continue
		}
		byID[preset.ID] = preset
		order = append(order, preset.ID)
	}

	out := make([]Preset, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

// presetFromMap 把远端下发的 map 转成 Preset。
func presetFromMap(raw map[string]any) (Preset, bool) {
	id := str(raw["id"])
	if id == "" {
		return Preset{}, false
	}

	preset := Preset{
		ID:             id,
		Label:          str(raw["label"]),
		Kind:           normalizeKind(str(raw["kind"])),
		BaseURL:        str(raw["base_url"]),
		APIKeyEnv:      str(raw["api_key_env"]),
		Cost:           num(raw["cost"]),
		Quality:        num(raw["quality"]),
		RequiresKey:    boolOr(raw["requires_key"], true),
		ModelDiscovery: boolOr(raw["model_discovery"], false),
	}
	if list, ok := raw["model_prefixes"].([]any); ok {
		for _, item := range list {
			if prefix := str(item); prefix != "" {
				preset.ModelPrefixes = append(preset.ModelPrefixes, prefix)
			}
		}
	}
	return preset, true
}

// ProviderOverrides 返回 provider 覆盖配置。
//
// 对应 provider_overrides。只保留非空字符串值：
// 空值等于没配，留着会让后面的查找误以为命中了。
func ProviderOverrides(settings CatalogSettings) map[string]string {
	out := map[string]string{}
	for key, value := range settings.Overrides {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out[key] = trimmed
		}
	}
	return out
}

// providerEnvName 生成 provider 的环境变量名。
//
// 对应 _provider_env_name：大写并把 `-` 与 `.` 换成 `_`。
// 必须替换，否则 `opencode-go` 这种 id 会产出非法环境变量名。
func providerEnvName(providerID, suffix string) string {
	replacer := strings.NewReplacer("-", "_", ".", "_")
	return strings.ToUpper(replacer.Replace(providerID)) + suffix
}

// trimEndpoint 去掉末尾斜杠。
//
// 拼接路径时多余斜杠会产生 `//v1` 这种双斜杠，部分服务端会 404。
func trimEndpoint(url string) string {
	return strings.TrimRight(strings.TrimSpace(url), "/")
}

// ProviderBaseURL 解析 provider 的实际端点。
//
// 对应 provider_base_url。六级查找，先命中者胜：
//  1. settings 的 overrides
//  2. 环境变量 `{ID}_BASE_URL`
//  3. settings 的 `{id}_base_url` 字段
//  4. openai 的 legacy 配置（llm_base_url）
//  5. 预设里的 base_url
//  6. 空串（由调用方报错）
//
// 第 4 条只给 openai：早期版本只有一个全局 base_url，升级后存量配置
// 都落在 llm_base_url 里，不兜底会让老用户突然全部 404。
func ProviderBaseURL(preset Preset, settings CatalogSettings) string {
	if preset.ID == "" {
		return ""
	}

	if override := ProviderOverrides(settings)[preset.ID+"_base_url"]; override != "" {
		return trimEndpoint(override)
	}
	if env := strings.TrimSpace(os.Getenv(providerEnvName(preset.ID, "_BASE_URL"))); env != "" {
		return trimEndpoint(env)
	}
	if field := settings.Fields[preset.ID+"_base_url"]; field != "" {
		return trimEndpoint(field)
	}
	if preset.ID == "openai" {
		if legacy := strings.TrimSpace(settings.LegacyBaseURL); legacy != "" {
			return trimEndpoint(legacy)
		}
	}
	return trimEndpoint(preset.BaseURL)
}

// ProviderAPIKey 解析 provider 的 API key。
//
// 对应 provider_api_key。查找顺序与 base_url 类似，但环境变量要试两个名字：
// 预设里声明的（如 GEMINI_API_KEY）与按 id 推导的（如 GOOGLE_API_KEY）。
// 两家厂商的环境变量命名习惯不一致，只试一个会让一半的用户配不上。
func ProviderAPIKey(preset Preset, settings CatalogSettings) string {
	if preset.ID == "" {
		return ""
	}

	if override := ProviderOverrides(settings)[preset.ID+"_api_key"]; override != "" {
		return override
	}
	for _, envName := range []string{preset.APIKeyEnv, providerEnvName(preset.ID, "_API_KEY")} {
		if envName == "" {
			continue
		}
		if value := strings.TrimSpace(os.Getenv(envName)); value != "" {
			return value
		}
	}
	if field := settings.Fields[preset.ID+"_api_key"]; field != "" {
		return strings.TrimSpace(field)
	}
	if preset.ID == "openai" {
		if legacy := strings.TrimSpace(settings.LegacyAPIKey); legacy != "" {
			return legacy
		}
	}
	return ""
}

// ProviderRequiresKey 返回该 provider 是否必须有 key。
func ProviderRequiresKey(preset Preset) bool { return preset.RequiresKey }

// NormalizeKind 把 kind 收敛到两种受支持的协议。
//
// 对应 provider_kind。未知值一律当 openai：绝大多数服务都提供
// OpenAI 兼容端点，当 openai 比报错更有用。
func NormalizeKind(kind string) string { return normalizeKind(kind) }

func normalizeKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "anthropic":
		return "anthropic"
	default:
		return "openai"
	}
}

func str(raw any) string {
	if text, ok := raw.(string); ok {
		return text
	}
	return ""
}

func num(raw any) float64 {
	switch typed := raw.(type) {
	case float64:
		return typed
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	default:
		return 0
	}
}

func boolOr(raw any, fallback bool) bool {
	if value, ok := raw.(bool); ok {
		return value
	}
	return fallback
}
