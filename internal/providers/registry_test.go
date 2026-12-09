package providers

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

// stubResolverForBuild 是一个恒定的密钥解析器。
type stubResolverForBuild struct{ key string }

func (s stubResolverForBuild) Resolve(context.Context) (string, string, error) {
	return s.key, "id", nil
}
func (s stubResolverForBuild) ReportFailure(context.Context, string) error { return nil }

func TestBuildProviderOpenAIKind(t *testing.T) {
	preset := Preset{ID: "deepseek", Kind: "openai", BaseURL: "https://api.deepseek.com"}
	provider, err := BuildProvider(preset, CatalogSettings{}, BuildOptions{APIKey: "sk-test"})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if provider.Name() != "deepseek" {
		t.Fatalf("名字不对：%q", provider.Name())
	}
	if _, ok := provider.(*OpenAIProvider); !ok {
		t.Fatalf("应为 OpenAI 兼容实现，实际 %T", provider)
	}
}

func TestBuildProviderAnthropicKind(t *testing.T) {
	preset := Preset{ID: "claude-proxy", Kind: "anthropic", BaseURL: "https://proxy"}
	provider, err := BuildProvider(preset, CatalogSettings{}, BuildOptions{APIKey: "sk-test"})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if _, ok := provider.(*AnthropicProvider); !ok {
		t.Fatalf("应为 Anthropic 实现，实际 %T", provider)
	}
}

// 需要 key 却一个都没有时不构造：构造出来必然 401，
// 而且到那时错误信息已经失去了「没配 key」这个最直接的原因。
func TestBuildProviderRequiresKey(t *testing.T) {
	preset := Preset{ID: "openai", Kind: "openai", APIKeyEnv: "OPENAI_API_KEY", RequiresKey: true}
	_, err := BuildProvider(preset, CatalogSettings{}, BuildOptions{})
	if err == nil {
		t.Fatal("缺 key 应报错")
	}
	// 错误里要指出是哪个环境变量
	if !strings.Contains(err.Error(), "OPENAI_API_KEY") {
		t.Fatalf("错误应指出环境变量名：%v", err)
	}
}

// 本地服务不需要 key。
func TestBuildProviderLocalNoKey(t *testing.T) {
	preset := Preset{ID: "ollama", Kind: "openai", BaseURL: "http://localhost:11434/v1", RequiresKey: false}
	provider, err := BuildProvider(preset, CatalogSettings{}, BuildOptions{})
	if err != nil {
		t.Fatalf("本地服务不该要求 key：%v", err)
	}
	if provider == nil {
		t.Fatal("应返回实例")
	}
}

// 有密钥池时不要求静态 key。
func TestBuildProviderWithKeyResolver(t *testing.T) {
	preset := Preset{ID: "openai", Kind: "openai", RequiresKey: true}
	provider, err := BuildProvider(preset, CatalogSettings{}, BuildOptions{
		KeyResolver: stubResolverForBuild{key: "pool-key"},
	})
	if err != nil {
		t.Fatalf("有密钥池不该报错：%v", err)
	}
	if provider == nil {
		t.Fatal("应返回实例")
	}
}

// base_url 与 key 都从配置解析。
func TestBuildProviderResolvesFromSettings(t *testing.T) {
	preset := Preset{
		ID: "testprov", Kind: "openai", BaseURL: "https://preset/v1",
		APIKeyEnv: "TESTPROV_KEY", RequiresKey: true,
	}
	settings := CatalogSettings{
		Overrides: map[string]string{"testprov_base_url": "https://override/v1"},
		Fields:    map[string]string{"testprov_api_key": "field-key"},
	}

	provider, err := BuildProvider(preset, settings, BuildOptions{})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	typed := provider.(*OpenAIProvider)
	if typed.config.BaseURL != "https://override/v1" {
		t.Fatalf("端点应从 overrides 解析，实际 %q", typed.config.BaseURL)
	}
	if typed.config.APIKey != "field-key" {
		t.Fatalf("key 应从 settings 解析，实际 %q", typed.config.APIKey)
	}
}

// 显式传入的 opts 优先于配置。
func TestBuildProviderOptionsOverride(t *testing.T) {
	preset := Preset{ID: "x", Kind: "openai", RequiresKey: true}
	settings := CatalogSettings{Fields: map[string]string{"x_api_key": "from-settings"}}

	provider, _ := BuildProvider(preset, settings, BuildOptions{
		APIKey:  "explicit",
		BaseURL: "https://explicit/v1",
	})
	typed := provider.(*OpenAIProvider)
	if typed.config.APIKey != "explicit" {
		t.Fatalf("应使用显式 key，实际 %q", typed.config.APIKey)
	}
	if typed.config.BaseURL != "https://explicit/v1" {
		t.Fatalf("应使用显式端点，实际 %q", typed.config.BaseURL)
	}
}

func TestBuildProviderEmptyID(t *testing.T) {
	if _, err := BuildProvider(Preset{}, CatalogSettings{}, BuildOptions{}); err == nil {
		t.Fatal("空 id 应报错")
	}
}

// ---------- BuildAll ----------

// 没配 key 的 provider 跳过而不是让整体失败。
func TestBuildAllSkipsUnconfigured(t *testing.T) {
	settings := CatalogSettings{
		Fields: map[string]string{"openai_api_key": "sk-configured"},
	}

	built, skipped := BuildAll(settings, BuildOptions{})

	if _, ok := built["openai"]; !ok {
		t.Fatal("配了 key 的应被构造")
	}
	// 本地服务不需要 key，也应被构造
	for _, local := range []string{"ollama", "vllm", "lmstudio"} {
		if _, ok := built[local]; !ok {
			t.Errorf("%s 是本地服务，应被构造", local)
		}
	}
	// 其余没 key 的应该被跳过
	if len(skipped) == 0 {
		t.Fatal("应有被跳过的 provider")
	}
	if _, ok := built["anthropic"]; ok {
		t.Fatal("没配 key 的不该被构造")
	}
	// skipped 应排序
	for i := 1; i < len(skipped); i++ {
		if skipped[i-1] > skipped[i] {
			t.Fatalf("skipped 应排序：%v", skipped)
		}
	}
}

func TestBuildAllWithResolverBuildsEverything(t *testing.T) {
	// 有密钥池时所有 provider 都能构造
	built, skipped := BuildAll(CatalogSettings{}, BuildOptions{
		KeyResolver: stubResolverForBuild{key: "k"},
	})
	if len(skipped) != 0 {
		t.Fatalf("有密钥池时不该跳过任何 provider：%v", skipped)
	}
	if len(built) != len(FallbackCatalog) {
		t.Fatalf("应构造 %d 个，实际 %d", len(FallbackCatalog), len(built))
	}
}

// ---------- DescribeCatalog ----------

func TestDescribeCatalogReadyFlag(t *testing.T) {
	settings := CatalogSettings{
		Fields: map[string]string{"openai_api_key": "sk-x"},
	}
	entries := DescribeCatalog(settings)

	byID := map[string]CatalogEntry{}
	for _, entry := range entries {
		byID[entry.ID] = entry
	}

	if !byID["openai"].Ready {
		t.Fatal("配了 key 的应标记为就绪")
	}
	if byID["anthropic"].Ready {
		t.Fatal("没配 key 的不该就绪")
	}
	// 本地服务不需要 key，应就绪
	if !byID["ollama"].Ready {
		t.Fatal("本地服务应就绪")
	}
	// 端点应被解析
	if byID["openai"].BaseURLResolved == "" {
		t.Fatal("应给出解析后的端点")
	}
}

// ---------- 辅助 ----------

func TestEnsureOpenAIProvider(t *testing.T) {
	openai := NewOpenAIProvider(OpenAIConfig{Name: "openai"})
	if _, err := EnsureOpenAIProvider(openai); err != nil {
		t.Fatalf("OpenAI 实现应通过：%v", err)
	}

	anthropic := NewAnthropicProvider(AnthropicConfig{Name: "anthropic"})
	if _, err := EnsureOpenAIProvider(anthropic); err == nil {
		t.Fatal("Anthropic 实现不该通过")
	}
}

func TestCloseAll(t *testing.T) {
	providers := map[string]gateway.LLMProvider{
		"a": NewOpenAIProvider(OpenAIConfig{Name: "a"}),
		"b": NewAnthropicProvider(AnthropicConfig{Name: "b"}),
	}
	if err := CloseAll(providers); err != nil {
		t.Fatalf("不该报错：%v", err)
	}
}

func TestCloseAllCollectsFirstError(t *testing.T) {
	providers := map[string]gateway.LLMProvider{"bad": &failingCloseProvider{}}
	err := CloseAll(providers)
	if err == nil {
		t.Fatal("应返回错误")
	}
}

type failingCloseProvider struct{}

func (f *failingCloseProvider) Name() string                 { return "failing" }
func (f *failingCloseProvider) SupportsResponseFormat() bool { return false }
func (f *failingCloseProvider) Chat(context.Context, []gateway.ChatMessage, string, gateway.ChatOptions) (gateway.ChatResponse, error) {
	return gateway.ChatResponse{}, errors.New("nope")
}
func (f *failingCloseProvider) ChatStream(context.Context, []gateway.ChatMessage, string, gateway.ChatOptions) (<-chan gateway.ChatResponse, error) {
	return nil, errors.New("nope")
}
func (f *failingCloseProvider) Embed(context.Context, string, string) (gateway.EmbeddingResponse, error) {
	return gateway.EmbeddingResponse{}, errors.New("nope")
}
func (f *failingCloseProvider) Close() error { return errors.New("close failed") }

// 构造出来的 provider 应能真正接受请求（不验证上游，只验证不是空壳）。
func TestBuiltProviderIsUsable(t *testing.T) {
	built, _ := BuildAll(CatalogSettings{
		Fields: map[string]string{"openai_api_key": "sk-x"},
	}, BuildOptions{HTTPClient: &http.Client{Timeout: time.Second}})

	provider, ok := built["openai"]
	if !ok {
		t.Fatal("应有 openai")
	}
	// 构造请求体不 panic，且字段正确
	body := provider.(*OpenAIProvider).BuildRequest(context.Background(),
		[]gateway.ChatMessage{{Role: "user", Content: "hi"}}, "gpt-4o", gateway.ChatOptions{}, "")
	if body["model"] != "gpt-4o" {
		t.Fatalf("请求体不对：%v", body)
	}
}

// deepseek 的默认 base_url 与 id 都应正确。
func TestDeepSeekPreset(t *testing.T) {
	var found *Preset
	for i := range FallbackCatalog {
		if FallbackCatalog[i].ID == "deepseek" {
			found = &FallbackCatalog[i]
			break
		}
	}
	if found == nil {
		t.Fatal("应有 deepseek 预设")
	}
	if found.BaseURL != "https://api.deepseek.com" {
		t.Fatalf("base_url 不对：%q", found.BaseURL)
	}
	if found.Kind != "openai" {
		t.Fatalf("kind 不对：%q", found.Kind)
	}
}
