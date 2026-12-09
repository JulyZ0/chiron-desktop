package gateway

import "sort"

// ModelTier 描述一个模型的能力档与所属 provider。
type ModelTier struct {
	// Tier 越高越强。降级只会往低处走。
	Tier int
	// Provider 是直连这个模型需要的 provider。
	Provider string
	// Series 是同系列的名字（gpt-4 / gpt-4-turbo 都属于 gpt-4 系列）。
	Series string
}

// ModelTiers 是内置的模型档位表。对应 model_degrade.py:9 的 MODEL_TIERS。
var ModelTiers = map[string]ModelTier{
	"gpt-4":             {5, "openai", "gpt-4"},
	"gpt-4-turbo":       {5, "openai", "gpt-4"},
	"gpt-4o":            {5, "openai", "gpt-4o"},
	"claude-3-opus":     {5, "anthropic", "claude-3"},
	"claude-3.5-sonnet": {5, "anthropic", "claude-3.5"},
	"claude-3.5-haiku":  {4, "anthropic", "claude-3.5"},
	"gpt-4o-mini":       {4, "openai", "gpt-4o"},
	"claude-3-sonnet":   {4, "anthropic", "claude-3"},
	"deepseek-chat":     {4, "deepseek", "deepseek"},
	"gpt-3.5-turbo":     {3, "openai", "gpt-3.5"},
	"claude-3-haiku":    {3, "anthropic", "claude-3"},
	"deepseek-reasoner": {3, "deepseek", "deepseek"},
	"gemini-pro":        {4, "google", "gemini"},
	"gemini-1.5-flash":  {3, "google", "gemini-1.5"},
}

// SeriesFallback 是同系列内的首选降级目标。
// 对应 model_degrade.py:25 的 SERIES_FALLBACK。
var SeriesFallback = map[string]string{
	"gpt-4":             "gpt-4o-mini",
	"gpt-4o":            "gpt-4o-mini",
	"claude-3-opus":     "claude-3-sonnet",
	"claude-3.5-sonnet": "claude-3.5-haiku",
	"claude-3-sonnet":   "claude-3-haiku",
}

// PeerAlternatives 是跨 provider 的对等替代（按偏好顺序）。
// 对应 model_degrade.py:33 的 PEER_ALTERNATIVES。
var PeerAlternatives = map[string][]string{
	"gpt-4":             {"claude-3-opus", "deepseek-chat"},
	"gpt-4o":            {"claude-3.5-sonnet", "deepseek-chat"},
	"gpt-4o-mini":       {"claude-3.5-haiku", "deepseek-reasoner"},
	"gpt-3.5-turbo":     {"claude-3-haiku", "gemini-1.5-flash"},
	"claude-3-opus":     {"gpt-4", "deepseek-chat"},
	"claude-3.5-sonnet": {"gpt-4o", "deepseek-chat"},
	"claude-3.5-haiku":  {"gpt-4o-mini", "deepseek-reasoner"},
	"claude-3-sonnet":   {"gpt-4o-mini"},
	"claude-3-haiku":    {"gpt-3.5-turbo", "gemini-1.5-flash"},
	"deepseek-chat":     {"gpt-4o-mini", "claude-3.5-haiku"},
	"deepseek-reasoner": {"gpt-3.5-turbo"},
}

// ModelDegrader 在模型不可用时挑选替代品。
//
// 对应 model_degrade.py:55。三级策略，先命中者胜：
//  1. 同系列回退（最接近原模型）
//  2. 跨 provider 的对等替代
//  3. 任意更弱一档的模型
type ModelDegrader struct {
	tiers map[string]ModelTier
}

// NewModelDegrader 用内置档位表构造，custom 覆盖同名项。
func NewModelDegrader(custom map[string]ModelTier) *ModelDegrader {
	tiers := make(map[string]ModelTier, len(ModelTiers)+len(custom))
	for name, tier := range ModelTiers {
		tiers[name] = tier
	}
	for name, tier := range custom {
		tiers[name] = tier
	}
	return &ModelDegrader{tiers: tiers}
}

// Select 挑一个降级目标，找不到返回空串。
//
// 对应 model_degrade.py:62 的 select。三个参数：
//   - originalModel 原模型
//   - failedProvider 刚失败的 provider（空串表示没有限制）
//   - exclude 已经试过、不该再选的模型
//
// failedProvider 的用处：同一 provider 挂了就别再挑它的模型，否则必然再失败一次。
func (d *ModelDegrader) Select(originalModel, failedProvider string, exclude map[string]struct{}) string {
	excluded := func(name string) bool {
		if exclude == nil {
			return false
		}
		_, found := exclude[name]
		return found
	}
	providerOK := func(info ModelTier) bool {
		return failedProvider == "" || info.Provider != failedProvider
	}

	// 1. 同系列回退
	if fallback, ok := SeriesFallback[originalModel]; ok && !excluded(fallback) {
		if info, exists := d.tiers[fallback]; exists && providerOK(info) {
			return fallback
		}
	}

	// 2. 跨 provider 的对等替代
	for _, peer := range PeerAlternatives[originalModel] {
		if excluded(peer) {
			continue
		}
		if info, exists := d.tiers[peer]; exists && providerOK(info) {
			return peer
		}
	}

	// 3. 更弱一档
	originalInfo, hasOriginal := d.tiers[originalModel]
	if !hasOriginal {
		return ""
	}

	type candidate struct {
		name string
		tier int
	}
	var candidates []candidate
	for name, info := range d.tiers {
		if info.Tier >= originalInfo.Tier {
			continue
		}
		if excluded(name) || !providerOK(info) {
			continue
		}
		candidates = append(candidates, candidate{name: name, tier: info.Tier})
	}
	if len(candidates) == 0 {
		return ""
	}
	// 取档位最高的那个（降得最少）。
	// map 迭代顺序随机，必须排序后再取，否则同一份输入每次结果不同。
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].tier != candidates[j].tier {
			return candidates[i].tier > candidates[j].tier
		}
		return candidates[i].name < candidates[j].name
	})
	return candidates[0].name
}

// DegradeChain 返回一条完整的降级链（从原模型出发，逐级往下）。
//
// 对应 model_degrade.py:132 的 degrade_chain。最多 10 层，且用 excluded 防环：
// 两个模型互为对等替代时（gpt-4 ↔ claude-3-opus），不防环会无限往下走。
func (d *ModelDegrader) DegradeChain(originalModel, failedProvider string) []string {
	var chain []string
	excluded := map[string]struct{}{}
	current := originalModel

	for depth := 0; depth < 10; depth++ {
		next := d.Select(current, failedProvider, excluded)
		if next == "" || containsString(chain, next) {
			break
		}
		chain = append(chain, next)
		excluded[next] = struct{}{}
		excluded[current] = struct{}{}
		current = next
	}
	return chain
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}
