package api

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

// 纯路径收敛：会话 id 只能落在单层目录里，且不能是 "." / ".." 之类的段。
func TestSafePathSegment(t *testing.T) {
	cases := map[string]string{
		"49b980b7-60ae-42aa-8fa6-dc208bf6956f": "49b980b7-60ae-42aa-8fa6-dc208bf6956f",
		"../../../etc/passwd":                  "etcpasswd",
		"..":                                   "",
		".":                                    "",
		"a/../b":                               "ab",
		"UPPER Case":                           "uppercase",
		"café-1":                               "caf-1",
	}
	for input, want := range cases {
		if got := safePathSegment(input); got != want {
			t.Fatalf("safePathSegment(%q) = %q, want %q", input, got, want)
		}
	}
}

// 没有项目的对话必须有一个可用的工作目录（否则本地循环直接放弃这一轮）。
func TestSessionWorkspaceRootCreatesPerSessionDir(t *testing.T) {
	base := t.TempDir()
	h := &SubmitHandler{agentCfg: &config.Config{StorageRoot: base}}

	root := h.sessionWorkspaceRoot("abc-123")
	if root == "" {
		t.Fatal("sessionWorkspaceRoot returned empty")
	}
	if !strings.HasPrefix(root, filepath.Join(base, "workspaces")) {
		t.Fatalf("root = %q, want under %q", root, filepath.Join(base, "workspaces"))
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		t.Fatalf("workspace not created: %v", err)
	}
	// 不同会话不共用目录。
	if other := h.sessionWorkspaceRoot("def-456"); other == root {
		t.Fatal("different sessions must not share a workspace")
	}
	// 空会话 id 不产生目录。
	if got := h.sessionWorkspaceRoot("   "); got != "" {
		t.Fatalf("blank session id should yield empty root, got %q", got)
	}
}

// 真库验收：后台配的 key 必须能被编排器看到，并且真的能跑通一轮对话。
//
// 只有设了 CHIRON_TEST_PG_DSN + CHIRON_TEST_APP_SECRET 才跑（默认跳过）——
// 它连的是"用户自己的库"，不是配置为空也能通过的假数据。
func TestLocalOrchestratorLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("CHIRON_TEST_PG_DSN"))
	secret := strings.TrimSpace(os.Getenv("CHIRON_TEST_APP_SECRET"))
	if dsn == "" || secret == "" {
		t.Skip("未设置 CHIRON_TEST_PG_DSN / CHIRON_TEST_APP_SECRET，跳过真库测试")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := db.ConnectPostgres(ctx, dsn, 2, 1); err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	defer db.ClosePostgres()
	resetLocalOrchestratorCache()

	orchestrator, err := localOrchestrator(ctx, secret)
	if err != nil {
		t.Fatalf("localOrchestrator: %v（后台服务商管理中是否已配 key？）", err)
	}
	if orchestrator == nil || orchestrator.Selector == nil {
		t.Fatal("orchestrator / selector should be built")
	}
	providers := make([]string, 0, len(orchestrator.Selector.Providers))
	for name := range orchestrator.Selector.Providers {
		providers = append(providers, name)
	}
	if len(providers) == 0 {
		t.Fatal("no provider in orchestrator")
	}
	t.Logf("providers = %v", providers)

	model := firstEnabledModelName(ctx)
	if model == "" {
		t.Skip("llm_models 里没有启用中的模型（先去模型配置里启用一个）")
	}
	t.Logf("default title model = %s", model)

	// 配置指纹缓存：同一份配置不应每轮重建。
	second, err := localOrchestrator(ctx, secret)
	if err != nil {
		t.Fatalf("localOrchestrator (second call): %v", err)
	}
	if second != orchestrator {
		t.Fatal("same configuration should reuse the cached orchestrator")
	}
}

// 真上游对话验收：设 CHIRON_TEST_LIVE_CHAT=1 才跑。
//
// 单独一个开关的原因：编排器能装配（上面那条）与"上游真的愿意为这把 key 推理"
// 是两件事——后者取决于账号订阅与额度，不该让结构回归测试跟着红。
func TestLocalOrchestratorLiveChat(t *testing.T) {
	if strings.TrimSpace(os.Getenv("CHIRON_TEST_LIVE_CHAT")) != "1" {
		t.Skip("未设置 CHIRON_TEST_LIVE_CHAT=1，跳过真实推理测试")
	}
	dsn := strings.TrimSpace(os.Getenv("CHIRON_TEST_PG_DSN"))
	secret := strings.TrimSpace(os.Getenv("CHIRON_TEST_APP_SECRET"))
	if dsn == "" || secret == "" {
		t.Skip("未设置 CHIRON_TEST_PG_DSN / CHIRON_TEST_APP_SECRET，跳过真上游测试")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := db.ConnectPostgres(ctx, dsn, 2, 1); err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	defer db.ClosePostgres()
	resetLocalOrchestratorCache()

	orchestrator, err := localOrchestrator(ctx, secret)
	if err != nil {
		t.Fatalf("localOrchestrator: %v", err)
	}
	model := firstEnabledModelName(ctx)
	if model == "" {
		t.Skip("没有启用中的模型")
	}

	resp := orchestrator.Chat(ctx, gateway.ChatRequest{
		Model:        model,
		MaxTokens:    32,
		ProviderHint: "opencode-go",
		Messages:     []any{map[string]any{"role": "user", "content": "只回两个字：收到"}},
	})
	t.Logf("model=%s provider=%s finish=%s content=%q message=%q error_code=%q tokens=%d/%d",
		model, resp.Provider, resp.FinishReason, resp.Content, resp.Message, resp.ErrorCode,
		resp.InputTokens, resp.OutputTokens)
	if resp.ErrorCode != "" || strings.TrimSpace(resp.Content) == "" {
		t.Fatalf("upstream chat failed: error_code=%q message=%q", resp.ErrorCode, resp.Message)
	}
}
