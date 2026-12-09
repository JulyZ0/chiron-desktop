package knowledge

import (
	"fmt"
	"strings"
	"unicode"
)

// ModelOverrideKeys 是知识库支持的模型覆盖项。对应 MODEL_OVERRIDE_KEYS。
//
// 两项分别控制索引与问答用的模型：索引要可控成本，问答要可控质量，
// 这两个诉求经常不一样。
var ModelOverrideKeys = []string{"index_model", "chat_model"}

// MaxModelNameLength 是模型名的长度上限。对应 MAX_MODEL_NAME_LENGTH。
const MaxModelNameLength = 120

// UserKnowledgeSettings 是单个用户的知识库设置。
//
// 对应 UserKnowledgeSettings。CloudAPIKey 是**解密后**的明文——
// 从数据库读出来时就已经解好了，调用方不需要关心加密。
type UserKnowledgeSettings struct {
	UserID        string
	TenantID      int64
	Provider      string
	CloudAPIKey   string
	CloudFolderID string
	Status        string
	ErrorMessage  string
}

// BuiltinServiceURL 返回内置检索服务的地址。
//
// 对应 builtin_service_url。地址来自启动配置，运行时可被 Runtime 覆盖。
func BuiltinServiceURL(configured string) string {
	return strings.TrimSpace(configured)
}

// DefaultProvider 返回默认的 provider 名。
//
// 对应 default_provider。**有内置服务时才是 selfhosted**——
// 没有内置服务却报 selfhosted 的话，后续调用会全部失败在「连不上」。
func DefaultProvider(builtinURL string) string {
	if strings.TrimSpace(builtinURL) != "" {
		return ProviderSelfhosted
	}
	return ""
}

// EffectiveProviderName 返回实际生效的 provider 名。
//
// 对应 effective_provider_name。用户显式选的优先，
// 没选时退到默认值。
func EffectiveProviderName(stored *UserKnowledgeSettings, builtinURL string) string {
	if stored != nil && stored.Provider != "" {
		return stored.Provider
	}
	return DefaultProvider(builtinURL)
}

// SaveInput 是一次保存请求的输入。
type SaveInput struct {
	UserID   string
	TenantID int64
	Provider string
	// CloudAPIKey 为 nil 表示「不修改已有的 key」。
	// 空字符串表示「显式清空」，那在 Cloud 模式下会报错。
	CloudAPIKey *string
	// AppSecret 用于加密校验。
	AppSecret string
	// Existing 是已有的设置，用于取回旧 key。
	Existing *UserKnowledgeSettings
}

// ValidateSaveInput 校验保存请求，返回要加密的明文 key（Cloud 模式）。
//
// 对应 save() 里落库之前的校验。**不碰数据库**——
// 校验与持久化分开，前者能独立测，后者需要真实 PG。
//
// 返回的第二个值是错误，第三个值是 key 的指纹（非 Cloud 模式为空）。
func ValidateSaveInput(input SaveInput) (apiKey string, fingerprint string, err error) {
	if strings.TrimSpace(input.UserID) == "" {
		return "", "", fmt.Errorf("%w: user_id 必填", ErrKnowledge)
	}

	if !IsKnownProvider(input.Provider) {
		return "", "", fmt.Errorf("%w: 未知的知识库 provider %q", ErrKnowledge, input.Provider)
	}

	if input.Provider != ProviderCloud {
		// 其他模式不需要 key
		return "", "", nil
	}

	// Cloud 模式的 key 来源：显式传入 > 已有值
	key := ""
	if input.CloudAPIKey != nil {
		key = strings.TrimSpace(*input.CloudAPIKey)
	} else if input.Existing != nil {
		key = strings.TrimSpace(input.Existing.CloudAPIKey)
	}

	if key == "" {
		return "", "", fmt.Errorf("%w: 选择 Cloud 模式必须提供 PageIndex Cloud API key", ErrKnowledge)
	}
	if !EncryptionAvailable(input.AppSecret) {
		return "", "", WrapProviderUnavailable("APP_SECRET 未配置，无法保存 Cloud API key")
	}

	return key, KeyFingerprint(key), nil
}

// SaveStatus 返回保存后应写入的状态。
//
// 对应 save() 里 `status = "active"` 那段。只有 Cloud 模式带 key 时才是 active，
// 其他情况都是 disabled——没有可用配置的模式不该显示为可用。
func SaveStatus(provider string, apiKey string) string {
	if provider == ProviderCloud && strings.TrimSpace(apiKey) != "" {
		return "active"
	}
	return StatusDisabled
}

// DecryptFailureStatus 返回 key 解密失败时的状态与消息。
//
// 对应 load() 里对 SecretCryptoError 的处理。
//
// **解密失败不是「没有 key」**：它说明 APP_SECRET 变了或数据损坏，
// 直接当成未配置会让用户以为需要重新填，而不知道原来的配置出了问题。
func DecryptFailureStatus() (status string, message string) {
	return StatusError, "Cloud API key 无法解密（APP_SECRET 可能已变更），请重新填写"
}

// NormalizeModelName 校验并规范化模型名。
//
// 对应 normalize_model_name。三处规则：
//  1. 空值合法，返回空串（表示用默认模型）
//  2. 超长报错——**按 rune 计数**，按字节算中文模型名会提前被拒
//  3. 含空白或控制字符报错——模型名会进请求体，空白会被当成参数分隔
func NormalizeModelName(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", nil
	}

	runes := []rune(text)
	if len(runes) > MaxModelNameLength {
		// 报错消息里带前 40 个字符便于定位，但不能把整个超长串塞进去
		head := string(runes[:40])
		return "", fmt.Errorf("%w: 模型名过长（>%d 字符）：%s…",
			ErrKnowledge, MaxModelNameLength, head)
	}

	for _, char := range text {
		if unicode.IsSpace(char) || char < 32 {
			return "", fmt.Errorf("%w: 模型名不能包含空白或控制字符：%q", ErrKnowledge, text)
		}
	}

	return text, nil
}

// KBModelOverrides 从知识库配置里提取模型覆盖。
//
// 对应 kb_model_overrides。只保留校验通过的非空值——
// 非法值直接丢弃而不是报错：配置里塞了坏值不该让整个知识库不可用，
// 用默认模型继续跑更合理。
func KBModelOverrides(config map[string]any) map[string]string {
	out := make(map[string]string, len(ModelOverrideKeys))

	for _, key := range ModelOverrideKeys {
		raw, ok := config[key]
		if !ok || raw == nil {
			continue
		}
		value, err := NormalizeModelName(fmt.Sprint(raw))
		if err != nil {
			// 坏值跳过，用默认模型
			continue
		}
		if value != "" {
			out[key] = value
		}
	}
	return out
}

// ModelOverrideDiff 描述一次模型覆盖的变更。
type ModelOverrideDiff struct {
	// Updates 是要写入的键值。
	Updates map[string]string
	// Removals 是要删除的键。
	Removals []string
}

// IsEmpty 判断这次变更是否什么都没做。
func (d ModelOverrideDiff) IsEmpty() bool {
	return len(d.Updates) == 0 && len(d.Removals) == 0
}

// DiffModelOverrides 计算模型覆盖的变更。
//
// 对应 save_kb_models 里构造 updates/removals 的那段。**nil 与空串不同**：
//   - nil 表示「不改这项」
//   - 空串表示「清空这项」
//
// 这个区别让前端可以用一个 PATCH 请求只改其中一项。
func DiffModelOverrides(indexModel, chatModel *string) (ModelOverrideDiff, error) {
	diff := ModelOverrideDiff{Updates: map[string]string{}}

	if indexModel != nil {
		value, err := NormalizeModelName(*indexModel)
		if err != nil {
			return ModelOverrideDiff{}, err
		}
		if value != "" {
			diff.Updates["index_model"] = value
		} else {
			diff.Removals = append(diff.Removals, "index_model")
		}
	}

	if chatModel != nil {
		value, err := NormalizeModelName(*chatModel)
		if err != nil {
			return ModelOverrideDiff{}, err
		}
		if value != "" {
			diff.Updates["chat_model"] = value
		} else {
			diff.Removals = append(diff.Removals, "chat_model")
		}
	}

	return diff, nil
}

// ResetFolderOnProviderChange 判断换 provider 时是否要清空云端文件夹。
//
// 对应 save() 里的 SQL CASE。folder 属于「那个账号」的空间：
// 换了 provider 或 key 就必须重建，否则会往别人的文件夹里写。
func ResetFolderOnProviderChange(previousProvider, nextProvider string) bool {
	return previousProvider != nextProvider
}
