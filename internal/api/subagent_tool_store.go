package api

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/subagent"
)

// subagentToolDB 是子代理工具需要的三件事（可注入，便于测试）。
type subagentToolDB interface {
	FetchOne(ctx context.Context, sql string, args ...interface{}) (map[string]interface{}, error)
	FetchAll(ctx context.Context, sql string, args ...interface{}) ([]map[string]interface{}, error)
	Execute(ctx context.Context, sql string, args ...interface{}) (int64, error)
}

// subagentToolStore 是 `list/read/rerun/resume_subagent` 四个工具的数据面。
//
// 查询走 subagent_runs / subagent_run_steps 两张表，访问控制复用
// subagent.RunAccessClause（租户 + 本人/公开 + 根会话）。rerun/resume 在
// 本进程里用 agent.RunSubagent 重新执行，并把新运行写回同一张表。
type subagentToolStore struct {
	sessionID string
	tenant    string
	userID    string
	chat      agent.ChatTurnFunc
	runner    agent.ToolRunner
	depth     int
	store     subagentToolDB
}

func (s *subagentToolStore) db() subagentToolDB {
	if s.store != nil {
		return s.store
	}
	if db.GlobalDBManager != nil {
		return db.GlobalDBManager
	}
	return nil
}

func (s *subagentToolStore) List(ctx context.Context, limit int) (map[string]any, error) {
	store := s.db()
	if store == nil {
		return map[string]any{"ok": false, "error": subagent.FormatStoreUnavailable}, nil
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := store.FetchAll(ctx, `
		SELECT id, COALESCE(parent_run_id, '') AS parent_run_id, depth,
		       COALESCE(profile_name, '') AS profile_name, status,
		       COALESCE(summary, '') AS summary, input_tokens, output_tokens, steps,
		       redacted_count, COALESCE(error, '') AS error,
		       artifacts, write_paths, created_at
		  FROM subagent_runs
		 WHERE tenant_id = $1
		   AND (user_id = $2 OR user_id IS NULL)
		 ORDER BY created_at DESC
		 LIMIT $3`, s.tenant, s.userID, limit)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return subagent.BuildSubagentList(rows, "", limit).Dict(), nil
}

func (s *subagentToolStore) Read(ctx context.Context, runID string, includeSteps bool, maxSteps int) (map[string]any, error) {
	store := s.db()
	if store == nil {
		return map[string]any{"ok": false, "error": subagent.FormatStoreUnavailable}, nil
	}
	row, err := store.FetchOne(ctx, subagent.ReadRunSQL,
		runID, s.tenant, s.userID, s.sessionID)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	if row == nil {
		return map[string]any{"ok": false, "error": subagent.FormatRunNotFound(runID)}, nil
	}
	var steps []map[string]any
	if includeSteps {
		steps, err = store.FetchAll(ctx, subagent.ReadStepsSQL,
			runID, subagent.ClampReadMaxSteps(maxSteps))
		if err != nil {
			return map[string]any{"ok": false, "error": subagent.ErrStepsUnavailable + ": " + err.Error()}, nil
		}
	}
	return subagent.BuildSubagentRunResult(row, steps, includeSteps).Dict(), nil
}

func (s *subagentToolStore) Rerun(ctx context.Context, runID, taskOverride string) (map[string]any, error) {
	row, failure := s.loadRun(ctx, runID)
	if failure != nil {
		return failure, nil
	}
	status := stringOf(row["status"])
	if !subagent.IsRerunnable(status) {
		return map[string]any{
			"ok":    false,
			"error": fmt.Sprintf("subagent run is %s; only finished runs can be rerun", status),
		}, nil
	}
	if s.chat == nil || s.runner == nil {
		return map[string]any{
			"ok":    false,
			"error": "subagent rerun unavailable: local runtime is not attached",
		}, nil
	}
	task := strings.TrimSpace(taskOverride)
	if task == "" {
		task = strings.TrimSpace(stringOf(row["task"]))
	}
	if task == "" {
		return map[string]any{"ok": false, "error": "rerun target has no task to replay"}, nil
	}

	parentSession := stringOf(row["root_session_id"])
	if parentSession == "" {
		parentSession = s.sessionID
	}
	depth := intOf(row["depth"]) + 1
	newID := fmt.Sprintf("%s-rr-%d", runID, time.Now().UnixNano())
	store := s.db()
	if _, err := store.Execute(ctx, subagent.SubagentRunInsertSQL,
		newID, parentSession, "", runID, depth, s.tenant, s.userID, "",
		stringOf(row["profile_name"]), task, "running", false, "[]"); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	_, _ = store.Execute(ctx, subagent.SubagentRerunOfSQL, newID, runID)

	outcome, runErr := agent.RunSubagent(ctx, agent.SubagentSpec{
		Task: task, Depth: depth, Chat: s.chat, Runner: s.runner,
	})
	s.finishRun(ctx, newID, outcome, runErr)

	payload := outcome.Dict()
	payload["ok"] = runErr == nil
	payload["run_id"] = newID
	payload["rerun_of"] = runID
	payload["depth"] = depth
	if runErr != nil {
		payload["error"] = runErr.Error()
	}
	return payload, nil
}

func (s *subagentToolStore) Resume(ctx context.Context, runID, instruction string, atStep int) (map[string]any, error) {
	row, failure := s.loadRun(ctx, runID)
	if failure != nil {
		return failure, nil
	}
	if s.chat == nil || s.runner == nil {
		return map[string]any{
			"ok":    false,
			"error": "subagent resume unavailable: local runtime is not attached",
		}, nil
	}
	store := s.db()
	steps, err := store.FetchAll(ctx, subagent.ReadStepsSQL, runID, 200)
	if err != nil {
		return map[string]any{"ok": false, "error": subagent.ErrStepsUnavailable + ": " + err.Error()}, nil
	}
	resumed := subagent.BuildResumeContext(steps, runID, atStep, 200, subagent.ResumeDefaultMaxChars, nil)
	task := strings.TrimSpace(resumed.Text)
	if instruction = strings.TrimSpace(instruction); instruction != "" {
		task += "\n\n当前指令：" + instruction
	}
	if task == "" {
		return map[string]any{"ok": false, "error": "no steps to resume from"}, nil
	}

	parentSession := stringOf(row["root_session_id"])
	if parentSession == "" {
		parentSession = s.sessionID
	}
	depth := intOf(row["depth"]) + 1
	newID := fmt.Sprintf("%s-rs-%d", runID, time.Now().UnixNano())
	if _, err := store.Execute(ctx, subagent.SubagentRunInsertSQL,
		newID, parentSession, "", runID, depth, s.tenant, s.userID, "",
		stringOf(row["profile_name"]), task, "running", false, "[]"); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	_, _ = store.Execute(ctx, subagent.SubagentResumedFromSQL, newID, runID, atStep)

	outcome, runErr := agent.RunSubagent(ctx, agent.SubagentSpec{
		Task: task, Depth: depth, Chat: s.chat, Runner: s.runner,
	})
	s.finishRun(ctx, newID, outcome, runErr)

	payload := outcome.Dict()
	payload["ok"] = runErr == nil
	payload["run_id"] = newID
	payload["resumed_from"] = runID
	payload["resume_at_step"] = atStep
	payload["used_steps"] = resumed.UsedSteps
	payload["dropped_steps"] = resumed.DroppedSteps
	if runErr != nil {
		payload["error"] = runErr.Error()
	}
	return payload, nil
}

// loadRun 取一次运行的可见性检查结果；失败时返回可直接回灌的工具结果。
func (s *subagentToolStore) loadRun(ctx context.Context, runID string) (map[string]any, map[string]any) {
	store := s.db()
	if store == nil {
		return nil, map[string]any{"ok": false, "error": subagent.FormatStoreUnavailable}
	}
	row, err := store.FetchOne(ctx, `
		SELECT id, status, COALESCE(task, '') AS task,
		       COALESCE(profile_name, '') AS profile_name,
		       COALESCE(root_session_id, '') AS root_session_id, depth
		  FROM subagent_runs
		 WHERE id = $1 AND tenant_id = $2 AND (user_id = $3 OR user_id IS NULL)`,
		runID, s.tenant, s.userID)
	if err != nil {
		return nil, map[string]any{"ok": false, "error": err.Error()}
	}
	if row == nil {
		return nil, map[string]any{"ok": false, "error": subagent.FormatRunNotFound(runID)}
	}
	return row, nil
}

// finishRun 把本地执行结果写回运行表。
func (s *subagentToolStore) finishRun(ctx context.Context, runID string, outcome agent.SubagentOutcome, runErr error) {
	store := s.db()
	if store == nil {
		return
	}
	status := "completed"
	errText := ""
	if runErr != nil {
		status = "failed"
		errText = runErr.Error()
	}
	_, _ = store.Execute(ctx, subagent.SubagentRunFinishSQL,
		runID, status, outcome.Content, "text", "[]", 0, 0, outcome.Turns, 0, 0, errText)
}
