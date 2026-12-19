package llm

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

// 后台「服务商管理」配的 key 必须能独立撑起编排器。
//
// 历史 bug：BuildFromEnv 只认环境变量，桌面版的 key 全在库里 → 编排器永远
// 是「无 provider」，本地代理循环建不起来，对话只能退回已删除的 Python 引擎。
func TestBuildFromEnvUsesKeysetSeeds(t *testing.T) {
	built, err := BuildFromEnv(EnvBuildOptions{
		LookupEnv: func(string) string { return "" },
		AppSecret: "test-secret",
		KeysetSeeds: map[string][]string{
			"opencode-go": {"oc_sk_from_db"},
		},
	})
	if err != nil {
		t.Fatalf("BuildFromEnv: %v", err)
	}
	if len(built.Providers) != 1 || built.Providers[0] != "opencode-go" {
		t.Fatalf("providers = %v, want [opencode-go]", built.Providers)
	}
	if built.Orchestrator == nil || built.Orchestrator.Keys == nil {
		t.Fatal("orchestrator / keyring should be built")
	}
	keys := built.Orchestrator.Keys.ActiveKeys("opencode-go")
	if len(keys) != 1 || keys[0].Key != "oc_sk_from_db" {
		t.Fatalf("keyring keys = %+v, want the keyset seed", keys)
	}
}

// 环境变量优先：运维临时覆盖不该被库里的配置顶掉。
func TestBuildFromEnvEnvSeedWinsOverKeyset(t *testing.T) {
	built, err := BuildFromEnv(EnvBuildOptions{
		LookupEnv: func(name string) string {
			if name == "OPENCODE_GO_API_KEY" {
				return "env-key"
			}
			return ""
		},
		KeysetSeeds: map[string][]string{"opencode-go": {"db-key"}},
	})
	if err != nil {
		t.Fatalf("BuildFromEnv: %v", err)
	}
	keys := built.Orchestrator.Keys.ActiveKeys("opencode-go")
	if len(keys) != 1 || keys[0].Key != "env-key" {
		t.Fatalf("keys = %+v, want env seed to win", keys)
	}
}

// 后台配的 base_url 必须真的用在请求上（自定义 / 自建网关只有这个端点）。
func TestBuildFromEnvAppliesKeysetBaseURL(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]any{"role": "assistant", "content": "pong"},
			}},
			"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 1},
		})
	}))
	defer srv.Close()

	built, err := BuildFromEnv(EnvBuildOptions{
		LookupEnv:       func(string) string { return "" },
		KeysetSeeds:     map[string][]string{"custom": {"sk-custom"}},
		KeysetOverrides: map[string]string{"custom": srv.URL + "/v1"},
	})
	if err != nil {
		t.Fatalf("BuildFromEnv: %v", err)
	}
	if _, ok := built.Orchestrator.Selector.Providers["custom"]; !ok {
		t.Fatalf("custom provider missing: %v", built.Providers)
	}
	resp := built.Orchestrator.Chat(t.Context(), gateway.ChatRequest{
		Model:        "custom-model",
		MaxTokens:    8,
		ProviderHint: "custom",
		Messages:     []any{map[string]any{"role": "user", "content": "ping"}},
	})
	if resp.ErrorCode != "" {
		t.Fatalf("chat error: %s / %s", resp.ErrorCode, resp.Message)
	}
	if gotPath != "/v1/chat/completions" {
		t.Fatalf("request path = %q, want /v1/chat/completions（base_url 覆盖没生效）", gotPath)
	}
}

// 一个 provider 都配不出来时必须是明确的错误，而不是空编排器。
func TestBuildFromEnvNoProviderError(t *testing.T) {
	if _, err := BuildFromEnv(EnvBuildOptions{LookupEnv: func(string) string { return "" }}); err == nil {
		t.Fatal("want error when nothing is configured")
	}
}
