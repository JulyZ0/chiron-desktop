package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	ctxcondense "github.com/JulyZ0/chiron-desktop/internal/context"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/providers"
)

// openAIChatStub 是一个最小的 OpenAI 兼容 chat/completions 端点。
func openAIChatStub(t *testing.T, content string, wantModel string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			t.Errorf("请求路径不对：%s", r.URL.Path)
		}
		if auth := r.Header.Get("Authorization"); !strings.HasPrefix(auth, "Bearer ") {
			t.Errorf("缺少 Bearer 认证：%q", auth)
		}
		var body struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("请求体不是 JSON：%v", err)
		}
		if wantModel != "" && body.Model != wantModel {
			t.Errorf("模型不对：%q，期望 %q", body.Model, wantModel)
		}
		if len(body.Messages) < 2 {
			t.Errorf("消息数太少：%d", len(body.Messages))
		}
		resp := map[string]any{
			"id":    "chatcmpl-stub",
			"model": body.Model,
			"choices": []map[string]any{{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": content},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
}

func testPreset(baseURL string) []providers.Preset {
	return []providers.Preset{{
		ID: "local-test", Label: "Local Test", Kind: "openai",
		BaseURL: baseURL, APIKeyEnv: "LOCAL_TEST_API_KEY",
		ModelPrefixes: []string{"stub-model"},
		Cost:          1.0, Quality: 0.9, RequiresKey: true,
	}}
}

func TestBuildOrchestratorNoKeys(t *testing.T) {
	result, err := BuildOrchestrator(BuildOptions{
		Presets:   providers.FallbackCatalog,
		LookupEnv: func(string) string { return "" },
	})
	if err == nil {
		t.Fatal("没有任何密钥时应当报错")
	}
	if !strings.Contains(err.Error(), "no LLM provider configured") {
		t.Fatalf("错误文案不对：%v", err)
	}
	if len(result.Providers) != 0 {
		t.Fatalf("不该有可用 provider：%v", result.Providers)
	}
	if len(result.Skipped) == 0 {
		t.Fatal("应当记录被跳过的 provider")
	}
}

func TestBuildOrchestratorFromEnvKey(t *testing.T) {
	server := openAIChatStub(t, "ok", "stub-model")
	defer server.Close()

	built, err := BuildOrchestrator(BuildOptions{
		Presets:   testPreset(server.URL),
		LookupEnv: func(key string) string { return map[string]string{"LOCAL_TEST_API_KEY": "sk-test"}[key] },
	})
	if err != nil {
		t.Fatalf("不该失败：%v", err)
	}
	if len(built.Providers) != 1 || built.Providers[0] != "local-test" {
		t.Fatalf("provider 构造不对：%+v", built.Providers)
	}
	if built.Orchestrator == nil || built.Orchestrator.Selector == nil {
		t.Fatal("编排器结构不完整")
	}
	if built.Orchestrator.Keys == nil {
		t.Fatal("KeyRing 应当初始化")
	}
}

func TestBuildOrchestratorEnvSeeds(t *testing.T) {
	// EnvSeeds 优先于 env 变量；空 seed 会被过滤掉。
	built, err := BuildOrchestrator(BuildOptions{
		Presets:   testPreset("https://example.invalid/v1"),
		EnvSeeds:  map[string][]string{"local-test": {"  ", "sk-seed"}},
		LookupEnv: func(string) string { return "" },
	})
	if err != nil {
		t.Fatalf("EnvSeeds 应当让 provider 可用：%v", err)
	}
	if len(built.Providers) != 1 {
		t.Fatalf("应当构造 1 个：%v", built.Providers)
	}
}

func TestBuildOrchestratorBaseURLOverride(t *testing.T) {
	built, err := BuildOrchestrator(BuildOptions{
		Presets:          testPreset("https://example.invalid/v1"),
		EnvSeeds:         map[string][]string{"local-test": {"sk-seed"}},
		BaseURLOverrides: map[string]string{"local-test": "https://override.invalid/v1"},
		LookupEnv:        func(string) string { return "" },
	})
	if err != nil {
		t.Fatalf("不该失败：%v", err)
	}
	if len(built.Providers) != 1 {
		t.Fatalf("应当构造 1 个：%v", built.Providers)
	}
}

// TestTitleGenerationEndToEnd 是 P7-3 的关键断言：
// **用 Go 自己构造的编排器完成一次标题生成**，不再经过 Python。
func TestTitleGenerationEndToEnd(t *testing.T) {
	server := openAIChatStub(t, "标题：Go 迁移进度", "stub-model")
	defer server.Close()

	built, err := BuildOrchestrator(BuildOptions{
		Presets:   testPreset(server.URL),
		EnvSeeds:  map[string][]string{"local-test": {"sk-test"}},
		LookupEnv: func(string) string { return "" },
	})
	if err != nil {
		t.Fatalf("构造失败：%v", err)
	}

	chat := TitleChat(built.Orchestrator)
	if chat == nil {
		t.Fatal("TitleChat 不该为空")
	}
	result, err := gateway.GenerateSessionTitle(context.Background(), chat, "stub-model", gateway.TitleRequest{
		UserMessage:      "把 python-engine 迁移到 Go 进展如何",
		AssistantMessage: "已经完成工具层和执行器",
	})
	if err != nil {
		t.Fatalf("标题生成失败：%v", err)
	}
	if result.Title != "Go 迁移进度" {
		t.Fatalf("标题清洗不对：%q", result.Title)
	}
	if result.Model != "stub-model" {
		t.Fatalf("模型不对：%q", result.Model)
	}
}

func TestTitleChatNil(t *testing.T) {
	if TitleChat(nil) != nil {
		t.Fatal("nil 编排器应当返回 nil")
	}
	if ChatFuncOf(nil) != nil {
		t.Fatal("ChatFuncOf(nil) 应当返回 nil")
	}
}

func TestDescribeBuild(t *testing.T) {
	text := DescribeBuild(BuiltOrchestrator{
		Providers: []string{"openai", "local-test"},
		Skipped:   []string{"anthropic"},
	})
	if !strings.Contains(text, "openai") || !strings.Contains(text, "缺密钥跳过") {
		t.Fatalf("描述不对：%s", text)
	}
	if got := DescribeBuild(BuiltOrchestrator{}); !strings.Contains(got, "无 provider") {
		t.Fatalf("空结果描述不对：%s", got)
	}
}

func TestPresetToCatalogEntry(t *testing.T) {
	entry := presetToCatalogEntry(providers.Preset{
		ID: "x", Label: "X", Kind: "openai", BaseURL: "https://x", ModelPrefixes: []string{"m"},
		Cost: 2, Quality: 0.5, RequiresKey: true,
	})
	if entry["id"] != "x" || entry["cost"] != 2.0 || entry["requires_key"] != true {
		t.Fatalf("目录项不对：%+v", entry)
	}
}

func TestKeylessProviderNeedsExplicitOverride(t *testing.T) {
	presets := []providers.Preset{{
		ID: "ollama", Label: "Ollama", Kind: "openai",
		BaseURL: "http://127.0.0.1:11434/v1", ModelPrefixes: []string{"llama"},
		Cost: 0, Quality: 0.7, RequiresKey: false,
	}}

	// 没有显式配置：不该构造（否则会去探测一个用户从没配过的本地端口）。
	if _, err := BuildOrchestrator(BuildOptions{
		Presets: presets, LookupEnv: func(string) string { return "" },
	}); err == nil {
		t.Fatal("免密钥 provider 未显式配置时不该被构造")
	}

	// 显式覆盖 base_url 后可用。
	built, err := BuildOrchestrator(BuildOptions{
		Presets:          presets,
		BaseURLOverrides: map[string]string{"ollama": "http://127.0.0.1:12345/v1"},
		LookupEnv:        func(string) string { return "" },
	})
	if err != nil {
		t.Fatalf("显式配置后应当可用：%v", err)
	}
	if len(built.Providers) != 1 || built.Providers[0] != "ollama" {
		t.Fatalf("构造结果不对：%v", built.Providers)
	}
}

func TestBuildFromEnvKeysAndOverrides(t *testing.T) {
	server := openAIChatStub(t, "ok", "stub-model")
	defer server.Close()

	presets := append(testPreset(server.URL),
		providers.Preset{ID: "ollama", Label: "Ollama", Kind: "openai",
			BaseURL: "http://127.0.0.1:11434/v1", ModelPrefixes: []string{"llama"}, RequiresKey: false})
	env := map[string]string{
		"LOCAL_TEST_API_KEY": "sk-env",
		"OLLAMA_BASE_URL":    "http://127.0.0.1:23456/v1",
	}
	built, err := BuildFromEnv(EnvBuildOptions{
		Presets:   presets,
		LookupEnv: func(key string) string { return env[key] },
	})
	if err != nil {
		t.Fatalf("应当装配成功：%v", err)
	}
	names := map[string]bool{}
	for _, name := range built.Providers {
		names[name] = true
	}
	if !names["local-test"] || !names["ollama"] {
		t.Fatalf("两个 provider 都该构造出来：%v", built.Providers)
	}
}

func TestBuildFromEnvGenericKey(t *testing.T) {
	presets := []providers.Preset{{
		ID: "proxy", Label: "Proxy", Kind: "openai",
		BaseURL: "https://proxy.invalid/v1", APIKeyEnv: "PROXY_API_KEY",
		ModelPrefixes: []string{"m"}, RequiresKey: true,
	}}
	env := map[string]string{"LLM_API_KEY": "sk-generic"}
	built, err := BuildFromEnv(EnvBuildOptions{
		Presets:   presets,
		LookupEnv: func(key string) string { return env[key] },
	})
	if err != nil {
		t.Fatalf("通用密钥应当生效：%v", err)
	}
	if len(built.Providers) != 1 {
		t.Fatalf("应当构造 1 个：%v", built.Providers)
	}
}

func TestBuildFromEnvWithoutKeys(t *testing.T) {
	presets := []providers.Preset{{
		ID: "needs-key", Kind: "openai", APIKeyEnv: "NOPE_KEY", RequiresKey: true,
	}}
	if _, err := BuildFromEnv(EnvBuildOptions{
		Presets: presets, LookupEnv: func(string) string { return "" },
	}); err == nil {
		t.Fatal("没有密钥应当报错")
	}
}

func TestTitleRuntime(t *testing.T) {
	// 没有编排器：不该切本地。
	if _, _, ok := TitleRuntime(nil, nil); ok {
		t.Fatal("nil 编排器不该给出 ok")
	}

	server := openAIChatStub(t, "ok", "stub-model")
	defer server.Close()
	built, err := BuildFromEnv(EnvBuildOptions{
		Presets:   testPreset(server.URL),
		LookupEnv: func(key string) string { return map[string]string{"LOCAL_TEST_API_KEY": "sk"}[key] },
	})
	if err != nil {
		t.Fatalf("构造失败：%v", err)
	}

	chat, modelFn, ok := TitleRuntime(built.Orchestrator, func(key string) string {
		return map[string]string{"CHIRON_DEFAULT_MODEL": "stub-model"}[key]
	})
	if !ok || chat == nil || modelFn == nil {
		t.Fatal("应当给出可用的两个钩子")
	}
	if modelFn() != "stub-model" {
		t.Fatalf("默认模型解析不对：%q", modelFn())
	}
}

func TestTitleRuntimeModelPriority(t *testing.T) {
	built, err := BuildOrchestrator(BuildOptions{
		Presets:   testPreset("https://example.invalid/v1"),
		EnvSeeds:  map[string][]string{"local-test": {"sk"}},
		LookupEnv: func(string) string { return "" },
	})
	if err != nil {
		t.Fatalf("构造失败：%v", err)
	}
	env := map[string]string{"CHIRON_SESSION_TITLE_MODEL": "title-model", "DEFAULT_MODEL": "fallback"}
	_, modelFn, ok := TitleRuntime(built.Orchestrator, func(key string) string { return env[key] })
	if !ok {
		t.Fatal("应当可用")
	}
	if modelFn() != "title-model" {
		t.Fatalf("应当优先 CHIRON_SESSION_TITLE_MODEL：%q", modelFn())
	}

	_, modelFn, _ = TitleRuntime(built.Orchestrator, func(key string) string {
		return map[string]string{"DEFAULT_MODEL": "fallback"}[key]
	})
	if modelFn() != "fallback" {
		t.Fatalf("其次应当用 DEFAULT_MODEL：%q", modelFn())
	}

	_, modelFn, _ = TitleRuntime(built.Orchestrator, func(string) string { return "" })
	if modelFn() != "" {
		t.Fatalf("都没有时应当返回空：%q", modelFn())
	}
}

func TestCondenseSummarizer(t *testing.T) {
	// nil 编排器 / nil 模型函数：都给 nil（调用方保持走引擎）。
	if CondenseSummarizer(nil, func() string { return "m" }) != nil {
		t.Fatal("nil 编排器应当返回 nil")
	}
	built, err := BuildOrchestrator(BuildOptions{
		Presets:   testPreset("https://example.invalid/v1"),
		EnvSeeds:  map[string][]string{"local-test": {"sk"}},
		LookupEnv: func(string) string { return "" },
	})
	if err != nil {
		t.Fatalf("构造失败：%v", err)
	}
	if CondenseSummarizer(built.Orchestrator, nil) != nil {
		t.Fatal("nil 模型函数应当返回 nil")
	}
	// 模型名恒为空 → 摘要函数存在，但调用时报"没有模型"。
	summarizer := CondenseSummarizer(built.Orchestrator, func() string { return "" })
	if summarizer == nil {
		t.Fatal("应当返回函数")
	}
	if _, _, err := summarizer("sys", "user"); err == nil {
		t.Fatal("没有模型时应当报错，让上层降级")
	}
}

func TestCondenseSummarizerCallsModel(t *testing.T) {
	server := openAIChatStub(t, "## 目标\n迁移", "stub-model")
	defer server.Close()
	built, err := BuildOrchestrator(BuildOptions{
		Presets:   testPreset(server.URL),
		EnvSeeds:  map[string][]string{"local-test": {"sk"}},
		LookupEnv: func(string) string { return "" },
	})
	if err != nil {
		t.Fatalf("构造失败：%v", err)
	}
	summarizer := CondenseSummarizer(built.Orchestrator, func() string { return "stub-model" })
	text, usage, err := summarizer("系统提示", "用户提示")
	if err != nil {
		t.Fatalf("不该失败：%v", err)
	}
	if !strings.Contains(text, "迁移") {
		t.Fatalf("摘要内容不对：%q", text)
	}
	if usage.TotalTokens <= 0 {
		t.Fatalf("应当带回用量：%+v", usage)
	}
}

// TestCondenseLocallyEndToEnd 走完整条本地压缩：
// 会话消息 → CondenseMessages → 摘要函数（真实 HTTP）→ 摘要文本。
func TestCondenseLocallyEndToEnd(t *testing.T) {
	server := openAIChatStub(t, "## 目标\n把注释写完", "stub-model")
	defer server.Close()
	built, err := BuildOrchestrator(BuildOptions{
		Presets:   testPreset(server.URL),
		EnvSeeds:  map[string][]string{"local-test": {"sk"}},
		LookupEnv: func(string) string { return "" },
	})
	if err != nil {
		t.Fatalf("构造失败：%v", err)
	}
	summarizer := CondenseSummarizer(built.Orchestrator, func() string { return "stub-model" })
	if summarizer == nil {
		t.Fatal("应当有摘要器")
	}

	messages := []ctxcondense.CondenseMessage{
		{Role: "user", Content: "第一轮"},
		{Role: "assistant", Content: "好的"},
		{Role: "user", Content: "第二轮"},
		{Role: "assistant", Content: "继续"},
		{Role: "user", Content: "第三轮"},
		{Role: "assistant", Content: "收尾"},
	}
	result := ctxcondense.CondenseMessages(ctxcondense.CondenseRequest{
		Messages: messages, KeepTail: 2,
	}, summarizer)
	if !result.Condensed {
		t.Fatalf("应当压缩：%+v", result)
	}
	if result.Degraded {
		t.Fatalf("不该降级：%+v", result)
	}
	if !strings.Contains(result.Summary, "注释") {
		t.Fatalf("摘要不对：%q", result.Summary)
	}
}
