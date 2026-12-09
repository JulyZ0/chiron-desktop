package api

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

type ProjectCheckpoint struct {
	ID            string `json:"id"`
	Seq           int64  `json:"seq"`
	Kind          string `json:"kind"`
	State         string `json:"state"`
	Label         string `json:"label"`
	CommitSHA     string `json:"commit_sha"`
	RefName       string `json:"ref_name"`
	BranchName    string `json:"branch_name"`
	Backend       string `json:"backend,omitempty"`
	HeadSHA       string `json:"head_sha,omitempty"`
	LaneID        string `json:"lane_id,omitempty"`
	SegmentID     int    `json:"segment_id"`
	Trigger       string `json:"trigger,omitempty"`
	ParentNodeID  string `json:"parent_node_id,omitempty"`
	BranchFrom    string `json:"branch_from,omitempty"`
	HeadBefore    string `json:"head_before,omitempty"`
	HeadAfter     string `json:"head_after,omitempty"`
	BranchChanged bool   `json:"branch_changed,omitempty"`
	Exactness     string `json:"exactness,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	FileCount     int    `json:"file_count"`
	SkippedCount  int    `json:"skipped_count"`
	ByteSize      int64  `json:"byte_size"`
	ErrorCode     string `json:"error_code,omitempty"`
	ErrorMsg      string `json:"error_msg,omitempty"`
	AppliedAt     string `json:"applied_at,omitempty"`
	CreatedAt     string `json:"created_at"`
}

func (h *SessionMapHandler) ListProjectCheckpoints(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireProject(w, r); !ok {
		return
	}
	if db.GlobalDBManager == nil {
		logAndRespond(w, nil, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	wsID := strings.TrimSpace(r.PathValue("id"))

	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	cursor := strings.TrimSpace(r.URL.Query().Get("cursor"))

	args := []interface{}{wsID, smTenantID(claims), claims.UserID}
	where := `workspace_id = $1 AND tenant_id = $2 AND COALESCE(user_id,'') = $3`
	if sessionID != "" {
		args = append(args, sessionID)
		where += ` AND session_id = $` + strconv.Itoa(len(args))
	}
	if cursor != "" {
		parts := strings.SplitN(cursor, "|", 3)
		if len(parts) != 3 || parts[0] == "" || parts[2] == "" {
			BadRequest(w, "invalid cursor")
			return
		}
		base := len(args)
		args = append(args, parts[0], parts[1], parts[2])
		where += fmt.Sprintf(
			` AND (created_at, seq, id) < ($%d::timestamptz, $%d::bigint, $%d)`,
			base+1, base+2, base+3,
		)
	}
	args = append(args, limit+1)
	limitPlaceholder := "$" + strconv.Itoa(len(args))

	rows, err := db.GlobalDBManager.FetchAll(r.Context(),
		`SELECT id, seq, kind, state, label, commit_sha, ref_name,
		        COALESCE(branch_name,'') AS branch_name,
		        COALESCE(backend,'') AS backend,
		        COALESCE(head_sha,'') AS head_sha,
		        COALESCE(lane_id,'') AS lane_id,
		        COALESCE(segment_id,0) AS segment_id,
		        COALESCE(trigger,'') AS trigger,
		        COALESCE(parent_node_id,'') AS parent_node_id,
		        COALESCE(branch_from,'') AS branch_from,
		        COALESCE(head_before,'') AS head_before,
		        COALESCE(head_after,'') AS head_after,
		        COALESCE(branch_changed,false) AS branch_changed,
		        COALESCE(exactness,'') AS exactness,
		        COALESCE(session_id,'') AS session_id,
		        COALESCE(file_count,0) AS file_count,
		        COALESCE(skipped_count,0) AS skipped_count,
		        COALESCE(byte_size,0) AS byte_size,
		        COALESCE(error_code,'') AS error_code,
		        COALESCE(error_msg,'') AS error_msg,
		        applied_at, created_at
		   FROM project_checkpoints
		  WHERE `+where+`
		  ORDER BY created_at DESC, seq DESC, id DESC
		  LIMIT `+limitPlaceholder, args...)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "could not read checkpoints")
		return
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	nextCursor := ""
	if hasMore && len(rows) > 0 {
		nextCursor = checkpointCursorOf(rows[len(rows)-1])
	}

	out := make([]ProjectCheckpoint, 0, len(rows))
	for _, row := range rows {
		out = append(out, ProjectCheckpoint{
			ID:            stringOf(row["id"]),
			Seq:           int64(intOf(row["seq"])),
			Kind:          stringOf(row["kind"]),
			State:         stringOf(row["state"]),
			Label:         stringOf(row["label"]),
			CommitSHA:     stringOf(row["commit_sha"]),
			RefName:       stringOf(row["ref_name"]),
			BranchName:    stringOf(row["branch_name"]),
			Backend:       stringOf(row["backend"]),
			HeadSHA:       stringOf(row["head_sha"]),
			LaneID:        stringOf(row["lane_id"]),
			SegmentID:     intOf(row["segment_id"]),
			Trigger:       stringOf(row["trigger"]),
			ParentNodeID:  stringOf(row["parent_node_id"]),
			BranchFrom:    stringOf(row["branch_from"]),
			HeadBefore:    stringOf(row["head_before"]),
			HeadAfter:     stringOf(row["head_after"]),
			BranchChanged: boolOf(row["branch_changed"]),
			Exactness:     stringOf(row["exactness"]),
			SessionID:     stringOf(row["session_id"]),
			FileCount:     intOf(row["file_count"]),
			SkippedCount:  intOf(row["skipped_count"]),
			ByteSize:      int64(intOf(row["byte_size"])),
			ErrorCode:     stringOf(row["error_code"]),
			ErrorMsg:      stringOf(row["error_msg"]),
			AppliedAt:     smTimeOf(row["applied_at"]),
			CreatedAt:     smTimeOf(row["created_at"]),
		})
	}
	lanes := []map[string]interface{}{}
	if rows, err := db.GlobalDBManager.FetchAll(r.Context(),
		`SELECT l.id, l.repo_key, l.branch_name, l.detached_sha,
		        COUNT(c.id) AS node_count,
		        MAX(c.created_at) AS last_node_at
		   FROM checkpoint_lanes l
		   LEFT JOIN project_checkpoints c
		     ON c.lane_id = l.id AND c.tenant_id = l.tenant_id
		  WHERE l.workspace_id = $1 AND l.tenant_id = $2
		  GROUP BY l.id, l.repo_key, l.branch_name, l.detached_sha
		  ORDER BY last_node_at DESC NULLS LAST`,
		wsID, smTenantID(claims)); err == nil {
		for _, row := range rows {
			lanes = append(lanes, map[string]interface{}{
				"id":           stringOf(row["id"]),
				"repo_key":     stringOf(row["repo_key"]),
				"branch_name":  stringOf(row["branch_name"]),
				"detached_sha": stringOf(row["detached_sha"]),
				"node_count":   intOf(row["node_count"]),
				"last_node_at": smTimeOf(row["last_node_at"]),
			})
		}
	} else {
		slog.Warn("checkpoint lanes query failed", "workspace", wsID, "error", err)
	}

	transitions := []map[string]interface{}{}
	if rows, err := db.GlobalDBManager.FetchAll(r.Context(),
		`SELECT id, from_node_id, to_node_id, kind,
		        from_branch, to_branch, from_head, to_head,
		        detected_by, created_at
		   FROM checkpoint_transitions
		  WHERE workspace_id = $1 AND tenant_id = $2
		  ORDER BY created_at DESC
		  LIMIT 500`,
		wsID, smTenantID(claims)); err == nil {
		for _, row := range rows {
			transitions = append(transitions, map[string]interface{}{
				"id":           stringOf(row["id"]),
				"from_node_id": stringOf(row["from_node_id"]),
				"to_node_id":   stringOf(row["to_node_id"]),
				"kind":         stringOf(row["kind"]),
				"from_branch":  stringOf(row["from_branch"]),
				"to_branch":    stringOf(row["to_branch"]),
				"from_head":    stringOf(row["from_head"]),
				"to_head":      stringOf(row["to_head"]),
				"detected_by":  stringOf(row["detected_by"]),
				"created_at":   smTimeOf(row["created_at"]),
			})
		}
	} else {
		slog.Warn("checkpoint transitions query failed", "workspace", wsID, "error", err)
	}

	OK(w, map[string]interface{}{
		"checkpoints": out,
		"lanes":       lanes,
		"transitions": transitions,
		"has_more":    hasMore,
		"next_cursor": nextCursor,
		"stats":       checkpointAverages(r.Context(), wsID),
	})
}

const ingestUntrackedMax = 5000

type ingestUntrackedEntry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type ingestRawFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Mode   string `json:"mode"`
	Size   int64  `json:"size"`
}

type ingestAds struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type ingestFsMeta struct {
	Path      string      `json:"path"`
	Kind      string      `json:"kind"`
	Mode      int         `json:"mode"`
	Size      int64       `json:"size"`
	MtimeNS   *int64      `json:"mtime_ns"`
	LinkGroup string      `json:"link_group"`
	ACLSHA256 string      `json:"acl_sha256"`
	ADS       []ingestAds `json:"ads"`
}

type ingestCheckpointBody struct {
	SessionID     string                 `json:"session_id"`
	TurnID        string                 `json:"turn_id"`
	Seq           int64                  `json:"seq"`
	Kind          string                 `json:"kind"`
	CommitSHA     string                 `json:"commit_sha"`
	TreeSHA       string                 `json:"tree_sha"`
	ParentSHA     string                 `json:"parent_sha"`
	HeadSHA       string                 `json:"head_sha"`
	RefName       string                 `json:"ref_name"`
	BranchName    string                 `json:"branch_name"`
	Backend       string                 `json:"backend"`
	RepoKey       string                 `json:"repo_key"`
	Trigger       string                 `json:"trigger"`
	HeadBefore    string                 `json:"head_before"`
	HeadAfter     string                 `json:"head_after"`
	BranchBefore  string                 `json:"branch_before"`
	BranchAfter   string                 `json:"branch_after"`
	BranchChanged bool                   `json:"branch_changed"`
	Exactness     string                 `json:"exactness"`
	GitConfig     map[string]string      `json:"git_config"`
	FileCount     int                    `json:"file_count"`
	SkippedCount  int                    `json:"skipped_count"`
	ByteSize      int64                  `json:"byte_size"`
	State         string                 `json:"state"`
	Error         string                 `json:"error"`
	ErrorCode     string                 `json:"error_code"`
	Untracked     []ingestUntrackedEntry `json:"untracked"`
	RawFiles      []ingestRawFile        `json:"raw_files"`
	FsMetadata    []ingestFsMeta         `json:"fs_metadata"`
}

func checkpointCursorOf(row map[string]interface{}) string {
	var ts string
	switch t := row["created_at"].(type) {
	case time.Time:
		ts = t.UTC().Format(time.RFC3339Nano)
	case string:
		ts = t
	default:
		ts = fmt.Sprint(t)
	}
	return fmt.Sprintf("%s|%d|%s", ts, intOf(row["seq"]), stringOf(row["id"]))
}

func checkpointID(sessionID string, seq int64, kind, repoKey string) string {
	raw := fmt.Sprintf("%s|%d|%s", sessionID, seq, kind)
	if repoKey != "" {
		raw += "|" + repoKey
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])[:32]
}

func checkpointLaneID(workspaceID, repoKey, branchName, detachedSHA string) string {
	sum := md5.Sum([]byte(strings.Join([]string{
		workspaceID, repoKey, branchName, detachedSHA,
	}, "|")))
	return hex.EncodeToString(sum[:])
}

func ensureCheckpointLane(ctx context.Context, tenantID int, userID, workspaceID, repoKey, branchName, detachedSHA string) (string, error) {
	laneID := checkpointLaneID(workspaceID, repoKey, branchName, detachedSHA)
	_, err := db.GlobalDBManager.Exec(ctx,
		`INSERT INTO checkpoint_lanes
		   (id, tenant_id, user_id, workspace_id, repo_key, branch_name, detached_sha,
		    created_at, last_seen_at)
		 VALUES ($1,$2,NULLIF($3,''),$4,$5,$6,$7,NOW(),NOW())
		 ON CONFLICT (workspace_id, repo_key, branch_name, detached_sha)
		 DO UPDATE SET last_seen_at = NOW()`,
		laneID, tenantID, userID, workspaceID, repoKey, branchName, detachedSHA)
	if err != nil {
		return "", err
	}
	return laneID, nil
}

type checkpointNode struct {
	ID         string
	LaneID     string
	SegmentID  int
	BranchName string
	HeadSHA    string
	TurnID     string
}

func checkpointTransitionID(fromNodeID, toNodeID string) string {
	sum := sha256.Sum256([]byte(fromNodeID + "|" + toNodeID))
	return hex.EncodeToString(sum[:])[:32]
}

func IngestProjectCheckpoint(w http.ResponseWriter, r *http.Request) {
	var body ingestCheckpointBody
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid request")
		return
	}
	body.SessionID = strings.TrimSpace(body.SessionID)
	body.Kind = strings.TrimSpace(body.Kind)
	body.CommitSHA = strings.TrimSpace(body.CommitSHA)
	body.TreeSHA = strings.TrimSpace(body.TreeSHA)
	body.RefName = strings.TrimSpace(body.RefName)
	body.BranchName = strings.TrimSpace(body.BranchName)
	body.Trigger = strings.ToLower(strings.TrimSpace(body.Trigger))
	body.HeadBefore = strings.TrimSpace(body.HeadBefore)
	body.HeadAfter = strings.TrimSpace(body.HeadAfter)
	body.BranchBefore = strings.TrimSpace(body.BranchBefore)
	body.BranchAfter = strings.TrimSpace(body.BranchAfter)
	body.Exactness = strings.ToLower(strings.TrimSpace(body.Exactness))
	if body.Trigger == "" {
		body.Trigger = body.Kind
	}
	switch body.Trigger {
	case "pre_turn", "post_turn", "pre_restore", "branch_leave", "branch_enter", "detected_switch", "manual":
	default:
		body.Trigger = body.Kind
	}
	switch body.Exactness {
	case "legacy", "code", "selective":
	default:
		body.Exactness = "code"
	}
	body.Backend = strings.ToLower(strings.TrimSpace(body.Backend))
	body.RepoKey = strings.TrimSpace(body.RepoKey)
	body.State = strings.TrimSpace(body.State)
	body.Error = strings.TrimSpace(body.Error)
	body.ErrorCode = strings.TrimSpace(body.ErrorCode)
	if body.Backend != "" && body.Backend != "git" && body.Backend != "plain" {
		body.Backend = ""
	}
	if len(body.RepoKey) > 64 {
		body.RepoKey = body.RepoKey[:64]
	}
	if body.State == "" {
		body.State = "ok"
	}
	if body.SessionID == "" || body.Kind == "" {
		BadRequest(w, "session_id and kind are required")
		return
	}
	if body.State == "ok" && (body.CommitSHA == "" || body.TreeSHA == "" || body.RefName == "") {
		BadRequest(w, "commit_sha, tree_sha and ref_name are required when state is ok")
		return
	}
	if body.Seq <= 0 {
		BadRequest(w, "seq must be positive")
		return
	}
	if len(body.Untracked) > ingestUntrackedMax {
		BadRequest(w, fmt.Sprintf("too many untracked entries (max %d)", ingestUntrackedMax))
		return
	}
	if len(body.RawFiles) > ingestUntrackedMax {
		BadRequest(w, fmt.Sprintf("too many raw files (max %d)", ingestUntrackedMax))
		return
	}
	if db.GlobalDBManager == nil {
		JSON(w, http.StatusServiceUnavailable, APIResponse{Success: false, Error: "database unavailable"})
		return
	}

	ws, err := db.GlobalDBManager.FetchOne(r.Context(),
		`SELECT w.id AS workspace_id, w.tenant_id AS tenant_id, COALESCE(w.user_id,'') AS user_id
		   FROM session_map_nodes n
		   JOIN session_map_workspaces w ON w.id = n.workspace_id
		  WHERE n.session_id = $1 AND n.edge_kind = 'project'
		  LIMIT 1`, body.SessionID)
	if err != nil {
		slog.Error("checkpoint ingest: session project lookup failed", "error", err, "session", body.SessionID)
		InternalError(w, "lookup failed")
		return
	}
	if ws == nil {
		OK(w, map[string]interface{}{"stored": false, "reason": "session has no bound project"})
		return
	}

	wsID := stringOf(ws["workspace_id"])
	tenantID := intOf(ws["tenant_id"])
	userID := stringOf(ws["user_id"])

	ctx := r.Context()
	nodeBranch := firstNonEmpty(body.BranchAfter, body.BranchName)
	nodeHead := firstNonEmpty(body.HeadAfter, body.HeadSHA)
	detachedSHA := ""
	if nodeBranch == "" && nodeHead != "" {
		detachedSHA = nodeHead
	}
	laneID, err := ensureCheckpointLane(
		ctx, tenantID, userID, wsID, body.RepoKey, nodeBranch, detachedSHA,
	)
	if err != nil {
		slog.Error("checkpoint ingest: ensure lane failed", "error", err)
		InternalError(w, "store failed")
		return
	}
	prev, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT id, COALESCE(lane_id,'') AS lane_id,
		        COALESCE(segment_id,0) AS segment_id,
		        COALESCE(branch_name,'') AS branch_name,
		        COALESCE(head_sha,'') AS head_sha,
		        COALESCE(turn_id,'') AS turn_id
		   FROM project_checkpoints
		  WHERE workspace_id = $1 AND session_id = $2
		  ORDER BY created_at DESC, seq DESC
		  LIMIT 1`, wsID, body.SessionID)
	if err != nil {
		slog.Error("checkpoint ingest: previous node lookup failed", "error", err)
		InternalError(w, "store failed")
		return
	}
	segmentID := 0
	parentNodeID := ""
	branchFrom := ""
	branchChanged := body.BranchChanged
	prevLane := ""
	if prev != nil {
		prevLane = stringOf(prev["lane_id"])
		prevSegment := intOf(prev["segment_id"])
		prevBranch := stringOf(prev["branch_name"])
		if prevLane == laneID {
			segmentID = prevSegment
			parentNodeID = stringOf(prev["id"])
		} else {
			segmentID = prevSegment + 1
			branchFrom = prevBranch
			if prevTurn := stringOf(prev["turn_id"]); prevTurn != "" && body.TurnID != "" && prevTurn == body.TurnID {
				branchChanged = true
			}
		}
	}

	tx, err := db.GlobalDBManager.Begin(ctx)
	if err != nil {
		slog.Error("checkpoint ingest: begin tx failed", "error", err)
		InternalError(w, "store failed")
		return
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	}()
	cpID := checkpointID(body.SessionID, body.Seq, body.Kind, body.RepoKey)
	headBefore := firstNonEmpty(body.HeadBefore, body.HeadSHA)
	gitConfigJSON := "{}"
	if len(body.GitConfig) > 0 {
		if encoded, err := json.Marshal(body.GitConfig); err == nil {
			gitConfigJSON = string(encoded)
		} else {
			slog.Warn("checkpoint ingest: git_config marshal failed", "error", err, "id", cpID)
		}
	}

	tag, err := tx.Exec(ctx,
		`INSERT INTO project_checkpoints
		   (id, tenant_id, user_id, workspace_id, session_id, turn_id, seq,
		    commit_sha, tree_sha, parent_sha, head_sha, ref_name, branch_name,
		    backend, repo_key, lane_id, segment_id, trigger, parent_node_id,
		    branch_from, head_before, head_after, branch_changed, exactness, kind,
		    state, error_code, error_msg, label,
		    file_count, skipped_count, byte_size, git_config, created_at)
		 VALUES ($1,$2,NULLIF($3,''),$4,$5,NULLIF($6,''),$7,$8,$9,NULLIF($10,''),NULLIF($11,''),
		         $12,$13,$14,$15,$16,$17,$18,NULLIF($19,''),$20,$21,$22,$23,$24,$25,
		         $26,NULLIF($27,''),NULLIF($28,''),'',$29,$30,$31,$32::jsonb,NOW())
		 ON CONFLICT (id) DO UPDATE SET
		   workspace_id = EXCLUDED.workspace_id,
		   session_id  = EXCLUDED.session_id,
		   turn_id     = EXCLUDED.turn_id,
		   commit_sha  = EXCLUDED.commit_sha,
		   tree_sha    = EXCLUDED.tree_sha,
		   parent_sha  = EXCLUDED.parent_sha,
		   head_sha    = EXCLUDED.head_sha,
		   ref_name    = EXCLUDED.ref_name,
		   branch_name = EXCLUDED.branch_name,
		   backend     = EXCLUDED.backend,
		   repo_key    = EXCLUDED.repo_key,
		   lane_id     = EXCLUDED.lane_id,
		   segment_id  = EXCLUDED.segment_id,
		   trigger     = EXCLUDED.trigger,
		   parent_node_id = EXCLUDED.parent_node_id,
		   branch_from = EXCLUDED.branch_from,
		   head_before = EXCLUDED.head_before,
		   head_after  = EXCLUDED.head_after,
		   branch_changed = EXCLUDED.branch_changed,
		   exactness   = EXCLUDED.exactness,
		   state       = EXCLUDED.state,
		   error_code  = EXCLUDED.error_code,
		   error_msg   = EXCLUDED.error_msg,
		   file_count  = EXCLUDED.file_count,
		   skipped_count = EXCLUDED.skipped_count,
		   byte_size   = EXCLUDED.byte_size,
		   git_config  = EXCLUDED.git_config,
		   created_at  = EXCLUDED.created_at,
		   applied_at  = NULL
		 -- 成功记录只能被"同一个 commit / 同一个项目"的重试覆盖。
		 -- 只按 (session, seq, kind) 判重时，seq 因仓库切换而回退会让**不同的**
		 -- 快照撞上同一行：tree/ref 被换掉、清单却按 DO NOTHING 合并，时间线
		 -- 出现树与清单不属于同一时刻的混合点。失败记录仍允许升级为成功。
		 WHERE (EXCLUDED.state = 'ok' AND (
		          project_checkpoints.state <> 'ok'
		          OR (project_checkpoints.commit_sha = EXCLUDED.commit_sha
		              AND project_checkpoints.workspace_id = EXCLUDED.workspace_id)))
		    OR (EXCLUDED.state <> 'ok' AND project_checkpoints.state <> 'ok')`,
		cpID, tenantID, userID, wsID, body.SessionID, body.TurnID, body.Seq,
		body.CommitSHA, body.TreeSHA, body.ParentSHA, body.HeadSHA, body.RefName, body.BranchName,
		body.Backend, body.RepoKey, laneID, segmentID, body.Trigger,
		parentNodeID, branchFrom, headBefore, nodeHead, branchChanged, body.Exactness, body.Kind,
		body.State, body.ErrorCode, body.Error,
		body.FileCount, body.SkippedCount, body.ByteSize, gitConfigJSON)
	if err != nil {
		_ = tx.Rollback(ctx)
		slog.Error("checkpoint ingest: insert failed", "error", err, "id", cpID)
		InternalError(w, "store failed")
		return
	}
	if tag.RowsAffected() == 0 {
		_ = tx.Rollback(ctx)
		JSONWithCode(w, http.StatusConflict, "checkpoint_conflict", nil,
			"checkpoint id already exists with a different commit/workspace")
		return
	}

	if prev != nil && prevLane != "" && prevLane != laneID {
		kind := "detected_switch"
		detectedBy := "external"
		if body.Trigger == "branch_enter" {
			kind = "branch_switch"
			detectedBy = "tool"
		}
		_, err = tx.Exec(ctx,
			`INSERT INTO checkpoint_transitions
			   (id, tenant_id, workspace_id, from_node_id, to_node_id, kind,
			    from_branch, to_branch, from_head, to_head, detected_by, created_at)
			 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,NOW())
			 ON CONFLICT (id) DO NOTHING`,
			checkpointTransitionID(stringOf(prev["id"]), cpID),
			tenantID, wsID, stringOf(prev["id"]), cpID, kind,
			stringOf(prev["branch_name"]), nodeBranch,
			stringOf(prev["head_sha"]), nodeHead, detectedBy)
		if err != nil {
			_ = tx.Rollback(ctx)
			slog.Error("checkpoint ingest: transition insert failed", "error", err, "id", cpID)
			InternalError(w, "store failed")
			return
		}
	}

	if _, err := tx.Exec(ctx,
		`DELETE FROM checkpoint_untracked WHERE checkpoint_id = $1`, cpID); err != nil {
		_ = tx.Rollback(ctx)
		slog.Error("checkpoint ingest: clear manifest failed", "error", err, "id", cpID)
		InternalError(w, "store failed")
		return
	}

	if len(body.Untracked) > 0 {
		const chunk = 500
		for start := 0; start < len(body.Untracked); start += chunk {
			end := start + chunk
			if end > len(body.Untracked) {
				end = len(body.Untracked)
			}
			args := make([]interface{}, 0, (end-start)*4)
			var sb strings.Builder
			sb.WriteString(`INSERT INTO checkpoint_untracked (checkpoint_id, path, sha256, size) VALUES `)
			for i, e := range body.Untracked[start:end] {
				if i > 0 {
					sb.WriteString(",")
				}
				base := len(args)
				sb.WriteString(fmt.Sprintf("($%d,$%d,$%d,$%d)", base+1, base+2, base+3, base+4))
				args = append(args, cpID, e.Path, e.SHA256, e.Size)
			}
			sb.WriteString(" ON CONFLICT DO NOTHING")
			if _, err := tx.Exec(ctx, sb.String(), args...); err != nil {
				_ = tx.Rollback(ctx)
				slog.Error("checkpoint ingest: untracked insert failed", "error", err, "id", cpID)
				JSON(w, http.StatusInternalServerError, APIResponse{
					Success: false, Error: "checkpoint ingest rolled back: untracked manifest failed",
					Code: CodeInternal,
				})
				return
			}
		}
	}

	if _, err := tx.Exec(ctx,
		`DELETE FROM checkpoint_raw_files WHERE checkpoint_id = $1`, cpID); err != nil {
		_ = tx.Rollback(ctx)
		slog.Error("checkpoint ingest: clear raw files failed", "error", err, "id", cpID)
		InternalError(w, "store failed")
		return
	}
	if len(body.RawFiles) > 0 {
		const chunk = 500
		for start := 0; start < len(body.RawFiles); start += chunk {
			end := start + chunk
			if end > len(body.RawFiles) {
				end = len(body.RawFiles)
			}
			args := make([]interface{}, 0, (end-start)*5)
			var sb strings.Builder
			sb.WriteString(`INSERT INTO checkpoint_raw_files (checkpoint_id, path, sha256, mode, size) VALUES `)
			for i, e := range body.RawFiles[start:end] {
				if i > 0 {
					sb.WriteString(",")
				}
				base := len(args)
				sb.WriteString(fmt.Sprintf("($%d,$%d,$%d,$%d,$%d)", base+1, base+2, base+3, base+4, base+5))
				args = append(args, cpID, e.Path, e.SHA256, e.Mode, e.Size)
			}
			if _, err := tx.Exec(ctx, sb.String(), args...); err != nil {
				_ = tx.Rollback(ctx)
				slog.Error("checkpoint ingest: raw files insert failed", "error", err, "id", cpID)
				InternalError(w, "store failed")
				return
			}
		}
	}

	if _, err := tx.Exec(ctx,
		`DELETE FROM checkpoint_fs_metadata WHERE checkpoint_id = $1`, cpID); err != nil {
		_ = tx.Rollback(ctx)
		slog.Error("checkpoint ingest: clear fs metadata failed", "error", err, "id", cpID)
		InternalError(w, "store failed")
		return
	}
	if len(body.FsMetadata) > 0 {
		const chunk = 500
		for start := 0; start < len(body.FsMetadata); start += chunk {
			end := start + chunk
			if end > len(body.FsMetadata) {
				end = len(body.FsMetadata)
			}
			args := make([]interface{}, 0, (end-start)*8)
			var sb strings.Builder
			sb.WriteString(`INSERT INTO checkpoint_fs_metadata
			   (checkpoint_id, path, kind, mode, size, mtime_ns, link_group, acl_sha256, ads_manifest) VALUES `)
			for i, e := range body.FsMetadata[start:end] {
				if i > 0 {
					sb.WriteString(",")
				}
				base := len(args)
				sb.WriteString(fmt.Sprintf(
					"($%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d::jsonb)",
					base+1, base+2, base+3, base+4, base+5, base+6, base+7, base+8, base+9,
				))
				var mtime interface{}
				if e.MtimeNS != nil {
					mtime = *e.MtimeNS
				}
				ads := "[]"
				if len(e.ADS) > 0 {
					if encoded, err := json.Marshal(e.ADS); err == nil {
						ads = string(encoded)
					}
				}
				args = append(args, cpID, e.Path, e.Kind, e.Mode, e.Size, mtime,
					e.LinkGroup, e.ACLSHA256, ads)
			}
			if _, err := tx.Exec(ctx, sb.String(), args...); err != nil {
				_ = tx.Rollback(ctx)
				slog.Error("checkpoint ingest: fs metadata insert failed", "error", err, "id", cpID)
				InternalError(w, "store failed")
				return
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		slog.Error("checkpoint ingest: commit failed", "error", err, "id", cpID)
		InternalError(w, "store failed")
		return
	}
	committed = true

	OK(w, map[string]interface{}{"stored": true, "id": cpID})
}
