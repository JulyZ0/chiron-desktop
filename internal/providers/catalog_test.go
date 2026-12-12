package providers

import (
	"os"
	"testing"
)

func TestFallbackCatalogComplete(t *testing.T) {
	if len(FallbackCatalog) != 27 {
		t.Fatalf("内置预设应为 27 个，实际 %d", len(FallbackCatalog))
	}

	seen := map[string]bool{}
	for _, preset := range FallbackCatalog {
		if preset.ID == "" || preset.Label == "" {
			t.Errorf("每项都应有 id 与 label：%+v", preset)
		}
		if seen[preset.ID] {
			t.Errorf("id 重复：%q", preset.ID)
		}
		seen[preset.ID] = true

		if preset.Kind != "openai" && preset.Kind != "anthropic" {
			t.Errorf("%s 的 kind 非法：%q", preset.ID, preset.Kind)
		}
	}
}

// 本地服务不该要求 API key。
func TestLocalProvidersDoNotRequireKey(t *testing.T) {
	locals := map[string]bool{"ollama": true, "vllm": true, "lmstudio": true}
	for _, preset := range FallbackCatalog {
		if locals[preset.ID] && preset.RequiresKey {
			t.Errorf("%s 是本地服务，不该要求 key", preset.ID)
		}
		if !locals[preset.ID] && preset.ID != "" && !preset.RequiresKey {
			// 其他 provider 都应有 key 要求（custom 类也要）
			t.Errorf("%s 应要求 key", preset.ID)
		}
	}
}

// Anthropic 协议不支持模型发现；这是 API 能力差异，不是配置疏忽。
func TestAnthropicKindHasNoDiscovery(t *testing.T) {
	for _, preset := range FallbackCatalog {
		if preset.Kind == "anthropic" && preset.ModelDiscovery {
			t.Errorf("%s 是 anthropic 协议，不该开 model_discovery", preset.ID)
		}
	}
}

func TestProviderCatalogMergesRemote(t *testing.T) {
	settings := CatalogSettings{
		Remote: []map[string]any{
			{"id": "openai", "label": "Remote OpenAI", "kind": "openai", "base_url": "https://remote/v1"},
			{"id": "newco", "label": "NewCo", "kind": "openai", "base_url": "https://newco/v1"},
			{"label": "无 id 应被跳过"},
		},
	}

	catalog := ProviderCatalog(settings)

	byID := map[string]Preset{}
	for _, preset := range catalog {
		byID[preset.ID] = preset
	}

	// 远端覆盖内置
	if byID["openai"].Label != "Remote OpenAI" {
		t.Fatalf("远端应覆盖内置，实际 %q", byID["openai"].Label)
	}
	// 远端新增
	if byID["newco"].Label != "NewCo" {
		t.Fatal("远端新增应保留")
	}
	// 内置补齐
	if byID["anthropic"].Label == "" {
		t.Fatal("内置未下发的应补齐")
	}
	// 无 id 的跳过
	if _, ok := byID[""]; ok {
		t.Fatal("无 id 的应被跳过")
	}
}

func TestProviderOverridesFiltersEmpty(t *testing.T) {
	settings := CatalogSettings{
		Overrides: map[string]string{
			"openai_base_url": "https://custom/v1",
			"empty_key":       "   ",
			"also_empty":      "",
		},
	}
	got := ProviderOverrides(settings)
	if len(got) != 1 {
		t.Fatalf("只应保留非空值，实际 %v", got)
	}
	if got["openai_base_url"] != "https://custom/v1" {
		t.Fatalf("值不对：%v", got)
	}
}

func TestProviderEnvName(t *testing.T) {
	cases := map[string]string{
		"openai":           "OPENAI_BASE_URL",
		"opencode-go":      "OPENCODE_GO_BASE_URL",
		"opencode-go.test": "OPENCODE_GO_TEST_BASE_URL",
		"anthropic":        "ANTHROPIC_BASE_URL",
	}
	for id, want := range cases {
		if got := providerEnvName(id, "_BASE_URL"); got != want {
			t.Errorf("providerEnvName(%q) = %q，期望 %q", id, got, want)
		}
	}
}

func TestProviderBaseURLPrecedence(t *testing.T) {
	preset := Preset{ID: "testprov", BaseURL: "https://preset/v1"}

	// 1. overrides 最高
	settings := CatalogSettings{
		Overrides: map[string]string{"testprov_base_url": "https://override/v1/"},
		Fields:    map[string]string{"testprov_base_url": "https://field/v1"},
	}
	if got := ProviderBaseURL(preset, settings); got != "https://override/v1" {
		t.Fatalf("overrides 应最高，实际 %q", got)
	}

	// 2. 环境变量次之
	t.Setenv("TESTPROV_BASE_URL", "https://env/v1/")
	settings = CatalogSettings{Fields: map[string]string{"testprov_base_url": "https://field/v1"}}
	if got := ProviderBaseURL(preset, settings); got != "https://env/v1" {
		t.Fatalf("环境变量应次之，实际 %q", got)
	}

	// 3. settings 字段
	_ = os.Unsetenv("TESTPROV_BASE_URL")
	settings = CatalogSettings{Fields: map[string]string{"testprov_base_url": "https://field/v1/"}}
	if got := ProviderBaseURL(preset, settings); got != "https://field/v1" {
		t.Fatalf("settings 字段应第三，实际 %q", got)
	}

	// 4. 预设默认
	settings = CatalogSettings{}
	if got := ProviderBaseURL(preset, settings); got != "https://preset/v1" {
		t.Fatalf("应回落到预设，实际 %q", got)
	}
}

// openai 的 legacy 配置要能兜底：早期版本只有一个全局 base_url，
// 不兜底会让升级后的老配置全部 404。
func TestProviderBaseURLLegacyOpenAI(t *testing.T) {
	preset := Preset{ID: "openai", BaseURL: "https://api.openai.com/v1"}
	settings := CatalogSettings{LegacyBaseURL: "https://legacy/v1/"}
	if got := ProviderBaseURL(preset, settings); got != "https://legacy/v1" {
		t.Fatalf("应使用 legacy，实际 %q", got)
	}

	// 其他 provider 不吃 legacy
	other := Preset{ID: "deepseek", BaseURL: "https://api.deepseek.com"}
	if got := ProviderBaseURL(other, settings); got != "https://api.deepseek.com" {
		t.Fatalf("非 openai 不该吃 legacy，实际 %q", got)
	}
}

// 尾部斜杠必须去掉，否则拼出来是 //v1 会被某些服务端 404。
func TestBaseURLTrimsTrailingSlash(t *testing.T) {
	preset := Preset{ID: "x", BaseURL: "https://example.com/v1///"}
	if got := ProviderBaseURL(preset, CatalogSettings{}); got != "https://example.com/v1" {
		t.Fatalf("应去掉尾部斜杠，实际 %q", got)
	}
}

func TestProviderAPIKeyPrecedence(t *testing.T) {
	preset := Preset{ID: "testprov", APIKeyEnv: "TESTPROV_CUSTOM_KEY"}

	settings := CatalogSettings{Overrides: map[string]string{"testprov_api_key": "override-key"}}
	if got := ProviderAPIKey(preset, settings); got != "override-key" {
		t.Fatalf("overrides 应最高，实际 %q", got)
	}

	// 预设声明的环境变量优先于推导的
	t.Setenv("TESTPROV_CUSTOM_KEY", "custom-env-key")
	t.Setenv("TESTPROV_API_KEY", "derived-env-key")
	settings = CatalogSettings{}
	if got := ProviderAPIKey(preset, settings); got != "custom-env-key" {
		t.Fatalf("应优先预设声明的环境变量，实际 %q", got)
	}

	// 没有预设声明时用推导的
	_ = os.Unsetenv("TESTPROV_CUSTOM_KEY")
	if got := ProviderAPIKey(preset, settings); got != "derived-env-key" {
		t.Fatalf("应回落到推导的环境变量，实际 %q", got)
	}

	// settings 字段
	_ = os.Unsetenv("TESTPROV_API_KEY")
	settings = CatalogSettings{Fields: map[string]string{"testprov_api_key": "  field-key  "}}
	if got := ProviderAPIKey(preset, settings); got != "field-key" {
		t.Fatalf("应使用 settings 字段并去空白，实际 %q", got)
	}

	// 都没有
	settings = CatalogSettings{}
	if got := ProviderAPIKey(preset, settings); got != "" {
		t.Fatalf("都没有时应返回空，实际 %q", got)
	}
}

func TestProviderAPIKeyLegacyOpenAI(t *testing.T) {
	preset := Preset{ID: "openai", APIKeyEnv: "OPENAI_API_KEY"}
	settings := CatalogSettings{LegacyAPIKey: "sk-legacy"}
	if got := ProviderAPIKey(preset, settings); got != "sk-legacy" {
		t.Fatalf("应使用 legacy key，实际 %q", got)
	}

	other := Preset{ID: "anthropic", APIKeyEnv: "ANTHROPIC_API_KEY"}
	if got := ProviderAPIKey(other, settings); got != "" {
		t.Fatalf("非 openai 不该吃 legacy，实际 %q", got)
	}
}

func TestProviderAPIKeyEnvNameVariants(t *testing.T) {
	// 两家厂商命名习惯不同，两个名字都要试
	cases := []struct {
		preset Preset
		envKey string
		envVal string
	}{
		{Preset{ID: "google", APIKeyEnv: "GEMINI_API_KEY"}, "GEMINI_API_KEY", "gemini-key"},
		{Preset{ID: "google", APIKeyEnv: "GEMINI_API_KEY"}, "GOOGLE_API_KEY", "google-key"},
	}
	for _, c := range cases {
		t.Setenv(c.envKey, c.envVal)
		if got := ProviderAPIKey(c.preset, CatalogSettings{}); got != c.envVal {
			t.Errorf("%s 应被读到，实际 %q", c.envKey, got)
		}
		_ = os.Unsetenv(c.envKey)
	}
}

func TestNormalizeKind(t *testing.T) {
	cases := map[string]string{
		"openai":    "openai",
		"anthropic": "anthropic",
		"ANTHROPIC": "anthropic",
		"  OpenAI ": "openai",
		"unknown":   "openai",
		"":          "openai",
	}
	for raw, want := range cases {
		if got := NormalizeKind(raw); got != want {
			t.Errorf("NormalizeKind(%q) = %q，期望 %q", raw, got, want)
		}
	}
}

func TestPresetFromMapDefaults(t *testing.T) {
	preset, ok := presetFromMap(map[string]any{"id": "x"})
	if !ok {
		t.Fatal("有 id 就该接受")
	}
	if preset.Kind != "openai" {
		t.Fatalf("kind 缺省应为 openai，实际 %q", preset.Kind)
	}
	// requires_key 缺省 true（保守：宁可要求 key 也不要意外裸奔）
	if !preset.RequiresKey {
		t.Fatal("requires_key 缺省应为 true")
	}
	if preset.ModelDiscovery {
		t.Fatal("model_discovery 缺省应为 false")
	}

	if _, ok := presetFromMap(map[string]any{}); ok {
		t.Fatal("无 id 应拒绝")
	}
}
