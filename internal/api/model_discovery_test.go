package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
