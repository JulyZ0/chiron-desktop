package llm

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"

	ctxcondense "github.com/JulyZ0/chiron-desktop/internal/context"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/providers"
)

// 编排器的生产构造（P7-3 前置）。
//
// 在这之前，Go 侧的 `gateway.Orchestrator` 只在测试里被手工拼过——provider、密钥、
// 目录都还留在 Python 的 `main._start_gateway()` 里。本文件把**能确定的那部分**
// 搬过来：
//
//	目录       `providers.FallbackCatalog` 或调用方传入的 preset 列表
//	密钥       env（`OPENAI_API_KEY` 等）→ 静态 key；KeyRing 留作轮换扩展点
//	provider   按 preset 的 `kind` 造 openai / anthropic / responses
//	选路       `gateway.NewSelector` + 熔断器 + 权重
//
// **故意没搬的**：Redis 里的 keyset（管理端保存的密钥）、TieredRateLimiter、
// TokenQuota、SemanticCache、TokenBudget。这些依赖"管理端写入 → 引擎读取"的
// 运行期链路，属于 P7-4 接入管理面时一起做；这里留 nil，语义等价于"没配这个
// 功能"，而不是"配了但坏了"。

// BuildOptions 是构造编排器的输入。
type BuildOptions struct {
	// Presets 为空时用 providers.FallbackCatalog。
	Presets []providers.Preset
	// EnvSeeds 是 provider → env 里的密钥（用于 KeyRing）。
	EnvSeeds map[string][]string
	// KeysetSeeds 是"管理端（后台-服务商管理）配的密钥"：provider → 已解密的明文 key。
	//
	// 为什么必须有这一路：桌面版的 key 全在后台配（写进 llm_provider_keys），
	// 环境变量里一个都没有。只有 EnvSeeds 时编排器会认为"没有任何 provider"，
	// 于是本地代理循环建不起来，对话只能退回已删除的 Python 引擎——
	// 表现就是"一直思考中"或一句 "Service temporarily unavailable"。
	KeysetSeeds map[string][]string
	// KeysetAllowlists 是"这个 provider 实际提供了哪些模型"（来自模型发现的结果）。
	//
	// 为什么需要：`gateway.DefaultPlanAllowlist` 是 Python 时代写死的套餐前缀表
	// （opencode-go 里没有 claude / gemini 某些型号），而发现出来的模型表才是
	// 上游真实提供的列表。两者冲突时按真实列表走，否则用户明明在模型配置里看到
	// 这个模型、选中后却被告知"该 provider 不支持"。
	KeysetAllowlists map[string][]string
	// BaseURLOverrides 覆盖 preset 的 base_url（自建端点、代理、测试）。
	BaseURLOverrides map[string]string
	// HTTPClient 供测试注入。
	HTTPClient *http.Client
	AppSecret  string
	// LookupEnv 供测试注入；为空用 os.Getenv。
	LookupEnv func(string) string
}

// BuiltOrchestrator 是构造结果（带上"哪些 provider 可用"的事实）。
type BuiltOrchestrator struct {
	Orchestrator *gateway.Orchestrator
	// Providers 是构造成功的 provider 名字（顺序不保证）。
	Providers []string
	// Skipped 是"目录里有、但没密钥所以跳过"的 provider。
	Skipped []string
}

// BuildOrchestrator 按目录与 env 构造编排器。
//
// 一个 provider 都没有时**返回错误**：让调用方立刻知道"现在不能生成标题/压缩"，
// 而不是拿一个空编排器去调、每次都在运行期失败。
func BuildOrchestrator(opts BuildOptions) (BuiltOrchestrator, error) {
	presets := opts.Presets
	if len(presets) == 0 {
		presets = providers.FallbackCatalog
	}
	lookup := opts.LookupEnv
	if lookup == nil {
		lookup = os.Getenv
	}

	catalog := make(gateway.ProviderCatalog, len(presets))
	envSeeds := map[string][]string{}
	if len(opts.EnvSeeds) > 0 {
		for name, seeds := range opts.EnvSeeds {
			copied := make([]string, 0, len(seeds))
			for _, seed := range seeds {
				if trimmed := strings.TrimSpace(seed); trimmed != "" {
					copied = append(copied, trimmed)
				}
			}
			if len(copied) > 0 {
				envSeeds[name] = copied
			}
		}
	}
	// 管理端配的密钥并进同一张表：环境变量优先（运维临时覆盖），后台配置作
	// 第二路。两路都为空才是"这个 provider 没配"。
	for name, seeds := range opts.KeysetSeeds {
		provider := strings.ToLower(strings.TrimSpace(name))
		if provider == "" || len(envSeeds[provider]) > 0 {
			continue
		}
		copied := make([]string, 0, len(seeds))
		for _, seed := range seeds {
			if trimmed := strings.TrimSpace(seed); trimmed != "" {
				copied = append(copied, trimmed)
			}
		}
		if len(copied) > 0 {
			envSeeds[provider] = copied
		}
	}

	providerMap := map[string]gateway.LLMProvider{}
	built := make([]string, 0, len(presets))
	skipped := make([]string, 0)
	for _, preset := range presets {
		id := strings.TrimSpace(preset.ID)
		if id == "" {
			continue
		}
		catalog[id] = presetToCatalogEntry(preset)
		if allow := opts.KeysetAllowlists[id]; len(allow) > 0 {
			// 模型发现的结果比内置套餐前缀表更可信：它来自上游的 /models。
			catalog[id]["model_allowlist"] = allow
		}

		apiKey := resolvePresetKey(preset, lookup, envSeeds)
		baseURL := strings.TrimSpace(preset.BaseURL)
		if override := strings.TrimSpace(opts.BaseURLOverrides[id]); override != "" {
			baseURL = override
		}
		if apiKey == "" {
			if preset.RequiresKey {
				skipped = append(skipped, id)
				continue
			}
			// 免密钥的 provider（Ollama / vLLM / LM Studio）只有在**被显式配置**时
			// 才构造：默认目录里它们也有 base_url，无条件构造就会在用户从未配置的
			// 情况下也去探测本地端口。Python 侧的判据是 `base_url != 默认值`，
			// 对应到这里就是"有覆盖"。
			if strings.TrimSpace(opts.BaseURLOverrides[id]) == "" {
				skipped = append(skipped, id)
				continue
			}
		}

		switch strings.ToLower(strings.TrimSpace(preset.Kind)) {
		case "anthropic":
			providerMap[id] = providers.NewAnthropicProvider(providers.AnthropicConfig{
				Name:       id,
				BaseURL:    baseURL,
				APIKey:     apiKey,
				HTTPClient: opts.HTTPClient,
			})
		case "responses":
			providerMap[id] = providers.NewResponsesProvider(providers.ResponsesConfig{
				Name:       id,
				BaseURL:    baseURL,
				APIKey:     apiKey,
				HTTPClient: opts.HTTPClient,
			})
		default:
			providerMap[id] = providers.NewOpenAIProvider(providers.OpenAIConfig{
				Name:       id,
				BaseURL:    baseURL,
				APIKey:     apiKey,
				HTTPClient: opts.HTTPClient,
			})
		}
		built = append(built, id)
	}

	if len(providerMap) == 0 {
		return BuiltOrchestrator{Skipped: skipped}, errors.New(
			"no LLM provider configured: set one of OPENAI_API_KEY / ANTHROPIC_API_KEY / DEEPSEEK_API_KEY / LLM_API_KEY")
	}

	selector := gateway.NewSelector(providerMap, catalog)
	orchestrator := &gateway.Orchestrator{
		Selector: selector,
		Keys:     gateway.NewKeyRing(nil, envSeeds, opts.AppSecret, nil),
	}
	return BuiltOrchestrator{Orchestrator: orchestrator, Providers: built, Skipped: skipped}, nil
}

// resolvePresetKey 取一个 provider 的密钥：env_seeds 优先，其次 preset 声明的 env。
func resolvePresetKey(preset providers.Preset, lookup func(string) string,
	envSeeds map[string][]string) string {
	if seeds := envSeeds[preset.ID]; len(seeds) > 0 {
		return strings.TrimSpace(seeds[0])
	}
	envName := strings.TrimSpace(preset.APIKeyEnv)
	if envName == "" {
		return ""
	}
	return strings.TrimSpace(lookup(envName))
}

// presetToCatalogEntry 把 preset 转成选路用的静态描述。
func presetToCatalogEntry(preset providers.Preset) map[string]any {
	return map[string]any{
		"id":             preset.ID,
		"label":          preset.Label,
		"kind":           preset.Kind,
		"base_url":       preset.BaseURL,
		"model_prefixes": preset.ModelPrefixes,
		"cost":           preset.Cost,
		"quality":        preset.Quality,
		"requires_key":   preset.RequiresKey,
	}
}

// TitleChat 把编排器适配成标题生成需要的调用函数。
//
// 接线处只写一行：`handler.titleChat = llm.TitleChat(orch)`。
// **不能**写成 gateway.Orchestrator 的方法——Go 不允许给别的包的类型定义方法。
func TitleChat(orchestrator *gateway.Orchestrator) gateway.TitleChatFunc {
	if orchestrator == nil {
		return nil
	}
	return func(ctx context.Context, req gateway.ChatRequest) gateway.ChatResponse {
		return orchestrator.Chat(ctx, req)
	}
}

// ChatFuncOf 是 TitleChat 的别名（读起来更顺的调用点）。
func ChatFuncOf(orchestrator *gateway.Orchestrator) gateway.TitleChatFunc {
	return TitleChat(orchestrator)
}

// DescribeBuild 生成一行可读描述（启动日志用）。
func DescribeBuild(result BuiltOrchestrator) string {
	parts := make([]string, 0, 3)
	if len(result.Providers) > 0 {
		parts = append(parts, "可用："+strings.Join(result.Providers, ", "))
	}
	if len(result.Skipped) > 0 {
		parts = append(parts, "缺密钥跳过："+strings.Join(result.Skipped, ", "))
	}
	if len(parts) == 0 {
		return "LLM 编排器：无 provider"
	}
	return "LLM 编排器：" + strings.Join(parts, "；")
}

// EnvBuildOptions 是"从环境变量装配"的输入。
type EnvBuildOptions struct {
	// Presets 为空时用 providers.FallbackCatalog。
	Presets    []providers.Preset
	LookupEnv  func(string) string
	HTTPClient *http.Client
	AppSecret  string
	// GenericKeyEnv 是给 openai 兼容端点用的通用密钥变量名（默认 LLM_API_KEY）。
	GenericKeyEnv string
	// KeysetSeeds 是后台"服务商管理"里配的密钥（provider → 明文 key）。
	// 桌面版没有 env 密钥，全部走这一路——见 BuildOptions.KeysetSeeds。
	KeysetSeeds map[string][]string
	// KeysetOverrides 是后台配的 base_url 覆盖（provider → base_url）。
	KeysetOverrides map[string]string
	// KeysetAllowlists 是模型发现得到的 provider → 模型名单（见 BuildOptions）。
	KeysetAllowlists map[string][]string
}

// BaseURLEnvSuffix 是端点覆盖的环境变量后缀（`<PROVIDER>_BASE_URL`）。
const BaseURLEnvSuffix = "_BASE_URL"

// TitleModelEnvKeys 是查找"默认标题模型"的变量名，按顺序取第一个非空值。
var TitleModelEnvKeys = []string{
	"CHIRON_SESSION_TITLE_MODEL",
	"CHIRON_DEFAULT_MODEL",
	"DEFAULT_MODEL",
}

// BuildFromEnv 从环境变量装配编排器。
//
// 密钥来源（按优先级）：
//
//	preset.APIKeyEnv（如 OPENAI_API_KEY）
//	通用变量 LLM_API_KEY（给自建/代理的 OpenAI 兼容端点用）
//
// 端点覆盖：`<PROVIDER_ID 大写>_BASE_URL`，例如 `OLLAMA_BASE_URL`、
// `OPENROUTER_BASE_URL`。免密钥的本地服务**必须**有覆盖才会被构造
// （见 BuildOrchestrator 里的说明）。
func BuildFromEnv(opts EnvBuildOptions) (BuiltOrchestrator, error) {
	lookup := opts.LookupEnv
	if lookup == nil {
		lookup = os.Getenv
	}
	presets := opts.Presets
	if len(presets) == 0 {
		presets = providers.FallbackCatalog
	}
	genericEnv := strings.TrimSpace(opts.GenericKeyEnv)
	if genericEnv == "" {
		genericEnv = "LLM_API_KEY"
	}

	envSeeds := map[string][]string{}
	overrides := map[string]string{}
	for _, preset := range presets {
		id := strings.TrimSpace(preset.ID)
		if id == "" {
			continue
		}
		if preset.RequiresKey {
			if seed := strings.TrimSpace(lookup(strings.TrimSpace(preset.APIKeyEnv))); seed != "" {
				envSeeds[id] = []string{seed}
			} else if generic := strings.TrimSpace(lookup(genericEnv)); generic != "" {
				envSeeds[id] = []string{generic}
			}
		}
		envName := strings.ToUpper(strings.ReplaceAll(id, "-", "_")) + BaseURLEnvSuffix
		if base := strings.TrimSpace(lookup(envName)); base != "" {
			overrides[id] = base
		}
	}

	// 后台配置的端点覆盖优先于 preset 默认值，但不覆盖运维显式给的环境变量：
	// 环境变量属于"本机临时改一下"的排查手段。
	for name, base := range opts.KeysetOverrides {
		id := strings.ToLower(strings.TrimSpace(name))
		value := strings.TrimSpace(base)
		if id == "" || value == "" {
			continue
		}
		if _, fromEnv := overrides[id]; fromEnv {
			continue
		}
		overrides[id] = value
	}

	return BuildOrchestrator(BuildOptions{
		Presets:          presets,
		EnvSeeds:         envSeeds,
		KeysetSeeds:      opts.KeysetSeeds,
		KeysetAllowlists: opts.KeysetAllowlists,
		BaseURLOverrides: overrides,
		HTTPClient:       opts.HTTPClient,
		AppSecret:        opts.AppSecret,
		LookupEnv:        lookup,
	})
}

// TitleRuntime 返回标题生成所需的两个钩子。
//
// 返回值 ok=false 表示"不该切到 Go 路径"：没有编排器就没有本地生成能力，
// 调用方应当保持原来的引擎调用。**不做空实现**——空实现会让标题静默消失。
func TitleRuntime(orchestrator *gateway.Orchestrator,
	lookupEnv func(string) string) (gateway.TitleChatFunc, func() string, bool) {

	chat := TitleChat(orchestrator)
	if chat == nil {
		return nil, nil, false
	}
	lookup := lookupEnv
	if lookup == nil {
		lookup = os.Getenv
	}
	modelFn := func() string {
		for _, key := range TitleModelEnvKeys {
			if value := strings.TrimSpace(lookup(key)); value != "" {
				return value
			}
		}
		return ""
	}
	return chat, modelFn, true
}

// CondenseSummarizer 把编排器适配成上下文压缩用的摘要函数。
//
// 与标题生成同构：一次 chat 调用 + 结构转换。`modelFn` 为空或返回空串时
// 返回 nil——调用方据此保持走引擎，**不做空实现**。
func CondenseSummarizer(orchestrator *gateway.Orchestrator,
	modelFn func() string) ctxcondense.CondenseSummaryFunc {

	if orchestrator == nil || modelFn == nil {
		return nil
	}
	return func(systemPrompt, userPrompt string) (string, ctxcondense.CondenseUsage, error) {
		model := strings.TrimSpace(modelFn())
		if model == "" {
			return "", ctxcondense.CondenseUsage{}, errors.New("no default model configured")
		}
		response := orchestrator.Chat(context.Background(), gateway.ChatRequest{
			Messages: []any{
				map[string]any{"role": "system", "content": systemPrompt},
				map[string]any{"role": "user", "content": userPrompt},
			},
			Model:     model,
			MaxTokens: ctxcondense.CondenseLLMMaxTokens,
		})
		if strings.EqualFold(response.FinishReason, "error") {
			message := strings.TrimSpace(response.Message)
			if message == "" {
				message = "condense failed"
			}
			return "", ctxcondense.CondenseUsage{}, errors.New(message)
		}
		// ChatResponse 的用量字段是 Input/Output（不是 OpenAI 的 prompt/completion）。
		return response.Content, ctxcondense.CondenseUsage{
			PromptTokens:     response.InputTokens,
			CompletionTokens: response.OutputTokens,
			TotalTokens:      response.TotalTokens(),
		}, nil
	}
}
