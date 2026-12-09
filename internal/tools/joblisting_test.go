package tools

import (
	"strings"
	"testing"
)

func TestJobListConstants(t *testing.T) {
	if JobTaskStreamKey != "engine:tasks" {
		t.Fatalf("任务流键不对：%q", JobTaskStreamKey)
	}
	if JobTTLHours != 24 {
		t.Fatalf("TTL 应为 24 小时，实际 %d", JobTTLHours)
	}
	if JobListDefaultLimit != 20 {
		t.Fatalf("默认条数应为 20，实际 %d", JobListDefaultLimit)
	}
	if JobListMaxLimit != 100 {
		t.Fatalf("上限应为 100，实际 %d", JobListMaxLimit)
	}
	if JobListMaxOutputChars != 4096 {
		t.Fatalf("预览上限应为 4096，实际 %d", JobListMaxOutputChars)
	}
	if JobSessionDefault != "default" {
		t.Fatalf("默认会话不对：%q", JobSessionDefault)
	}
}

func TestJobIndexKey(t *testing.T) {
	if got := JobIndexKey("sess-1"); got != "job:index:sess-1" {
		t.Fatalf("格式不对：%q", got)
	}
	// **空会话用 default**
	if got := JobIndexKey(""); got != "job:index:default" {
		t.Fatalf("空会话应用 default：%q", got)
	}
}

// ---------- 解码 ----------

func TestDecodeJobValue(t *testing.T) {
	// 字符串原样
	if got := DecodeJobValue("hello"); got != "hello" {
		t.Fatalf("不该改：%q", got)
	}

	// bytes
	if got := DecodeJobValue([]byte("hello")); got != "hello" {
		t.Fatalf("bytes 应解码：%q", got)
	}

	// nil
	if got := DecodeJobValue(nil); got != "" {
		t.Fatalf("nil 应是空：%q", got)
	}

	// 数字字符串化
	if got := DecodeJobValue(42); got != "42" {
		t.Fatalf("数字应字符串化：%q", got)
	}
}

// **非法字节替换而不是报错**（与 Python errors="replace" 等价）。
func TestDecodeJobValueInvalidUTF8(t *testing.T) {
	// 截断的多字节序列
	got := DecodeJobValue([]byte{'a', 0xff, 'b'})

	if !strings.Contains(got, "a") || !strings.Contains(got, "b") {
		t.Fatalf("应保留可读部分：%q", got)
	}
	// 应含替换字符
	if !strings.ContainsRune(got, '\uFFFD') {
		t.Fatalf("应含替换字符：%q", got)
	}
}

// 中文应正确解码。
func TestDecodeJobValueChinese(t *testing.T) {
	got := DecodeJobValue([]byte("作业输出"))

	if got != "作业输出" {
		t.Fatalf("中文解码不对：%q", got)
	}
}

// ---------- 条数夹取 ----------

// **0 变成 20 而不是 1**。
func TestClampJobListLimit(t *testing.T) {
	// **0 → 默认 20**
	if got := ClampJobListLimit(0); got != JobListDefaultLimit {
		t.Fatalf("0 应变成 20：%d", got)
	}

	// 负数 → 1（不是默认）
	if got := ClampJobListLimit(-5); got != 1 {
		t.Fatalf("负数应夹到 1：%d", got)
	}
	if got := ClampJobListLimit(-1); got != 1 {
		t.Fatalf("-1 应夹到 1：%d", got)
	}

	// 正常值保留
	if got := ClampJobListLimit(50); got != 50 {
		t.Fatalf("应保留：%d", got)
	}

	// 超上限
	if got := ClampJobListLimit(500); got != JobListMaxLimit {
		t.Fatalf("应夹到上限：%d", got)
	}
	if got := ClampJobListLimit(JobListMaxLimit); got != JobListMaxLimit {
		t.Fatalf("恰好上限应保留：%d", got)
	}

	// 1 保留
	if got := ClampJobListLimit(1); got != 1 {
		t.Fatalf("1 应保留：%d", got)
	}
}

// ---------- 列表项 ----------

// **`output_truncated` 必须在截断前判断**。
func TestBuildJobListEntryOutputTruncation(t *testing.T) {
	long := strings.Repeat("x", JobListMaxOutputChars+500)

	entry := BuildJobListEntry("job-1", map[string]string{}, map[string]any{
		"output": long,
	})

	if !entry.OutputTruncated {
		t.Fatal("应标记截断")
	}
	if len([]rune(entry.Output)) != JobListMaxOutputChars {
		t.Fatalf("应截到 %d：%d", JobListMaxOutputChars, len([]rune(entry.Output)))
	}

	// 恰好上限不算截断
	exact := strings.Repeat("y", JobListMaxOutputChars)
	entry = BuildJobListEntry("job-2", nil, map[string]any{"output": exact})
	if entry.OutputTruncated {
		t.Fatal("恰好上限不该截断")
	}

	// 短输出
	entry = BuildJobListEntry("job-3", nil, map[string]any{"output": "short"})
	if entry.OutputTruncated || entry.Output != "short" {
		t.Fatalf("短输出不该截断：%+v", entry)
	}
}

// **status 三级回退**。
func TestBuildJobListEntryStatus(t *testing.T) {
	// result 优先
	entry := BuildJobListEntry("j", map[string]string{"status": "from-meta"},
		map[string]any{"status": "from-result"})
	if entry.Status != "from-result" {
		t.Fatalf("应用 result：%q", entry.Status)
	}

	// 回退 meta
	entry = BuildJobListEntry("j", map[string]string{"status": "from-meta"}, nil)
	if entry.Status != "from-meta" {
		t.Fatalf("应用 meta：%q", entry.Status)
	}

	// **都没时用 running**
	entry = BuildJobListEntry("j", nil, nil)
	if entry.Status != JobStatusRunning {
		t.Fatalf("应用 running：%q", entry.Status)
	}
}

// **updated_at 回退到 created_at**。
func TestBuildJobListEntryUpdatedAt(t *testing.T) {
	entry := BuildJobListEntry("j", map[string]string{
		"created_at": "2026-01-01",
	}, nil)
	if entry.UpdatedAt != "2026-01-01" {
		t.Fatalf("应回退 created_at：%q", entry.UpdatedAt)
	}

	entry = BuildJobListEntry("j", map[string]string{
		"created_at": "2026-01-01",
		"updated_at": "2026-01-02",
	}, nil)
	if entry.UpdatedAt != "2026-01-02" {
		t.Fatalf("应用 updated_at：%q", entry.UpdatedAt)
	}
}

// **exit_code 双来源**。
func TestBuildJobListEntryExitCode(t *testing.T) {
	// result 优先
	entry := BuildJobListEntry("j", map[string]string{"exit_code": "1"},
		map[string]any{"exit_code": 2})
	if entry.ExitCode == nil || *entry.ExitCode != 2 {
		t.Fatalf("应用 result：%v", entry.ExitCode)
	}

	// 回退 meta 字符串
	entry = BuildJobListEntry("j", map[string]string{"exit_code": "3"}, nil)
	if entry.ExitCode == nil || *entry.ExitCode != 3 {
		t.Fatalf("应用 meta：%v", entry.ExitCode)
	}

	// 都没有时是 nil
	entry = BuildJobListEntry("j", nil, nil)
	if entry.ExitCode != nil {
		t.Fatalf("应是 nil：%v", entry.ExitCode)
	}

	// 非法值 → nil
	entry = BuildJobListEntry("j", map[string]string{"exit_code": "abc"}, nil)
	if entry.ExitCode != nil {
		t.Fatalf("非法值应是 nil：%v", entry.ExitCode)
	}
}

func TestJobListEntryDict(t *testing.T) {
	code := 0
	entry := JobListEntry{
		JobID:           "job-1",
		Command:         "ls",
		Status:          JobStatusCompleted,
		ExitCode:        &code,
		CreatedAt:       "t1",
		UpdatedAt:       "t2",
		Output:          "out",
		OutputTruncated: true,
	}

	dict := entry.Dict()
	if dict["job_id"] != "job-1" {
		t.Fatalf("job_id 不对：%v", dict)
	}
	if dict["exit_code"] != 0 {
		t.Fatalf("exit_code 不对：%v", dict)
	}
	if dict["output_truncated"] != true {
		t.Fatalf("truncated 不对：%v", dict)
	}

	// nil 退出码
	noCode := JobListEntry{JobID: "x"}
	if noCode.Dict()["exit_code"] != nil {
		t.Fatalf("应是 nil：%v", noCode.Dict())
	}
}

// ---------- 结果解析 ----------

func TestParseJobResultBlob(t *testing.T) {
	// 正常
	result := ParseJobResultBlob(`{"output":"ok","status":"completed"}`)
	if result["output"] != "ok" {
		t.Fatalf("解析不对：%v", result)
	}

	// **非对象返回空字典**
	for _, raw := range []string{`[1,2]`, `"string"`, `42`, `null`} {
		if got := ParseJobResultBlob(raw); len(got) != 0 {
			t.Errorf("%q 应返回空：%v", raw, got)
		}
	}

	// 非法 JSON
	if got := ParseJobResultBlob("not json"); len(got) != 0 {
		t.Fatalf("非法应返回空：%v", got)
	}

	// 空
	if got := ParseJobResultBlob(""); len(got) != 0 {
		t.Fatalf("空应返回空：%v", got)
	}
}

func TestDecodeJobMeta(t *testing.T) {
	meta := DecodeJobMeta(map[string]any{
		"command": []byte("ls -la"),
		"status":  "completed",
	})

	if meta["command"] != "ls -la" {
		t.Fatalf("bytes 应解码：%q", meta["command"])
	}
	if meta["status"] != "completed" {
		t.Fatalf("字符串应保留：%q", meta["status"])
	}
}

// ---------- 列表组装 ----------

func TestBuildJobList(t *testing.T) {
	entries := []JobListEntry{
		{JobID: "a", Status: JobStatusRunning},
		{JobID: "b", Status: JobStatusCompleted},
	}

	result := BuildJobList(entries, "sess-1")

	if result["count"] != 2 {
		t.Fatalf("count 不对：%v", result)
	}
	if result["session_id"] != "sess-1" {
		t.Fatalf("session 不对：%v", result)
	}

	jobs := result["jobs"].([]map[string]any)
	if len(jobs) != 2 {
		t.Fatalf("jobs 不对：%v", jobs)
	}
}

// 空会话用 default。
func TestBuildJobListDefaultSession(t *testing.T) {
	result := BuildJobList(nil, "")

	if result["session_id"] != JobSessionDefault {
		t.Fatalf("应用 default：%v", result)
	}
	// 空列表不该是 nil
	if result["count"] != 0 {
		t.Fatalf("count 应是 0：%v", result)
	}
	if result["jobs"] == nil {
		t.Fatal("jobs 不该是 nil")
	}
}

// **满了要能提前退出**。
func TestAppendJobEntry(t *testing.T) {
	var entries []JobListEntry

	entries, full := AppendJobEntry(entries, JobListEntry{JobID: "a"}, 2)
	if full {
		t.Fatal("不该满")
	}

	entries, full = AppendJobEntry(entries, JobListEntry{JobID: "b"}, 2)
	if !full {
		t.Fatal("应满")
	}
	if len(entries) != 2 {
		t.Fatalf("应有 2 条：%d", len(entries))
	}
}

// ---------- 本地状态 ----------

// 本地任务的四态推导。
func TestLocalJobStatus(t *testing.T) {
	// 未完成
	status, output, code := LocalJobStatus(false, false, nil, nil)
	if status != JobStatusRunning || output != "" || code != nil {
		t.Fatalf("未完成应是 running：%q/%q/%v", status, output, code)
	}

	// **已完成但没给 status → completed**
	status, _, _ = LocalJobStatus(true, false, map[string]any{"output": "done"}, nil)
	if status != JobStatusCompleted {
		t.Fatalf("应用 completed：%q", status)
	}

	// 已完成且给了 status
	status, _, _ = LocalJobStatus(true, false, map[string]any{"status": "failed"}, nil)
	if status != "failed" {
		t.Fatalf("应用给定 status：%q", status)
	}

	// 取消
	status, _, _ = LocalJobStatus(true, true, nil, nil)
	if status != JobStatusCancelled {
		t.Fatalf("应用 cancelled：%q", status)
	}

	// 异常
	status, output, _ = LocalJobStatus(true, false, nil, errTest("炸了"))
	if status != JobStatusFailed {
		t.Fatalf("应用 failed：%q", status)
	}
	// **异常消息作为输出**
	if !strings.Contains(output, "炸了") {
		t.Fatalf("异常应作为输出：%q", output)
	}
}

// errTest 是测试用错误。
type errTest string

func (e errTest) Error() string { return string(e) }

// 本地完成时退出码要透传。
func TestLocalJobStatusExitCode(t *testing.T) {
	_, _, code := LocalJobStatus(true, false, map[string]any{"exit_code": 7}, nil)

	if code == nil || *code != 7 {
		t.Fatalf("退出码不对：%v", code)
	}
}

func TestPreviewJobOutput(t *testing.T) {
	// 短
	preview, truncated := PreviewJobOutput("short")
	if preview != "short" || truncated {
		t.Fatalf("短输出不该截断：%q/%v", preview, truncated)
	}

	// 长
	long := strings.Repeat("z", JobListMaxOutputChars+10)
	preview, truncated = PreviewJobOutput(long)
	if !truncated {
		t.Fatal("应截断")
	}
	if len([]rune(preview)) != JobListMaxOutputChars {
		t.Fatalf("截断长度不对：%d", len([]rune(preview)))
	}
}

func TestDescribeJobList(t *testing.T) {
	entries := []JobListEntry{
		{JobID: "a", Status: JobStatusRunning},
		{JobID: "b", Status: JobStatusRunning},
		{JobID: "c", Status: JobStatusCompleted},
	}

	desc := DescribeJobList(entries, "s1")

	if !strings.Contains(desc, "3 total") {
		t.Fatalf("应含总数：%q", desc)
	}
	if !strings.Contains(desc, "2 running") {
		t.Fatalf("应含运行数：%q", desc)
	}
	if !strings.Contains(desc, "1 finished") {
		t.Fatalf("应含完成数：%q", desc)
	}
}

// ---------- 端到端 ----------

// Redis 分支的完整链路：原始存储 → 列表项 → 响应。
func TestJobListRedisEndToEnd(t *testing.T) {
	// 1. 键
	indexKey := JobIndexKey("sess-abc")
	if indexKey != "job:index:sess-abc" {
		t.Fatalf("键不对：%q", indexKey)
	}

	// 2. 解码 meta
	meta := DecodeJobMeta(map[string]any{
		"command":    []byte("sleep 10"),
		"status":     []byte("running"),
		"created_at": "2026-01-01T00:00:00Z",
	})

	// 3. 解析结果
	result := ParseJobResultBlob(`{"output":"开始运行","status":"running"}`)

	// 4. 构造项
	entry := BuildJobListEntry("job-1", meta, result)

	if entry.Command != "sleep 10" {
		t.Fatalf("命令不对：%q", entry.Command)
	}
	if entry.Status != "running" {
		t.Fatalf("状态不对：%q", entry.Status)
	}
	if entry.UpdatedAt != "2026-01-01T00:00:00Z" {
		t.Fatalf("updated_at 应回退：%q", entry.UpdatedAt)
	}

	// 5. 组装
	list := BuildJobList([]JobListEntry{entry}, "sess-abc")
	if list["count"] != 1 {
		t.Fatalf("count 不对：%v", list)
	}
}

// 本地兜底分支的完整链路。
func TestJobListLocalEndToEnd(t *testing.T) {
	limit := ClampJobListLimit(0)
	if limit != JobListDefaultLimit {
		t.Fatalf("limit 不对：%d", limit)
	}

	var entries []JobListEntry
	for i := 0; i < 5; i++ {
		status, output, code := LocalJobStatus(true, false,
			map[string]any{"output": strings.Repeat("o", JobListMaxOutputChars+1)}, nil)

		preview, truncated := PreviewJobOutput(output)

		var full bool
		entries, full = AppendJobEntry(entries, JobListEntry{
			JobID:           "job",
			Status:          status,
			ExitCode:        code,
			Output:          preview,
			OutputTruncated: truncated,
		}, limit)
		if full {
			break
		}
	}

	if len(entries) != 5 {
		t.Fatalf("应有 5 条：%d", len(entries))
	}
	// **每条都应标记截断**
	for _, entry := range entries {
		if !entry.OutputTruncated {
			t.Fatal("应标记截断")
		}
	}

	list := BuildJobList(entries, "sess-local")
	if list["count"] != 5 {
		t.Fatalf("count 不对：%v", list)
	}
}

// 两个分支的对外字段必须一致。
func TestJobListBranchesConsistent(t *testing.T) {
	redisEntry := BuildJobListEntry("j", map[string]string{
		"command": "ls", "status": "completed", "created_at": "t",
	}, map[string]any{"output": "ok", "exit_code": 0})

	localStatus, localOutput, localCode := LocalJobStatus(true, false,
		map[string]any{"output": "ok", "exit_code": 0}, nil)
	localEntry := JobListEntry{
		JobID:     "j",
		Command:   "ls",
		Status:    localStatus,
		ExitCode:  localCode,
		CreatedAt: "t",
		UpdatedAt: "t",
		Output:    localOutput,
	}

	redisDict := redisEntry.Dict()
	localDict := localEntry.Dict()

	// **键集合必须完全一致**
	if len(redisDict) != len(localDict) {
		t.Fatalf("字段数不同：%d vs %d", len(redisDict), len(localDict))
	}
	for key := range redisDict {
		if _, exists := localDict[key]; !exists {
			t.Errorf("本地分支缺字段 %q", key)
		}
	}
}
