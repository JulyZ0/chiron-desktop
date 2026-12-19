package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/settings"
)

// 模型发现必须把库里的密文 key 解开再发给上游。
// 历史 bug：H20 起 Redis keyset 存密文，发现流程把密文当 Bearer token，
// /models 稳定 401，表现就是"一个模型都发现不了"。
func TestDecryptProviderKey(t *testing.T) {
	const appSecret = "model-discovery-test-secret"
	store := settings.New(nil, appSecret)
	cipher, err := store.EncryptString("sk-live-key")
	if err != nil {
		t.Fatalf("EncryptString: %v", err)
	}

	got, err := decryptProviderKey(store, cipher)
	if err != nil {
		t.Fatalf("decryptProviderKey(cipher): %v", err)
	}
	if got != "sk-live-key" {
		t.Fatalf("decrypted key = %q, want %q", got, "sk-live-key")
	}

	// 历史明文数据原样返回，避免迁移期误伤。
	got, err = decryptProviderKey(store, "sk-plain")
	if err != nil || got != "sk-plain" {
		t.Fatalf("plaintext key = %q, err = %v; want %q, nil", got, err, "sk-plain")
	}

	// 换了 APP_SECRET 必须报错而不是把密文当 key 发出去。
	if _, err := decryptProviderKey(settings.New(nil, "another-secret"), cipher); err == nil {
		t.Fatal("decrypt with wrong app secret must fail")
	}
}

func TestFetchProviderModelsSendsDecryptedKey(t *testing.T) {
	var authHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "gpt-test", "context_length": 8192},
				{"id": "gpt-test"}, // 重复项应被去重
			},
		})
	}))
	defer srv.Close()

	models, err := fetchProviderModels(context.Background(), srv.URL, "sk-live-key")
	if err != nil {
		t.Fatalf("fetchProviderModels: %v", err)
	}
	if authHeader != "Bearer sk-live-key" {
		t.Fatalf("Authorization = %q, want %q", authHeader, "Bearer sk-live-key")
	}
	if len(models) != 1 || models[0].ID != "gpt-test" || models[0].Window != 8192 {
		t.Fatalf("models = %+v, want one gpt-test with 8192 window", models)
	}
}

// 有些网关的 /models 只认 x-api-key（OpenCode Zen/Go 就是这样）：
// 带 Authorization: Bearer 稳定 401，两个头都带也是 401。
// 历史 bug：发现流程只会发 Bearer，于是"有效 key 也发现不了任何模型"。
func TestFetchProviderModelsFallsBackToAPIKeyHeader(t *testing.T) {
	const key = "oc_sk_test"
	var bearerHits, apiKeyHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "" {
			bearerHits++
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"type":"authentication_error","message":"Invalid credential"}}`))
			return
		}
		if r.Header.Get("x-api-key") != key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		apiKeyHits++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object": "list",
			"data": []map[string]any{
				{"id": "glm-5.3", "limit": map[string]any{"context": 1000000, "output": 384000}},
				{"id": "deepseek-v4-pro", "limit": map[string]any{"context": 1000000}},
			},
		})
	}))
	defer srv.Close()

	models, err := fetchProviderModels(context.Background(), srv.URL, key)
	if err != nil {
		t.Fatalf("fetchProviderModels: %v", err)
	}
	if bearerHits != 1 || apiKeyHits != 1 {
		t.Fatalf("bearer hits = %d, x-api-key hits = %d; want 1 and 1", bearerHits, apiKeyHits)
	}
	if len(models) != 2 || models[0].ID != "glm-5.3" || models[0].Window != 1000000 {
		t.Fatalf("models = %+v, want glm-5.3 with 1000000 window", models)
	}
}

// 非鉴权失败（404/500）不该触发换头重试：多打一次上游没有意义。
func TestFetchProviderModelsNoRetryOnServerError(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	if _, err := fetchProviderModels(context.Background(), srv.URL, "sk-x"); err == nil {
		t.Fatal("want error on HTTP 500")
	}
	if hits != 1 {
		t.Fatalf("upstream hits = %d, want 1 (no auth retry on 500)", hits)
	}
}

// 真上游验收：鉴权头是逐家网关的行为，只有真接口能确认。
// 设 CHIRON_TEST_MODELS_BASE + CHIRON_TEST_MODELS_KEY 才会跑（默认跳过）。
func TestFetchProviderModelsLive(t *testing.T) {
	base := strings.TrimSpace(os.Getenv("CHIRON_TEST_MODELS_BASE"))
	key := strings.TrimSpace(os.Getenv("CHIRON_TEST_MODELS_KEY"))
	if base == "" || key == "" {
		t.Skip("未设置 CHIRON_TEST_MODELS_BASE / CHIRON_TEST_MODELS_KEY，跳过真上游测试")
	}
	models, err := fetchProviderModels(context.Background(), base, key)
	if err != nil {
		t.Fatalf("fetchProviderModels(%s): %v", base, err)
	}
	if len(models) == 0 {
		t.Fatalf("%s 返回 0 个模型", base)
	}
	reported := 0
	for _, m := range models {
		if m.Window > 0 {
			reported++
		}
	}
	t.Logf("%s: %d 个模型，其中 %d 个带上下文窗口（首个 %s/%d）", base, len(models), reported, models[0].ID, models[0].Window)
}
