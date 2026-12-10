package api

import (
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

const checkpointIndexMaxPaths = 2000

type checkpointIndexBody struct {
	Mode  string   `json:"mode"`
	Paths []string `json:"paths"`
}

func CheckpointIndexHandler(python *engine.PythonClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if python == nil {
			InternalError(w, "python engine not available")
			return
		}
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
		var body checkpointIndexBody
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
		mode := strings.ToLower(strings.TrimSpace(body.Mode))
		if mode != "stage" && mode != "reset" {
			BadRequest(w, "mode must be 'stage' or 'reset'")
			return
		}
		if len(body.Paths) == 0 {
			BadRequest(w, "paths is required")
			return
		}
		if len(body.Paths) > checkpointIndexMaxPaths {
			BadRequest(w, "too many paths")
			return
		}
		if db.GlobalDBManager == nil {
			JSON(w, http.StatusServiceUnavailable, APIResponse{Success: false, Error: "database unavailable"})
			return
		}

		owned, err := db.GlobalDBManager.FetchOne(r.Context(), checkpointDiffOwnershipSQL,
			cid, smTenantID(claims), claims.UserID)
		if err != nil {
			slog.Error("checkpoint index: ownership lookup failed", "error", err, "id", cid)
			InternalError(w, "lookup failed")
			return
		}
		if owned == nil {
			NotFound(w, "checkpoint not found")
			return
		}
		if st := stringOf(owned["state"]); st != "" && st != "ok" {
			JSON(w, http.StatusConflict, APIResponse{
				Success: false, Error: "checkpoint state is " + st + ", not ok",
				Code: CodeRequestFailed,
			})
			return
		}

		loc := checkpointLocatorFromRow(owned)
		if loc.Provider == smProviderClient && !deviceWriteAllowed(r.Context(), loc.ID) {
			JSONWithCode(w, http.StatusForbidden, "device_write_required", nil,
				"grant write access to this project before changing its git index")
			return
		}
		root, err := checkpointRootForLocator(r.Context(), claims, loc)
		if err != nil {
			JSONWithCode(w, http.StatusConflict, "checkpoint_root_unavailable", nil, err.Error())
			return
		}

		active, err := projectHasActiveRuns(r.Context(), loc.ID)
		if err != nil {
			logAndRespond(w, err, http.StatusServiceUnavailable, ErrDBUnavailable)
			return
		}
		if active {
			JSONWithRetryable(w, http.StatusConflict, CodeGitBusy, nil,
				"an agent run is still active for this project", true)
			return
		}
		release, err := acquireProjectGitLock(r.Context(), loc.ID)
		if err != nil {
			if errors.Is(err, errGitWriteBusy) {
				JSONWithRetryable(w, http.StatusConflict, CodeGitBusy, nil,
					"another write (git or restore) is in progress for this project", true)
				return
			}
			logAndRespond(w, err, http.StatusServiceUnavailable, ErrDBUnavailable)
			return
		}
		defer release()

		if loc.Provider != smProviderClient {
			if op := projectGitOperationInProgress(r.Context(), root); op != "" {
				JSONWithCode(w, http.StatusConflict, "checkpoint_git_operation_in_progress",
					map[string]interface{}{"operation": op},
					"a git operation ("+op+") is in progress; finish or abort it first")
				return
			}
		}

		// **本地执行**（P7-3）：plain 检查点没有 git 索引，直接 409。
		var result map[string]interface{}
		indexResult, indexErr := runCheckpointIndexLocal(r.Context(), cid, mode, body.Paths, root)
		if indexErr != nil {
			slog.Warn("checkpoint index failed (local)", "id", cid, "error", indexErr)
			JSON(w, http.StatusConflict, APIResponse{
				Success: false, Error: indexErr.Error(), Code: CodeRequestFailed,
			})
			return
		}
		result = indexResult.Dict()
		db.AuditLog(r.Context(), claims.UserID, claims.TenantID, "checkpoint.index",
			"project_checkpoints:"+cid, "", remoteIP(r),
			map[string]any{"checkpoint_id": cid, "mode": mode, "paths": len(body.Paths)})
		OK(w, result)
	}
}

func CheckpointIndexPatchHandler(python *engine.PythonClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if python == nil {
			InternalError(w, "python engine not available")
			return
		}
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, "missing auth context")
			return
		}
		cid := strings.TrimSpace(r.PathValue("cid"))
		sha := strings.ToLower(strings.TrimSpace(r.PathValue("sha")))
		if cid == "" {
			BadRequest(w, "checkpoint id is required")
			return
		}
		if len(sha) != 64 || !isHexString(sha) {
			BadRequest(w, "invalid patch digest")
			return
		}
		if db.GlobalDBManager == nil {
			JSON(w, http.StatusServiceUnavailable, APIResponse{Success: false, Error: "database unavailable"})
			return
		}
		owned, err := db.GlobalDBManager.FetchOne(r.Context(), checkpointDiffOwnershipSQL,
			cid, smTenantID(claims), claims.UserID)
		if err != nil {
			slog.Error("checkpoint patch: ownership lookup failed", "error", err, "id", cid)
			InternalError(w, "lookup failed")
			return
		}
		if owned == nil {
			NotFound(w, "checkpoint not found")
			return
		}
		// **本地读取**（P7-3）：补丁库布局与 `PutIndexPatch` 同源，
		// 所以本地写出的补丁本地一定读得回来。
		data := agent.GetIndexPatch(filepath.Join(checkpointStateDir(), "patches"), cid, sha)
		if data == nil {
			JSON(w, http.StatusNotFound, APIResponse{
				Success: false, Error: "checkpoint patch not found", Code: CodeNotFound,
			})
			return
		}
		OK(w, map[string]any{
			"sha":   sha,
			"bytes": len(data),
			"text":  string(data),
		})
	}
}

func isHexString(v string) bool {
	for _, ch := range v {
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}
