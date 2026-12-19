package api

import (
	"net/http"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

func registerSystemRoutes(
	mux *http.ServeMux,
	authMW, rlMW, _ routeMiddleware,
	toolHandler *ToolHandler,
	systemHandler *SystemHandler,
	traceHandler *TraceHandler,
	upstreamClient *engine.UpstreamClient,
	runtimeHandler *RuntimeHandler,
) {
	mux.Handle("GET /v1/tools", authMW(rlMW(http.HandlerFunc(toolHandler.ListTools))))

	mux.Handle("GET /v1/system/health", authMW(rlMW(RequirePermission(auth.PermAdminRead)(http.HandlerFunc(systemHandler.HealthScores)))))
	mux.Handle("GET /v1/system/components", authMW(rlMW(http.HandlerFunc(systemHandler.ComponentsHealth))))
	mux.Handle("GET /v1/system/browser-status", authMW(rlMW(http.HandlerFunc(systemHandler.BrowserStatus))))
	mux.Handle("GET /v1/usage/budget", authMW(rlMW(http.HandlerFunc(GetUsageBudget))))
	mux.Handle("GET /v1/system/spans", authMW(rlMW(RequirePermission(auth.PermAdminRead)(http.HandlerFunc(systemHandler.Spans)))))
	mux.Handle("GET /v1/system/traces", authMW(rlMW(RequirePermission(auth.PermAdminRead)(http.HandlerFunc(systemHandler.Traces)))))
	mux.Handle("GET /v1/metrics", authMW(rlMW(RequirePermission(auth.PermAdminRead)(http.HandlerFunc(systemHandler.Metrics)))))
	mux.Handle("POST /v1/admin/log-level", authMW(rlMW(RequirePermission(auth.PermAdminWrite)(http.HandlerFunc(systemHandler.SetLogLevel)))))
	mux.Handle("POST /v1/billing/prices/sync", authMW(rlMW(RequirePermission(auth.PermAdminWrite)(http.HandlerFunc(systemHandler.PriceSync)))))

	if traceHandler != nil {
		mux.Handle("GET /v1/traces", authMW(rlMW(http.HandlerFunc(traceHandler.ListTraces))))
		mux.Handle("GET /v1/traces/{trace_id}", authMW(rlMW(http.HandlerFunc(traceHandler.GetTrace))))
		mux.Handle("GET /v1/traces/{trace_id}/graph", authMW(rlMW(http.HandlerFunc(traceHandler.GetTraceGraph))))
	}

	registerSubagentRoutes(mux, authMW, rlMW, NewSubagentHandler(db.Redis, upstreamClient))
	if runtimeHandler != nil {
		runtimeHandler.RegisterRoutes(mux, authMW, rlMW)
	}
	NewScoopHandler().RegisterRoutes(mux, authMW, rlMW)
	NewCapabilityHandler().RegisterRoutes(mux, authMW, rlMW)
}

func registerSubagentRoutes(
	mux *http.ServeMux,
	authMW, rlMW routeMiddleware,
	h *SubagentHandler,
) {
	mux.Handle("GET /v1/subagent/runs", authMW(rlMW(http.HandlerFunc(h.ListRuns))))
	mux.Handle("GET /v1/subagent/runs/{run_id}", authMW(rlMW(http.HandlerFunc(h.GetRun))))
	mux.Handle("GET /v1/subagent/runs/{run_id}/events", authMW(rlMW(http.HandlerFunc(h.GetRunEvents))))
	mux.Handle("POST /v1/subagent/runs/{run_id}/cancel", authMW(rlMW(http.HandlerFunc(h.CancelRun))))
	mux.Handle("POST /v1/subagent/sessions/{session_id}/cancel", authMW(rlMW(http.HandlerFunc(h.CancelSessionRuns))))
	mux.Handle("POST /v1/subagent/runs/{run_id}/rerun", authMW(rlMW(http.HandlerFunc(h.RerunRun))))
	mux.Handle("POST /v1/subagent/runs/{run_id}/steer", authMW(rlMW(http.HandlerFunc(h.SteerRun))))
	mux.Handle("POST /v1/sessions/{session_id}/subagents", authMW(rlMW(http.HandlerFunc(h.DispatchSubagent))))
}
