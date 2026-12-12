package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

const (
	subagentListLimit    = 200
	subagentEventsLimit  = 200
	subagentContentChars = 8000
)

type SubagentHandler struct {
	rdb    db.RedisClient
	engine *engine.UpstreamClient
	store  subagentStore
}

type subagentStore interface {
	FetchOne(ctx context.Context, sql string, args ...interface{}) (map[string]interface{}, error)
	FetchAll(ctx context.Context, sql string, args ...interface{}) ([]map[string]interface{}, error)
	Execute(ctx context.Context, sql string, args ...interface{}) (int64, error)
}

func NewSubagentHandler(rdb db.RedisClient, pc *engine.UpstreamClient) *SubagentHandler {
	var store subagentStore
	if db.GlobalDBManager != nil {
		store = db.GlobalDBManager
	}
	return &SubagentHandler{rdb: rdb, engine: pc, store: store}
}

func subagentTenant(claims *auth.Claims) string {
	if claims == nil {
		return ""
	}
	if claims.TenantID != 0 {
		return tenantStr(claims.TenantID)
	}
	return claims.UserID
}

func subagentKey(parts ...string) string {
	return db.RedisKey("subagent:" + strings.Join(parts, ":"))
}

func (h *SubagentHandler) ListRuns(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	tenant := subagentTenant(claims)
	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	parentRunID := strings.TrimSpace(r.URL.Query().Get("parent_run_id"))
	if sessionID == "" && parentRunID == "" {
		BadRequest(w, "session_id or parent_run_id is required")
		return
	}
	if sessionID != "" && !h.sessionOwnedByCaller(r.Context(), sessionID, claims.UserID, claims.TenantID) {
		NotFound(w, "session not found")
		return
	}
	if sessionID == "" && parentRunID != "" {
		if _, _, ok := h.runAccessForCaller(r.Context(), tenant, claims.UserID, parentRunID); !ok {
			NotFound(w, "subagent run not found")
			return
		}
	}

	if sessionID != "" {
		if runs, err := h.treeFromRedis(r.Context(), tenant, sessionID); err == nil && len(runs) > 0 {
			OK(w, map[string]interface{}{"runs": runs, "source": "redis"})
			return
		}
	}
	if parentRunID != "" {
		if runs, err := h.childrenFromRedis(r.Context(), tenant, parentRunID); err == nil && len(runs) > 0 {
			OK(w, map[string]interface{}{"runs": runs, "source": "redis"})
			return
		}
	}
	runs := h.runsFromDB(r.Context(), tenant, claims.UserID, sessionID, parentRunID)
	OK(w, map[string]interface{}{"runs": runs, "source": "db"})
}

func (h *SubagentHandler) GetRun(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	tenant := subagentTenant(claims)
	runID := strings.TrimSpace(r.PathValue("run_id"))
	if runID == "" {
		BadRequest(w, "run_id is required")
		return
	}
	if _, _, ok := h.runAccessForCaller(r.Context(), tenant, claims.UserID, runID); !ok {
		NotFound(w, "subagent run not found")
		return
	}
	if view, err := h.runFromRedis(r.Context(), tenant, runID); err == nil && view != nil {
		OK(w, map[string]interface{}{"run": view, "source": "redis"})
		return
	}
	view := h.runFromDB(r.Context(), tenant, claims.UserID, runID)
	if view == nil {
		NotFound(w, "subagent run not found")
		return
	}
	OK(w, map[string]interface{}{"run": view, "source": "db"})
}

func (h *SubagentHandler) GetRunEvents(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	tenant := subagentTenant(claims)
	runID := strings.TrimSpace(r.PathValue("run_id"))
	if runID == "" {
		BadRequest(w, "run_id is required")
		return
	}
	if _, _, ok := h.runAccessForCaller(r.Context(), tenant, claims.UserID, runID); !ok {
		NotFound(w, "subagent run not found")
		return
	}
	limit := subagentEventsLimit
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= subagentEventsLimit {
		limit = v
	}

	if events, err := h.eventsFromRedis(r.Context(), tenant, runID, limit); err == nil && len(events) > 0 {
		OK(w, map[string]interface{}{"events": events, "source": "redis"})
		return
	}
	OK(w, map[string]interface{}{"events": h.stepsFromDB(r.Context(), runID, limit), "source": "db"})
}

func (h *SubagentHandler) treeFromRedis(ctx context.Context, tenant, sessionID string) ([]map[string]interface{}, error) {
	if h.rdb == nil || tenant == "" {
		return nil, nil
	}
	raw, err := h.hashAll(ctx, subagentKey(tenant, "tree", sessionID))
	if err != nil {
		return nil, err
	}
	out := make([]map[string]interface{}, 0, len(raw))
	for _, value := range raw {
		var item map[string]interface{}
		if json.Unmarshal([]byte(value), &item) == nil && item["run_id"] != nil {
			out = append(out, item)
		}
	}
	return out, nil
}

func (h *SubagentHandler) childrenFromRedis(ctx context.Context, tenant, parentRunID string) ([]map[string]interface{}, error) {
	if h.rdb == nil || tenant == "" {
		return nil, nil
	}
	res := h.rdb.Do(ctx, "SMEMBERS", subagentKey(tenant, "children", parentRunID))
	if res.Err() != nil {
		return nil, res.Err()
	}
	ids, _ := res.Val().([]interface{})
	out := make([]map[string]interface{}, 0, len(ids))
	for _, id := range ids {
		runID, _ := id.(string)
		if runID == "" {
			continue
		}
		if view, err := h.runFromRedis(ctx, tenant, runID); err == nil && view != nil {
			out = append(out, view)
		}
	}
	return out, nil
}

func (h *SubagentHandler) runFromRedis(ctx context.Context, tenant, runID string) (map[string]interface{}, error) {
	if h.rdb == nil || tenant == "" {
		return nil, nil
	}
	fields, err := db.HashAll(ctx, h.rdb, subagentKey(tenant, "run", runID))
	if err != nil {
		return nil, err
	}
	if len(fields) == 0 {
		return nil, nil
	}
	view := map[string]interface{}{"run_id": runID}
	for field, value := range fields {
		switch field {
		case "depth":
			if n, err := strconv.Atoi(value); err == nil {
				view["depth"] = n
			}
		case "usage":
			var usage map[string]interface{}
			if json.Unmarshal([]byte(value), &usage) == nil {
				view["usage"] = usage
			}
		case "run_id":
		default:
			if value != "" {
				view[field] = value
			}
		}
	}
	return view, nil
}

func (h *SubagentHandler) eventsFromRedis(ctx context.Context, tenant, runID string, limit int) ([]map[string]interface{}, error) {
	if h.rdb == nil || tenant == "" {
		return nil, nil
	}
	msgs, err := h.rdb.XRange(ctx, subagentKey(tenant, "ev", runID), "+", "-", int64(limit)).Result()
	if err != nil {
		return nil, err
	}
	out := make([]map[string]interface{}, 0, len(msgs))
	for i := len(msgs) - 1; i >= 0; i-- {
		payload, ok := msgs[i].Values["data"].(string)
		if !ok {
			continue
		}
		var event map[string]interface{}
		if json.Unmarshal([]byte(payload), &event) == nil {
			event["id"] = msgs[i].ID
			out = append(out, event)
		}
	}
	return out, nil
}

func (h *SubagentHandler) hashAll(ctx context.Context, key string) (map[string]string, error) {
	return db.HashAll(ctx, h.rdb, key)
}

func (h *SubagentHandler) runsFromDB(ctx context.Context, tenant, userID, sessionID, parentRunID string) []map[string]interface{} {
	out := []map[string]interface{}{}
	if tenant == "" || h.store == nil {
		return out
	}
	rows, err := h.store.FetchAll(ctx, `
		SELECT id, COALESCE(parent_run_id, '') AS parent_run_id, depth,
		       COALESCE(profile_name, '') AS profile_name, status,
		       COALESCE(summary, '') AS summary, input_tokens, output_tokens, steps,
		       redacted_count, COALESCE(error, '') AS error,
		       artifacts, write_paths, created_at
		  FROM subagent_runs
		 WHERE tenant_id = $1
		   AND (user_id = $2 OR user_id IS NULL)
		   AND ($3 = '' OR root_session_id = $3)
		   AND ($4 = '' OR parent_run_id = $4)
		 ORDER BY created_at DESC
		 LIMIT $5`, tenant, userID, sessionID, parentRunID, subagentListLimit)
	if err != nil {
		slog.Warn("subagent runs query failed", "tenant", tenant, "error", err)
		return out
	}
	for _, row := range rows {
		out = append(out, normalizeRunRow(row))
	}
	return out
}

func (h *SubagentHandler) runFromDB(ctx context.Context, tenant, userID, runID string) map[string]interface{} {
	if tenant == "" || h.store == nil {
		return nil
	}
	row, err := h.store.FetchOne(ctx, `
		SELECT id, COALESCE(parent_run_id, '') AS parent_run_id, depth,
		       COALESCE(profile_name, '') AS profile_name, status,
		       COALESCE(summary, '') AS summary, input_tokens, output_tokens, steps,
		       redacted_count, COALESCE(error, '') AS error,
		       artifacts, write_paths, created_at
		  FROM subagent_runs
		 WHERE id = $1 AND tenant_id = $2 AND (user_id = $3 OR user_id IS NULL)`,
		runID, tenant, userID)
	if err != nil || row == nil {
		return nil
	}
	return normalizeRunRow(row)
}

func (h *SubagentHandler) runAccessForCaller(
	ctx context.Context, tenant, userID, runID string,
) (status, rootSession string, ok bool) {
	if tenant == "" || userID == "" || runID == "" || h.store == nil {
		return "", "", false
	}
	row, err := h.store.FetchOne(ctx, `
		SELECT status, COALESCE(root_session_id, '') AS root_session_id
		  FROM subagent_runs
		 WHERE id = $1 AND tenant_id = $2 AND (user_id = $3 OR user_id IS NULL)`,
		runID, tenant, userID)
	if err != nil || row == nil {
		return "", "", false
	}
	status, _ = row["status"].(string)
	rootSession, _ = row["root_session_id"].(string)
	return status, rootSession, true
}

func (h *SubagentHandler) sessionOwnedByCaller(ctx context.Context, sessionID, userID string, tenantID int16) bool {
	if sessionID == "" || userID == "" || h.store == nil {
		return false
	}
	row, err := h.store.FetchOne(ctx,
		`SELECT 1 AS ok FROM sessions
		  WHERE id = $1 AND user_id = $2 AND ($3 = 0 OR tenant_id = $3)`,
		sessionID, userID, tenantID)
	return err == nil && row != nil
}

func (h *SubagentHandler) stepsFromDB(ctx context.Context, runID string, limit int) []map[string]interface{} {
	out := []map[string]interface{}{}
	if h.store == nil {
		return out
	}
	rows, err := h.store.FetchAll(ctx, `
		SELECT seq, kind, COALESCE(role, '') AS role, COALESCE(tool_name, '') AS tool_name,
		       COALESCE(tool_call_id, '') AS tool_call_id, COALESCE(content, '') AS content,
		       truncated, input_tokens, output_tokens
		  FROM subagent_run_steps
		 WHERE run_id = $1
		 ORDER BY seq
		 LIMIT $2`, runID, limit)
	if err != nil {
		slog.Warn("subagent steps query failed", "run_id", runID, "error", err)
		return out
	}
	for _, row := range rows {
		content, _ := row["content"].(string)
		truncated, _ := row["truncated"].(bool)
		if len(content) > subagentContentChars {
			content = content[:subagentContentChars]
			truncated = true
		}
		row["content"] = content
		row["truncated"] = truncated
		kind := stringOf(row["kind"])
		row["type"] = stepKindToEventType(kind)
		row["run_id"] = runID
		if kind == "tool_call" {
			row["tool_arguments"] = stringOf(row["content"])
			row["content"] = ""
			row["status"] = "tool"
		}
		if kind == "tool_result" {
			row["status"] = "tool"
		}
		out = append(out, row)
	}
	return out
}

func stepKindToEventType(kind string) string {
	switch kind {
	case "message":
		return "subagent.text"
	case "tool_call":
		return "subagent.tool_call"
	case "tool_result":
		return "subagent.tool_result"
	case "approval":
		return "subagent.approval"
	case "ask":
		return "subagent.ask"
	default:
		return "subagent.notice"
	}
}

func runHitBudgetWall(status, errText string) bool {
	if strings.EqualFold(strings.TrimSpace(status), "partial") {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(errText), "budget_exceeded")
}

func normalizeRunRow(row map[string]interface{}) map[string]interface{} {
	view := map[string]interface{}{"source": "db"}
	view["run_id"] = stringOf(row["id"])
	view["status"] = stringOf(row["status"])
	if v := stringOf(row["profile_name"]); v != "" {
		view["profile"] = v
	}
	for _, field := range []string{"parent_run_id", "summary", "error"} {
		if v := stringOf(row[field]); v != "" {
			view[field] = v
		}
	}
	view["depth"] = intOf(row["depth"])
	view["usage"] = map[string]interface{}{
		"input_tokens":  intOf(row["input_tokens"]),
		"output_tokens": intOf(row["output_tokens"]),
		"steps":         intOf(row["steps"]),
	}
	if n := intOf(row["redacted_count"]); n > 0 {
		view["redacted_count"] = n
	}
	if ts := stringOf(row["created_at"]); ts != "" {
		view["created_at"] = ts
	}
	if v := stringOf(row["artifacts"]); v != "" && v != "[]" {
		view["artifacts"] = v
	}
	if v := stringOf(row["write_paths"]); v != "" && v != "[]" {
		view["write_paths"] = v
	}
	if runHitBudgetWall(view["status"].(string), stringOf(row["error"])) {
		view["budget_exceeded"] = true
	}
	return view
}

func stringOf(v interface{}) string {
	switch value := v.(type) {
	case string:
		return value
	case []byte:
		return string(value)
	case nil:
		return ""
	case time.Time:
		return value.UTC().Format(time.RFC3339)
	default:
		return fmt.Sprintf("%v", value)
	}
}

func intOf(v interface{}) int {
	switch value := v.(type) {
	case int:
		return value
	case int8:
		return int(value)
	case int16:
		return int(value)
	case int32:
		return int(value)
	case int64:
		return int(value)
	case uint16:
		return int(value)
	case float64:
		return int(value)
	case pgtype.Numeric:
		return numericToInt(value)
	case *pgtype.Numeric:
		if value == nil {
			return 0
		}
		return numericToInt(*value)
	case string:
		if n, err := strconv.Atoi(value); err == nil {
			return n
		}
		if f, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil {
			return int(math.Round(f))
		}
	}
	return 0
}

func numericToInt(n pgtype.Numeric) int {
	if !n.Valid {
		return 0
	}
	if v, err := n.Int64Value(); err == nil && v.Valid {
		return int(v.Int64)
	}
	if f, err := n.Float64Value(); err == nil && f.Valid {
		return int(math.Round(f.Float64))
	}
	return 0
}
