package tools

import (
	"strings"
	"testing"
)

func TestJobLifecycleConstants(t *testing.T) {
	// **48 小时比 24 小时宽松一倍**
	if JobStaleRunningHours != 48 {
		t.Fatalf("僵尸阈值不对：%d", JobStaleRunningHours)
	}
	if JobStaleRunningHours != JobTTLHours*2 {
		t.Fatalf("应是 TTL 的两倍：%d vs %d", JobStaleRunningHours, JobTTLHours)
	}
	if JobCleanupIntervalSeconds != 3600 {
		t.Fatalf("清理间隔不对：%d", JobCleanupIntervalSeconds)
	}
	if JobIDPrefix != "job_" {
		t.Fatalf("前缀不对：%q", JobIDPrefix)
	}
	if JobIDDigestChars != 10 {
		t.Fatalf("随机部分不对：%d", JobIDDigestChars)
	}
	// **五个终态**
	if len(JobTerminalStatuses) != 5 {
		t.Fatalf("应有 5 个：%d", len(JobTerminalStatuses))
	}
	// **四个精简态（不含 discarded）**
	if len(JobCompactOutputStatuses) != 4 {
		t.Fatalf("应有 4 个：%d", len(JobCompactOutputStatuses))
	}
	if _, compact := JobCompactOutputStatuses["discarded"]; compact {
		t.Fatal("discarded 不该走精简路径")
	}
}

// ---------- 作业 ID ----------

// **`job_` + 10 位十六进制**。
func TestNewJobID(t *testing.T) {
	// 全零
	id := NewJobID(func() [16]byte { return [16]byte{} })
	if id != "job_0000000000" {
		t.Fatalf("格式不对：%q", id)
	}
	if !IsJobID(id) {
		t.Fatal("应合法")
	}

	// 混合
	id = NewJobID(func() [16]byte {
		var raw [16]byte
		raw[0] = 0xab
		raw[1] = 0xcd
		return raw
	})
	if id != "job_abcd000000" {
		t.Fatalf("格式不对：%q", id)
	}

	// nil 安全
	if got := NewJobID(nil); len(got) != len(JobIDPrefix)+JobIDDigestChars {
		t.Fatalf("长度不对：%d", len(got))
	}
}

func TestIsJobID(t *testing.T) {
	valid := "job_0123456789"
	if !IsJobID(valid) {
		t.Fatal("应合法")
	}

	invalid := []string{
		"",
		"job_012345678",   // 9 位
		"job_01234567890", // 11 位
		"JOB_0123456789",  // 前缀大写
		"job_012345678G",  // 非十六进制
		"job_ABCDEF0123",  // 大写十六进制不合法
		"0123456789",      // 无前缀
	}
	for _, id := range invalid {
		if IsJobID(id) {
			t.Errorf("%q 不该合法", id)
		}
	}
}

// ---------- 输出查询 ----------

// **Redis 结果优先**。
func TestResolveJobOutputRedisResult(t *testing.T) {
	view := ResolveJobOutput(JobStateSnapshot{
		JobID:           "job_abc",
		FromRedisResult: true,
		RedisResult: map[string]any{
			"status": "completed", "output": "done", "exit_code": float64(0),
		},
		// **本地也有一条，但 Redis 优先**
		HasLocal: true, LocalDone: true,
	})

	if view.Status != "completed" {
		t.Fatalf("状态不对：%q", view.Status)
	}
	if view.Output != "done" {
		t.Fatalf("输出不对：%q", view.Output)
	}
}

// **缺省 completed 而不是 running**。
func TestResolveJobOutputRedisDefaults(t *testing.T) {
	view := ResolveJobOutput(JobStateSnapshot{
		JobID:           "job_abc",
		FromRedisResult: true,
		RedisResult:     map[string]any{}, // 空数据
	})

	if view.Status != "completed" {
		t.Fatalf("应缺省 completed：%q", view.Status)
	}
	if view.Output != "" {
		t.Fatalf("输出应是空：%q", view.Output)
	}
	if view.ExitCode != 0 {
		t.Fatalf("退出码应是 0：%d", view.ExitCode)
	}
}

// **Redis 说还在跑**。
func TestResolveJobOutputRedisRunning(t *testing.T) {
	view := ResolveJobOutput(JobStateSnapshot{
		JobID:           "job_abc",
		RedisMetaStatus: JobStatusRunning,
		// 本地没有
		HasLocal: false,
	})

	if view.Status != JobStatusRunning {
		t.Fatalf("应是运行中：%q", view.Status)
	}
	if view.Error != "" {
		t.Fatalf("不该报错：%q", view.Error)
	}
}

// **未知作业**。
func TestResolveJobOutputUnknown(t *testing.T) {
	view := ResolveJobOutput(JobStateSnapshot{JobID: "job_abc", HasLocal: false})

	if view.Error == "" {
		t.Fatal("应报错")
	}
	if !strings.Contains(view.Error, "unknown job") {
		t.Fatalf("消息不对：%q", view.Error)
	}
	if !strings.Contains(view.Error, "job_abc") {
		t.Fatalf("应含作业 ID：%q", view.Error)
	}
}

// **本地未完成**。
func TestResolveJobOutputLocalRunning(t *testing.T) {
	view := ResolveJobOutput(JobStateSnapshot{
		JobID: "job_abc", HasLocal: true, LocalDone: false,
	})

	if view.Status != JobStatusRunning {
		t.Fatalf("应是运行中：%q", view.Status)
	}
}

// **取消与失败分开**。
func TestResolveJobOutputLocalTerminal(t *testing.T) {
	// 取消
	view := ResolveJobOutput(JobStateSnapshot{
		JobID: "job_abc", HasLocal: true, LocalDone: true, LocalCancelled: true,
	})
	if view.Status != "cancelled" {
		t.Fatalf("应是取消：%q", view.Status)
	}
	if view.Error != "" {
		t.Fatalf("取消不该带错误：%q", view.Error)
	}

	// **失败**
	view = ResolveJobOutput(JobStateSnapshot{
		JobID: "job_abc", HasLocal: true, LocalDone: true,
		LocalError: "boom",
	})
	if view.Status != "failed" {
		t.Fatalf("应是失败：%q", view.Status)
	}
	if view.Error != "boom" {
		t.Fatalf("应带原因：%q", view.Error)
	}
}

// **四终态回精简，其他回完整**。
func TestResolveJobOutputCompactVsFull(t *testing.T) {
	// 四终态
	for _, status := range []string{"completed", "failed", "cancelled", "blocked"} {
		view := ResolveJobOutput(JobStateSnapshot{
			JobID: "job_abc", HasLocal: true, LocalDone: true,
			LocalResult: map[string]any{
				"status": status, "output": "x", "exit_code": 1,
				"extra_field": "should-be-dropped",
			},
		})
		if len(view.Extra) != 0 {
			t.Errorf("%q 应走精简路径：%v", status, view.Extra)
		}
	}

	// **discarded 回完整**
	view := ResolveJobOutput(JobStateSnapshot{
		JobID: "job_abc", HasLocal: true, LocalDone: true,
		LocalResult: map[string]any{
			"status": "discarded", "output": "x", "exit_code": 0,
			"reason": "queue full",
		},
	})
	if len(view.Extra) == 0 {
		t.Fatal("discarded 应回完整")
	}
	if view.Extra["reason"] != "queue full" {
		t.Fatalf("应保留附加字段：%v", view.Extra)
	}
	// **不该重复包含三个基础字段**
	for _, key := range []string{"status", "output", "exit_code"} {
		if _, exists := view.Extra[key]; exists {
			t.Errorf("Extra 不该含 %q", key)
		}
	}
}

// AsDict 形状。
func TestJobOutputViewAsDict(t *testing.T) {
	// 错误路径
	dict := JobOutputView{Error: "unknown job"}.AsDict()
	if len(dict) != 1 || dict["error"] != "unknown job" {
		t.Fatalf("错误路径不对：%v", dict)
	}

	// 运行中：不该有 output / exit_code
	dict = JobOutputView{JobID: "job_x", Status: JobStatusRunning}.AsDict()
	if _, exists := dict["output"]; exists {
		t.Fatal("运行中不该有 output")
	}
	if _, exists := dict["exit_code"]; exists {
		t.Fatal("运行中不该有 exit_code")
	}

	// 完成
	dict = JobOutputView{JobID: "job_x", Status: "completed", Output: "done"}.AsDict()
	if dict["output"] != "done" {
		t.Fatalf("输出不对：%v", dict["output"])
	}
	if _, exists := dict["exit_code"]; !exists {
		t.Fatal("完成时应有 exit_code")
	}
}

// ---------- 取消 ----------

// **查询失败不能当成「未知」**。
func TestResolveJobKillProbeFailed(t *testing.T) {
	outcome := ResolveJobKill(JobKillSnapshot{
		JobID:       "job_abc",
		ProbeFailed: true,
		ProbeError:  "connection refused",
	})

	if outcome.Error == "" {
		t.Fatal("应报错")
	}
	// **必须是 kill failed 而不是 unknown job**
	if !strings.Contains(outcome.Error, "kill failed") {
		t.Fatalf("应是 kill failed：%q", outcome.Error)
	}
	if strings.Contains(outcome.Error, "unknown job") {
		t.Fatalf("不该说未知作业：%q", outcome.Error)
	}
}

// **本地任务的两种情况**。
func TestResolveJobKillLocal(t *testing.T) {
	// 已完成
	outcome := ResolveJobKill(JobKillSnapshot{
		JobID: "job_abc", HasLocalTask: true, LocalDone: true,
	})
	if !strings.Contains(outcome.Error, "already finished") {
		t.Fatalf("消息不对：%q", outcome.Error)
	}

	// **未完成 → 取消**
	outcome = ResolveJobKill(JobKillSnapshot{
		JobID: "job_abc", HasLocalTask: true, LocalDone: false,
	})
	if !outcome.Cancelled {
		t.Fatal("应取消")
	}
	if outcome.Status != "cancelled" {
		t.Fatalf("状态不对：%q", outcome.Status)
	}
}

// **Redis 的四道**。
func TestResolveJobKillRedis(t *testing.T) {
	// 元数据不存在
	outcome := ResolveJobKill(JobKillSnapshot{JobID: "job_abc", RedisMetaExists: false})
	if !strings.Contains(outcome.Error, "unknown job") {
		t.Fatalf("应是未知：%q", outcome.Error)
	}

	// 已有结果
	outcome = ResolveJobKill(JobKillSnapshot{
		JobID: "job_abc", RedisMetaExists: true, RedisResultExists: true,
	})
	if !strings.Contains(outcome.Error, "already finished") {
		t.Fatalf("应说已完成：%q", outcome.Error)
	}

	// **元数据是终态**
	for _, status := range []string{"completed", "failed", "cancelled", "blocked", "discarded"} {
		outcome = ResolveJobKill(JobKillSnapshot{
			JobID: "job_abc", RedisMetaExists: true, RedisMetaStatus: status,
		})
		if !strings.Contains(outcome.Error, "already finished") {
			t.Errorf("%q 应说已完成：%q", status, outcome.Error)
		}
	}

	// **写标志成功**
	outcome = ResolveJobKill(JobKillSnapshot{
		JobID: "job_abc", RedisMetaExists: true,
		RedisMetaStatus: JobStatusRunning, KillFlagWritten: true,
	})
	if !outcome.Cancelled {
		t.Fatal("应取消")
	}

	// **写标志失败**
	outcome = ResolveJobKill(JobKillSnapshot{
		JobID: "job_abc", RedisMetaExists: true,
		RedisMetaStatus: JobStatusRunning, KillFlagWritten: false,
	})
	if !strings.Contains(outcome.Error, "kill failed") {
		t.Fatalf("应报写失败：%q", outcome.Error)
	}
}

func TestJobKillOutcomeAsDict(t *testing.T) {
	// 错误
	dict := JobKillOutcome{Error: "nope"}.AsDict()
	if len(dict) != 1 {
		t.Fatalf("错误路径应只 1 个键：%v", dict)
	}

	// 成功
	dict = JobKillOutcome{JobID: "job_x", Status: "cancelled"}.AsDict()
	if dict["job_id"] != "job_x" {
		t.Fatalf("ID 不对：%v", dict["job_id"])
	}
}

// ---------- 会话归属 ----------

// **三处回退，空串表示「不知道」**。
func TestResolveJobSessionID(t *testing.T) {
	// 本地优先
	if got := ResolveJobSessionID("local-s", "redis-s", true); got != "local-s" {
		t.Fatalf("应本地优先：%q", got)
	}

	// 退到 Redis
	if got := ResolveJobSessionID("", "redis-s", true); got != "redis-s" {
		t.Fatalf("应用 Redis：%q", got)
	}

	// **Redis 不可用 → 空串（不是 "default"）**
	if got := ResolveJobSessionID("", "redis-s", false); got != "" {
		t.Fatalf("应是空：%q", got)
	}

	// 都空
	if got := ResolveJobSessionID("", "", true); got != "" {
		t.Fatalf("应是空：%q", got)
	}
}

// ---------- 清理判定 ----------

// **两条阈值不同**。
func TestDecideJobCleanup(t *testing.T) {
	// 已完成 24 小时内 → 保留
	action := DecideJobCleanup(JobCleanupSnapshot{
		JobID: "job_x", Done: true, AgeHours: 20,
	})
	if action.Remove {
		t.Fatal("不该清理")
	}

	// **已完成超过 24 → 回收**
	action = DecideJobCleanup(JobCleanupSnapshot{
		JobID: "job_x", Done: true, AgeHours: 25,
	})
	if !action.Remove {
		t.Fatal("应清理")
	}
	if action.Cancel {
		t.Fatal("已完成不该取消")
	}
	if action.Reason != JobCleanupReasonTTL {
		t.Fatalf("原因不对：%q", action.Reason)
	}

	// **未完成 30 小时 → 仍保留**（未到 48）
	action = DecideJobCleanup(JobCleanupSnapshot{
		JobID: "job_x", Done: false, AgeHours: 30,
	})
	if action.Remove {
		t.Fatal("未到 48 小时不该清理")
	}

	// **未完成超过 48 → 先取消再回收**
	action = DecideJobCleanup(JobCleanupSnapshot{
		JobID: "job_x", Done: false, AgeHours: 49,
	})
	if !action.Remove {
		t.Fatal("应清理")
	}
	if !action.Cancel {
		t.Fatal("**未完成的必须先取消**")
	}
	if action.Reason != JobCleanupReasonStale {
		t.Fatalf("原因不对：%q", action.Reason)
	}
}

// **边界：恰好等于阈值不清理**。
func TestDecideJobCleanupBoundary(t *testing.T) {
	// 恰好 24
	if DecideJobCleanup(JobCleanupSnapshot{
		Done: true, AgeHours: JobTTLHours,
	}).Remove {
		t.Fatal("恰好 24 小时不该清理")
	}
	// 恰好 48
	if DecideJobCleanup(JobCleanupSnapshot{
		Done: false, AgeHours: JobStaleRunningHours,
	}).Remove {
		t.Fatal("恰好 48 小时不该清理")
	}
}

func TestSummarizeJobCleanup(t *testing.T) {
	snapshots := []JobCleanupSnapshot{
		{Done: true, AgeHours: 30},  // ttl
		{Done: true, AgeHours: 10},  // 保留
		{Done: false, AgeHours: 50}, // stale
		{Done: false, AgeHours: 5},  // 保留
		{Done: true, AgeHours: 40},  // ttl
	}

	summary := SummarizeJobCleanup(snapshots)

	if summary.Total != 3 {
		t.Fatalf("应清理 3 个：%d", summary.Total)
	}
	if summary.Expired != 2 {
		t.Fatalf("过期应 2 个：%d", summary.Expired)
	}
	if summary.Stale != 1 {
		t.Fatalf("僵尸应 1 个：%d", summary.Stale)
	}
}

// ---------- 启动门控 ----------

// **两道门控**。
func TestShouldRunInBackground(t *testing.T) {
	// 通过
	ok, reason := ShouldRunInBackground("make build", false)
	if !ok {
		t.Fatalf("应通过：%q", reason)
	}
	if reason != "" {
		t.Fatalf("不该有原因：%q", reason)
	}

	// 空命令
	ok, reason = ShouldRunInBackground("   ", false)
	if ok {
		t.Fatal("空命令不该通过")
	}
	if !strings.Contains(reason, "command is required") {
		t.Fatalf("消息不对：%q", reason)
	}

	// **no-retention**
	ok, reason = ShouldRunInBackground("make build", true)
	if ok {
		t.Fatal("隐私模式不该通过")
	}
	if !strings.Contains(reason, "no_retention") {
		t.Fatalf("应说明模式：%q", reason)
	}
	// **必须解释原因并给替代方案**
	if !strings.Contains(reason, "Redis") {
		t.Fatalf("应说明留存位置：%q", reason)
	}
	if !strings.Contains(reason, "foreground") {
		t.Fatalf("应给替代方案：%q", reason)
	}
}

func TestBuildJobStartedResult(t *testing.T) {
	result := BuildJobStartedResult("job_abc")

	// **三个键**
	if len(result) != 3 {
		t.Fatalf("应有 3 个键：%d", len(result))
	}
	if result["job_id"] != "job_abc" {
		t.Fatalf("ID 不对：%v", result["job_id"])
	}
	if result["status"] != JobStatusStarted {
		t.Fatalf("状态不对：%v", result["status"])
	}
	// **note 要指路**
	if !strings.Contains(result["note"].(string), "job_output") {
		t.Fatalf("应指路：%v", result["note"])
	}
}

// ---------- 描述 ----------

func TestDescribeJobOutputView(t *testing.T) {
	// 错误
	desc := DescribeJobOutputView(JobOutputView{Error: "unknown job"})
	if !strings.Contains(desc, "error") {
		t.Fatalf("应说错误：%q", desc)
	}

	// 完成无输出
	desc = DescribeJobOutputView(JobOutputView{
		JobID: "job_x", Status: "completed",
	})
	if !strings.Contains(desc, "no output") {
		t.Fatalf("应标注无输出：%q", desc)
	}

	// 运行中
	desc = DescribeJobOutputView(JobOutputView{
		JobID: "job_x", Status: JobStatusRunning,
	})
	if !strings.Contains(desc, "running") {
		t.Fatalf("应说运行中：%q", desc)
	}
}

func TestDescribeJobKillOutcome(t *testing.T) {
	desc := DescribeJobKillOutcome(JobKillOutcome{Error: "nope"})
	if !strings.Contains(desc, "refused") {
		t.Fatalf("应说拒绝：%q", desc)
	}

	desc = DescribeJobKillOutcome(JobKillOutcome{JobID: "job_x", Status: "cancelled"})
	if !strings.Contains(desc, "cancelled") {
		t.Fatalf("应说取消：%q", desc)
	}
}

func TestDescribeJobCleanup(t *testing.T) {
	if got := DescribeJobCleanup(JobCleanupSummary{}); !strings.Contains(got, "nothing") {
		t.Fatalf("应说无事：%q", got)
	}

	desc := DescribeJobCleanup(JobCleanupSummary{Expired: 2, Stale: 1, Total: 3})
	for _, expected := range []string{"3 removed", "2 expired", "1 stale"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

// ---------- 端到端 ----------

// 作业生命周期的完整链路。
func TestJobLifecycleEndToEnd(t *testing.T) {
	// 1. **启动门控**
	ok, reason := ShouldRunInBackground("npm run build", false)
	if !ok {
		t.Fatalf("应通过：%q", reason)
	}

	// 2. 生成 ID
	id := NewJobID(func() [16]byte {
		var raw [16]byte
		for index := range raw {
			raw[index] = byte(index)
		}
		return raw
	})
	if !IsJobID(id) {
		t.Fatalf("ID 不合法：%q", id)
	}

	// 3. 启动回包
	started := BuildJobStartedResult(id)
	if started["job_id"] != id {
		t.Fatal("ID 不一致")
	}

	// 4. **运行中查询**
	view := ResolveJobOutput(JobStateSnapshot{
		JobID: id, HasLocal: true, LocalDone: false,
	})
	if view.Status != JobStatusRunning {
		t.Fatalf("应运行中：%q", view.Status)
	}

	// 5. **完成查询**
	view = ResolveJobOutput(JobStateSnapshot{
		JobID: id, HasLocal: true, LocalDone: true,
		LocalResult: map[string]any{
			"status": "completed", "output": "built", "exit_code": float64(0),
		},
	})
	if view.Status != "completed" || view.Output != "built" {
		t.Fatalf("完成查询不对：%+v", view)
	}

	// 6. **已完成后再取消 → 拒绝**
	outcome := ResolveJobKill(JobKillSnapshot{
		JobID: id, HasLocalTask: true, LocalDone: true,
	})
	if outcome.Error == "" {
		t.Fatal("应拒绝取消")
	}
}

// 清理循环的完整链。
func TestJobCleanupEndToEnd(t *testing.T) {
	now := func(hoursAgo float64) JobCleanupSnapshot {
		return JobCleanupSnapshot{Done: true, AgeHours: hoursAgo}
	}

	snapshots := []JobCleanupSnapshot{
		now(1),                      // 保留
		now(23),                     // 保留
		now(25),                     // 清理
		{Done: false, AgeHours: 47}, // 保留
		{Done: false, AgeHours: 49}, // 取消并清理
	}

	summary := SummarizeJobCleanup(snapshots)

	if summary.Total != 2 {
		t.Fatalf("应清理 2 个：%d", summary.Total)
	}

	// **僵尸那条必须带 Cancel**
	stale := DecideJobCleanup(JobCleanupSnapshot{Done: false, AgeHours: 49})
	if !stale.Cancel {
		t.Fatal("僵尸必须先取消")
	}

	// 描述
	desc := DescribeJobCleanup(summary)
	if !strings.Contains(desc, "2 removed") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// 隐私模式下后台作业被拒的完整链。
func TestJobNoRetentionEndToEnd(t *testing.T) {
	ok, reason := ShouldRunInBackground("sleep 10", true)

	if ok {
		t.Fatal("应该拒绝")
	}
	// **消息要同时说明「在哪留存」与「怎么办」**
	if !strings.Contains(reason, "Redis") {
		t.Fatalf("应说明留存位置：%q", reason)
	}
	if !strings.Contains(reason, "foreground") {
		t.Fatalf("应给替代方案：%q", reason)
	}
	if !strings.Contains(reason, "replayed") {
		t.Fatalf("应说明会被重放：%q", reason)
	}
}
