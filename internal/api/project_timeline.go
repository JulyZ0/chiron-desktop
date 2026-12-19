package api

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	TimelineKindCommit     = "commit"
	TimelineKindCheckpoint = "checkpoint"
)

type TimelineEntry struct {
	Kind       string             `json:"kind"`
	At         string             `json:"at"`
	Commit     *ProjectCommit     `json:"commit,omitempty"`
	Checkpoint *ProjectCheckpoint `json:"checkpoint,omitempty"`
}

type ProjectTimeline struct {
	Entries         []TimelineEntry `json:"entries"`
	Repo            bool            `json:"repo"`
	GitMissing      bool            `json:"git_missing,omitempty"`
	CommitCount     int             `json:"commit_count"`
	CheckpointCount int             `json:"checkpoint_count"`
	Truncated       bool            `json:"truncated,omitempty"`
}

const (
	maxTimelineCommits     = 100
	maxTimelineCheckpoints = 100
)

func parseTimelineInstant(raw string) time.Time {
	value := strings.TrimSpace(raw)
	if value == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05Z0700"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC()
		}
	}
	return time.Time{}
}

func mergeTimeline(commits []ProjectCommit, checkpoints []ProjectCheckpoint) []TimelineEntry {
	entries := make([]TimelineEntry, 0, len(commits)+len(checkpoints))
	for i := range commits {
		commit := commits[i]
		entries = append(entries, TimelineEntry{
			Kind:   TimelineKindCommit,
			At:     parseTimelineInstant(commit.Date).Format(time.RFC3339),
			Commit: &commit,
		})
	}
	for i := range checkpoints {
		checkpoint := checkpoints[i]
		entries = append(entries, TimelineEntry{
			Kind:       TimelineKindCheckpoint,
			At:         parseTimelineInstant(checkpoint.CreatedAt).Format(time.RFC3339),
			Checkpoint: &checkpoint,
		})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		ti := parseTimelineInstant(entries[i].At)
		tj := parseTimelineInstant(entries[j].At)
		if ti.Equal(tj) {
			return entries[i].Kind == TimelineKindCheckpoint
		}
		return ti.After(tj)
	})
	return entries
}

func loadTimelineCheckpoints(
	ctx context.Context, wsID string, tenantID int16, userID string, limit int,
) ([]ProjectCheckpoint, error) {
	if limit <= 0 || limit > maxTimelineCheckpoints {
		limit = maxTimelineCheckpoints
	}
	rows, err := db.GlobalDBManager.FetchAll(ctx,
		`SELECT id, seq, kind, state, COALESCE(label,'') AS label,
		        COALESCE(commit_sha,'') AS commit_sha,
		        COALESCE(branch_name,'') AS branch_name,
		        COALESCE(head_sha,'') AS head_sha,
		        COALESCE(session_id,'') AS session_id,
		        COALESCE(file_count,0) AS file_count,
		        COALESCE(error_code,'') AS error_code,
		        COALESCE(error_msg,'') AS error_msg,
		        COALESCE(applied_at::text,'') AS applied_at,
		        to_char(created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"') AS created_at
		   FROM project_checkpoints
		  WHERE workspace_id = $1 AND tenant_id = $2 AND COALESCE(user_id,'') = $3
		  ORDER BY created_at DESC, seq DESC, id DESC
		  LIMIT $4`,
		wsID, tenantID, userID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectCheckpoint, 0, len(rows))
	for _, row := range rows {
		out = append(out, ProjectCheckpoint{
			ID:         stringOf(row["id"]),
			Seq:        int64(intOf(row["seq"])),
			Kind:       stringOf(row["kind"]),
			State:      stringOf(row["state"]),
			Label:      stringOf(row["label"]),
			CommitSHA:  stringOf(row["commit_sha"]),
			BranchName: stringOf(row["branch_name"]),
			HeadSHA:    stringOf(row["head_sha"]),
			SessionID:  stringOf(row["session_id"]),
			FileCount:  intOf(row["file_count"]),
			ErrorCode:  stringOf(row["error_code"]),
			ErrorMsg:   stringOf(row["error_msg"]),
			AppliedAt:  stringOf(row["applied_at"]),
			CreatedAt:  stringOf(row["created_at"]),
		})
	}
	return out, nil
}

func (h *SessionMapHandler) ProjectTimelineHandler(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.requireProject(w, r)
	if !ok {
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

	// 时间线只要「仓库标志 + 提交列表」：用 collectProjectCommits 一发取完，
	// 而不是 collectProjectLog 那 5～6 趟 git（每趟在 Windows GUI 宿主里都是一个
	// 控制台进程）。checkpoints 走 DB，没有子进程。
	log, err := collectProjectCommits(r.Context(), loc.RootPath, maxTimelineCommits)
	if err != nil {
		log = ProjectLog{Commits: []ProjectCommit{}}
	}
	checkpoints, err := loadTimelineCheckpoints(
		r.Context(), wsID, smTenantID(claims), claims.UserID, maxTimelineCheckpoints)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "could not read checkpoints")
		return
	}

	OK(w, ProjectTimeline{
		Entries:         mergeTimeline(log.Commits, checkpoints),
		Repo:            log.Repo,
		GitMissing:      log.GitMissing,
		CommitCount:     len(log.Commits),
		CheckpointCount: len(checkpoints),
	})
}
