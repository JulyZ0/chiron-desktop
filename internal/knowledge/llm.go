package knowledge

import (
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/providers"
)

// LLMTarget 是知识库调用 LLM 的目标。对应 llm.py 的 LLMTarget。
type LLMTarget struct {
	Model   string
	APIKey  string
	BaseURL string
}

// Backend 返回非空的连接信息。
//
// 只放有值的字段：空字符串出现在配置里会被下游当成「显式设为空」，
// 而语义应该是「没配」。
func (t LLMTarget) Backend() map[string]string {
	out := make(map[string]string, 2)
	if t.APIKey != "" {
		out["api_key"] = t.APIKey
	}
	if t.BaseURL != "" {
		out["base_url"] = t.BaseURL
	}
	return out
}

// MatchPreset 把一个模型名匹配到 provider 预设。
//
// 对应 _match_preset。三种匹配方式，优先级从高到低：
//  1. `provider/model` 形式，且 provider 是预设的 id
//  2. `kind/model` 形式，且 kind 是预设的协议类型（如 openai/gpt-4）
//  3. 按预设的 model_prefixes 做前缀匹配（如 `gpt-` 命中 openai）
//
// 返回匹配到的预设与去掉前缀后的模型名；没匹配到时预设为 nil、
// 模型名原样返回。
func MatchPreset(model string, catalog []providers.Preset) (*providers.Preset, string) {
	raw := strings.TrimSpace(model)
	if raw == "" {
		return nil, ""
	}

	if head, bare, found := strings.Cut(raw, "/"); found {
		// 按预设 id 匹配
		for i := range catalog {
			if catalog[i].ID == head {
				return &catalog[i], bare
			}
		}
		// 按协议类型匹配
		if bare != "" {
			for i := range catalog {
				if providers.NormalizeKind(catalog[i].Kind) == head {
					return &catalog[i], bare
				}
			}
		}
	}

	// 按前缀匹配
	for i := range catalog {
		for _, prefix := range catalog[i].ModelPrefixes {
			if prefix != "" && strings.HasPrefix(raw, prefix) {
				return &catalog[i], raw
			}
		}
	}

	return nil, raw
}

// ResolveTarget 把一个模型名解析成可调用的目标。
//
// 对应 resolve_target。匹配到预设时：
//   - 模型名改写成 `kind/bare` 形式，让下游知道该走哪种协议
//   - 带出预设配置的 key 与 base_url
//
// 没匹配到时原样返回：知识库可以让用户填任意模型名，
// 由下游的 provider 自己决定怎么调。
func ResolveTarget(model string, catalog []providers.Preset, settings providers.CatalogSettings) LLMTarget {
	preset, bare := MatchPreset(model, catalog)
	if preset == nil {
		return LLMTarget{Model: strings.TrimSpace(model)}
	}

	kind := providers.NormalizeKind(preset.Kind)
	resolved := LLMTarget{
		APIKey:  providers.ProviderAPIKey(*preset, settings),
		BaseURL: providers.ProviderBaseURL(*preset, settings),
	}

	if bare != "" {
		resolved.Model = kind + "/" + bare
	} else {
		resolved.Model = strings.TrimSpace(model)
	}
	return resolved
}
