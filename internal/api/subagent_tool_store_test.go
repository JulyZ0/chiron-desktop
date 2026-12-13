package api

import (
	"context"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
)

type fakeSubagentToolDB struct {
	one      map[string]any
	all      []map[string]any
	sqls     []string
	executes int
}

func (f *fakeSubagentToolDB) FetchOne(ctx context.Context, sql string, args ...interface{}) (map[string]interface{}, error) {
	f.sqls = append(f.sqls, sql)
	return f.one, nil
}

func (f *fakeSubagentToolDB) FetchAll(ctx context.Context, sql string, args ...interface{}) ([]map[string]interface{}, error) {
	f.sqls = append(f.sqls, sql)
	return f.all, nil
}

func (f *fakeSubagentToolDB) Execute(ctx context.Context, sql string, args ...interface{}) (int64, error) {
	f.sqls = append(f.sqls, sql)
	f.executes++
	return 1, nil
}

func subagentRunRow() map[string]any {
	return map[string]any{
		"id":              "run_1",
		"parent_run_id":   "",
		"depth":           1,
		"profile_name":    "general",
		"status":          "completed",
		"summary":         "done",
		"input_tokens":    10,
		"output_tokens":   5,
		"steps":           2,
		"redacted_count":  0,
		"error":           "",
		"artifacts":       "[]",
		"write_paths":     "[]",
		"created_at":      time.Now(),
		"task":            "整理日志",
		"root_session_id": "s1",
	}
}

func TestSubagentToolStoreList(t *testing.T) {
	db := &fakeSubagentToolDB{all: []map[string]any{subagentRunRow()}}
	store := &subagentToolStore{store: db, sessionID: "s1", tenant: "1", userID: "u1"}

	result, err := store.List(context.Background(), 10)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if result["count"] != 1 {
		t.Fatalf("count = %v", result["count"])
	}
	runs, _ := result["runs"].([]map[string]any)
	if len(runs) != 1 || runs[0]["run_id"] != "run_1" {
		t.Fatalf("runs = %+v", result["runs"])
	}
}

func TestSubagentToolStoreRead(t *testing.T) {
	db := &fakeSubagentToolDB{
		one: subagentRunRow(),
		all: []map[string]any{{
			"seq": 1, "kind": "assistant", "role": "assistant",
			"tool_name": "", "tool_call_id": "", "content": "hi", "truncated": false,
		}},
	}
	store := &subagentToolStore{store: db, sessionID: "s1", tenant: "1", userID: "u1"}

	result, err := store.Read(context.Background(), "run_1", true, 20)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if result["run_id"] != "run_1" {
		t.Fatalf("run_id = %v", result["run_id"])
	}
	steps, _ := result["steps"].([]map[string]any)
	if len(steps) != 1 {
		t.Fatalf("steps = %+v", result["steps"])
	}
}

func TestSubagentToolStoreRuntimeUnavailable(t *testing.T) {
	db := &fakeSubagentToolDB{one: subagentRunRow()}
	store := &subagentToolStore{store: db, sessionID: "s1", tenant: "1", userID: "u1"}

	rerun, err := store.Rerun(context.Background(), "run_1", "")
	if err != nil {
		t.Fatalf("Rerun: %v", err)
	}
	if rerun["ok"] != false || rerun["error"] == "" {
		t.Fatalf("rerun 应当结构化拒绝：%+v", rerun)
	}

	resume, err := store.Resume(context.Background(), "run_1", "继续", -1)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if resume["ok"] != false || resume["error"] == "" {
		t.Fatalf("resume 应当结构化拒绝：%+v", resume)
	}
}

type fakeSubagentRunner struct{ calls int }

func (r *fakeSubagentRunner) Run(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
	r.calls++
	return map[string]any{"ok": true}, nil
}

func TestSubagentToolStoreRerunAndResumeExecute(t *testing.T) {
	row := subagentRunRow()
	db := &fakeSubagentToolDB{
		one: row,
		all: []map[string]any{{
			"seq": 1, "kind": "assistant", "role": "assistant",
			"tool_name": "", "tool_call_id": "", "content": "已读日志", "truncated": false,
		}},
	}
	chat := func(ctx context.Context, messages []map[string]any) (agent.ChatTurn, error) {
		return agent.ChatTurn{Content: "完成"}, nil
	}
	runner := &fakeSubagentRunner{}
	store := &subagentToolStore{
		store: db, sessionID: "s1", tenant: "1", userID: "u1",
		chat: chat, runner: runner,
	}

	rerun, err := store.Rerun(context.Background(), "run_1", "重跑一次")
	if err != nil {
		t.Fatalf("Rerun: %v", err)
	}
	if rerun["ok"] != true || rerun["rerun_of"] != "run_1" {
		t.Fatalf("rerun = %+v", rerun)
	}

	resume, err := store.Resume(context.Background(), "run_1", "继续收尾", -1)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if resume["ok"] != true || resume["resumed_from"] != "run_1" {
		t.Fatalf("resume = %+v", resume)
	}
	if resume["used_steps"] != 1 {
		t.Fatalf("resume 应带 1 步上下文：%+v", resume)
	}
}
