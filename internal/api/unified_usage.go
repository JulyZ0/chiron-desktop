package api


import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/id"
)

const unifiedUsageStoreTimeout = 5 * time.Second

type unifiedUsage struct {
	Model        string `json:"model"`
	Provider     string `json:"provider"`
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
	CachedTokens int    `json:"cached_tokens"`
}

func unifiedUsageFromResponse(resp map[string]any) (unifiedUsage, bool, bool) {
	if resp == nil {
		return unifiedUsage{}, false, false
	}
	raw, ok := resp["usage"].(map[string]any)
	if !ok {
		meta, _ := resp["metadata"].(map[string]any)
		raw, ok = meta["usage"].(map[string]any)
	}
	missing := boolOf(resp["usage_missing"])
	if !missing {
		if meta, ok := resp["metadata"].(map[string]any); ok {
			missing = boolOf(meta["usage_missing"])
		}
	}
	if !ok {
		return unifiedUsage{}, false, missing
	}
	return unifiedUsage{
		Model:        strings.TrimSpace(stringOf(raw["model"])),
		Provider:     strings.TrimSpace(stringOf(raw["provider"])),
		InputTokens:  intOf(raw["input_tokens"]),
		OutputTokens: intOf(raw["output_tokens"]),
		CachedTokens: intOf(raw["cached_tokens"]),
	}, true, missing
}

func recordUnifiedUsage(
	r *http.Request,
	claims *auth.Claims,
	sessionID, turnID, model string,
	u unifiedUsage,
	hasUsage bool,
	usageMissing bool,
) {
	if claims == nil {
		return
	}
	if !hasUsage && model == "" {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), unifiedUsageStoreTimeout)
	defer cancel()

	model = strings.TrimSpace(model)
	if model == "" {
		model = u.Model
	}
	provider := u.Provider

	var costCents *int
	if u.InputTokens > 0 || u.OutputTokens > 0 {
		costCents = usageCostCents(ctx, model, u.InputTokens, u.OutputTokens, u.CachedTokens)
	}

	RecordUsageEvent(ctx, UsageEvent{
		TenantID:     claims.TenantID,
		UserID:       claims.UserID,
		SessionID:    sessionID,
		TurnID:       turnID,
		Model:        model,
		Provider:     provider,
		InputTokens:  u.InputTokens,
		OutputTokens: u.OutputTokens,
		CachedTokens: u.CachedTokens,
		CostCents:    costCents,
		UsageMissing: usageMissing || !hasUsage,
	})
}

func recordUnifiedUsageFromResponse(
	r *http.Request,
	claims *auth.Claims,
	requestBody map[string]any,
	resp map[string]any,
) {
	if resp == nil {
		return
	}
	usage, hasUsage, usageMissing := unifiedUsageFromResponse(resp)

	sessionID := stringOf(requestBody["session_id"])
	model := ""
	if cfg, ok := requestBody["llm_config"].(map[string]any); ok {
		model = stringOf(cfg["model"])
	}
	turnID := stringOf(resp["task_id"])
	if turnID == "" {
		turnID = stringOf(resp["trace_id"])
	}
	if turnID == "" {
		turnID = "unified_" + id.NextID()
	}

	if !hasUsage {
		slog.Debug("unified usage: engine reported no usage; recording call with zero tokens",
			"session", sessionID, "turn", turnID, "model", model, "usage_missing", usageMissing)
	}
	recordUnifiedUsage(r, claims, sessionID, turnID, model, usage, hasUsage, usageMissing)
}
