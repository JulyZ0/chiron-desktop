package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/model"
	"github.com/JulyZ0/chiron-desktop/internal/session"
)

const (
	sessionRuntimeTTL = 24 * time.Hour
	sessionMetricsTTL = 24 * time.Hour

	fallbackMode      = "normal"
	fallbackToolsMode = "yolo"
	fallbackModel     = "deepseek-chat"
)

var validAgentModes = map[string]bool{"normal": true, "code": true}

type SessionRuntimeHandler struct {
	rdb        db.RedisClient
	sessionMgr *session.Manager
}

func NewSessionRuntimeHandler(rdb db.RedisClient, sessionMgr *session.Manager) *SessionRuntimeHandler {
	return &SessionRuntimeHandler{rdb: rdb, sessionMgr: sessionMgr}
}

type resolvedValue struct {
	Value  string `json:"value"`
	Source string `json:"source"`
}

type runtimeView struct {
	Model           string         `json:"model,omitempty"`
	Provider        string         `json:"provider,omitempty"`
	Compaction      map[string]any `json:"compaction,omitempty"`
	Context         map[string]any `json:"context,omitempty"`
	PlanPhase       string         `json:"plan_phase,omitempty"`
	ContextSnapshot map[string]any `json:"context_snapshot,omitempty"`
	UpdatedAt       string         `json:"updated_at,omitempty"`
	UpdatedBy       string         `json:"updated_by,omitempty"`
}

func sessionRuntimeKey(tenant, sessionID string) string {
	return db.RedisKey(fmt.Sprintf("session:runtime:%s:%s", tenant, sessionID))
}

func sessionMetricsKey(tenant, sessionID string) string {
	return db.RedisKey(fmt.Sprintf("session:metrics:%s:%s", tenant, sessionID))
}

func (h *SessionRuntimeHandler) GetRuntime(w http.ResponseWriter, r *http.Request) {
	claims, tenant, sessionID, ok := h.authorize(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	state := h.loadRuntime(ctx, tenant, sessionID)
	defaults := h.loadDefaults(ctx, tenant, claims.UserID)
	resolved := h.resolveAgentConfig(claims.UserID, state, defaults, nil)

	OK(w, map[string]any{
		"runtime":  state,
		"defaults": defaults,
		"resolved": map[string]resolvedValue{
			"model":    resolved.model,
			"provider": resolved.provider,
		},
	})
}

func (h *SessionRuntimeHandler) PutRuntime(w http.ResponseWriter, r *http.Request) {
	claims, tenant, sessionID, ok := h.authorize(w, r)
	if !ok {
		return
	}
	var patch map[string]json.RawMessage
	if err := DecodeJSON(w, r, &patch); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if raw, ok := patch["context"]; ok && len(raw) > 0 && string(raw) != "null" {
		var payload map[string]any
		if json.Unmarshal(raw, &payload) != nil {
			BadRequest(w, "invalid context: must be an object")
			return
		}
	}
	if raw, ok := patch["context_snapshot"]; ok && len(raw) > 0 && string(raw) != "null" {
		var payload map[string]any
		if json.Unmarshal(raw, &payload) != nil {
			BadRequest(w, "invalid context_snapshot: must be an object")
			return
		}
	}
	if raw, ok := patch["plan_phase"]; ok && len(raw) > 0 && string(raw) != "null" {
		var v string
		if json.Unmarshal(raw, &v) != nil {
			BadRequest(w, "invalid plan_phase: must be a string")
			return
		}
		if _, valid := normalizePlanPhase(strings.TrimSpace(v)); !valid {
			BadRequest(w, "invalid plan_phase")
			return
		}
	}

	ctx := r.Context()
	state := h.loadRuntime(ctx, tenant, sessionID)
	applyRuntimePatch(state, patch, claims.UserID)
	if err := h.saveRuntime(ctx, tenant, sessionID, state); err != nil {
		slog.Error("save session runtime failed", "session", sessionID, "error", err)
		InternalError(w, "failed to save session runtime")
		return
	}
	defaults := h.loadDefaults(ctx, tenant, claims.UserID)
	resolved := h.resolveAgentConfig(claims.UserID, state, defaults, nil)
	OK(w, map[string]any{
		"runtime": state,
		"resolved": map[string]resolvedValue{
			"model": resolved.model, "provider": resolved.provider,
		},
	})
}

func (h *SessionRuntimeHandler) GetMetrics(w http.ResponseWriter, r *http.Request) {
	_, tenant, sessionID, ok := h.authorize(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if turns, source := h.metricsFromRedis(ctx, tenant, sessionID); len(turns) > 0 {
		OK(w, aggregateMetrics(turns, source))
		return
	}
	OK(w, h.metricsFromDB(ctx, sessionID))
}

func (h *SessionRuntimeHandler) authorize(w http.ResponseWriter, r *http.Request) (*auth.Claims, string, string, bool) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return nil, "", "", false
	}
	sessionID := strings.TrimSpace(r.PathValue("session_id"))
	if sessionID == "" {
		BadRequest(w, "session_id is required")
		return nil, "", "", false
	}
	if h.sessionMgr != nil {
		s, err := h.sessionMgr.GetSession(r.Context(), sessionID)
		if status, msg := sessionOwnershipVerdict(s, err, claims.UserID); status != 0 {
			if status == http.StatusServiceUnavailable {
				slog.Error("session ownership check failed; refusing to serve runtime state",
					"session_id", sessionID, "user_id", claims.UserID, "error", err)
			}
			JSON(w, status, APIResponse{Success: false, Error: msg})
			return nil, "", "", false
		}
	}
	tenant := claims.TenantID
	if tenant == 0 {
		tenant = parseTenantID(claims.UserID)
	}
	return claims, tenantStr(tenant), sessionID, true
}

func sessionOwnershipVerdict(s *model.Session, err error, userID string) (int, string) {
	const (
		allow        = 0
		forbiddenMsg = "session does not belong to the current user"
		unverifiable = "session ownership cannot be verified, please retry"
	)
	if err == nil && s != nil {
		if s.UserID == userID {
			return allow, ""
		}
		return http.StatusForbidden, forbiddenMsg
	}
	if errors.Is(err, session.ErrSessionNotFound) {
		return allow, ""
	}
	return http.StatusServiceUnavailable, unverifiable
}

func (h *SessionRuntimeHandler) loadRuntime(ctx context.Context, tenant, sessionID string) *runtimeView {
	view := &runtimeView{Context: map[string]any{}}
	if db.GlobalDBManager != nil {
		if row, err := db.GlobalDBManager.FetchOne(ctx,
			`SELECT COALESCE(runtime, '{}'::jsonb) AS runtime FROM unified_sessions WHERE id = $1`, sessionID); err == nil && row != nil {
			if raw := stringOf(row["runtime"]); raw != "" && raw != "{}" {
				_ = json.Unmarshal([]byte(raw), view)
			}
		}
	}
	if view.Context == nil {
		view.Context = map[string]any{}
	}
	if h.rdb != nil {
		if pairs, err := h.hashAll(ctx, sessionRuntimeKey(tenant, sessionID)); err == nil {
			mergeRuntime(view, pairs)
		}
	}
	return view
}

func (h *SessionRuntimeHandler) saveRuntime(ctx context.Context, tenant, sessionID string, state *runtimeView) error {
	payload, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if db.GlobalDBManager != nil {
		if _, err := db.GlobalDBManager.Exec(ctx,
			`UPDATE unified_sessions SET runtime = $1::jsonb WHERE id = $2`, string(payload), sessionID); err != nil {
			return err
		}
	}
	if h.rdb != nil {
		key := sessionRuntimeKey(tenant, sessionID)
		args := []any{"HSET", key}
		for _, pair := range [][2]string{
			{"model", state.Model}, {"provider", state.Provider},
			{"plan_phase", state.PlanPhase},
			{"updated_at", state.UpdatedAt}, {"updated_by", state.UpdatedBy},
		} {
			args = append(args, pair[0], pair[1])
		}
		if state.Compaction != nil {
			if raw, err := json.Marshal(state.Compaction); err == nil {
				args = append(args, "compaction", string(raw))
			}
		}
		if state.Context != nil {
			if raw, err := json.Marshal(state.Context); err == nil {
				args = append(args, "context", string(raw))
			}
		}
		if state.ContextSnapshot != nil {
			if raw, err := json.Marshal(state.ContextSnapshot); err == nil {
				args = append(args, "context_snapshot", string(raw))
			}
		}
		if err := h.rdb.Do(ctx, args...).Err(); err != nil {
			slog.Warn("session runtime redis write failed (db 已写)", "session", sessionID, "error", err)
		}
		_ = h.rdb.Expire(ctx, key, sessionRuntimeTTL).Err()
	}
	return nil
}

func (h *SessionRuntimeHandler) loadDefaults(ctx context.Context, tenant, userID string) map[string]string {
	out := map[string]string{}
	if db.GlobalDBManager != nil {
		if row, err := db.GlobalDBManager.FetchOne(ctx,
			`SELECT COALESCE(settings, '{}'::json) AS settings FROM users WHERE id = $1`, userID); err == nil && row != nil {
			var settings map[string]any
			if json.Unmarshal([]byte(stringOf(row["settings"])), &settings) == nil {
				for _, key := range []string{"default_mode", "default_tools_mode", "default_model"} {
					if v, ok := settings[key].(string); ok && v != "" {
						out[key] = v
					}
				}
			}
		}
		if rows, err := db.GlobalDBManager.FetchAll(ctx,
			`SELECT key, value::text FROM system_settings WHERE category = 'agent'`); err == nil {
			for _, row := range rows {
				key := stringOf(row["key"])
				if _, set := out[key]; set {
					continue
				}
				if v := strings.Trim(stringOf(row["value"]), `"`); v != "" && v != "null" {
					out[key] = v
				}
			}
		}
	}
	return out
}

type agentConfig struct {
	mode      resolvedValue
	toolsMode resolvedValue
	model     resolvedValue
	provider  resolvedValue
	planPhase string
}

func (h *SessionRuntimeHandler) resolveAgentConfig(userID string, state *runtimeView, defaults map[string]string, explicit map[string]string) agentConfig {
	pick := func(key, runtime, userKey, fallback string) resolvedValue {
		if v := explicit[key]; v != "" {
			return resolvedValue{v, "request"}
		}
		if runtime != "" {
			return resolvedValue{runtime, "session"}
		}
		if v := defaults[userKey]; v != "" {
			return resolvedValue{v, "default"}
		}
		return resolvedValue{fallback, "system"}
	}
	cfg := agentConfig{
		mode:      pick("mode", "", "default_mode", fallbackMode),
		toolsMode: pick("tools_mode", "", "default_tools_mode", fallbackToolsMode),
		model:     pick("model", state.Model, "default_model", fallbackModel),
		provider:  pick("provider", state.Provider, "", ""),
	}
	if cfg.provider.Value == "" {
		cfg.provider.Source = "auto"
	}
	if state != nil {
		cfg.planPhase = state.PlanPhase
	}
	return cfg
}

func ResolveSessionAgentConfig(
	ctx context.Context, rdb db.RedisClient, tenantID, userID, sessionID string, explicit map[string]string,
) agentConfig {
	h := &SessionRuntimeHandler{rdb: rdb}
	state := h.loadRuntime(ctx, tenantID, sessionID)
	defaults := h.loadDefaults(ctx, tenantID, userID)
	return h.resolveAgentConfig(userID, state, defaults, explicit)
}

func applyResolvedLLMConfig(ctx context.Context, llmConfig map[string]interface{}, cfg agentConfig) {
	if llmConfig == nil {
		return
	}
	llmConfig["mode"] = cfg.mode.Value
	llmConfig["tools_mode"] = cfg.toolsMode.Value
	if cfg.planPhase != "" {
		llmConfig["plan_phase"] = cfg.planPhase
	}
	llmConfig["model"] = cfg.model.Value
	applyCostDefaults(ctx, llmConfig, cfg.model.Value)
	if cfg.provider.Value != "" {
		llmConfig["provider"] = cfg.provider.Value
	}
}

func InjectSessionRuntime(w http.ResponseWriter, r *http.Request, body map[string]interface{}) bool {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		return true
	}
	sessionID, _ := body["session_id"].(string)
	if sessionID == "" {
		sessionID, _ = body["sessionId"].(string)
	}
	if sessionID == "" {
		return true
	}
	if loc, ok := projectLocatorForSession(r.Context(), sessionID); ok {
		root, hasRoot := projectRootFromLocator(claims, loc, ok)
		if hasRoot {
			if loc.Provider == smProviderClient {
				mirror, err := ensureProjectMirror(r.Context(), smTenant(claims), claims.UserID, loc)
				if err != nil {
					JSONWithCode(w, http.StatusServiceUnavailable, "project_mirror_unavailable", nil, err.Error())
					return false
				}
				root = mirror
			}
			ctxMap, _ := body["context"].(map[string]interface{})
			if ctxMap == nil {
				ctxMap = map[string]interface{}{}
			}
			ctxMap["root_path"] = root
			ctxMap["project_locator"] = map[string]interface{}{
				"id":        loc.ID,
				"provider":  loc.Provider,
				"device_id": loc.DeviceID,
				"root":      root,
				"root_key":  loc.RootKey,
			}
			body["context"] = ctxMap
		}
	}
	tenant := claims.TenantID
	if tenant == 0 {
		tenant = parseTenantID(claims.UserID)
	}
	llmConfig, _ := body["llm_config"].(map[string]interface{})
	if llmConfig == nil {
		llmConfig = map[string]interface{}{}
	}
	explicit := map[string]string{}
	for _, key := range []string{"mode", "model"} {
		if v, ok := llmConfig[key].(string); ok && v != "" {
			explicit[key] = v
		}
	}
	if v, ok := llmConfig["tools_mode"].(string); ok && v != "" {
		explicit["tools_mode"] = normalizeToolsMode(v)
	}
	cfg := ResolveSessionAgentConfig(r.Context(), db.Redis, tenantStr(tenant), claims.UserID, sessionID, explicit)
	applyResolvedLLMConfig(r.Context(), llmConfig, cfg)
	applyPlanEpoch(r.Context(), db.Redis, llmConfig, sessionID)
	body["llm_config"] = llmConfig

	if text, ok := body["message"].(string); ok && text != "" {
		body["message"] = expandFileRefs(r.Context(), sessionID, text)
	} else if text, ok := body["user_input"].(string); ok && text != "" {
		body["user_input"] = expandFileRefs(r.Context(), sessionID, text)
	}
	return true
}

func applyRuntimePatch(state *runtimeView, patch map[string]json.RawMessage, userID string) {
	assign := func(raw json.RawMessage, dst *string) {
		if len(raw) == 0 || string(raw) == "null" {
			*dst = ""
			return
		}
		var v string
		if json.Unmarshal(raw, &v) == nil {
			*dst = strings.TrimSpace(v)
		}
	}
	if raw, ok := patch["model"]; ok {
		assign(raw, &state.Model)
	}
	if raw, ok := patch["provider"]; ok {
		assign(raw, &state.Provider)
	}
	if raw, ok := patch["plan_phase"]; ok {
		assign(raw, &state.PlanPhase)
	}
	if raw, ok := patch["compaction"]; ok {
		if len(raw) == 0 || string(raw) == "null" {
			state.Compaction = nil
		} else {
			var m map[string]any
			if json.Unmarshal(raw, &m) == nil {
				state.Compaction = m
			}
		}
	}
	if raw, ok := patch["context"]; ok {
		if len(raw) == 0 || string(raw) == "null" {
			state.Context = map[string]any{}
		} else {
			var m map[string]any
			if json.Unmarshal(raw, &m) == nil {
				state.Context = m
			}
		}
	}
	if raw, ok := patch["context_snapshot"]; ok {
		if len(raw) == 0 || string(raw) == "null" {
			state.ContextSnapshot = nil
		} else {
			var m map[string]any
			if json.Unmarshal(raw, &m) == nil {
				state.ContextSnapshot = m
			}
		}
	}
	state.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	state.UpdatedBy = userID
}

func mergeRuntime(view *runtimeView, pairs map[string]string) {
	for field, value := range pairs {
		switch field {
		case "model":
			if value != "" {
				view.Model = value
			}
		case "provider":
			if value != "" {
				view.Provider = value
			}
		case "plan_phase":
			view.PlanPhase = value
		case "compaction":
			var m map[string]any
			if json.Unmarshal([]byte(value), &m) == nil {
				view.Compaction = m
			}
		case "context":
			var m map[string]any
			if json.Unmarshal([]byte(value), &m) == nil {
				view.Context = m
			}
		case "context_snapshot":
			var m map[string]any
			if json.Unmarshal([]byte(value), &m) == nil {
				view.ContextSnapshot = m
			}
		case "updated_at":
			view.UpdatedAt = value
		case "updated_by":
			view.UpdatedBy = value
		}
	}
}

func (h *SessionRuntimeHandler) hashAll(ctx context.Context, key string) (map[string]string, error) {
	return db.HashAll(ctx, h.rdb, key)
}

func (h *SessionRuntimeHandler) metricsFromRedis(ctx context.Context, tenant, sessionID string) ([]map[string]any, string) {
	if h.rdb == nil {
		return nil, ""
	}
	pairs, err := h.hashAll(ctx, sessionMetricsKey(tenant, sessionID))
	if err != nil || len(pairs) == 0 {
		return nil, ""
	}
	turns := make([]map[string]any, 0, len(pairs))
	for _, raw := range pairs {
		var item map[string]any
		if json.Unmarshal([]byte(raw), &item) == nil {
			turns = append(turns, item)
		}
	}
	return turns, "redis"
}

func (h *SessionRuntimeHandler) metricsFromDB(ctx context.Context, sessionID string) map[string]any {
	out := map[string]any{"source": "db", "totals": map[string]any{}, "turns": []any{}}
	if db.GlobalDBManager == nil {
		return out
	}
	row, err := db.GlobalDBManager.FetchOne(ctx, `
		SELECT count(*)                                                  AS turns,
		       COALESCE(SUM(input_tokens), 0)::bigint                     AS input_tokens,
		       COALESCE(SUM(output_tokens), 0)::bigint                    AS output_tokens,
		       COALESCE(SUM(cached_tokens), 0)::bigint                    AS cached_tokens,
		       COALESCE(SUM(CASE WHEN cache_hit THEN 1 ELSE 0 END), 0)::bigint AS cache_hits
		  FROM turns WHERE session_id = $1`, sessionID)
	if err != nil || row == nil {
		return out
	}
	item, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT COALESCE(SUM(cost_cents), 0)::bigint AS cost_cents FROM usage_events WHERE session_id = $1`, sessionID)
	cost := 0
	if err == nil && item != nil {
		cost = intOf(item["cost_cents"])
	}
	totals := map[string]any{
		"turns":         intOf(row["turns"]),
		"input_tokens":  intOf(row["input_tokens"]),
		"output_tokens": intOf(row["output_tokens"]),
		"cached_tokens": intOf(row["cached_tokens"]),
		"cache_hits":    intOf(row["cache_hits"]),
		"cost_cents":    cost,
	}
	if in := intOf(row["input_tokens"]); in > 0 {
		totals["cache_hit_rate"] = float64(intOf(row["cached_tokens"])) / float64(in)
	}
	if rows, err := db.GlobalDBManager.FetchAll(ctx, `
		SELECT id, input_tokens, output_tokens, cached_tokens, cache_hit, status, created_at,
		       COALESCE(model, '') AS model
		  FROM turns WHERE session_id = $1 ORDER BY created_at DESC LIMIT 50`, sessionID); err == nil {
		list := make([]map[string]any, 0, len(rows))
		for _, r := range rows {
			list = append(list, map[string]any{
				"turn_id":       stringOf(r["id"]),
				"input_tokens":  intOf(r["input_tokens"]),
				"output_tokens": intOf(r["output_tokens"]),
				"cached_tokens": intOf(r["cached_tokens"]),
				"cache_hit":     r["cache_hit"] == true,
				"model":         stringOf(r["model"]),
				"status":        stringOf(r["status"]),
				"created_at":    stringOf(r["created_at"]),
			})
		}
		out["turns"] = list
	}
	out["totals"] = totals
	return out
}

func aggregateMetrics(turns []map[string]any, source string) map[string]any {
	var in, out, cached, hits, cost int
	durations := make([]float64, 0, len(turns))
	tps := make([]float64, 0, len(turns))
	for _, t := range turns {
		in += intOf(t["input_tokens"])
		out += intOf(t["output_tokens"])
		cached += intOf(t["cached_tokens"])
		if t["cache_hit"] == true {
			hits++
		}
		cost += intOf(t["cost_cents"])
		if ms := float64(intOf(t["duration_ms"])); ms > 0 {
			durations = append(durations, ms)
			if tokens := intOf(t["output_tokens"]); tokens > 0 {
				tps = append(tps, float64(tokens)/(ms/1000.0))
			}
		}
	}
	totals := map[string]any{
		"turns": len(turns), "input_tokens": in, "output_tokens": out,
		"cached_tokens": cached, "cache_hits": hits, "cost_cents": cost,
	}
	if in > 0 {
		totals["cache_hit_rate"] = float64(cached) / float64(in)
	}
	result := map[string]any{"source": source, "totals": totals, "turns": turns}
	if len(durations) > 0 {
		result["throughput"] = map[string]any{
			"ttft_ms_p50":    percentile(durations, 0.5),
			"output_tps_p50": percentile(tps, 0.5),
			"output_tps_p95": percentile(tps, 0.95),
			"sample_turns":   len(tps),
		}
	}
	return result
}

func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j] < sorted[j-1]; j-- {
			sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
		}
	}
	idx := int(float64(len(sorted)-1) * p)
	return sorted[idx]
}
