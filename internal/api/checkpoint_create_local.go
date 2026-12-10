package api

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/id"
)

// 创建检查点（plain 后端）的 Go 实现。
//
// 对应 Python `attempt_checkpoint` 的 plain 分支。分层与还原对称：
//
//	agent.CreatePlainSnapshot  扫工作区 + 落 CAS（纯文件操作，可测）
//	本文件                     DB 行写入（`project_checkpoints` + `checkpoint_untracked`）
//
// **为什么先做 plain**：它不需要影子 git 仓库，而且是 pre-restore 备份的前提——
// 没有"能创建检查点"，还原就没有回滚点。
//
// 写入用**一个事务**：检查点行与清单必须一致。分成两次写一旦中途失败，
// 会留下"有行没清单"（还原时 file_count > manifest → 409，检查点变砖）
// 或"有清单没行"（孤儿清单永不回收）。

// CheckpointCreateOptions 是创建入参。
type CheckpointCreateOptions struct {
	Root string
	// Backend 为空表示自动判定（目录里有 .git 就是 git）。
	Backend     string
	SessionID   string
	WorkspaceID string
	TenantID    string
	UserID      string
	Kind        string
	Label       string
	// StateDir 为空时用 checkpointStateDir()。
	StateDir string
}

// CheckpointCreateResult 是创建结果。
type CheckpointCreateResult struct {
	Payload map[string]any
	Status  int
	Code    string
	Error   string
}

// CreatePlainCheckpointLocal 拍一张 plain 检查点。
func CreatePlainCheckpointLocal(ctx context.Context, opts CheckpointCreateOptions) CheckpointCreateResult {
	if db.GlobalDBManager == nil {
		return CheckpointCreateResult{Status: http.StatusServiceUnavailable, Code: "db_unavailable",
			Error: "database unavailable"}
	}
	root := strings.TrimSpace(opts.Root)
	if root == "" {
		return CheckpointCreateResult{Status: http.StatusBadRequest, Code: "invalid_root",
			Error: "root is required"}
	}
	if !filepath.IsAbs(root) {
		return CheckpointCreateResult{Status: http.StatusBadRequest, Code: "invalid_root",
			Error: "root must be absolute"}
	}

	stateDir := strings.TrimSpace(opts.StateDir)
	if stateDir == "" {
		stateDir = checkpointStateDir()
	}
	// **状态目录必须在工作区之外**：放在里面会被自己扫进快照，
	// 而且还原时会把自己的存储当成用户文件删掉。
	stateAbs, stateErr := filepath.Abs(stateDir)
	if stateErr == nil {
		rootAbs, rootErr := filepath.Abs(root)
		if rootErr == nil && isPathWithin(stateAbs, rootAbs) {
			return CheckpointCreateResult{Status: http.StatusConflict,
				Code:  "state_dir_inside_root",
				Error: "checkpoint state directory must be outside the project root"}
		}
	}

	// 后端：显式指定优先，否则看目录是不是 git 仓库。
	backend := resolveCheckpointBackend(opts.Backend, root)

	var plainSnapshot agent.PlainSnapshot
	var gitSnapshot agent.GitSnapshot
	if backend == CheckpointBackendGit {
		snap, snapErr := agent.CreateGitSnapshot(root, stateDir, opts.SessionID)
		if snapErr != nil {
			// 敏感文件被跟踪属于**拒绝**而不是故障：给 409 让用户去处理仓库。
			status := http.StatusInternalServerError
			code := "snapshot_failed"
			if strings.Contains(snapErr.Error(), "protected patterns") {
				status, code = http.StatusConflict, "tracked_secrets"
			}
			return CheckpointCreateResult{Status: status, Code: code, Error: snapErr.Error()}
		}
		gitSnapshot = snap
	} else {
		snap, snapErr := agent.CreatePlainSnapshot(root, filepath.Join(stateDir, "untracked"),
			agent.DefaultCheckpointLimits())
		if snapErr != nil {
			return CheckpointCreateResult{Status: http.StatusInternalServerError, Code: "snapshot_failed",
				Error: "cannot snapshot workspace: " + snapErr.Error()}
		}
		plainSnapshot = snap
	}

	checkpointID, idErr := id.UUID()
	if idErr != nil {
		return CheckpointCreateResult{Status: http.StatusInternalServerError, Code: "checkpoint_create_failed",
			Error: "cannot allocate checkpoint id"}
	}
	kind := strings.TrimSpace(opts.Kind)
	if kind == "" {
		kind = "manual"
	}
	seq, seqErr := nextCheckpointSeq(ctx, opts.SessionID)
	if seqErr != nil {
		return CheckpointCreateResult{Status: http.StatusInternalServerError, Code: "checkpoint_create_failed",
			Error: "cannot allocate checkpoint sequence"}
	}

	fileCount := plainSnapshot.FileCount
	byteSize := plainSnapshot.ByteSize
	commitSHA, treeSHA, headSHA, branchName := "", "", "", ""
	if backend == CheckpointBackendGit {
		fileCount = gitSnapshot.FileCount
		byteSize = gitSnapshot.ByteSize
		commitSHA = gitSnapshot.CommitSHA
		treeSHA = gitSnapshot.TreeSHA
		headSHA = gitSnapshot.HeadSHA
		branchName = gitSnapshot.Branch
	}

	insertErr := db.GlobalDBManager.WithTransaction(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO project_checkpoints
			   (id, tenant_id, user_id, workspace_id, session_id, seq, commit_sha, tree_sha,
			    head_sha, branch_name, ref_name, kind, state, label, file_count, byte_size, created_at)
			 VALUES ($1, $2, $3, $4, NULLIF($5,'')::varchar, $6, $7, $8,
			         NULLIF($9,'')::varchar, NULLIF($10,'')::varchar, $11, $12, 'ok', $13, $14, $15, NOW())`,
			checkpointID, opts.TenantID, opts.UserID, opts.WorkspaceID, opts.SessionID, seq,
			commitSHA, treeSHA, headSHA, branchName,
			checkpointRefName(opts.SessionID, seq), kind, strings.TrimSpace(opts.Label),
			fileCount, byteSize); err != nil {
			return err
		}
		// 清单只对 plain 有意义：git 检查点的内容在 tree 里，不重复存一份。
		for _, entry := range plainSnapshot.Entries {
			if _, err := tx.Exec(ctx,
				`INSERT INTO checkpoint_untracked (checkpoint_id, path, sha256, size)
				 VALUES ($1, $2, $3, $4)`,
				checkpointID, entry.Path, entry.SHA256, entry.Size); err != nil {
				return err
			}
		}
		return nil
	})
	if insertErr != nil {
		return CheckpointCreateResult{Status: http.StatusInternalServerError, Code: "checkpoint_create_failed",
			Error: "insert checkpoint failed: " + insertErr.Error()}
	}

	return CheckpointCreateResult{Status: http.StatusOK, Payload: map[string]any{
		"ok":                true,
		"id":                checkpointID,
		"seq":               seq,
		"kind":              kind,
		"backend":           backend,
		"file_count":        fileCount,
		"byte_size":         byteSize,
		"commit_sha":        commitSHA,
		"tree_sha":          treeSHA,
		"branch_name":       branchName,
		"skipped_secrets":   append([]string{}, plainSnapshot.SkippedSecrets...),
		"skipped_oversized": append([]string{}, plainSnapshot.SkippedOversized...),
	}}
}

// nextCheckpointSeq 取同一 session 的下一个序号。
func nextCheckpointSeq(ctx context.Context, sessionID string) (int64, error) {
	if strings.TrimSpace(sessionID) == "" {
		return 1, nil
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT COALESCE(MAX(seq), 0) + 1 AS next_seq
		   FROM project_checkpoints WHERE session_id = $1`, sessionID)
	if err != nil {
		return 0, err
	}
	if row == nil {
		return 1, nil
	}
	next := intOf(row["next_seq"])
	if next <= 0 {
		next = 1
	}
	return int64(next), nil
}

// checkpointRefName 生成 ref 名（`refs/chiron/<session>/<seq>`）。
//
// 列是 NOT NULL，plain 检查点不用 git 也必须有值：留空会让后续按 ref
// 查询的地方拿不到东西。保持与 git 后端同名规则，便于两类检查点统一处理。
func checkpointRefName(sessionID string, seq int64) string {
	session := strings.TrimSpace(sessionID)
	if session == "" {
		session = "manual"
	}
	return "refs/chiron/" + session + "/" + itoaKB(int(seq))
}

// isPathWithin 判断 child 是否在 parent 之内（含相等）。
func isPathWithin(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return !strings.HasPrefix(rel, "..")
}
