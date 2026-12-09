// Package providers 是 python-engine/app/providers 的 Go 对等实现。
//
// 按「依赖已就绪」的原则推进。已覆盖的模块见各文件头注释。
package providers

import "strings"

// reasoningOff 是表示「关闭推理」的取值。对应 effort.py:3 的 _OFF。
var reasoningOff = map[string]struct{}{
	"disabled": {}, "false": {}, "no": {}, "none": {},
	"nothink": {}, "no-think": {}, "no_think": {},
	"off": {}, "0": {}, "closed": {},
}

// reasoningOn 是表示「开启推理」的取值。对应 effort.py:7 的 _ON。
var reasoningOn = map[string]struct{}{
	"enable": {}, "enabled": {}, "on": {}, "true": {},
	"yes": {}, "1": {}, "auto": {}, "default": {},
}

// reasoningAliases 是档位别名。对应 effort.py:9 的 _ALIASES。
var reasoningAliases = map[string]string{
	"max": "high", "highest": "high",
	"lowest": "low",
	"min":    "minimal",
}

// sdkReasoningLevels 是 SDK 认可的档位。对应 effort.py:11 的 _SDK_LEVELS。
var sdkReasoningLevels = map[string]struct{}{
	"minimal": {}, "low": {}, "medium": {}, "high": {},
}

// NormalizeReasoningEffort 把各种写法归一化成 SDK 认可的档位。
//
// 对应 normalize_reasoning_effort。三层：
//   - 关闭类的写法（off/disabled/none/0…）→ 空串，表示「不发这个参数」
//   - 开启类的写法（on/true/auto/default…）→ "medium"，一个合理的中间档
//   - 别名（max→high / min→minimal）归一化后校验
//
// 返回空串表示「不该向上游发送 effort 参数」。这个区分很重要：
// 空串是「不说」，而 "medium" 是「明确要求中等」——某些 provider 对后者会
// 真的调整 thinking budget，行为不同。
func NormalizeReasoningEffort(raw any) string {
	text, ok := raw.(string)
	if !ok {
		return ""
	}
	value := strings.ToLower(strings.TrimSpace(text))
	if value == "" {
		return ""
	}
	if _, off := reasoningOff[value]; off {
		return ""
	}
	if _, on := reasoningOn[value]; on {
		return "medium"
	}
	if alias, exists := reasoningAliases[value]; exists {
		value = alias
	}
	if _, valid := sdkReasoningLevels[value]; valid {
		return value
	}
	return ""
}

// Reasonings 返回全部合法档位，供 UI 枚举。
func Reasonings() []string {
	return []string{"minimal", "low", "medium", "high"}
}

// LanguageAuto 是「推理语言自动」。对应 reasoning_language.py:5 的 LANGUAGE_AUTO。
const LanguageAuto = "auto"

// SupportedReasoningLanguages 是可选语言。对应 SUPPORTED_REASONING_LANGUAGES。
var SupportedReasoningLanguages = []string{LanguageAuto, "zh-CN", "en-US", "ar"}

// languageNames 是语言代码到英文名的映射，用于生成指令。
var languageNames = map[string]string{
	"zh-CN": "Simplified Chinese",
	"en-US": "English",
	"ar":    "Arabic",
}

// NormalizeReasoningLanguage 归一化语言代码。
//
// 对应 normalize_reasoning_language。两轮：
//  1. 精确匹配（含 auto）
//  2. 小写并把下划线换成连字符后再匹配
//
// 第二轮是为了兼容 `zh_CN` / `en_us` 这类写法——它们在前端表单里很常见。
// 都不匹配时回落到 auto，而不是报错：语言只是偏好，不该阻断请求。
func NormalizeReasoningLanguage(raw any) string {
	value := strings.TrimSpace(toStringOr(raw, ""))
	if value == "" {
		return LanguageAuto
	}
	for _, language := range SupportedReasoningLanguages {
		if language == value {
			return language
		}
	}
	normalized := strings.ReplaceAll(strings.ToLower(value), "_", "-")
	for _, language := range SupportedReasoningLanguages {
		if strings.ToLower(language) == normalized {
			return language
		}
	}
	return LanguageAuto
}

// ReasoningLanguageInstruction 生成「用某种语言推理」的提示片段。
//
// 对应 reasoning_language_instruction。auto 时返回空串——不干预模型的语言选择。
//
// 指令刻意区分「可见推理」与「最终回答」：用户可能希望模型用英文思考、
// 用中文作答，这两件事不该被绑在一起。
func ReasoningLanguageInstruction(language string) string {
	lang := NormalizeReasoningLanguage(language)
	if lang == LanguageAuto {
		return ""
	}
	name, ok := languageNames[lang]
	if !ok {
		name = lang
	}
	return "Think and reason in " + name + " (" + lang + "). " +
		"Your visible reasoning should be in that language; " +
		"only the final answer follows the reply-language setting."
}

// ReasoningLanguageOption 是给前端的选择项。
type ReasoningLanguageOption struct {
	Value string `json:"value"`
	I18n  string `json:"i18n"`
}

// DescribeReasoningLanguages 返回语言选择项。
func DescribeReasoningLanguages() []ReasoningLanguageOption {
	return []ReasoningLanguageOption{
		{Value: LanguageAuto, I18n: "chat.think_lang_auto"},
		{Value: "zh-CN", I18n: "chat.think_lang_zh"},
		{Value: "en-US", I18n: "chat.think_lang_en"},
		{Value: "ar", I18n: "chat.think_lang_ar"},
	}
}

// DropUnsupportedParams 从参数里删掉目标不接受的键。
//
// 对应 sdk_compat.py 的 drop_unsupported_params。Python 版靠
// inspect.signature 读真实签名；Go 是静态类型，改成显式传入接受列表。
//
// 语义保留的部分：返回**被丢弃的键名**供上层记日志。这个返回值不能省——
// 依赖升级后上游悄悄废掉某个参数时，没有这条日志就只能靠猜为什么行为变了。
//
// accepted 为 nil 表示「全接受」（等价于 Python 版检测到 **kwargs）。
func DropUnsupportedParams(accepted []string, params map[string]any) map[string]any {
	if accepted == nil || len(params) == 0 {
		return params
	}

	allowed := make(map[string]struct{}, len(accepted))
	for _, key := range accepted {
		allowed[key] = struct{}{}
	}

	for key := range params {
		if _, ok := allowed[key]; !ok {
			delete(params, key)
		}
	}
	return params
}

// UnsupportedParams 返回会被丢弃的键名（排序后），供调用方记日志。
//
// 与 DropUnsupportedParams 分开是因为「先看再删」更安全：
// 有些调用方只想记录而不想真的删。
func UnsupportedParams(accepted []string, params map[string]any) []string {
	if accepted == nil {
		return nil
	}
	allowed := make(map[string]struct{}, len(accepted))
	for _, key := range accepted {
		allowed[key] = struct{}{}
	}

	var dropped []string
	for key := range params {
		if _, ok := allowed[key]; !ok {
			dropped = append(dropped, key)
		}
	}
	// 排序：日志与测试都需要可复现的顺序。
	for i := 1; i < len(dropped); i++ {
		for j := i; j > 0 && dropped[j] < dropped[j-1]; j-- {
			dropped[j], dropped[j-1] = dropped[j-1], dropped[j]
		}
	}
	return dropped
}

func toStringOr(raw any, fallback string) string {
	if text, ok := raw.(string); ok {
		return text
	}
	return fallback
}
