package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

// 检查点还原的 Go 编排（`/v1/checkpoints/{id}/restore`）。
//
// 分层：
//
//	agent.RestorePlainDirectory  纯文件操作（写/删/受保护路径/空目录清理）
//	agent.Begin/FinishRestoreIntent  崩溃可观测性
//	本文件                         DB 读取 + 完整性校验 + 意图生命周期 + 分支判定
//
// **只处理 plain（非 git）后端**：git 后端要接影子仓库与分支切换，本轮没做，
// 会明确回 `checkpoint_git_restore_not_supported`，而不是静默按 plain 处理——
// 那会把用户的 git 工作树当成普通目录乱写。
const (
	// CheckpointBackendPlain 表示非 git 目录快照。
	CheckpointBackendPlain = "plain"
	// CheckpointBackendGit 表示 git 快照。
	CheckpointBackendGit = "git"
)

// RestoreLocalOptions 是本地还原的入参。
type RestoreLocalOptions struct {
	CheckpointID string
	// Backend 为空表示自动判定（目录里有 `.git` 就是 git）。
	Backend string
	// Root 覆盖工作区根（客户端提供时优先）。
	Root string
	// Paths 非空时只还原这些相对路径。
	Paths []string
	// AllowDelete 允许删除"快照里没有"的文件。
	AllowDelete bool
	// SkipBackup 为 true 时不拍 pre-restore 备份。
	SkipBackup bool
	// 身份与工作区信息：pre-restore 备份要按它们写检查点行。
	SessionID   string
	WorkspaceID string
	TenantID    string
	UserID      string
}

// ShouldBackupBeforeRestore 判断这次还原是否需要先拍快照。
//
// 对齐 Python 的条件：**只有"整体还原"才自动备份**——
// `paths` 非空（部分还原）或 `allow_delete`（会删文件）时调用方已经在做
// 精细操作，自动备份反而会堆出一串无意义的检查点；显式 `skip_backup` 也尊重。
func ShouldBackupBeforeRestore(opts RestoreLocalOptions) bool {
	if opts.SkipBackup {
		return false
	}
	if len(opts.Paths) > 0 {
		return false
	}
	if opts.AllowDelete {
		return false
	}
	return strings.TrimSpace(opts.WorkspaceID) != ""
}

// RestoreLocalResult 是本地还原结果。
type RestoreLocalResult struct {
	Payload map[string]any
	Status  int
	Code    string
	Error   string
}

// RestoreCheckpointLocal 执行一次 plain 还原。
func RestoreCheckpointLocal(ctx context.Context, opts RestoreLocalOptions) RestoreLocalResult {
	if db.GlobalDBManager == nil {
		return RestoreLocalResult{Status: http.StatusServiceUnavailable, Code: "db_unavailable",
			Error: "database unavailable"}
	}
	// 列名以 `0001_authoritative_baseline.sql` 为准：`project_checkpoints` 里
	// **没有** `backend` / `repo_key`，后端只能由「请求显式指定 + 目录是不是 git」推出来。
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT id, COALESCE(state,'') AS state, COALESCE(tree_sha,'') AS tree_sha,
		        COALESCE(session_id,'') AS session_id, COALESCE(file_count,0) AS file_count,
		        COALESCE(head_sha,'') AS head_sha, COALESCE(workspace_id,'') AS workspace_id
		   FROM project_checkpoints WHERE id = $1`, opts.CheckpointID)
	if err != nil {
		// 读库失败**不能**报成 404：那会让用户以为检查点被删了。
		return RestoreLocalResult{Status: http.StatusInternalServerError, Code: "checkpoint_read_failed",
			Error: "cannot read checkpoint"}
	}
	if row == nil {
		return RestoreLocalResult{Status: http.StatusNotFound, Code: "checkpoint_not_found",
			Error: "checkpoint not found"}
	}
	if state := strings.TrimSpace(kbText(row["state"])); state != "" && state != "ok" {
		return RestoreLocalResult{Status: http.StatusConflict, Code: "checkpoint_state",
			Error: "checkpoint state is " + state + ", not 'ok'"}
	}

	root := strings.TrimSpace(opts.Root)
	if root == "" {
		root = workspaceRootPath(ctx, kbText(row["workspace_id"]))
	}
	if root == "" {
		return RestoreLocalResult{Status: http.StatusConflict, Code: "workspace_root_missing",
			Error: "workspace has no root path"}
	}
	if !filepath.IsAbs(root) {
		return RestoreLocalResult{Status: http.StatusBadRequest, Code: "invalid_root",
			Error: "trusted root must be absolute"}
	}

	backend := resolveCheckpointBackend(opts.Backend, root)

	// git 后端：内容在 tree 里，用 `git cat-file` 取；不读 untracked 清单。
	treeSHA := strings.TrimSpace(kbText(row["tree_sha"]))
	if backend == CheckpointBackendGit && treeSHA == "" {
		return RestoreLocalResult{Status: http.StatusConflict, Code: "checkpoint_tree_missing",
			Error: "git checkpoint has no tree sha"}
	}

	var manifest map[string]string
	if backend == CheckpointBackendPlain {
		var manifestErr error
		manifest, manifestErr = loadCheckpointManifest(ctx, opts.CheckpointID)
		if manifestErr != nil {
			return RestoreLocalResult{Status: http.StatusInternalServerError, Code: "manifest_read_failed",
				Error: "cannot read checkpoint manifest"}
		}
		// **不完整清单拒绝还原**：按缺损清单还原会把"清单里没记录的文件"当成
		// 该删的，等于删用户数据。Python 侧同样 409。
		expected := intOf(row["file_count"])
		if expected > len(manifest) {
			return RestoreLocalResult{Status: http.StatusConflict, Code: "manifest_incomplete",
				Error: "checkpoint file manifest is incomplete: refusing to restore a partial snapshot"}
		}
	}

	// **pre-restore 备份**：先给自己留一个回滚点，再动用户文件。
	// 备份失败**不阻断还原**（与 Python 一致）：这时候用户已经决定要还原，
	// 拦住他只会让人更被动；但要把失败原因带回结果里。
	var preRestore map[string]any
	if ShouldBackupBeforeRestore(opts) {
		backup := CreatePlainCheckpointLocal(ctx, CheckpointCreateOptions{
			Root:        root,
			SessionID:   opts.SessionID,
			WorkspaceID: opts.WorkspaceID,
			TenantID:    opts.TenantID,
			UserID:      opts.UserID,
			Kind:        "pre_restore",
			Label:       "restore " + opts.CheckpointID,
		})
		if backup.Status == http.StatusOK {
			preRestore = map[string]any{
				"id":         backup.Payload["id"],
				"seq":        backup.Payload["seq"],
				"kind":       "pre_restore",
				"file_count": backup.Payload["file_count"],
			}
		} else {
			preRestore = map[string]any{"error": backup.Code, "detail": backup.Error}
		}
	}

	stateDir := checkpointStateDir()
	intent, intentErr := agent.BeginRestoreIntent(stateDir, opts.CheckpointID,
		strings.TrimSpace(kbText(row["head_sha"])), root, strings.TrimSpace(kbText(row["tree_sha"])))
	if intentErr != nil {
		// 意图写不进去**不阻断**还原（与 Python 一致）：这是可观测性，不是正确性。
		intent = nil
	}

	var result agent.PlainRestoreResult
	if backend == CheckpointBackendGit {
		gitResult, restoreErr := agent.RestoreGitTree(agent.GitRestoreOptions{
			Root:        root,
			TreeSHA:     treeSHA,
			Paths:       opts.Paths,
			AllowDelete: opts.AllowDelete,
		})
		if restoreErr != nil {
			return RestoreLocalResult{Status: http.StatusConflict, Code: "checkpoint_restore_failed",
				Error: restoreErr.Error()}
		}
		result = gitResult
	} else {
		result = agent.RestorePlainDirectory(agent.PlainRestoreOptions{
			Root:        root,
			Manifest:    manifest,
			StoreRoot:   filepath.Join(stateDir, "untracked"),
			Paths:       opts.Paths,
			AllowDelete: opts.AllowDelete,
		})
	}
	if intent != nil {
		agent.FinishRestoreIntent(stateDir)
	}

	payload := result.Dict()
	payload["ok"] = len(result.Failed) == 0
	payload["checkpoint_id"] = opts.CheckpointID
	payload["root"] = root
	payload["backend"] = backend
	if preRestore != nil {
		payload["pre_restore"] = preRestore
	}
	return RestoreLocalResult{Status: http.StatusOK, Payload: payload}
}

// loadCheckpointManifest 读 rel → sha256 清单。
func loadCheckpointManifest(ctx context.Context, checkpointID string) (map[string]string, error) {
	if db.GlobalDBManager == nil {
		return nil, nil
	}
	rows, err := db.GlobalDBManager.FetchAll(ctx,
		`SELECT path, sha256 FROM checkpoint_untracked WHERE checkpoint_id = $1`, checkpointID)
	if err != nil {
		return nil, err
	}
	manifest := make(map[string]string, len(rows))
	for _, row := range rows {
		path := strings.TrimSpace(kbText(row["path"]))
		digest := strings.TrimSpace(kbText(row["sha256"]))
		if path == "" || digest == "" {
			continue
		}
		manifest[path] = digest
	}
	return manifest, nil
}

// boolValueOf 从 map 里取布尔值（缺省 false）。
func boolValueOf(value any) bool {
	if flag, ok := value.(bool); ok {
		return flag
	}
	return false
}

// restorePathList 取 paths 参数（`[]string` 或 `[]any` 都认）。
//
// 不复用 `stringSliceOf`：包内已有同名函数服务于 git 凭据，语义不同
// （那边会把空串保留）。这里只保留非空路径。
func restorePathList(value any) []string {
	switch typed := value.(type) {
	case []string:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if strings.TrimSpace(item) != "" {
				out = append(out, item)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, text)
			}
		}
		return out
	}
	return nil
}

// workspaceRootPath 查工作区根目录。
func workspaceRootPath(ctx context.Context, workspaceID string) string {
	if db.GlobalDBManager == nil || strings.TrimSpace(workspaceID) == "" {
		return ""
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT COALESCE(root_path,'') AS root_path FROM session_map_workspaces WHERE id = $1`, workspaceID)
	if err != nil || row == nil {
		return ""
	}
	return strings.TrimSpace(kbText(row["root_path"]))
}

// resolveCheckpointBackend 判定后端。
//
// **显式优先，其次看目录**：请求里写了 `plain`/`git` 就以它为准（客户端知道
// 检查点是怎么拍的）；没写就看 root 下有没有 `.git`。
// 「看起来像 git 但检查点是 plain」这种组合是存在的（用户删了 .git），
// 所以显式参数必须能覆盖自动判定。
func resolveCheckpointBackend(explicit, root string) string {
	switch strings.ToLower(strings.TrimSpace(explicit)) {
	case CheckpointBackendPlain:
		return CheckpointBackendPlain
	case CheckpointBackendGit:
		return CheckpointBackendGit
	}
	if info, err := os.Stat(filepath.Join(root, ".git")); err == nil && info.IsDir() {
		return CheckpointBackendGit
	}
	return CheckpointBackendPlain
}
