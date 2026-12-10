package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

func currentGitRef(ctx context.Context, root string) (string, string) {
	branch := ""
	if out, err := runProjectGit(ctx, root, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		branch = strings.TrimSpace(out)
		if branch == "HEAD" {
			branch = ""
		}
	}
	head := ""
	if out, err := runProjectGit(ctx, root, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
		head = strings.TrimSpace(out)
	}
	return branch, head
}

func gitWorktreeClean(ctx context.Context, root string) bool {
	out, err := runProjectGit(ctx, root, "status", "--porcelain", "-z")
	return err == nil && strings.TrimSpace(out) == ""
}

func gitBranchExists(ctx context.Context, root, branch string) bool {
	if strings.TrimSpace(branch) == "" {
		return false
	}
	_, err := runProjectGit(ctx, root, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

func gitStashDirty(ctx context.Context, root, message string) error {
	_, err := runProjectGit(ctx, root, "stash", "push", "-u", "-m", message)
	return err
}

func gitSwitchTo(ctx context.Context, root, branch, head string) error {
	if gitBranchExists(ctx, root, branch) {
		_, err := runProjectGit(ctx, root, "switch", branch)
		return err
	}
	if strings.TrimSpace(head) == "" {
		return errors.New("target branch no longer exists and checkpoint has no HEAD to detach")
	}
	_, err := runProjectGit(ctx, root, "switch", "--detach", head)
	return err
}

func projectGitOperationInProgress(ctx context.Context, root string) string {
	for _, name := range []string{
		"MERGE_HEAD", "rebase-merge", "rebase-apply", "CHERRY_PICK_HEAD", "REVERT_HEAD",
	} {
		out, err := runProjectGit(ctx, root, "rev-parse", "--git-path", name)
		if err != nil {
			continue
		}
		path := strings.TrimSpace(out)
		if path == "" {
			continue
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		if st, statErr := os.Stat(path); statErr == nil && st != nil {
			return name
		}
	}
	return ""
}

func CheckpointRestoreHandler(python *engine.PythonClient) http.HandlerFunc {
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
		var body map[string]interface{}
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
		if db.GlobalDBManager == nil {
			JSON(w, http.StatusServiceUnavailable, APIResponse{Success: false, Error: "database unavailable"})
			return
		}

		owned, err := db.GlobalDBManager.FetchOne(r.Context(),
			`SELECT c.id, c.state, COALESCE(c.session_id,'') AS session_id,
			        COALESCE(c.branch_name,'') AS branch_name,
			        COALESCE(c.head_sha,'') AS head_sha,
			        COALESCE(c.backend,'') AS backend,
			        COALESCE(c.workspace_id,'') AS workspace_id,
			        COALESCE(w.provider,'server') AS provider,
			        COALESCE(w.device_id,'') AS device_id,
			        COALESCE(w.root_path,'') AS root_path,
			        COALESCE(w.root_key,'') AS root_key
			   FROM project_checkpoints c
			   LEFT JOIN session_map_workspaces w ON w.id = c.workspace_id AND w.tenant_id = c.tenant_id
			  WHERE c.id = $1 AND c.tenant_id = $2 AND COALESCE(c.user_id,'') = $3`,
			cid, smTenantID(claims), claims.UserID)
		if err != nil {
			slog.Error("checkpoint restore: ownership lookup failed", "error", err, "id", cid)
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

		loc := checkpointLocatorFromRow(owned)
		if loc.Provider == smProviderClient && !deviceWriteAllowed(r.Context(), loc.ID) {
			JSONWithCode(w, http.StatusForbidden, "device_write_required", nil,
				"grant write access to this project before restoring a checkpoint")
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
					"a git operation ("+op+") is in progress; finish or abort it before restoring")
				return
			}
		}

		force, _ := body["force"].(bool)
		mode, _ := body["mode"].(string)
		mode = strings.ToLower(strings.TrimSpace(mode))
		stashDirty, _ := body["stash_dirty"].(bool)
		checkpointBranch := strings.TrimSpace(stringOf(owned["branch_name"]))
		checkpointHead := strings.TrimSpace(stringOf(owned["head_sha"]))
		checkpointBackend := strings.TrimSpace(stringOf(owned["backend"]))
		currentBranch, currentHead := currentGitRef(r.Context(), root)
		sameLane := checkpointBackend == "plain" ||
			(checkpointBranch != "" && checkpointBranch == currentBranch) ||
			(checkpointBranch == "" && checkpointHead != "" && checkpointHead == currentHead) ||
			(checkpointBranch == "" && checkpointHead == "" && currentBranch == "")
		switched := false
		if loc.Provider != smProviderClient && !sameLane && !(force && mode != "switch") {
			if mode != "switch" {
				JSONWithCode(w, http.StatusConflict, "checkpoint_branch_mismatch",
					map[string]interface{}{
						"checkpoint_branch": checkpointBranch,
						"checkpoint_head":   checkpointHead,
						"current_branch":    currentBranch,
						"current_head":      currentHead,
						"action_required":   "switch",
					},
					"checkpoint belongs to another branch; switch to it (or send mode=force) before restoring")
				return
			}
			if !gitWorktreeClean(r.Context(), root) {
				if !stashDirty {
					JSONWithCode(w, http.StatusConflict, "checkpoint_dirty_worktree",
						map[string]interface{}{"action_required": "stash"},
						"working tree is not clean; stash/commit changes before switching branches")
					return
				}
				if err := gitStashDirty(r.Context(), root, "chiron: before restore "+cid); err != nil {
					JSONWithCode(w, http.StatusConflict, "checkpoint_stash_failed", nil, err.Error())
					return
				}
			}
			if err := gitSwitchTo(r.Context(), root, checkpointBranch, checkpointHead); err != nil {
				JSONWithCode(w, http.StatusConflict, "checkpoint_switch_failed",
					map[string]interface{}{
						"checkpoint_branch": checkpointBranch,
						"checkpoint_head":   checkpointHead,
					}, err.Error())
				return
			}
			switched = true
			currentBranch, currentHead = currentGitRef(r.Context(), root)
			if !((checkpointBranch != "" && checkpointBranch == currentBranch) ||
				(checkpointBranch == "" && checkpointHead != "" && checkpointHead == currentHead)) {
				JSONWithCode(w, http.StatusConflict, "checkpoint_switch_mismatch",
					map[string]interface{}{
						"checkpoint_branch": checkpointBranch,
						"checkpoint_head":   checkpointHead,
						"current_branch":    currentBranch,
						"current_head":      currentHead,
					}, "git switch completed but HEAD does not match the checkpoint lane")
				return
			}
		}

		forward := map[string]interface{}{"checkpoint_id": cid}
		if loc.Provider == smProviderClient {
			forward["root"] = root
		}
		if v, ok := body["backend"]; ok {
			forward["backend"] = v
		}
		if v, ok := body["skip_backup"]; ok {
			forward["skip_backup"] = v
		}
		// pre-restore 备份需要知道"这是哪个会话/工作区"。
		if loc.Provider != smProviderClient {
			forward["session_id"] = kbText(body["session_id"])
			forward["workspace_id"] = kbText(body["workspace_id"])
		}
		if v, ok := body["allow_delete"]; ok {
			forward["allow_delete"] = v
		}
		if v, ok := body["paths"]; ok {
			forward["paths"] = v
		}

		// **plain 后端走本地还原**（P7-3）：DB 清单 + 意图文件 + 文件写删都在 Go。
		// git 后端本地实现会明确返回 not_supported，此时回退引擎转发。
		var result map[string]interface{}
		localOpts := RestoreLocalOptions{
			CheckpointID: cid,
			Backend:      stringOf(forward["backend"]),
			Root:         stringOf(forward["root"]),
			AllowDelete:  boolValueOf(forward["allow_delete"]),
			Paths:        restorePathList(forward["paths"]),
			SkipBackup:   boolValueOf(forward["skip_backup"]),
			// 身份与工作区：pre-restore 备份要按它们写检查点行。
			SessionID:   stringOf(forward["session_id"]),
			WorkspaceID: stringOf(forward["workspace_id"]),
			TenantID:    tenantStr(claims.TenantID),
			UserID:      claims.UserID,
		}
		local := RestoreCheckpointLocal(r.Context(), localOpts)
		if local.Status == http.StatusOK {
			result = local.Payload
		} else {
			slog.Warn("checkpoint restore failed (local)", "id", cid, "code", local.Code, "error", local.Error)
			db.AuditLog(r.Context(), claims.UserID, claims.TenantID, "checkpoint.restore.failed",
				"project_checkpoints:"+cid, "", remoteIP(r),
				map[string]any{"checkpoint_id": cid, "error": local.Code})
			JSON(w, local.Status, APIResponse{
				Success: false,
				Error:   local.Error,
				Code:    CodeRequestFailed,
			})
			return
		}
		if loc.Provider == smProviderClient {
			if ok, _ := result["ok"].(bool); ok {
				sctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				defer cancel()
				if err := syncProjectMirrorBack(sctx, smTenant(claims), claims.UserID, loc); err != nil {
					_, _ = db.GlobalDBManager.Execute(context.Background(),
						`UPDATE project_checkpoints SET applied_at = NULL WHERE id = $1`, cid)
					rollbackCtx, rollbackCancel := context.WithTimeout(context.Background(), 10*time.Minute)
					rollbackErr := rollbackClientMirror(rollbackCtx, python, result, root)
					rollbackCancel()
					detail := err.Error()
					if rollbackErr != nil {
						detail += "; mirror rollback failed: " + rollbackErr.Error()
					}
					db.AuditLog(r.Context(), claims.UserID, claims.TenantID, "checkpoint.restore.sync_failed",
						"project_checkpoints:"+cid, "", remoteIP(r),
						map[string]any{"checkpoint_id": cid})
					JSONWithCode(w, http.StatusConflict, "checkpoint_sync_failed", nil, detail)
					return
				}
			}
		}
		db.AuditLog(r.Context(), claims.UserID, claims.TenantID, "checkpoint.restore",
			"project_checkpoints:"+cid, "", remoteIP(r),
			map[string]any{
				"checkpoint_id": cid,
				"project_id":    loc.ID,
				"force":         body["force"] == true,
				"mode":          mode,
				"switched":      switched,
				"ok":            result["ok"],
				"written":       len(toAnySlice(result["written"])),
				"added":         len(toAnySlice(result["added"])),
				"deleted":       len(toAnySlice(result["deleted"])),
			})
		OK(w, result)
	}
}

func CheckpointPreflightHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, "missing auth context")
			return
		}
		cid := strings.TrimSpace(r.PathValue("cid"))
		if cid == "" || db.GlobalDBManager == nil {
			BadRequest(w, "checkpoint id is required")
			return
		}
		owned, err := db.GlobalDBManager.FetchOne(r.Context(),
			`SELECT c.id, c.state, COALESCE(c.branch_name,'') AS branch_name,
			        COALESCE(c.head_sha,'') AS head_sha,
			        COALESCE(c.workspace_id,'') AS workspace_id,
			        COALESCE(w.provider,'server') AS provider,
			        COALESCE(w.device_id,'') AS device_id,
			        COALESCE(w.root_path,'') AS root_path,
			        COALESCE(w.root_key,'') AS root_key
			   FROM project_checkpoints c
			   LEFT JOIN session_map_workspaces w ON w.id = c.workspace_id AND w.tenant_id = c.tenant_id
			  WHERE c.id = $1 AND c.tenant_id = $2 AND COALESCE(c.user_id,'') = $3`,
			cid, smTenantID(claims), claims.UserID)
		if err != nil {
			InternalError(w, "lookup failed")
			return
		}
		if owned == nil {
			NotFound(w, "checkpoint not found")
			return
		}
		loc := checkpointLocatorFromRow(owned)
		root, err := checkpointRootForLocator(r.Context(), claims, loc)
		if err != nil {
			JSONWithCode(w, http.StatusConflict, "checkpoint_root_unavailable", nil, err.Error())
			return
		}
		targetBranch := strings.TrimSpace(stringOf(owned["branch_name"]))
		targetHead := strings.TrimSpace(stringOf(owned["head_sha"]))
		backend := strings.TrimSpace(stringOf(owned["backend"]))
		currentBranch, currentHead := "", ""
		clean := true
		if loc.Provider != smProviderClient {
			currentBranch, currentHead = currentGitRef(r.Context(), root)
			clean = gitWorktreeClean(r.Context(), root)
		}
		sameLane := backend == "plain" ||
			(targetBranch != "" && targetBranch == currentBranch) ||
			(targetBranch == "" && targetHead != "" && targetHead == currentHead) ||
			(targetBranch == "" && targetHead == "" && currentBranch == "")
		action := "none"
		if !sameLane {
			if loc.Provider == smProviderClient {
				action = "unsupported"
			} else if !clean {
				action = "stash"
			} else {
				action = "switch"
			}
		}
		OK(w, map[string]interface{}{
			"checkpoint_id":     cid,
			"checkpoint_branch": targetBranch,
			"checkpoint_head":   targetHead,
			"current_branch":    currentBranch,
			"current_head":      currentHead,
			"clean":             clean,
			"same_lane":         sameLane,
			"branch_exists":     gitBranchExists(r.Context(), root, targetBranch),
			"action_required":   action,
		})
	}
}

func rollbackClientMirror(ctx context.Context, python *engine.PythonClient, result map[string]interface{}, root string) error {
	pre, _ := result["pre_restore"].(map[string]interface{})
	if pre == nil {
		return errors.New("no pre-restore checkpoint available")
	}
	sessionID, _ := pre["session_id"].(string)
	kind, _ := pre["kind"].(string)
	repoKey, _ := pre["repo_key"].(string)
	seq := intOf(pre["seq"])
	if sessionID == "" || kind == "" || seq <= 0 {
		return errors.New("pre-restore checkpoint is incomplete")
	}
	id := checkpointID(sessionID, int64(seq), kind, repoKey)
	// **本地回滚**（P7-3）：两条后端都能还原了，回滚不再绕引擎。
	// 回滚必须 `AllowDelete`（把还原时新增的文件收回）且 `SkipBackup`
	// （否则每次回滚都再拍一张快照，无限套娃）。
	// `python` 参数保留只为不改调用方签名。
	_ = python
	restore := RestoreCheckpointLocal(ctx, RestoreLocalOptions{
		CheckpointID: id,
		Root:         root,
		AllowDelete:  true,
		SkipBackup:   true,
	})
	if restore.Status != http.StatusOK {
		return errors.New("rollback restore failed: " + restore.Error)
	}
	return nil
}

func toAnySlice(v interface{}) []interface{} {
	if list, ok := v.([]interface{}); ok {
		return list
	}
	return nil
}
