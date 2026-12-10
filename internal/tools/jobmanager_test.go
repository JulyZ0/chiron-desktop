package tools

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

// waitJobDone 轮询直到作业结束（或超时）。
func waitJobDone(t *testing.T, exec *Executor, jobID string, timeout time.Duration) map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		result, err := exec.Execute("job_output", map[string]any{"job_id": jobID})
		if err != nil {
			t.Fatalf("job_output 失败：%v", err)
		}
		status, _ := result["status"].(string)
		if status != JobStatusRunning {
			return result
		}
		if time.Now().After(deadline) {
			t.Fatalf("作业 %s 在 %v 内没有结束：%+v", jobID, timeout, result)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestRunInBackgroundAndOutput(t *testing.T) {
	exec := newTestWorkspace(t)
	command := "echo background-ok"
	result, err := exec.Execute("run_in_background", map[string]any{"command": command})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["error"] != nil {
		t.Fatalf("不该失败：%+v", result)
	}
	jobID, _ := result["job_id"].(string)
	if !IsJobID(jobID) {
		t.Fatalf("作业 ID 形状不对：%q", jobID)
	}
	if result["status"] != JobStatusStarted {
		t.Fatalf("状态应当是 %s：%+v", JobStatusStarted, result)
	}
	if !strings.Contains(result["note"].(string), "job_output") {
		t.Fatalf("note 应当提示用 job_output：%v", result["note"])
	}

	final := waitJobDone(t, exec, jobID, 20*time.Second)
	if final["status"] != JobStatusCompleted {
		t.Fatalf("应当完成：%+v", final)
	}
	if !strings.Contains(final["output"].(string), "background-ok") {
		t.Fatalf("输出不对：%q", final["output"])
	}
	if final["exit_code"] != 0 {
		t.Fatalf("exit_code 应当是 0：%+v", final["exit_code"])
	}
}

func TestJobOutputExitCodeFailure(t *testing.T) {
	exec := newTestWorkspace(t)
	command := "exit 7"
	if runtime.GOOS == "windows" {
		command = "exit /b 7"
	}
	result, _ := exec.Execute("run_in_background", map[string]any{"command": command})
	jobID := result["job_id"].(string)

	final := waitJobDone(t, exec, jobID, 20*time.Second)
	if final["status"] != JobStatusFailed {
		t.Fatalf("非零退出应当 failed：%+v", final)
	}
	if final["exit_code"] != 7 {
		t.Fatalf("exit_code 应当是 7：%+v", final["exit_code"])
	}
}

func TestJobKillRunning(t *testing.T) {
	exec := newTestWorkspace(t)
	command := "ping -n 20 127.0.0.1 > nul"
	if runtime.GOOS != "windows" {
		command = "sleep 20"
	}
	result, _ := exec.Execute("run_in_background", map[string]any{"command": command})
	jobID := result["job_id"].(string)

	// 等它真的跑起来（快进程会在这个空档里结束）。
	time.Sleep(300 * time.Millisecond)
	killResult, err := exec.Execute("job_kill", map[string]any{"job_id": jobID})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if killResult["status"] != JobStatusCancelled {
		t.Fatalf("应当 cancelled：%+v", killResult)
	}

	final := waitJobDone(t, exec, jobID, 20*time.Second)
	if final["status"] != JobStatusCancelled {
		t.Fatalf("杀完之后查询应当是 cancelled：%+v", final)
	}

	// 再杀一次：已经结束 → 明确报错（不再是 cancelled）。
	again, _ := exec.Execute("job_kill", map[string]any{"job_id": jobID})
	if again["error"] == nil || !strings.Contains(again["error"].(string), "already finished") {
		t.Fatalf("重复 kill 应当报 already finished：%+v", again)
	}
}

func TestJobUnknownAndMissingArgs(t *testing.T) {
	exec := newTestWorkspace(t)
	for _, tool := range []string{"job_output", "job_kill"} {
		result, err := exec.Execute(tool, map[string]any{"job_id": "job-0000000000"})
		if err != nil {
			t.Fatalf("%s 失败：%v", tool, err)
		}
		if result["error"] == nil || !strings.Contains(result["error"].(string), "unknown job") {
			t.Fatalf("%s 未知作业应当报错：%+v", tool, result)
		}
		if _, err := exec.Execute(tool, map[string]any{}); err == nil {
			t.Fatalf("%s 缺 job_id 应当报错", tool)
		}
	}
	if _, err := exec.Execute("run_in_background", map[string]any{}); err != nil {
		t.Fatalf("缺 command 应当返回错误形状而不是 Go 错误：%v", err)
	}
	empty, _ := exec.Execute("run_in_background", map[string]any{"command": "  "})
	if empty["error"] == nil {
		t.Fatalf("空白 command 应当报错：%+v", empty)
	}
}

func TestJobList(t *testing.T) {
	exec := newTestWorkspace(t)
	exec.sessionID = "s-list"
	first, _ := exec.Execute("run_in_background", map[string]any{"command": "echo one"})
	second, _ := exec.Execute("run_in_background", map[string]any{"command": "echo two"})
	_ = waitJobDone(t, exec, first["job_id"].(string), 20*time.Second)
	_ = waitJobDone(t, exec, second["job_id"].(string), 20*time.Second)

	list, err := exec.Execute("job_list", nil)
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if list["error"] != nil {
		t.Fatalf("不该失败：%+v", list)
	}
	// BuildJobList 的 jobs 是 []map[string]any（不是 []any）。
	jobs, ok := list["jobs"].([]map[string]any)
	if !ok {
		t.Fatalf("jobs 字段缺失或类型不对：%T", list["jobs"])
	}
	if len(jobs) < 2 {
		t.Fatalf("应当至少两条：%+v", jobs)
	}
	if count, ok := list["count"].(int); !ok || count < 2 {
		t.Fatalf("count 不对：%+v", list["count"])
	}
	for _, entry := range jobs {
		if entry["job_id"] == "" || entry["job_id"] == nil {
			t.Fatalf("条目应当带 job_id：%+v", entry)
		}
	}
}

func TestCappedBuffer(t *testing.T) {
	buffer := &cappedBuffer{limit: 10}
	if _, err := buffer.Write([]byte("0123456789abcdef")); err != nil {
		t.Fatalf("写失败：%v", err)
	}
	text := buffer.String()
	if !strings.Contains(text, "0123456789") {
		t.Fatalf("保留内容不对：%q", text)
	}
	if !strings.Contains(text, "truncated at 10 bytes") {
		t.Fatalf("应当标注截断：%q", text)
	}
	if buffer.overflowed != true {
		t.Fatal("应当标记溢出")
	}

	small := &cappedBuffer{limit: 100}
	_, _ = small.Write([]byte("ok"))
	if small.String() != "ok" || small.overflowed {
		t.Fatalf("未超限不该截断：%q", small.String())
	}
}

func TestJobManagerTracksLimit(t *testing.T) {
	manager := NewJobManager(t.TempDir())
	manager.max = 2
	first := manager.Start("echo a", "s")
	second := manager.Start("echo b", "s")
	third := manager.Start("echo c", "s")
	time.Sleep(300 * time.Millisecond)

	if snapshot := manager.Snapshot(first); snapshot.HasLocal {
		t.Fatalf("被挤出登记表的作业不该还能查到：%s", first)
	}
	for _, id := range []string{second, third} {
		if !manager.Snapshot(id).HasLocal {
			t.Fatalf("%s 应当还在登记表里", id)
		}
	}
}
