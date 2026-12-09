package api

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	execAuditMaxBatch        = 500
	execAuditCommandMaxChars = 500
)

type execAuditRecord struct {
	TenantID   string `json:"tenant_id"`
	UserID     string `json:"user_id"`
	SessionID  string `json:"session_id"`
	Tool       string `json:"tool"`
	Command    string `json:"command"`
	Outcome    string `json:"outcome"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	Reason     string `json:"reason,omitempty"`
	DurationMS int    `json:"duration_ms,omitempty"`
	TS         string `json:"ts,omitempty"`
	Instance   string `json:"instance,omitempty"`
}

type execAuditBatch struct {
	Records []execAuditRecord `json:"records"`
}

func ExecAuditIngestHandler(w http.ResponseWriter, r *http.Request) {
	var body execAuditBatch
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid request")
		return
	}
	if len(body.Records) == 0 {
		BadRequest(w, "records is required")
		return
	}
	if len(body.Records) > execAuditMaxBatch {
		BadRequest(w, fmt.Sprintf("too many records in one batch (max %d)", execAuditMaxBatch))
		return
	}

	accepted, skipped := 0, 0
	for _, rec := range body.Records {
		tool := strings.TrimSpace(rec.Tool)
		outcome := strings.TrimSpace(rec.Outcome)
		if tool == "" || outcome == "" {
			skipped++
			continue
		}
		detail := "outcome=" + outcome
		if rec.ExitCode != nil {
			detail += fmt.Sprintf(" exit=%d", *rec.ExitCode)
		}
		if rec.DurationMS > 0 {
			detail += fmt.Sprintf(" %dms", rec.DurationMS)
		}
		if rec.Reason != "" {
			detail += " reason=" + truncateRunes(rec.Reason, 200)
		}
		if cmd := strings.TrimSpace(rec.Command); cmd != "" {
			detail += " cmd=" + truncateRunes(cmd, execAuditCommandMaxChars)
		}
		meta := map[string]interface{}{
			"tool":       tool,
			"outcome":    outcome,
			"session_id": rec.SessionID,
			"instance":   rec.Instance,
			"source":     "engine.exec_audit",
		}
		if rec.TS != "" {
			meta["source_ts"] = rec.TS
		}
		if rec.ExitCode != nil {
			meta["exit_code"] = *rec.ExitCode
		}
		db.AuditLog(r.Context(), rec.UserID, parseTenantID(rec.TenantID), "tool.exec", "tool:"+tool, detail, "", meta)
		accepted++
	}

	OK(w, map[string]any{"accepted": accepted, "skipped": skipped})
}

func truncateRunes(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit]) + "…"
}
