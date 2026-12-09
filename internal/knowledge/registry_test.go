package knowledge

import (
	"errors"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/providers"
)

// stubKnowledgeProvider 是测试用的 provider。
type stubKnowledgeProvider struct {
	health    HealthResult
	panicHere bool
}

func (s *stubKnowledgeProvider) Name() string { return "stub" }
func (s *stubKnowledgeProvider) Health() HealthResult {
	if s.panicHere {
		panic("boom")
	}
	return s.health
}
func (s *stubKnowledgeProvider) Supports(string) bool { return true }
func (s *stubKnowledgeProvider) PrepareIndex(ProviderContext) (string, error) {
	return "ref", nil
}
func (s *stubKnowledgeProvider) SubmitDocument(ProviderContext, string, string, []byte, string) (SubmitResult, error) {
	return SubmitResult{}, nil
}
func (s *stubKnowledgeProvider) DeleteDocument(ProviderContext, string) error { return nil }
func (s *stubKnowledgeProvider) Answer(ProviderContext, string) (AnswerResult, error) {
	return AnswerResult{}, nil
}
func (s *stubKnowledgeProvider) AgentTools(ProviderContext) []any         { return nil }
func (s *stubKnowledgeProvider) AgentInstructions(ProviderContext) string { return "" }

// ---------- BuildProvider ----------

func TestRegistryBuildProvider(t *testing.T) {
	var captured []string
	factory := func(name, apiKey, folderID, userFolderID string) (KnowledgeProvider, error) {
		captured = []string{name, apiKey, folderID, userFolderID}
		return &stubKnowledgeProvider{health: HealthResult{OK: true, Status: StatusReady}}, nil
	}
	registry := NewRegistry(factory, nil, "")

	provider, err := registry.BuildProvider(ProviderCloud, "key", "folder", "user-folder")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if provider == nil {
		t.Fatal("应返回实例")
	}
	// 参数要原样传下去
	if len(captured) != 4 || captured[0] != ProviderCloud || captured[1] != "key" {
		t.Fatalf("参数未正确传递：%v", captured)
	}
}

// 名字不认识直接报错：构造出一个跑不通的实例要到调用时才发现。
func TestRegistryBuildProviderUnknown(t *testing.T) {
	registry := NewRegistry(
		func(string, string, string, string) (KnowledgeProvider, error) { return nil, nil },
		nil, "")

	_, err := registry.BuildProvider("bogus", "", "", "")
	if err == nil {
		t.Fatal("未知 provider 应报错")
	}
	if !errors.Is(err, ErrKnowledge) {
		t.Fatalf("应是知识库错误：%v", err)
	}
}

func TestRegistryBuildProviderNoFactory(t *testing.T) {
	registry := NewRegistry(nil, nil, "")
	_, err := registry.BuildProvider(ProviderSelfhosted, "", "", "")
	if err == nil {
		t.Fatal("无工厂应报错")
	}
	if !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("应是「不可用」：%v", err)
	}
}

// ---------- ResolveForUser ----------

func TestRegistryResolveNoUser(t *testing.T) {
	registry := NewRegistry(nil, nil, "http://x")

	provider, settings, health := registry.ResolveForUser("", "")
	if provider != nil || settings != nil {
		t.Fatal("无用户时不返回实例与设置")
	}
	if health.OK || health.Status != StatusDisabled {
		t.Fatalf("应 disabled：%+v", health)
	}
}

// 两种「没有 provider」的原因给不同文案，
// 用户据此判断是要去选 provider 还是配环境变量。
func TestRegistryResolveNoProvider(t *testing.T) {
	// 情形 1：完全没有设置记录
	registry := NewRegistry(nil, func(string) (*UserKnowledgeSettings, error) {
		return nil, nil
	}, "")

	_, settings, health := registry.ResolveForUser("u1", "")
	if settings != nil {
		t.Fatal("不该有设置")
	}
	if health.Status != StatusDisabled {
		t.Fatalf("应 disabled：%+v", health)
	}
	if !contains(health.Detail, "尚未选择") {
		t.Fatalf("应说明尚未选择：%q", health.Detail)
	}

	// 情形 2：有记录但 provider 为空
	registry = NewRegistry(nil, func(string) (*UserKnowledgeSettings, error) {
		return &UserKnowledgeSettings{UserID: "u1", Provider: ""}, nil
	}, "")

	_, settings, health = registry.ResolveForUser("u1", "")
	if settings == nil {
		t.Fatal("应返回设置")
	}
	if !contains(health.Detail, "provider 为空") {
		t.Fatalf("应说明 provider 为空：%q", health.Detail)
	}
}

func TestRegistryResolveSuccess(t *testing.T) {
	registry := NewRegistry(
		func(name, apiKey, folderID, userFolderID string) (KnowledgeProvider, error) {
			if apiKey != "cloud-key" {
				t.Errorf("key 未传递：%q", apiKey)
			}
			return &stubKnowledgeProvider{
				health: HealthResult{OK: true, Status: StatusReady},
			}, nil
		},
		func(string) (*UserKnowledgeSettings, error) {
			return &UserKnowledgeSettings{
				UserID:      "u1",
				Provider:    ProviderCloud,
				CloudAPIKey: "cloud-key",
			}, nil
		},
		"")

	provider, settings, health := registry.ResolveForUser("u1", "folder")
	if provider == nil || settings == nil {
		t.Fatal("应返回实例与设置")
	}
	if !health.OK || health.Status != StatusReady {
		t.Fatalf("应 ready：%+v", health)
	}
}

// 无设置记录但有内置服务时，用默认 provider 并造一个空设置。
func TestRegistryResolveFallsBackToBuiltin(t *testing.T) {
	registry := NewRegistry(
		func(string, string, string, string) (KnowledgeProvider, error) {
			return &stubKnowledgeProvider{health: HealthResult{OK: true}}, nil
		},
		func(string) (*UserKnowledgeSettings, error) { return nil, nil },
		"http://builtin:8080")

	provider, settings, _ := registry.ResolveForUser("u1", "")
	if provider == nil {
		t.Fatal("应构造出实例")
	}
	if settings == nil {
		t.Fatal("应造出一个空设置")
	}
	if settings.Provider != ProviderSelfhosted {
		t.Fatalf("应退到 selfhosted，实际 %q", settings.Provider)
	}
}

// 构造失败按「不可用」上报而不是抛错：抛错会变成 500，
// 而这是可预期的配置问题。
func TestRegistryResolveBuildFailure(t *testing.T) {
	registry := NewRegistry(
		func(string, string, string, string) (KnowledgeProvider, error) {
			return nil, errors.New("构造失败")
		},
		func(string) (*UserKnowledgeSettings, error) {
			return &UserKnowledgeSettings{UserID: "u1", Provider: ProviderCloud}, nil
		},
		"")

	provider, settings, health := registry.ResolveForUser("u1", "")
	if provider != nil {
		t.Fatal("不该返回实例")
	}
	if settings == nil {
		t.Fatal("设置仍应返回")
	}
	if health.OK || health.Status != StatusError {
		t.Fatalf("应 error：%+v", health)
	}
	if !contains(health.Detail, "构造失败") {
		t.Fatalf("应含原因：%q", health.Detail)
	}
}

// health 约定不抛错，但实现可能违反约定——要兜底而不是 panic 到 HTTP 层。
func TestRegistryResolveHealthPanic(t *testing.T) {
	registry := NewRegistry(
		func(string, string, string, string) (KnowledgeProvider, error) {
			return &stubKnowledgeProvider{panicHere: true}, nil
		},
		func(string) (*UserKnowledgeSettings, error) {
			return &UserKnowledgeSettings{UserID: "u1", Provider: ProviderSelfhosted}, nil
		},
		"")

	provider, _, health := registry.ResolveForUser("u1", "")
	if provider == nil {
		t.Fatal("provider 应仍返回")
	}
	if health.OK || health.Status != StatusError {
		t.Fatalf("应 catch 住 panic：%+v", health)
	}
	if !contains(health.Detail, "健康检查异常") {
		t.Fatalf("应说明异常：%q", health.Detail)
	}
}

func TestRegistryResolveLoaderError(t *testing.T) {
	registry := NewRegistry(nil, func(string) (*UserKnowledgeSettings, error) {
		return nil, errors.New("数据库连接失败")
	}, "http://x")

	_, _, health := registry.ResolveForUser("u1", "")
	if health.OK || health.Status != StatusError {
		t.Fatalf("应 error：%+v", health)
	}
	if !contains(health.Detail, "数据库连接失败") {
		t.Fatalf("应含原因：%q", health.Detail)
	}
}

// ---------- SelfhostedHealth ----------

func TestRegistrySelfhostedHealth(t *testing.T) {
	registry := NewRegistry(
		func(name, _, _, _ string) (KnowledgeProvider, error) {
			if name != ProviderSelfhosted {
				t.Errorf("应构造 selfhosted，实际 %q", name)
			}
			return &stubKnowledgeProvider{health: HealthResult{OK: true, Status: StatusReady}}, nil
		}, nil, "")

	health := registry.SelfhostedHealth()
	if !health.OK || health.Status != StatusReady {
		t.Fatalf("应 ready：%+v", health)
	}
}

func TestRegistrySelfhostedHealthBuildFailure(t *testing.T) {
	registry := NewRegistry(
		func(string, string, string, string) (KnowledgeProvider, error) {
			return nil, errors.New("没配置")
		}, nil, "")

	health := registry.SelfhostedHealth()
	if health.OK || health.Status != StatusError {
		t.Fatalf("应 error：%+v", health)
	}
}

func TestRegistrySelfhostedHealthPanic(t *testing.T) {
	registry := NewRegistry(
		func(string, string, string, string) (KnowledgeProvider, error) {
			return &stubKnowledgeProvider{panicHere: true}, nil
		}, nil, "")

	health := registry.SelfhostedHealth()
	if health.OK || !contains(health.Detail, "健康检查异常") {
		t.Fatalf("应兜底 panic：%+v", health)
	}
}

// ---------- LLM 目标解析 ----------

func TestMatchPreset(t *testing.T) {
	catalog := providers.ProviderCatalog(providers.CatalogSettings{})

	// 按 id 匹配
	preset, bare := MatchPreset("openai/gpt-4o", catalog)
	if preset == nil {
		t.Fatal("应匹配到预设")
	}
	if preset.ID != "openai" {
		t.Fatalf("应匹配 openai，实际 %q", preset.ID)
	}
	if bare != "gpt-4o" {
		t.Fatalf("bare 不对：%q", bare)
	}

	// 按 kind 匹配（anthropic 是 kind 名）
	preset, bare = MatchPreset("anthropic/claude-3", catalog)
	if preset == nil {
		t.Fatal("应匹配到预设")
	}
	if bare != "claude-3" {
		t.Fatalf("bare 不对：%q", bare)
	}
}

// 按前缀匹配：`gpt-` 命中 openai。
func TestMatchPresetByPrefix(t *testing.T) {
	catalog := providers.ProviderCatalog(providers.CatalogSettings{})

	preset, bare := MatchPreset("gpt-4o", catalog)
	if preset == nil {
		t.Fatal("应匹配到预设")
	}
	// 前缀匹配时 bare 是原样
	if bare != "gpt-4o" {
		t.Fatalf("bare 应原样：%q", bare)
	}
}

func TestMatchPresetNoMatch(t *testing.T) {
	catalog := providers.ProviderCatalog(providers.CatalogSettings{})

	preset, bare := MatchPreset("totally-unknown-model-xyz", catalog)
	if preset != nil {
		t.Fatalf("不该匹配：%+v", preset)
	}
	if bare != "totally-unknown-model-xyz" {
		t.Fatalf("没匹配时应原样返回：%q", bare)
	}

	// 空模型名
	preset, bare = MatchPreset("", catalog)
	if preset != nil || bare != "" {
		t.Fatalf("空模型名应返回空：%+v %q", preset, bare)
	}
}

func TestResolveTarget(t *testing.T) {
	catalog := providers.ProviderCatalog(providers.CatalogSettings{})
	settings := providers.CatalogSettings{}

	// 匹配到预设：模型名改写成 kind/bare
	target := ResolveTarget("openai/gpt-4o", catalog, settings)
	if target.Model == "" {
		t.Fatal("模型名不该为空")
	}
	if !contains(target.Model, "/") {
		t.Fatalf("应改写成 kind/bare 形式：%q", target.Model)
	}
	if !contains(target.Model, "gpt-4o") {
		t.Fatalf("应保留 bare 部分：%q", target.Model)
	}
}

func TestResolveTargetNoMatch(t *testing.T) {
	catalog := providers.ProviderCatalog(providers.CatalogSettings{})

	target := ResolveTarget("unknown-model-xyz", catalog, providers.CatalogSettings{})
	if target.Model != "unknown-model-xyz" {
		t.Fatalf("没匹配时应原样返回：%q", target.Model)
	}
	if target.APIKey != "" || target.BaseURL != "" {
		t.Fatalf("没匹配时不该带连接信息：%+v", target)
	}
}

func TestLLMTargetBackend(t *testing.T) {
	// 只放有值的字段：空字符串会被下游当成「显式设为空」
	target := LLMTarget{Model: "m", APIKey: "key"}
	backend := target.Backend()

	if backend["api_key"] != "key" {
		t.Fatalf("应含 api_key：%v", backend)
	}
	if _, ok := backend["base_url"]; ok {
		t.Fatalf("空 base_url 不该出现：%v", backend)
	}

	// 全空时是空 map
	empty := LLMTarget{Model: "m"}
	if len(empty.Backend()) != 0 {
		t.Fatalf("全空时应为空 map：%v", empty.Backend())
	}
}

// contains 是 strings.Contains 的本地包装。
func contains(haystack, needle string) bool {
	if len(needle) == 0 {
		return true
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
