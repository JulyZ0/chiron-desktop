package api


import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	checkpointIndexModeAsk   = "ask"
	checkpointIndexModeStage = "stage"
	checkpointIndexModeReset = "reset"

	checkpointExtraBlacklistMax = 200
	checkpointBlacklistEntryMax = 256
)

type checkpointSettings struct {
	IndexMode      string   `json:"index_mode"`
	TrustFilters   bool     `json:"trust_filters"`
	ExtraBlacklist []string `json:"extra_blacklist"`
	MetadataTier   int      `json:"metadata_tier"`
}

func defaultCheckpointSettings() checkpointSettings {
	return checkpointSettings{
		IndexMode:      checkpointIndexModeAsk,
		TrustFilters:   false,
		ExtraBlacklist: []string{},
		MetadataTier:   1,
	}
}

func validIndexMode(mode string) bool {
	switch mode {
	case checkpointIndexModeAsk, checkpointIndexModeStage, checkpointIndexModeReset:
		return true
	default:
		return false
	}
}

func normalizeExtraBlacklist(items []string) ([]string, string) {
	if len(items) > checkpointExtraBlacklistMax {
		return nil, "too many blacklist entries"
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		item := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
		if item == "" {
			continue
		}
		if len(item) > checkpointBlacklistEntryMax {
			return nil, "blacklist entry too long"
		}
		if strings.HasPrefix(item, "/") || (len(item) > 1 && item[1] == ':') {
			return nil, "blacklist entry must be relative to the project root"
		}
		for _, segment := range strings.Split(item, "/") {
			if segment == ".." {
				return nil, "blacklist entry must not escape the project root"
			}
		}
		if _, dup := seen[item]; dup {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out, ""
}

func (h *SessionMapHandler) CheckpointSettingsHandler(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireProject(w, r); !ok {
		return
	}
	if db.GlobalDBManager == nil {
		logAndRespond(w, nil, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	wsID := strings.TrimSpace(r.PathValue("id"))
	settings := defaultCheckpointSettings()
	row, err := db.GlobalDBManager.FetchOne(r.Context(),
		`SELECT index_mode, trust_filters,
		        COALESCE(extra_blacklist, '[]'::jsonb)::text AS extra_blacklist,
		        metadata_tier
		   FROM project_checkpoint_settings
		  WHERE workspace_id = $1`, wsID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "could not read checkpoint settings")
		return
	}
	if row != nil {
		if mode := strings.TrimSpace(stringOf(row["index_mode"])); validIndexMode(mode) {
			settings.IndexMode = mode
		}
		settings.TrustFilters = boolOf(row["trust_filters"])
		if raw := stringOf(row["extra_blacklist"]); raw != "" {
			var items []string
			if err := json.Unmarshal([]byte(raw), &items); err == nil {
				settings.ExtraBlacklist = items
			}
		}
		if tier := intOf(row["metadata_tier"]); tier >= 1 && tier <= 3 {
			settings.MetadataTier = tier
		}
	}
	OK(w, settings)
}

func (h *SessionMapHandler) CheckpointSettingsPutHandler(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireProject(w, r); !ok {
		return
	}
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	if db.GlobalDBManager == nil {
		logAndRespond(w, nil, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	var body checkpointSettings
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	body.IndexMode = strings.ToLower(strings.TrimSpace(body.IndexMode))
	if !validIndexMode(body.IndexMode) {
		BadRequest(w, "index_mode must be one of: ask, stage, reset")
		return
	}
	if body.MetadataTier == 0 {
		body.MetadataTier = 1
	}
	if body.MetadataTier < 1 || body.MetadataTier > 3 {
		BadRequest(w, "metadata_tier must be between 1 and 3")
		return
	}
	blacklist, reason := normalizeExtraBlacklist(body.ExtraBlacklist)
	if reason != "" {
		BadRequest(w, reason)
		return
	}

	wsID := strings.TrimSpace(r.PathValue("id"))
	encoded, err := json.Marshal(blacklist)
	if err != nil {
		InternalError(w, "encode blacklist failed")
		return
	}
	payload := string(encoded)
	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`INSERT INTO project_checkpoint_settings
		   (workspace_id, index_mode, trust_filters, extra_blacklist, metadata_tier, updated_at)
		 VALUES ($1,$2,$3,$4::jsonb,$5,NOW())
		 ON CONFLICT (workspace_id) DO UPDATE SET
		   index_mode = EXCLUDED.index_mode,
		   trust_filters = EXCLUDED.trust_filters,
		   extra_blacklist = EXCLUDED.extra_blacklist,
		   metadata_tier = EXCLUDED.metadata_tier,
		   updated_at = NOW()`,
		wsID, body.IndexMode, body.TrustFilters, payload, body.MetadataTier); err != nil {
		slog.Error("checkpoint settings: upsert failed", "error", err, "workspace", wsID)
		InternalError(w, "store failed")
		return
	}
	db.AuditLog(r.Context(), claims.UserID, claims.TenantID, "checkpoint.settings.update",
		"session_map_workspaces:"+wsID, "", remoteIP(r),
		map[string]any{
			"workspace_id":  wsID,
			"index_mode":    body.IndexMode,
			"trust_filters": body.TrustFilters,
		})
	OK(w, body)
}
