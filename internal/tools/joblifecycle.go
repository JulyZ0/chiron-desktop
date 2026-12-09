package tools

import (
	"fmt"
	"strings"
)

// 后台作业的生命周期常量。对应 tools/jobs.py:17 / 247 / 335 / 341 / 347。
const (
	// JobStaleRunningHours 是强制取消未完成作业的时长。
	//
	// **48 小时**：比 TTL 宽松一倍。一个跑了两天的作业几乎
	// 一定已经卡死，但直接按 24 小时杀会误伤真正长时间运行的
	// 构建或测试。
	JobStaleRunningHours = 48
	// JobCleanupIntervalSeconds 是清理循环的间隔。
	JobCleanupIntervalSeconds = 3600
	// JobIDPrefix 是作业 ID 的前缀。
	JobIDPrefix = "job_"
	// JobIDDigestChars 是作业 ID 里随机部分的字符数。
	JobIDDigestChars = 10
)

// JobStatusStarted 表示刚启动。
//
// **不在 jobrunner.go 的状态集里**：那里的五个是**任务实际跑过**之后的结果，
// 而 `started` 是提交时的回包状态——那时任务连进程都还没起。
const JobStatusStarted = "started"

// JobTerminalStatuses 是终态集合。
//
// **五个**：后两个（`blocked` / `discarded`）是沙箱与队列
// 各自的结论，它们同样是「不会再有变化」。
var JobTerminalStatuses = map[string]struct{}{
	"completed": {}, "failed": {}, "cancelled": {},
	"blocked": {}, "discarded": {},
}

// JobCompactOutputStatuses 是只需回精简字段的终态。
//
// **四个，不含 `discarded`**：`discarded` 在 `job_output` 里会
// 走「回完整 result」那条路径，因为它的载荷里有丢弃原因。
var JobCompactOutputStatuses = map[string]struct{}{
	"completed": {}, "failed": {}, "cancelled": {}, "blocked": {},
}

// ---------- 作业 ID ----------

// NewJobID 生成一个作业 ID。
//
// 对应 `f"job_{uuid.uuid4().hex[:10]}"`。**10 位十六进制**：
// 足够在一次会话的作业里避免碰撞，又短到能直接念给用户听。
func NewJobID(random func() [16]byte) string {
	if random == nil {
		return JobIDPrefix + strings.Repeat("0", JobIDDigestChars)
	}
	raw := random()

	const hexDigits = "0123456789abcdef"
	encoded := make([]byte, 0, 32)
	for _, value := range raw {
		encoded = append(encoded, hexDigits[value>>4], hexDigits[value&0x0f])
	}
	return JobIDPrefix + string(encoded[:JobIDDigestChars])
}

// IsJobID 判断一个字符串是否像作业 ID。
func IsJobID(jobID string) bool {
	if !strings.HasPrefix(jobID, JobIDPrefix) {
		return false
	}
	digest := jobID[len(JobIDPrefix):]
	if len(digest) != JobIDDigestChars {
		return false
	}
	for _, char := range digest {
		if (char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') {
			continue
		}
		return false
	}
	return true
}

// jobIntValue 把一个值归一成整数。
//
// JSON 里的数字都是 float64，而 Redis 可能还回字符串。
// 两种都要能读。
func jobIntValue(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return 0, false
		}
		var parsed int
		if _, err := fmt.Sscanf(trimmed, "%d", &parsed); err != nil {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}

// ---------- 输出查询 ----------

// JobStateSnapshot 是一次作业状态查询的观测值。
type JobStateSnapshot struct {
	JobID string
	// FromRedisResult 表示 Redis 里有结果记录。
	FromRedisResult bool
	// RedisResult 是 Redis 里解析出的结果。
	RedisResult map[string]any
	// RedisMetaStatus 是 Redis 元数据里的状态。
	RedisMetaStatus string
	// HasLocal 表示本地有这条作业。
	HasLocal bool
	// LocalDone 表示本地任务已完成。
	LocalDone bool
	// LocalCancelled 表示本地任务被取消。
	LocalCancelled bool
	// LocalError 是本地任务的失败原因（空表示没有）。
	LocalError string
	// LocalResult 是本地任务的结果。
	LocalResult map[string]any
}

// JobOutputView 是一次输出查询的结果。
type JobOutputView struct {
	JobID    string
	Status   string
	Output   string
	ExitCode int
	Error    string
	// Extra 是「回完整 result」那条路径的附加字段。
	Extra map[string]any
}

// AsDict 把视图转成映射。
func (v JobOutputView) AsDict() map[string]any {
	out := map[string]any{}
	if v.Error != "" {
		out["error"] = v.Error
		return out
	}
	out["job_id"] = v.JobID
	out["status"] = v.Status
	if v.Output != "" || v.Status != JobStatusRunning {
		out["output"] = v.Output
	}
	if v.Status != JobStatusRunning {
		out["exit_code"] = v.ExitCode
	}
	for key, value := range v.Extra {
		out[key] = value
	}
	return out
}

// ResolveJobOutput 判定一次作业输出查询该返回什么。
//
// 对应 `job_output`。**优先级：Redis 结果 → Redis running →
// 本地任务 → 未知**。
//
// Redis 优先是必须的：跨进程的作业在**本地表里根本查不到**，
// 先查本地的话远端作业一律报「未知作业」。
//
// Redis 结果路径的两个默认值：`status` 缺省 `completed`、
// `output` 缺省空串、`exit_code` 缺省 0。**缺省 completed 而不是
// running**：能读到结果记录就说明它结束了。
//
// 本地路径有三种情形分开报：
//
//	取消 → cancelled（不是 failed）
//	异常 → failed + 原因
//	四终态 → 精简四字段；其他状态 → 回完整 result
//
// 最后那条分支的意义：`blocked` 之外的中间状态可能带额外
// 载荷（进度、部分输出），把它们丢掉用户就看不到了。
func ResolveJobOutput(snapshot JobStateSnapshot) JobOutputView {
	// 1. **Redis 有结果**
	if snapshot.FromRedisResult {
		status, _ := snapshot.RedisResult["status"].(string)
		if status == "" {
			status = "completed"
		}
		output, _ := snapshot.RedisResult["output"].(string)
		exitCode := 0
		if parsed, ok := jobIntValue(snapshot.RedisResult["exit_code"]); ok {
			exitCode = parsed
		}
		return JobOutputView{
			JobID: snapshot.JobID, Status: status,
			Output: output, ExitCode: exitCode,
		}
	}

	// 2. **Redis 说还在跑**
	if snapshot.RedisMetaStatus == JobStatusRunning {
		return JobOutputView{JobID: snapshot.JobID, Status: JobStatusRunning}
	}

	// 3. 本地任务
	if !snapshot.HasLocal {
		return JobOutputView{JobID: snapshot.JobID,
			Error: "unknown job: " + snapshot.JobID}
	}
	if !snapshot.LocalDone {
		return JobOutputView{JobID: snapshot.JobID, Status: JobStatusRunning}
	}
	// **取消与失败分开**
	if snapshot.LocalCancelled {
		return JobOutputView{JobID: snapshot.JobID, Status: "cancelled"}
	}
	if snapshot.LocalError != "" {
		return JobOutputView{JobID: snapshot.JobID,
			Status: "failed", Error: snapshot.LocalError}
	}

	status, _ := snapshot.LocalResult["status"].(string)
	if status == "" {
		status = "completed"
	}
	output, _ := snapshot.LocalResult["output"].(string)
	exitCode := 0
	if parsed, ok := jobIntValue(snapshot.LocalResult["exit_code"]); ok {
		exitCode = parsed
	}

	// **四终态 → 精简**
	if _, compact := JobCompactOutputStatuses[status]; compact {
		return JobOutputView{
			JobID: snapshot.JobID, Status: status,
			Output: output, ExitCode: exitCode,
		}
	}
	// **其他状态 → 回完整 result**
	extra := make(map[string]any, len(snapshot.LocalResult))
	for key, value := range snapshot.LocalResult {
		if key == "status" || key == "output" || key == "exit_code" {
			continue
		}
		extra[key] = value
	}
	return JobOutputView{
		JobID: snapshot.JobID, Status: status,
		Output: output, ExitCode: exitCode, Extra: extra,
	}
}

// ---------- 取消 ----------

// JobKillSnapshot 是一次作业取消的观测值。
type JobKillSnapshot struct {
	JobID string
	// HasLocalTask 表示本地有这条作业。
	HasLocalTask bool
	// LocalDone 表示本地任务已完成。
	LocalDone bool
	// RedisMetaExists 表示 Redis 元数据存在。
	RedisMetaExists bool
	// RedisResultExists 表示 Redis 结果存在。
	RedisResultExists bool
	// RedisMetaStatus 是 Redis 元数据里的状态。
	RedisMetaStatus string
	// ProbeFailed 表示存在性查询本身失败。
	ProbeFailed bool
	// ProbeError 是查询失败的原因。
	ProbeError string
	// KillFlagWritten 表示 kill 标志已写入成功。
	KillFlagWritten bool
}

// JobKillOutcome 是一次取消的结果。
type JobKillOutcome struct {
	JobID     string
	Status    string
	Error     string
	Cancelled bool
}

// AsDict 把结果转成映射。
func (o JobKillOutcome) AsDict() map[string]any {
	if o.Error != "" {
		return map[string]any{"error": o.Error}
	}
	return map[string]any{"job_id": o.JobID, "status": o.Status}
}

// ResolveJobKill 判定一次取消请求该返回什么。
//
// 对应 `job_kill`。**五道，顺序即安全边界**：
//
//  1. 本地任务：已完成 → 报「已完成」；否则取消
//  2. **Redis 元数据不存在 → 未知作业**
//  3. Redis 结果已存在 → 报「已完成」
//  4. Redis 元数据是终态 → 报「已完成」
//  5. 写 kill 标志
//
// **第 2–4 步的查询失败不能当成「未知」**：
//
//	查不通存在性时不敢假装成功 —— 报 `kill failed` 而不是
//	`unknown job`。进程可能还活着，报 unknown 会让用户以为
//	不用管了，而它还在跑。
//
// 这个区别是本函数最容易被写错的地方：把异常归到「未知」
// 分支看起来无害，实际是**把不确定性伪装成确定性**。
func ResolveJobKill(snapshot JobKillSnapshot) JobKillOutcome {
	// 1. 本地任务
	if snapshot.HasLocalTask {
		if snapshot.LocalDone {
			return JobKillOutcome{JobID: snapshot.JobID,
				Error: "job already finished: " + snapshot.JobID}
		}
		return JobKillOutcome{JobID: snapshot.JobID,
			Status: "cancelled", Cancelled: true}
	}

	// **查询失败 → 不敢假装成功**
	if snapshot.ProbeFailed {
		reason := snapshot.ProbeError
		if reason == "" {
			reason = "existence probe failed"
		}
		return JobKillOutcome{JobID: snapshot.JobID, Error: "kill failed: " + reason}
	}

	// 2. 元数据不存在
	if !snapshot.RedisMetaExists {
		return JobKillOutcome{JobID: snapshot.JobID,
			Error: "unknown job: " + snapshot.JobID}
	}

	// 3. 已有结果
	if snapshot.RedisResultExists {
		return JobKillOutcome{JobID: snapshot.JobID,
			Error: "job already finished: " + snapshot.JobID}
	}

	// 4. 元数据是终态
	if _, terminal := JobTerminalStatuses[snapshot.RedisMetaStatus]; terminal {
		return JobKillOutcome{JobID: snapshot.JobID,
			Error: "job already finished: " + snapshot.JobID}
	}

	// 5. 写标志
	if !snapshot.KillFlagWritten {
		return JobKillOutcome{JobID: snapshot.JobID,
			Error: "kill failed: could not publish the kill flag"}
	}
	return JobKillOutcome{JobID: snapshot.JobID, Status: "cancelled", Cancelled: true}
}

// ---------- 会话归属 ----------

// ResolveJobSessionID 判定一条作业属于哪个会话。
//
// 对应 `job_session_id`。**三处回退**：本地表 → Redis → 空串。
//
// 空串表示「不知道」，不是「默认会话」。那个区别在第 3 步：
// 查不到归属时返回空，让调用方决定要不要当成 default——
// 直接在这里填 default 会让跨会话的作业被误归到当前会话。
func ResolveJobSessionID(localSessionID string, redisSessionID string,
	redisAvailable bool) string {

	if localSessionID != "" {
		return localSessionID
	}
	if !redisAvailable {
		return ""
	}
	return redisSessionID
}

// ---------- 清理判定 ----------

// JobCleanupSnapshot 是一批作业的清理观测值。
type JobCleanupSnapshot struct {
	JobID string
	// Done 表示任务已完成。
	Done bool
	// AgeHours 是作业的年龄（小时）。
	AgeHours float64
}

// JobCleanupAction 是对一条作业的清理决定。
type JobCleanupAction struct {
	// Remove 表示该从本地表里移除。
	Remove bool
	// Cancel 表示该先取消。
	Cancel bool
	// Reason 说明为什么（`ttl` / `stale` / 空）。
	Reason string
}

// 清理原因。
const (
	// JobCleanupReasonTTL 表示已完成且超过保留时长。
	JobCleanupReasonTTL = "ttl"
	// JobCleanupReasonStale 表示未完成且超过僵尸阈值。
	JobCleanupReasonStale = "stale"
)

// DecideJobCleanup 判定一条作业是否该被清理。
//
// 对应 `_start_cleanup_loop` 里的两条分支。**两条阈值不同**：
//
//	已完成 → 超过 24 小时回收
//	**未完成 → 超过 48 小时先取消再回收**
//
// 未完成的那条必须**先 cancel**：直接丢掉本地表里的引用会让
// 协程变成孤儿——它还在跑，但再也没人能取消它，也没人回收
// 它的输出。
//
// 48 比 24 宽松一倍：一个跑了两天的作业几乎一定卡死，但按
// 24 小时直接杀会误伤真正长时间运行的构建或测试。
func DecideJobCleanup(snapshot JobCleanupSnapshot) JobCleanupAction {
	if snapshot.Done {
		if snapshot.AgeHours > JobTTLHours {
			return JobCleanupAction{Remove: true, Reason: JobCleanupReasonTTL}
		}
		return JobCleanupAction{}
	}
	if snapshot.AgeHours > JobStaleRunningHours {
		return JobCleanupAction{
			Remove: true, Cancel: true, Reason: JobCleanupReasonStale,
		}
	}
	return JobCleanupAction{}
}

// JobCleanupSummary 是一次清理的统计。
type JobCleanupSummary struct {
	Expired int
	Stale   int
	Total   int
}

// SummarizeJobCleanup 汇总一批清理决定。
func SummarizeJobCleanup(snapshots []JobCleanupSnapshot) JobCleanupSummary {
	summary := JobCleanupSummary{}
	for _, snapshot := range snapshots {
		action := DecideJobCleanup(snapshot)
		if !action.Remove {
			continue
		}
		summary.Total++
		switch action.Reason {
		case JobCleanupReasonTTL:
			summary.Expired++
		case JobCleanupReasonStale:
			summary.Stale++
		}
	}
	return summary
}

// ---------- 启动门控 ----------

// ShouldRunInBackground 判定能否把一条命令放到后台。
//
// 对应 `run_in_background` 的两道门控：
//
//  1. 命令非空
//  2. **不在 no-retention 隐私模式**
//
// 第 2 道的消息说明了原因：后台作业的输出**会留在 Redis 里
// 并被重放进会话**，而用户选择「不留存」正是为了让内容不落盘。
// 所以这条不是「功能不可用」而是「与你的隐私选择冲突」。
func ShouldRunInBackground(command string, noRetention bool) (bool, string) {
	if strings.TrimSpace(command) == "" {
		return false, "command is required"
	}
	if noRetention {
		return false, "run_in_background is unavailable in no_retention privacy mode: " +
			"its output would be retained in Redis and replayed into the session. " +
			"Run the command in the foreground instead."
	}
	return true, ""
}

// BuildJobStartedResult 构造启动成功的回包。
func BuildJobStartedResult(jobID string) map[string]any {
	return map[string]any{
		"job_id": jobID,
		"status": JobStatusStarted,
		"note":   "check with job_output(job_id)",
	}
}

// ---------- 描述 ----------

// DescribeJobOutputView 返回输出查询结果的一行描述。
func DescribeJobOutputView(view JobOutputView) string {
	if view.Error != "" {
		return "job output: error (" + view.Error + ")"
	}
	suffix := ""
	if view.Status != JobStatusRunning && view.Output == "" {
		suffix = " (no output)"
	}
	return fmt.Sprintf("job output: %s status=%s exit=%d%s",
		view.JobID, view.Status, view.ExitCode, suffix)
}

// DescribeJobKillOutcome 返回取消结果的一行描述。
func DescribeJobKillOutcome(outcome JobKillOutcome) string {
	if outcome.Error != "" {
		return "job kill: refused (" + outcome.Error + ")"
	}
	return "job kill: " + outcome.JobID + " → " + outcome.Status
}

// DescribeJobCleanup 返回清理统计的一行描述。
func DescribeJobCleanup(summary JobCleanupSummary) string {
	if summary.Total == 0 {
		return "job cleanup: nothing to do"
	}
	return fmt.Sprintf("job cleanup: %d removed (%d expired, %d stale)",
		summary.Total, summary.Expired, summary.Stale)
}
