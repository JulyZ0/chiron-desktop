package gateway

import "strings"

// DefaultPlanAllowlist 是各套餐默认允许的模型前缀。
// 对应 model_compat.py:7 的 DEFAULT_PLAN_ALLOWLIST。
var DefaultPlanAllowlist = map[string][]string{
	"opencode-go": {
		"glm", "kimi", "qwen", "minimax", "deepseek", "grok", "gpt-oss",
		"gpt-5", "gpt-6", "gemini", "longcat", "mimo", "muse", "hy",
		"step", "beam", "iceman",
	},
}

func init() {
	// anthropic 变体与主套餐共用同一份 allowlist（源实现也是直接赋值）。
	DefaultPlanAllowlist["opencode-go-anthropic"] = DefaultPlanAllowlist["opencode-go"]
}

// DirectProviderByFamily 是模型族到直连 provider 的映射。
// 对应 model_compat.py:28 的 DIRECT_PROVIDER_BY_FAMILY。
var DirectProviderByFamily = map[string]string{
	"anthropic": "anthropic",
	"openai":    "openai",
	"google":    "google",
	"deepseek":  "deepseek",
	"moonshot":  "moonshot",
	"zhipu":     "zhipu",
	"dashscope": "dashscope",
	"minimax":   "minimax",
	"xai":       "xai",
}

// ModelFamily 从模型名推断所属族。
//
// 对应 model_compat.py:41 的 model_family。判断顺序有意义：
//   - "gemini" 与 "gemma" 都归 google，但 gemma 只认开头（模型名常以它起头，
//     而 "gemini" 可能出现在任意位置）
//   - openai 一族用前缀判断（gpt/o1/o3/o4 都在开头）
//   - 其余用子串判断
//
// 未识别返回空串。
func ModelFamily(model string) string {
	name := strings.ToLower(strings.TrimSpace(model))
	if name == "" {
		return ""
	}

	if strings.Contains(name, "claude") {
		return "anthropic"
	}
	if strings.Contains(name, "gemini") || strings.HasPrefix(name, "gemma") {
		return "google"
	}
	if strings.Contains(name, "deepseek") {
		return "deepseek"
	}
	for _, prefix := range []string{"gpt", "o1", "o3", "o4", "text-embedding", "davinci"} {
		if strings.HasPrefix(name, prefix) {
			return "openai"
		}
	}
	if strings.Contains(name, "kimi") || strings.Contains(name, "moonshot") {
		return "moonshot"
	}
	if strings.Contains(name, "glm") || strings.Contains(name, "chatglm") {
		return "zhipu"
	}
	if strings.Contains(name, "qwen") || strings.Contains(name, "qwq") {
		return "dashscope"
	}
	for _, prefix := range []string{"minimax", "abab"} {
		if strings.HasPrefix(name, prefix) {
			return "minimax"
		}
	}
	if strings.Contains(name, "grok") {
		return "xai"
	}
	return ""
}

// SettingsLookup 从外部配置读一个 provider 对应的字符串列表。
//
// Python 侧直接读 app.config.settings 的属性；Go 侧没有那层装配，
// 用函数注入。返回 nil 表示「没有配置」，非 nil（可能是空切片）表示「有配置」。
type SettingsLookup func(mappingName, provider string) []string

// splitList 把候选值转成小写去空白的列表。
//
// 对应 model_compat.py:72 与 :88 里两处重复的归一化逻辑。
func splitList(raw any) []string {
	switch typed := raw.(type) {
	case nil:
		return nil
	case string:
		parts := strings.Split(typed, ",")
		out := make([]string, 0, len(parts))
		for _, part := range parts {
			if trimmed := strings.ToLower(strings.TrimSpace(part)); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	case []string:
		out := make([]string, 0, len(typed))
		for _, part := range typed {
			if trimmed := strings.ToLower(strings.TrimSpace(part)); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(typed))
		for _, part := range typed {
			if trimmed := strings.ToLower(strings.TrimSpace(toString(part))); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	default:
		return nil
	}
}

func toString(raw any) string {
	if s, ok := raw.(string); ok {
		return s
	}
	return ""
}

// PlanAllowlist 返回某 provider 允许的模型前缀列表。
//
// 对应 model_compat.py:102。三级查找，先命中者胜：
//  1. preset 里的 model_allowlist
//  2. 外部配置里的 provider_model_allowlist[provider]
//  3. 内置默认（DEFAULT_PLAN_ALLOWLIST）
//
// 返回 nil 表示「不限制」——这个区别很重要：空切片表示「一个都不许」。
func PlanAllowlist(provider string, preset map[string]any, lookup SettingsLookup) []string {
	if preset != nil {
		if candidate := splitList(preset["model_allowlist"]); candidate != nil {
			return candidate
		}
	}
	if lookup != nil {
		if candidate := lookup("provider_model_allowlist", provider); candidate != nil {
			return candidate
		}
	}
	if preset, ok := DefaultPlanAllowlist[provider]; ok {
		out := make([]string, len(preset))
		copy(out, preset)
		return out
	}
	return nil
}

// DenyPrefixes 返回某 provider 禁用的模型前缀。
//
// 对应 model_compat.py:112。没有默认值：deny 列表必须显式配置，
// 内置一份「默认禁用」会让新模型上线时莫名其妙不可用。
func DenyPrefixes(provider string, preset map[string]any, lookup SettingsLookup) []string {
	if preset != nil {
		if candidate := splitList(preset["model_deny_prefixes"]); candidate != nil {
			return candidate
		}
	}
	if lookup != nil {
		if candidate := lookup("provider_model_deny", provider); candidate != nil {
			return candidate
		}
	}
	return nil
}

// ProviderSupportsModel 判断某 provider 能否接受这个模型。
//
// 对应 model_compat.py:121。三步：
//  1. 空模型名放行（由上层决定用默认模型）
//  2. deny 前缀命中即拒绝（deny 优先于 allow）
//  3. allowlist 为 nil 时放行，否则要求模型名包含其中某个前缀
func ProviderSupportsModel(provider string, preset map[string]any, model string, lookup SettingsLookup) bool {
	name := strings.ToLower(strings.TrimSpace(model))
	if name == "" {
		return true
	}

	for _, prefix := range DenyPrefixes(provider, preset, lookup) {
		if prefix != "" && strings.Contains(name, prefix) {
			return false
		}
	}

	allow := PlanAllowlist(provider, preset, lookup)
	if allow == nil {
		return true
	}
	for _, prefix := range allow {
		if prefix != "" && strings.Contains(name, prefix) {
			return true
		}
	}
	return false
}

// IncompatibleMessage 生成「这个 provider 不支持该模型」的完整说明。
//
// 对应 model_compat.py:132。信息分三层，越往后越可执行：
//   - 直接原因 + 套餐 allowlist 摘要
//   - 该模型真正需要的直连 provider 是否已配置
//   - 当前有哪些 provider 可用
func IncompatibleMessage(model, provider string, available, configured []string, preset map[string]any, lookup SettingsLookup) string {
	family := ModelFamily(model)
	needed := DirectProviderByFamily[family]
	allow := PlanAllowlist(provider, preset, lookup)

	var parts []string
	head := "model " + model + " is not supported by provider " + provider
	if len(allow) > 0 {
		limit := len(allow)
		if limit > 8 {
			limit = 8
		}
		head += " (plan allowlist: " + strings.Join(allow[:limit], ", ") + "…)"
	}
	parts = append(parts, head)

	configuredSet := make(map[string]struct{}, len(configured))
	for _, name := range configured {
		configuredSet[strings.ToLower(name)] = struct{}{}
	}

	if needed != "" {
		if _, ok := configuredSet[strings.ToLower(needed)]; !ok {
			parts = append(parts, "该模型需要 provider="+needed+"（直连），当前未配置 —— "+
				"请在「管理后台 → API 密钥」为 "+needed+" 添加密钥")
		} else {
			parts = append(parts, "该模型需要 provider="+needed+"，但它当前不可用（熔断/鉴权/额度）")
		}
	}

	if len(available) > 0 {
		parts = append(parts, "可用 provider="+strings.Join(available, ", "))
	} else {
		parts = append(parts, "当前**没有**任何 provider 能接受该模型；请改选套餐内的模型或配置对应 provider")
	}

	return strings.Join(parts, "；")
}
