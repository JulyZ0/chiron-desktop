package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

type TraceSpan struct {
	TraceID      string         `json:"trace_id"`
	SpanName     string         `json:"span_name"`
	DurationMs   int            `json:"duration_ms"`
	Timestamp    time.Time      `json:"timestamp"`
	TenantID     string         `json:"tenant_id"`
	UserID       string         `json:"user_id,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
	SpanID       string         `json:"span_id,omitempty"`
	ParentSpanID string         `json:"parent_span_id,omitempty"`
	Kind         string         `json:"kind,omitempty"`
}

type TraceGraphNode struct {
	TraceSpan
	Children []TraceGraphNode `json:"children,omitempty"`
}

type TraceGraph struct {
	TraceID     string           `json:"trace_id"`
	TenantID    string           `json:"tenant_id"`
	Roots       []TraceGraphNode `json:"roots"`
	NodeCount   int              `json:"node_count"`
	OrphanCount int              `json:"orphan_count"`
}

type TraceQuery struct {
	TraceID         string      `json:"trace_id"`
	Tenant          string      `json:"tenant_id"`
	SpanCount       int         `json:"span_count"`
	TotalDurationMs int         `json:"total_duration_ms"`
	Spans           []TraceSpan `json:"spans"`
}

type TraceHandler struct {
	rdb db.RedisClient
}

func NewTraceHandler(rdb db.RedisClient) *TraceHandler {
	return &TraceHandler{rdb: rdb}
}

func (h *TraceHandler) GetTrace(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	traceID := r.PathValue("trace_id")
	if traceID == "" {
		BadRequest(w, "trace_id is required")
		return
	}

	tenantID := tenantStr(claims.TenantID)
	if tenantID == "" {
		tenantID = claims.UserID
	}

	spans, err := h.queryTraces(traceID, tenantID)
	if err != nil {
		slog.Error("trace query failed", "trace_id", traceID, "tenant", tenantID, "error", err)
		InternalError(w, "trace query failed")
		return
	}
	spans = filterTraceSpansForCaller(spans, claims)
	if len(spans) == 0 {
		NotFound(w, "trace not found")
		return
	}

	for _, span := range spans {
		if span.TenantID != tenantID && span.TenantID != "" {
			slog.Warn("trace span tenant mismatch (possible cross-tenant leak)",
				"trace_id", traceID,
				"claim_tenant", tenantID,
				"span_tenant", span.TenantID,
			)
			InternalError(w, "trace data integrity check failed")
			return
		}
	}

	totalDuration := 0
	for _, s := range spans {
		totalDuration += s.DurationMs
	}

	result := TraceQuery{
		TraceID:         traceID,
		Tenant:          tenantID,
		SpanCount:       len(spans),
		TotalDurationMs: totalDuration,
		Spans:           spans,
	}

	OK(w, result)
}

func (h *TraceHandler) GetTraceGraph(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	traceID := r.PathValue("trace_id")
	if traceID == "" {
		BadRequest(w, "trace_id is required")
		return
	}
	tenantID := tenantStr(claims.TenantID)
	if tenantID == "" {
		tenantID = claims.UserID
	}

	spans, err := h.queryTraces(traceID, tenantID)
	if err != nil {
		slog.Error("trace graph query failed", "trace_id", traceID, "error", err)
		InternalError(w, "trace query failed")
		return
	}
	spans = filterTraceSpansForCaller(spans, claims)
	if len(spans) == 0 {
		NotFound(w, "trace not found")
		return
	}
	for _, span := range spans {
		if span.TenantID != tenantID && span.TenantID != "" {
			slog.Warn("trace graph tenant mismatch (possible cross-tenant leak)",
				"trace_id", traceID, "claim_tenant", tenantID, "span_tenant", span.TenantID)
			InternalError(w, "trace data integrity check failed")
			return
		}
	}

	OK(w, BuildTraceGraph(traceID, tenantID, spans))
}

func BuildTraceGraph(traceID, tenantID string, spans []TraceSpan) TraceGraph {
	byID := make(map[string]int, len(spans))
	for i, s := range spans {
		if s.SpanID != "" {
			byID[s.SpanID] = i
		}
	}
	children := make(map[string][]int)
	var roots []int
	orphans := 0
	for i, s := range spans {
		if s.ParentSpanID == "" {
			roots = append(roots, i)
			continue
		}
		if _, ok := byID[s.ParentSpanID]; ok {
			children[s.ParentSpanID] = append(children[s.ParentSpanID], i)
			continue
		}
		orphans++
		roots = append(roots, i)
	}

	var build func(idx int) TraceGraphNode
	build = func(idx int) TraceGraphNode {
		s := spans[idx]
		node := TraceGraphNode{TraceSpan: s}
		kids := children[s.SpanID]
		sort.SliceStable(kids, func(a, b int) bool {
			return spans[kids[a]].Timestamp.Before(spans[kids[b]].Timestamp)
		})
		for _, k := range kids {
			node.Children = append(node.Children, build(k))
		}
		return node
	}

	sort.SliceStable(roots, func(a, b int) bool {
		return spans[roots[a]].Timestamp.Before(spans[roots[b]].Timestamp)
	})
	graph := TraceGraph{
		TraceID:     traceID,
		TenantID:    tenantID,
		NodeCount:   len(spans),
		OrphanCount: orphans,
	}
	for _, r := range roots {
		graph.Roots = append(graph.Roots, build(r))
	}
	return graph
}

func (h *TraceHandler) ListTraces(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	limitStr := r.URL.Query().Get("limit")
	limit, _ := strconv.Atoi(limitStr)
	if limit <= 0 || limit > 100 {
		limit = 20
	}

	tenantID := tenantStr(claims.TenantID)
	if tenantID == "" {
		tenantID = claims.UserID
	}

	streamKey := db.RedisKey("chiron:traces:" + tenantID)

	rawEntries, err := h.rdb.XRange(r.Context(), streamKey, "+", "-", int64(limit*10)).Result()
	if err != nil {
		slog.Warn("trace list scan failed", "tenant", tenantID, "error", err)
		OK(w, map[string]any{"traces": []any{}, "count": 0})
		return
	}

	traceMap := make(map[string]*TraceSpan)
	for _, entry := range rawEntries {
		var span TraceSpan
		metaRaw, _ := entry.Values["metadata"].(string)
		if err := json.Unmarshal([]byte(metaRaw), &span.Metadata); err != nil {
			continue
		}

		span.TraceID, _ = entry.Values["trace_id"].(string)
		span.SpanName, _ = entry.Values["span_name"].(string)
		durationMs, _ := entry.Values["duration_ms"].(string)
		span.DurationMs, _ = strconv.Atoi(durationMs)
		timestamp, _ := entry.Values["timestamp"].(string)
		span.Timestamp, _ = time.Parse(time.RFC3339, timestamp)

		if _, exists := traceMap[span.TraceID]; !exists {
			traceMap[span.TraceID] = &span
		}
	}

	traces := make([]any, 0, len(traceMap))
	for _, span := range traceMap {
		if span.TenantID != "" && span.TenantID != tenantID {
			slog.Warn("skipping cross-tenant trace entry",
				"trace_id", span.TraceID,
				"expected_tenant", tenantID,
				"actual_tenant", span.TenantID,
			)
			continue
		}

		traces = append(traces, map[string]any{
			"trace_id":    span.TraceID,
			"span_name":   span.SpanName,
			"duration_ms": span.DurationMs,
			"timestamp":   span.Timestamp.Format(time.RFC3339),
			"metadata":    span.Metadata,
		})
	}

	OK(w, map[string]any{
		"traces": traces,
		"count":  len(traces),
	})
}

func filterTraceSpansForCaller(spans []TraceSpan, claims *auth.Claims) []TraceSpan {
	if claims == nil || len(spans) == 0 {
		return nil
	}
	out := make([]TraceSpan, 0, len(spans))
	for _, span := range spans {
		if traceOwnerVisible(span.UserID, claims) {
			out = append(out, span)
		}
	}
	return out
}

func traceOwnerVisible(owner string, claims *auth.Claims) bool {
	if claims == nil {
		return false
	}
	owner = strings.TrimSpace(owner)
	caller := strings.TrimSpace(claims.UserID)
	if owner != "" && caller != "" && owner == caller {
		return true
	}
	return auth.HasPermission(claims, auth.PermAdminRead)
}

func traceSpanOwner(values map[string]interface{}, metadata map[string]any) string {
	if raw, ok := values["user_id"].(string); ok && strings.TrimSpace(raw) != "" {
		return strings.TrimSpace(raw)
	}
	if metadata != nil {
		if raw, ok := metadata["user_id"].(string); ok {
			return strings.TrimSpace(raw)
		}
	}
	return ""
}

func (h *TraceHandler) queryTraces(traceID, tenantID string) ([]TraceSpan, error) {
	if h.rdb == nil {
		return nil, nil
	}

	streamKey := db.RedisKey("chiron:traces:" + tenantID)

	queryCtx, queryCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer queryCancel()
	entries, err := h.rdb.XRange(queryCtx, streamKey, "+", "-", 1000).Result()
	if err != nil {
		return nil, err
	}

	var spans []TraceSpan
	for _, entry := range entries {
		entryTraceID, _ := entry.Values["trace_id"].(string)
		if entryTraceID != traceID {
			continue
		}

		var span TraceSpan
		metaRaw, _ := entry.Values["metadata"].(string)
		if err := json.Unmarshal([]byte(metaRaw), &span.Metadata); err != nil {
			continue
		}

		span.TraceID = entryTraceID
		span.SpanName, _ = entry.Values["span_name"].(string)
		durationMs, _ := entry.Values["duration_ms"].(string)
		span.DurationMs, _ = strconv.Atoi(durationMs)
		span.TenantID, _ = entry.Values["tenant_id"].(string)
		span.UserID = traceSpanOwner(entry.Values, span.Metadata)
		timestamp, _ := entry.Values["timestamp"].(string)
		span.Timestamp, _ = time.Parse(time.RFC3339, timestamp)
		span.SpanID, _ = entry.Values["span_id"].(string)
		span.ParentSpanID, _ = entry.Values["parent_span_id"].(string)
		span.Kind, _ = entry.Values["kind"].(string)

		spans = append(spans, span)
	}

	return spans, nil
}
