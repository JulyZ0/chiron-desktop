package providers

import (
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

// BuildOptions 是构造 provider 实例的可选参数。
type BuildOptions struct {
	// APIKey 覆盖从配置解析出的 key。
	APIKey string
	// BaseURL 覆盖从配置解析出的端点。
	BaseURL string
	// KeyResolver 挂上密钥轮换。非 nil 时 APIKey 只作兜底。
	KeyResolver KeyResolver
	// HTTPClient 注入（测试用）。
	HTTPClient *http.Client
	// Timeout 覆盖默认请求超时。
	Timeout time.Duration
	// UserAgent 随请求发送。
	UserAgent string
}

// BuildProvider 按预设规格构造一个 provider 实例。
//
// 这是 named.py 与 deepseek.py 在 Go 里的等价物：那两个文件在 Python 里
// 存在的唯一理由是「继承 + 改 name/base_url」，而 Go 里构造时传参就能做到，
// 不需要为每个变体写一个类型。
//
// 返回错误的情形只有三种：预设无 id、协议类型未知、该 provider 需要 key
// 但一个都拿不到。
func BuildProvider(preset Preset, settings CatalogSettings, opts BuildOptions) (gateway.LLMProvider, error) {
	if preset.ID == "" {
		return nil, fmt.Errorf("providers: 预设缺少 id")
	}

	baseURL := opts.BaseURL
	if baseURL == "" {
		baseURL = ProviderBaseURL(preset, settings)
	}
	apiKey := opts.APIKey
	if apiKey == "" {
		apiKey = ProviderAPIKey(preset, settings)
	}

	// 需要 key 却一个都没有：不构造实例。
	// 构造出来一个必然 401 的 provider，只会让上层在调用时才失败，
	// 而那时错误信息已经失去了「没配 key」这个最直接的原因。
	if ProviderRequiresKey(preset) && apiKey == "" && opts.KeyResolver == nil {
		return nil, fmt.Errorf("providers: %s 需要 API key，但未配置（环境变量 %s）",
			preset.ID, preset.APIKeyEnv)
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultHTTPTimeout
	}

	switch kindOfPreset(preset) {
	case "anthropic":
		provider := NewAnthropicProvider(AnthropicConfig{
			Name:       preset.ID,
			BaseURL:    baseURL,
			APIKey:     apiKey,
			UserAgent:  opts.UserAgent,
			Timeout:    timeout,
			HTTPClient: opts.HTTPClient,
		})
		if opts.KeyResolver != nil {
			provider.WithKeyResolver(opts.KeyResolver)
		}
		return provider, nil

	default:
		provider := NewOpenAIProvider(OpenAIConfig{
			Name:       preset.ID,
			BaseURL:    baseURL,
			APIKey:     apiKey,
			UserAgent:  opts.UserAgent,
			Timeout:    timeout,
			HTTPClient: opts.HTTPClient,
		})
		if opts.KeyResolver != nil {
			provider.WithKeyResolver(opts.KeyResolver)
		}
		return provider, nil
	}
}

// kindOfPreset 判断该预设该用哪种协议实现。
//
// 除了 Preset.Kind 之外还要看 id：Responses API 与其他 OpenAI 兼容端点
// 共享 kind="openai"，只能靠 id 区分。
func kindOfPreset(preset Preset) string {
	if preset.ID == "openai-responses" {
		return "responses"
	}
	return NormalizeKind(preset.Kind)
}

// BuildAll 从配置构造所有可用 provider。
//
// 跳过不能用的而不是报错：某个 provider 没配 key 不该让整个服务起不来。
// 返回的 map 以 provider id 为键，可直接交给 gateway.Selector。
func BuildAll(settings CatalogSettings, opts BuildOptions) (map[string]gateway.LLMProvider, []string) {
	catalog := ProviderCatalog(settings)
	built := make(map[string]gateway.LLMProvider, len(catalog))
	var skipped []string

	for _, preset := range catalog {
		provider, err := BuildProvider(preset, settings, opts)
		if err != nil {
			skipped = append(skipped, preset.ID)
			continue
		}
		built[preset.ID] = provider
	}

	sort.Strings(skipped)
	return built, skipped
}

// BuildCatalog 返回给前端展示用的目录（含「能否用」标记）。
//
// 前端需要知道哪些 provider 配了 key、可以选。只给原始预设的话，
// 用户会看到一个长长的列表，点进去才发现一半用不了。
type CatalogEntry struct {
	Preset
	// Ready 表示配了 key（或本地服务不需要 key）。
	Ready bool `json:"ready"`
	// BaseURLResolved 是实际生效的端点，便于排查配置问题。
	BaseURLResolved string `json:"base_url_resolved"`
	// RequiresKey 与 Preset 里的同名字段一致，单独暴露方便前端判断。
	RequiresKey bool `json:"requires_key"`
}

// DescribeCatalog 返回带就绪状态的目录。
func DescribeCatalog(settings CatalogSettings) []CatalogEntry {
	catalog := ProviderCatalog(settings)
	entries := make([]CatalogEntry, 0, len(catalog))

	for _, preset := range catalog {
		apiKey := ProviderAPIKey(preset, settings)
		ready := !preset.RequiresKey || apiKey != ""

		entries = append(entries, CatalogEntry{
			Preset:          preset,
			Ready:           ready,
			BaseURLResolved: ProviderBaseURL(preset, settings),
			RequiresKey:     preset.RequiresKey,
		})
	}
	return entries
}

// EnsureOpenAIProvider 保证返回的是 OpenAI 兼容实现，否则报错。
//
// 有些上层逻辑（比如基于 chat/completions 的探活）只对 OpenAI 兼容端点成立。
// 用类型断言而不是靠配置约定，避免配错时静默走错路径。
func EnsureOpenAIProvider(provider gateway.LLMProvider) (*OpenAIProvider, error) {
	if typed, ok := provider.(*OpenAIProvider); ok {
		return typed, nil
	}
	return nil, fmt.Errorf("providers: %s 不是 OpenAI 兼容实现（实际 %T）",
		provider.Name(), provider)
}

// CloseAll 关闭一批 provider，返回第一个错误。
//
// 关不掉不该阻断其余实例的关闭：一个连接池关不掉不影响进程退出。
func CloseAll(providers map[string]gateway.LLMProvider) error {
	var firstErr error
	for name, provider := range providers {
		if err := provider.Close(); err != nil {
			slog.Warn("关闭 provider 失败", "provider", name, "err", err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}
