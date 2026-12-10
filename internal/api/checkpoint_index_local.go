package api

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

// 检查点索引操作（stage / reset）的本地实现。
//
// 对应 Python `checkpoints.checkpoint_index`：
//
//	mode ∈ {stage, reset}，paths 必填
//	plain 检查点 → 409（没有 git 索引可动）
//	取索引补丁 → 存补丁库 → 执行 stage/reset
//
// **为什么 plain 要拒绝**：plain 快照根本不进 git 索引，此时"暂存"没有对象可动；
// 静默返回成功会让 UI 显示一个假的暂存状态。
func runCheckpointIndexLocal(ctx context.Context, checkpointID, mode string, paths []string,
	root string) (agent.IndexResult, error) {

	if !agent.IsValidIndexMode(mode) {
		return agent.IndexResult{}, fmt.Errorf("mode must be 'stage' or 'reset'")
	}
	if len(paths) == 0 {
		return agent.IndexResult{}, fmt.Errorf("paths is required")
	}

	backend, err := checkpointBackendOf(ctx, checkpointID)
	if err != nil {
		return agent.IndexResult{}, err
	}
	if backend == CheckpointBackendPlain {
		return agent.IndexResult{}, fmt.Errorf(
			"plain checkpoint: the project has no git index to update")
	}
	if strings.TrimSpace(root) == "" {
		return agent.IndexResult{}, fmt.Errorf("workspace has no root path")
	}
	if !filepath.IsAbs(root) {
		return agent.IndexResult{}, fmt.Errorf("trusted root must be absolute")
	}

	patch, patchErr := agent.GitIndexPatch(root, paths)
	if patchErr != nil {
		return agent.IndexResult{}, patchErr
	}
	result := agent.IndexResult{Mode: strings.ToLower(strings.TrimSpace(mode)), Patch: patch}
	if len(patch) > agent.MaxIndexPatchBytes {
		result.PatchTruncated = true
		result.Patch = patch[:agent.MaxIndexPatchBytes]
	}

	// 补丁进库：失败不阻断操作（补丁是给人核对用的，不是数据源），但要记在结果里。
	patchRoot := filepath.Join(checkpointStateDir(), "patches")
	if sha, putErr := agent.PutIndexPatch(patchRoot, checkpointID, result.Patch); putErr == nil {
		result.PatchSHA = sha
	}

	done, failed := agent.ApplyIndexAction(root, result.Mode, paths)
	result.Done = done
	result.Failed = failed
	return result, nil
}

// checkpointBackendOf 判定检查点后端。
//
// `project_checkpoints` 没有 backend 列（见 DDL），所以只能按工作区目录判定：
// 工作区不是 git 仓库 → 该检查点就是 plain。
func checkpointBackendOf(ctx context.Context, checkpointID string) (string, error) {
	if db.GlobalDBManager == nil {
		return "", fmt.Errorf("database unavailable")
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT COALESCE(w.root_path,'') AS root_path
		   FROM project_checkpoints c
		   LEFT JOIN session_map_workspaces w ON w.id = c.workspace_id
		  WHERE c.id = $1`, checkpointID)
	if err != nil {
		return "", fmt.Errorf("cannot read checkpoint")
	}
	if row == nil {
		return "", fmt.Errorf("checkpoint not found")
	}
	return resolveCheckpointBackend("", kbText(row["root_path"])), nil
}
