package providers

import "strings"

// 推理参数的三种挂载风格。对应 reasoning_contract.py:10-12。
const (
	// StyleTopLevel：参数直接放在请求体顶层。
	StyleTopLevel = "top-level"
	// StyleNested：参数是请求体里的一个子对象。
	StyleNested = "nested"
	// StyleNone：不发任何参数。
	StyleNone = "none"
)

// ReasoningContract 描述某个 provider/模型族怎么表达「推理强度」。
//
// 对应 ReasoningContract。同一件事在四家协议里有四种写法，硬编码在
// provider 实现里会让每加一家都要改一遍调用链。
type ReasoningContract struct {
	Prefixes  []string `json:"prefixes"`
	Style     string   `json:"style"`
	Field     string   `json:"field"`
	NestedKey string   `json:"nested_key"`
	// Levels 把统一档位映射到该协议认识的值。
	Levels map[string]string `json:"levels"`
	Notes  string            `json:"notes"`
}

// reasoningContracts 是内置契约。对应 _CONTRACTS。
//
// 中文说明源实现是乱码，这里用正确写法。
var reasoningContracts = []ReasoningContract{
	{
		Prefixes: []string{"openai", "o1", "o3", "o4", "gpt-5"},
		Style:    StyleTopLevel,
		Field:    "reasoning_effort",
		Levels: map[string]string{
			"minimal": "minimal", "low": "low", "medium": "medium", "high": "high",
		},
		Notes: "OpenAI 兼容 chat/completions：顶层 reasoning_effort，无 max。",
	},
	{
		Prefixes:  []string{"openai-responses", "responses"},
		Style:     StyleNested,
		Field:     "reasoning",
		NestedKey: "effort",
		Levels: map[string]string{
			"minimal": "minimal", "low": "low", "medium": "medium", "high": "high",
		},
		Notes: "OpenAI Responses：reasoning 子对象（可另带 summary）。",
	},
	{
		Prefixes:  []string{"anthropic", "claude"},
		Style:     StyleNested,
		Field:     "thinking",
		NestedKey: "type",
		Levels: map[string]string{
			"low": "enabled", "medium": "enabled", "high": "enabled",
		},
		Notes: "Anthropic 用 thinking 开关 + budget_tokens 预算，而不是档位；" +
			"档位只决定开不开，预算由调用方另行给。",
	},
	{
		Prefixes: []string{"deepseek"},
		Style:    StyleNone,
		Notes: "DeepSeek 直连：思考是模型固有行为，没有档位参数 —— " +
			"发任何字段都可能被拒。",
	},
}

// ResolveContract 按最长前缀匹配找出适用的契约，没有则返回 nil。
//
// 对应 resolve_contract。同时拿 provider 与 model 去匹配，取**最长**的那个前缀：
// provider 名 `openai` 与 model 名 `gpt-5` 都能命中第一条，
// 但如果是 `openai-responses`，更长的前缀应该胜出。
func ResolveContract(provider, model string) *ReasoningContract {
	var keys []string
	for _, raw := range []string{provider, model} {
		if trimmed := strings.ToLower(strings.TrimSpace(raw)); trimmed != "" {
			keys = append(keys, trimmed)
		}
	}
	if len(keys) == 0 {
		return nil
	}

	var best *ReasoningContract
	bestLen := 0
	for i := range reasoningContracts {
		contract := &reasoningContracts[i]
		for _, rawPrefix := range contract.Prefixes {
			prefix := strings.ToLower(strings.TrimSpace(rawPrefix))
			if prefix == "" {
				continue
			}
			for _, key := range keys {
				if strings.HasPrefix(key, prefix) && len(prefix) > bestLen {
					best = contract
					bestLen = len(prefix)
				}
			}
		}
	}
	return best
}

// ResolveReasoningParams 生成要并入请求体的推理参数，无参数时返回空 map。
//
// 对应 resolve。三层：
//  1. 没有契约，或契约声明「不发参数」→ 空
//  2. 档位无效（关闭/不认识）→ 空
//  3. 档位不在该契约的映射表里 → 空
//
// 第 3 条体现的是协议差异：Anthropic 只认 low/medium/high 三个「开启」档，
// 传 minimal 过去它没有对应值，静默不发比发错强。
func ResolveReasoningParams(effort any, provider, model string) map[string]any {
	contract := ResolveContract(provider, model)
	if contract == nil || contract.Style == StyleNone {
		return nil
	}

	level := NormalizeReasoningEffort(effort)
	if level == "" {
		return nil
	}
	mapped, ok := contract.Levels[level]
	if !ok || mapped == "" {
		return nil
	}

	switch contract.Style {
	case StyleTopLevel:
		return map[string]any{contract.Field: mapped}
	case StyleNested:
		return map[string]any{contract.Field: map[string]any{contract.NestedKey: mapped}}
	default:
		return nil
	}
}

// DescribeReasoningContracts 返回契约列表，供前端展示能力矩阵。
func DescribeReasoningContracts() []ReasoningContract {
	out := make([]ReasoningContract, 0, len(reasoningContracts))
	for _, contract := range reasoningContracts {
		entry := ReasoningContract{
			Prefixes: append([]string(nil), contract.Prefixes...),
			Style:    contract.Style,
			Notes:    contract.Notes,
			Levels:   map[string]string{},
		}
		for key, value := range contract.Levels {
			entry.Levels[key] = value
		}
		if contract.Style != StyleNone {
			entry.Field = contract.Field
		}
		if contract.Style == StyleNested {
			entry.NestedKey = contract.NestedKey
		}
		out = append(out, entry)
	}
	return out
}
