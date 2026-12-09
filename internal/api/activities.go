package api

import (
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/model"
)

type Activity struct {
	Workstation model.WorkstationType `json:"workstation"`
	Route       string                `json:"route"`
	Title       string                `json:"title"`
	Status      string                `json:"status"`
	StatusText  string                `json:"status_text"`
	Timestamp   int64                 `json:"timestamp"`
}

func activityStatusText(status string) string {
	switch status {
	case "running", "processing", "pending":
		return "进行中"
	case "completed", "done", "active", "success":
		return "已完成"
	case "failed", "error":
		return "失败"
	case "uploading", "building":
		return "处理中"
	default:
		return status
	}
}

func handleActivities(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.TenantID == 0 {
		Unauthorized(w, "missing tenant context")
		return
	}
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 50 {
			limit = n
		}
	}

	type item struct {
		workstation model.WorkstationType
		route       string
		title       string
		status      string
		ts          time.Time
	}
	items := make([]item, 0, limit*4)
	ctx := r.Context()

	pool := db.ReadPool()
	if pool == nil {
		ServiceUnavailable(w, "database not available")
		return
	}

	const combinedSQL = `
		SELECT workstation, route, title, status, ts FROM (
			SELECT $4::text as workstation, '/agents?session=' || id::text as route, COALESCE(name,'') as title, status, created_at as ts FROM agent_sessions
				WHERE tenant_id = $1 AND user_id = $2 ORDER BY created_at DESC LIMIT $3
		) AS agents_sub
		UNION ALL
		SELECT workstation, route, title, status, ts FROM (
			SELECT $5::text, '/chat?session=' || id::text, COALESCE(title,''), 'active'::text, updated_at FROM sessions
				WHERE tenant_id = $1 AND user_id = $2 ORDER BY updated_at DESC LIMIT $3
		) AS sessions_sub
		UNION ALL
		SELECT workstation, route, title, status, ts FROM (
			SELECT $6::text, '/knowledge/' || knowledge_base_id::text, COALESCE(name,''), status, created_at FROM knowledge_documents
				WHERE tenant_id = $1 AND user_id = $2 ORDER BY created_at DESC LIMIT $3
		) AS knowledge_sub
		ORDER BY 5 DESC
		LIMIT $3
	`
	if rows, err := pool.Query(ctx, combinedSQL,
		claims.TenantID,
		claims.UserID,
		limit*3,
		string(model.WorkstationAgent),
		string(model.WorkstationDialogue),
		string(model.WorkstationKnowledge),
	); err == nil {
		for rows.Next() {
			var ws, route, title, status string
			var ts time.Time
			if err := rows.Scan(&ws, &route, &title, &status, &ts); err == nil {
				items = append(items, item{model.WorkstationType(ws), route, title, status, ts})
			}
		}
		if err := rows.Err(); err != nil {
			slog.Warn("activities rows iteration error", "error", err)
		}
		rows.Close()
	}

	sort.Slice(items, func(i, j int) bool { return items[i].ts.After(items[j].ts) })
	if len(items) > limit {
		items = items[:limit]
	}

	out := make([]Activity, 0, len(items))
	for _, it := range items {
		out = append(out, Activity{
			Workstation: it.workstation,
			Route:       it.route,
			Title:       it.title,
			Status:      it.status,
			StatusText:  activityStatusText(it.status),
			Timestamp:   it.ts.UnixMilli(),
		})
	}
	OK(w, map[string]interface{}{"activities": out})
}
