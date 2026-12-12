package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const checkpointStatsWindowDays = 30

const checkpointGcDefaultRetentionDays = 90

type checkpointScaleStats struct {
	SampleCount  int64   `json:"sample_count"`
	AvgFileCount float64 `json:"avg_file_count"`
	AvgByteSize  float64 `json:"avg_byte_size"`
	WindowDays   int     `json:"window_days"`
	CurrentFiles int64   `json:"current_files,omitempty"`
	CurrentBytes int64   `json:"current_bytes,omitempty"`
	StoreFiles   int64   `json:"store_files,omitempty"`
	StoreBytes   int64   `json:"store_bytes,omitempty"`
}

func checkpointAverages(ctx context.Context, workspaceID string) checkpointScaleStats {
	stats := checkpointScaleStats{WindowDays: checkpointStatsWindowDays}
	if db.GlobalDBManager == nil {
		return stats
	}
	query := `SELECT COUNT(*) AS n,
	                 COALESCE(AVG(file_count),0)::float8 AS avg_files,
	                 COALESCE(AVG(byte_size),0)::float8 AS avg_bytes
	            FROM project_checkpoints
	           WHERE state = 'ok'
	             AND created_at > NOW() - ($1 || ' days')::interval`
	args := []interface{}{strconv.Itoa(checkpointStatsWindowDays)}
	if workspaceID != "" {
		query = `SELECT COUNT(*) AS n,
		                COALESCE(AVG(file_count),0)::float8 AS avg_files,
		                COALESCE(AVG(byte_size),0)::float8 AS avg_bytes
		           FROM project_checkpoints
		          WHERE workspace_id = $1 AND state = 'ok'
		            AND created_at > NOW() - ($2 || ' days')::interval`
		args = []interface{}{workspaceID, strconv.Itoa(checkpointStatsWindowDays)}
	}
	row, err := db.GlobalDBManager.FetchOne(ctx, query, args...)
	if err != nil || row == nil {
		if err != nil {
			slog.Warn("checkpoint stats query failed", "error", err, "workspace", workspaceID)
		}
		return stats
	}
	stats.SampleCount = int64(intOf(row["n"]))
	stats.AvgFileCount = floatOf(row["avg_files"])
	stats.AvgByteSize = floatOf(row["avg_bytes"])
	return stats
}

const checkpointDiffOwnershipSQL = `SELECT c.id, c.state, c.commit_sha,
	       COALESCE(c.backend,'') AS backend,
	       COALESCE(c.repo_key,'') AS repo_key,
	       COALESCE(c.session_id,'') AS session_id,
	       COALESCE(c.workspace_id,'') AS workspace_id,
	       COALESCE(w.provider,'server') AS provider,
	       COALESCE(w.device_id,'') AS device_id,
	       COALESCE(w.root_path,'') AS root_path,
	       COALESCE(w.root_key,'') AS root_key
	  FROM project_checkpoints c
	  LEFT JOIN session_map_workspaces w ON w.id = c.workspace_id AND w.tenant_id = c.tenant_id
	 WHERE c.id = $1 AND c.tenant_id = $2 AND COALESCE(c.user_id,'') = $3`

func CheckpointDiffHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, "missing auth context")
			return
		}
		cid := strings.TrimSpace(r.PathValue("cid"))
		if cid == "" {
			BadRequest(w, "checkpoint id is required")
			return
		}
		if db.GlobalDBManager == nil {
			JSON(w, http.StatusServiceUnavailable, APIResponse{Success: false, Error: "database unavailable"})
			return
		}

		owned, err := db.GlobalDBManager.FetchOne(r.Context(), checkpointDiffOwnershipSQL,
			cid, smTenantID(claims), claims.UserID)
		if err != nil {
			slog.Error("checkpoint diff: ownership lookup failed", "error", err, "id", cid)
			InternalError(w, "lookup failed")
			return
		}
		if owned == nil {
			NotFound(w, "checkpoint not found")
			return
		}
		if st := stringOf(owned["state"]); st != "" && st != "ok" {
			JSON(w, http.StatusConflict, APIResponse{
				Success: false,
				Error:   "checkpoint state is " + st + ", not ok",
				Code:    CodeRequestFailed,
			})
			return
		}
		if strings.TrimSpace(stringOf(owned["commit_sha"])) == "" {
			JSON(w, http.StatusConflict, APIResponse{
				Success: false, Error: "checkpoint has no commit", Code: CodeRequestFailed,
			})
			return
		}
		loc := checkpointLocatorFromRow(owned)
		rootPath, err := checkpointRootForLocator(r.Context(), claims, loc)
		if err != nil {
			JSON(w, http.StatusConflict, APIResponse{
				Success: false, Error: err.Error(), Code: CodeRequestFailed,
			})
			return
		}

		backend := resolveCheckpointBackend(stringOf(owned["backend"]), rootPath)
		if backend == CheckpointBackendGit {
			JSON(w, http.StatusConflict, APIResponse{
				Success: false,
				Error:   "git checkpoint diff preview is not implemented in Go yet",
				Code:    CodeRequestFailed,
			})
			return
		}
		manifest, manifestErr := loadCheckpointManifest(r.Context(), cid)
		if manifestErr != nil {
			InternalError(w, "cannot read checkpoint manifest")
			return
		}
		countRow, countErr := db.GlobalDBManager.FetchOne(r.Context(),
			`SELECT COALESCE(file_count,0) AS file_count FROM project_checkpoints WHERE id = $1`, cid)
		if countErr != nil {
			InternalError(w, "cannot read checkpoint")
			return
		}
		if expected := intOf(countRow["file_count"]); expected > len(manifest) {
			JSON(w, http.StatusConflict, APIResponse{
				Success: false,
				Error:   "checkpoint file manifest is incomplete: refusing to preview a partial snapshot",
				Code:    CodeRequestFailed,
			})
			return
		}
		// **本地预览**：同一套分类逻辑，只是不落盘。
		preview := agent.PreviewPlainRestore(agent.PlainRestoreOptions{
			Root:      rootPath,
			Manifest:  manifest,
			StoreRoot: filepath.Join(checkpointStateDir(), "untracked"),
		})
		result := map[string]interface{}{
			"restored":          preview.Written,
			"added":             preview.Added,
			"removed":           preview.Deleted,
			"protected_removed": preview.ProtectedRemoved,
			"unsupported":       []string{},
			"sparse_skipped":    []string{},
			"untracked_omitted": false,
			"current_files":     int64(len(manifest)),
		}
		if len(preview.Failed) > 0 {
			unsupported := make([]string, 0, len(preview.Failed))
			for _, failure := range preview.Failed {
				unsupported = append(unsupported, failure.Path)
			}
			result["unsupported"] = unsupported
		}

		stats := mergeEngineScaleStats(
			checkpointAverages(r.Context(), strings.TrimSpace(stringOf(owned["workspace_id"]))),
			result,
		)
		result["stats"] = stats
		OK(w, result)
	}
}

func mergeEngineScaleStats(stats checkpointScaleStats, result map[string]interface{}) checkpointScaleStats {
	stats.CurrentFiles = int64(intOf(result["current_files"]))
	stats.CurrentBytes = int64(intOf(result["current_bytes"]))
	if v, ok := result["store_files"]; ok {
		stats.StoreFiles = int64(intOf(v))
	}
	if v, ok := result["store_bytes"]; ok {
		stats.StoreBytes = int64(intOf(v))
	}
	return stats
}

type checkpointGcBody struct {
	RetentionDays int    `json:"retention_days"`
	DryRun        *bool  `json:"dry_run"`
	WorkspaceID   string `json:"workspace_id"`
	PlanDigest    string `json:"plan_digest"`
}

func resolveGcDryRun(v *bool) bool {
	if v == nil {
		return true
	}
	return *v
}

func resolveGcRetention(days int) int {
	if days <= 0 {
		return checkpointGcDefaultRetentionDays
	}
	if days > 3650 {
		return 3650
	}
	return days
}

func gcPlanSnapshot(
	ctx context.Context,
	workspaceID string,
	roots []string,
	retentionDays int,
) (string, error) {
	dryRun := true
	plan, status, msg := CheckpointGcLocal(ctx, checkpointGcRequest{
		Roots:         roots,
		RetentionDays: retentionDays,
		DryRun:        &dryRun,
	})
	if status != http.StatusOK || plan == nil {
		if msg == "" {
			msg = fmt.Sprintf("checkpoint dry-run failed (status %d)", status)
		}
		return "", errors.New(msg)
	}
	return gcPlanDigest(workspaceID, retentionDays, plan), nil
}

func workspaceIDOf(id string) string {
	return strings.TrimSpace(id)
}

func CheckpointGcHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if db.GlobalDBManager == nil {
			JSON(w, http.StatusServiceUnavailable, APIResponse{Success: false, Error: "database unavailable"})
			return
		}
		var body checkpointGcBody
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
		dryRun := resolveGcDryRun(body.DryRun)
		retention := resolveGcRetention(body.RetentionDays)

		if !dryRun && strings.TrimSpace(body.PlanDigest) == "" {
			BadRequest(w, "plan_digest is required for a destructive run：先 dry-run 取摘要再执行")
			return
		}

		roots, err := checkpointGcRoots(r.Context(), body.WorkspaceID)
		if err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "workspace roots lookup failed")
			return
		}

		if !dryRun {
			latest, same, err := verifyGcPlanAgainstSnapshot(
				r.Context(), workspaceIDOf(body.WorkspaceID), roots, retention, body.PlanDigest)
			if err != nil {
				logAndRespond(w, err, http.StatusServiceUnavailable, "checkpoint plan re-derivation failed")
				return
			}
			if !same {
				slog.Warn("checkpoint gc plan mismatch",
					"workspace", body.WorkspaceID, "expected", body.PlanDigest, "actual", latest)
				JSON(w, http.StatusConflict, APIResponse{
					Success: false,
					Code:    CodeRequestFailed,
					Error:   "checkpoint plan changed since preview（plan_digest mismatch）",
					Data:    map[string]interface{}{"plan_digest": latest},
				})
				return
			}
		}

		// **本地执行**：决策与文件操作都在 agent 包里，Python 不再参与。
		// 之前这里是转发调用；plan_digest 校验等保护逻辑保持不动。
		result, status, message := CheckpointGcLocal(r.Context(), checkpointGcRequest{
			Roots:         roots,
			RetentionDays: retention,
			DryRun:        &dryRun,
		})
		if status != http.StatusOK {
			slog.Warn("checkpoint gc failed", "status", status, "message", message)
			JSON(w, status, APIResponse{
				Success: false, Error: message, Code: CodeRequestFailed,
			})
			return
		}
		if result == nil {
			result = map[string]interface{}{}
		}
		stats := checkpointAverages(r.Context(), "")
		stats.StoreFiles = int64(intOf(result["store_files"]))
		stats.StoreBytes = int64(intOf(result["store_bytes"]))
		result["stats"] = stats
		if _, ok := result["plan_digest"]; !ok {
			result["plan_digest"] = gcPlanDigest(workspaceIDOf(body.WorkspaceID), retention, result)
		}
		OK(w, result)
	}
}
