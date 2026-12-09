package queue

import (
	"strings"
	"testing"
)

func TestQueueSpecConstants(t *testing.T) {
	if QueueDefaultMaxLen != 100000 {
		t.Fatalf("主流上限不对：%d", QueueDefaultMaxLen)
	}
	// **死信上限是主流的十分之一**
	if QueueDefaultDLQMaxLen != 10000 {
		t.Fatalf("死信上限不对：%d", QueueDefaultDLQMaxLen)
	}
	if QueueDefaultMaxLen != QueueDefaultDLQMaxLen*10 {
		t.Fatal("应是十倍关系")
	}
}

// ---------- 队列规格 ----------

// **两个队列，键与组独立**。
func TestQueueSpecs(t *testing.T) {
	engine := EngineQueue()
	kb := KBQueue()

	// **Key 不同**
	if engine.Key == kb.Key {
		t.Fatal("Key 不该相同")
	}
	// **Stream 不同**
	if engine.Stream == kb.Stream {
		t.Fatal("Stream 不该相同")
	}
	// **Group 不同**（独立消费组是分开的关键）
	if engine.Group == kb.Group {
		t.Fatal("Group 不该相同")
	}
	// **DLQ 不同**
	if engine.DLQ == kb.DLQ {
		t.Fatal("DLQ 不该相同")
	}
	// **Delayed 不同**
	if engine.Delayed == kb.Delayed {
		t.Fatal("Delayed 不该相同")
	}

	// 上限相同
	if engine.MaxLen != QueueDefaultMaxLen || kb.MaxLen != QueueDefaultMaxLen {
		t.Fatal("上限应一致")
	}
}

// **键都走 Rkey**。
func TestQueueSpecKeys(t *testing.T) {
	engine := EngineQueue()

	if !strings.Contains(engine.Stream, "engine:tasks") {
		t.Fatalf("Stream 不对：%q", engine.Stream)
	}
	if !strings.Contains(engine.DLQ, "dlq") {
		t.Fatalf("DLQ 不对：%q", engine.DLQ)
	}
	if !strings.Contains(engine.Delayed, "delayed") {
		t.Fatalf("Delayed 不对：%q", engine.Delayed)
	}
	// **KB 的流以引擎流为前缀**
	kb := KBQueue()
	if !strings.HasPrefix(kb.Stream, engine.Stream) {
		t.Fatalf("KB 流应是引擎流的子键：%q vs %q", kb.Stream, engine.Stream)
	}
	// **但不同**
	if kb.Stream == engine.Stream {
		t.Fatal("不该相同")
	}
}

func TestAllQueues(t *testing.T) {
	queues := AllQueues()

	if len(queues) != 2 {
		t.Fatalf("应有 2 个：%d", len(queues))
	}
}

// ---------- 任务路由 ----------

// **未知类型走引擎队列**。
func TestQueueForTask(t *testing.T) {
	// **kb_index 走 KB 队列**
	if got := QueueForTask("kb_index"); got.Key != "kb" {
		t.Fatalf("应是 kb：%q", got.Key)
	}

	// **其他走引擎**
	for _, taskType := range []string{"chat", "unknown", "", "kb"} {
		if got := QueueForTask(taskType); got.Key != "engine" {
			t.Errorf("%q 应走 engine：%q", taskType, got.Key)
		}
	}
}

// **按 Key 比较**。
func TestIsForeignQueue(t *testing.T) {
	engine := EngineQueue()
	kb := KBQueue()

	// **kb_index 在引擎队列里是「外来」**
	if !IsForeignQueue("kb_index", engine) {
		t.Fatal("应是外来")
	}
	// kb_index 在 KB 队列里不是外来
	if IsForeignQueue("kb_index", kb) {
		t.Fatal("不该是外来")
	}
	// 普通任务在引擎队列里不是外来
	if IsForeignQueue("chat", engine) {
		t.Fatal("不该是外来")
	}
	// **普通任务在 KB 队列里是外来**
	if !IsForeignQueue("chat", kb) {
		t.Fatal("应是外来")
	}
}

// ---------- PENDING 解析 ----------

// **五支，第一支是 Python 陷阱**。
func TestParseQueuePendingCount(t *testing.T) {
	// **布尔不是计数**
	for _, summary := range []any{true, false} {
		if _, ok := ParseQueuePendingCount(summary); ok {
			t.Errorf("%v 不该有值", summary)
		}
	}

	// 整数
	if got, ok := ParseQueuePendingCount(42); !ok || got != 42 {
		t.Fatalf("整数不对：%d %v", got, ok)
	}

	// 字符串
	if got, ok := ParseQueuePendingCount("17"); !ok || got != 17 {
		t.Fatalf("字符串不对：%d %v", got, ok)
	}

	// **字典取 pending**
	if got, ok := ParseQueuePendingCount(map[string]any{"pending": 5}); !ok || got != 5 {
		t.Fatalf("字典不对：%d %v", got, ok)
	}
	// **缺 pending → 0 但有值**
	if got, ok := ParseQueuePendingCount(map[string]any{}); !ok || got != 0 {
		t.Fatalf("缺字段应是 0 有值：%d %v", got, ok)
	}

	// **列表取第一个**
	if got, ok := ParseQueuePendingCount([]any{9, 1}); !ok || got != 9 {
		t.Fatalf("列表不对：%d %v", got, ok)
	}
	// **空列表 → 无值**
	if _, ok := ParseQueuePendingCount([]any{}); ok {
		t.Fatal("空列表不该有值")
	}

	// nil
	if _, ok := ParseQueuePendingCount(nil); ok {
		t.Fatal("nil 不该有值")
	}
}

// **「无值」与「0」不同**。
func TestParseQueuePendingCountUnknownVsZero(t *testing.T) {
	// **无值**：解析失败
	if _, ok := ParseQueuePendingCount("not a number"); ok {
		t.Fatal("解析失败应无值")
	}
	if _, ok := ParseQueuePendingCount(""); ok {
		t.Fatal("空串应无值")
	}
	if _, ok := ParseQueuePendingCount([]any{"bad"}); ok {
		t.Fatal("坏元素应无值")
	}

	// **0 有值**：明确的「没有待处理」
	if got, ok := ParseQueuePendingCount(0); !ok || got != 0 {
		t.Fatal("0 应有值")
	}
	if got, ok := ParseQueuePendingCount("0"); !ok || got != 0 {
		t.Fatal("字符串 0 应有值")
	}
}

// ---------- 作业事件 ----------

func TestJobEventConstants(t *testing.T) {
	if JobEventStarted != "job.started" {
		t.Fatalf("事件名不对：%q", JobEventStarted)
	}
	if JobEventSettled != "job.settled" {
		t.Fatalf("事件名不对：%q", JobEventSettled)
	}
	if JobEventsChannelName != "job:events" {
		t.Fatalf("通道名不对：%q", JobEventsChannelName)
	}
	if MaxJobEventErrorChars != 500 {
		t.Fatalf("错误上限不对：%d", MaxJobEventErrorChars)
	}
}

func TestJobEventsChannel(t *testing.T) {
	channel := JobEventsChannel()

	if !strings.Contains(channel, JobEventsChannelName) {
		t.Fatalf("应含通道名：%q", channel)
	}
}

// **五态**。
func TestJobStatuses(t *testing.T) {
	// **只有 running 不是终态**
	if IsTerminalJobStatus(JobStRunning) {
		t.Fatal("running 不该是终态")
	}
	if !IsValidJobEventStatus(JobStRunning) {
		t.Fatal("running 应合法")
	}

	// **四个终态**
	for _, status := range []string{JobStCompleted, JobStFailed, JobStDeferred, JobStDiscarded} {
		if !IsTerminalJobStatus(status) {
			t.Errorf("%q 应是终态", status)
		}
		if !IsValidJobEventStatus(status) {
			t.Errorf("%q 应合法", status)
		}
	}

	// 非法
	for _, status := range []string{"", "weird", "RUNNING", "done"} {
		if IsValidJobEventStatus(status) {
			t.Errorf("%q 不该合法", status)
		}
		if IsTerminalJobStatus(status) {
			t.Errorf("%q 不该是终态", status)
		}
	}
}

// ---------- 身份解析 ----------

// **四支，失败回退任务 ID**。
func TestResolveJobIdentity(t *testing.T) {
	// 正常
	jobID, sessionID := ResolveJobIdentity(
		`{"job_id":"j1","session_id":"s1"}`, "task-1")
	if jobID != "j1" || sessionID != "s1" {
		t.Fatalf("不对：%q %q", jobID, sessionID)
	}

	// **JSON 坏了 → 回退任务 ID**
	jobID, sessionID = ResolveJobIdentity("not json", "task-1")
	if jobID != "task-1" {
		t.Fatalf("应回退：%q", jobID)
	}
	if sessionID != "" {
		t.Fatalf("会话应是空：%q", sessionID)
	}

	// **非对象 → 回退**
	jobID, _ = ResolveJobIdentity(`"just a string"`, "task-1")
	if jobID != "task-1" {
		t.Fatalf("应回退：%q", jobID)
	}

	// **空载荷用 {}**
	jobID, sessionID = ResolveJobIdentity("", "task-1")
	if jobID != "task-1" || sessionID != "" {
		t.Fatalf("不对：%q %q", jobID, sessionID)
	}
}

// **job_id 的三级回退**。
func TestResolveJobIdentityFallback(t *testing.T) {
	// **payload 有 job_id → 用它**
	jobID, _ := ResolveJobIdentity(`{"job_id":"from-payload"}`, "from-task")
	if jobID != "from-payload" {
		t.Fatalf("应用 payload：%q", jobID)
	}

	// **job_id 为 null → 用 task_id**
	jobID, _ = ResolveJobIdentity(`{"job_id":null}`, "from-task")
	if jobID != "from-task" {
		t.Fatalf("应退到 task_id：%q", jobID)
	}

	// **job_id 为空串 → 用 task_id**
	jobID, _ = ResolveJobIdentity(`{"job_id":""}`, "from-task")
	if jobID != "from-task" {
		t.Fatalf("应退到 task_id：%q", jobID)
	}

	// **都说空 → 空串**
	jobID, _ = ResolveJobIdentity(`{}`, "")
	if jobID != "" {
		t.Fatalf("应是空：%q", jobID)
	}
}

// ---------- 事件载荷 ----------

// **八个键**。
func TestBuildJobEventPayload(t *testing.T) {
	timestamp := 1234.5
	payload := BuildJobEventPayload(JobEventInput{
		Event: JobEventStarted, JobID: "j1", TaskType: "kb_index",
		Status: JobStRunning, SessionID: "s1", TenantID: 7,
		Timestamp: &timestamp,
	}, nil)

	if len(payload) != 8 {
		t.Fatalf("应有 8 个键：%d (%v)", len(payload), payload)
	}
	if payload["type"] != JobEventStarted {
		t.Fatalf("type 不对：%v", payload["type"])
	}
	if payload["tenant_id"] != int64(7) {
		t.Fatalf("tenant_id 不对：%v", payload["tenant_id"])
	}
	if payload["ts"] != 1234.5 {
		t.Fatalf("ts 不对：%v", payload["ts"])
	}
	// **空错误保持空串**
	if payload["error"] != "" {
		t.Fatalf("error 应是空：%v", payload["error"])
	}
}

// **ts 缺省当前时刻**。
func TestBuildJobEventPayloadDefaultTimestamp(t *testing.T) {
	payload := BuildJobEventPayload(JobEventInput{
		Event: JobEventSettled, JobID: "j", Status: JobStCompleted,
	}, nil)

	stamp, ok := payload["ts"].(float64)
	if !ok {
		t.Fatalf("ts 应是浮点：%T", payload["ts"])
	}
	// 在合理范围内（2020 年之后）
	if stamp < 1577836800 {
		t.Fatalf("ts 不合理：%v", stamp)
	}
}

// **错误先脱敏再截断**。
func TestBuildJobEventPayloadErrorRedactFirst(t *testing.T) {
	// 秘密跨越 500 字符边界
	prefix := strings.Repeat("a", 495)
	secret := "LEAKEDSECRETVALUE"
	longError := prefix + secret + "tail"

	payload := BuildJobEventPayload(JobEventInput{
		Event: JobEventSettled, JobID: "j", Status: JobStFailed,
		Error: longError,
	}, func(text string) string {
		return strings.ReplaceAll(text, secret, "[redacted]")
	})

	errorText, _ := payload["error"].(string)

	// **不该残留秘密的任何部分**
	if strings.Contains(errorText, "LEAKED") {
		t.Fatalf("应完全脱敏：%q", errorText)
	}
	// **截断到 500 字符**
	if len([]rune(errorText)) > MaxJobEventErrorChars {
		t.Fatalf("应截断到 500：%d", len([]rune(errorText)))
	}
}

// 错误截断。
func TestBuildJobEventPayloadErrorTruncation(t *testing.T) {
	long := strings.Repeat("x", MaxJobEventErrorChars+200)

	payload := BuildJobEventPayload(JobEventInput{
		Event: JobEventSettled, Status: JobStFailed, Error: long,
	}, nil)

	errorText, _ := payload["error"].(string)

	if len([]rune(errorText)) != MaxJobEventErrorChars {
		t.Fatalf("应恰好 500：%d", len([]rune(errorText)))
	}
}

// 短错误不截断。
func TestBuildJobEventPayloadErrorShort(t *testing.T) {
	payload := BuildJobEventPayload(JobEventInput{
		Event: JobEventSettled, Status: JobStFailed, Error: "short error",
	}, nil)

	if payload["error"] != "short error" {
		t.Fatalf("不该改：%v", payload["error"])
	}
}

// ---------- 描述 ----------

func TestDescribeQueueSpec(t *testing.T) {
	desc := DescribeQueueSpec(EngineQueue())

	for _, expected := range []string{"engine", "engine-workers", "100000", "10000"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

// **不含错误内容**。
func TestDescribeJobEventPayload(t *testing.T) {
	payload := BuildJobEventPayload(JobEventInput{
		Event: JobEventSettled, JobID: "j1", Status: JobStFailed,
		Error: "connection to secret.internal:6379 refused",
	}, nil)

	desc := DescribeJobEventPayload(payload)

	if !strings.Contains(desc, "j1") {
		t.Fatalf("应含作业 ID：%q", desc)
	}
	if !strings.Contains(desc, "failed") {
		t.Fatalf("应含状态：%q", desc)
	}
	// **不含错误内容**
	if strings.Contains(desc, "secret.internal") {
		t.Fatalf("不该含错误内容：%q", desc)
	}
	if !strings.Contains(desc, "chars") {
		t.Fatalf("应报长度：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次任务路由的完整链。
func TestQueueRoutingEndToEnd(t *testing.T) {
	// 1. **一个索引任务**
	taskType := "kb_index"
	spec := QueueForTask(taskType)

	// 2. **路由到 KB 队列**
	if spec.Key != "kb" {
		t.Fatalf("应用 kb：%q", spec.Key)
	}

	// 3. **KB 消费者确认不是外来任务**
	if IsForeignQueue(taskType, spec) {
		t.Fatal("不该是外来")
	}

	// 4. **引擎消费者确认是外来任务**（应该重新投递）
	if !IsForeignQueue(taskType, EngineQueue()) {
		t.Fatal("引擎消费者应判外来")
	}

	// 5. **描述**
	desc := DescribeQueueSpec(spec)
	if !strings.Contains(desc, "kb-workers") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// 一次事件发布的完整链。
func TestJobEventPublishEndToEnd(t *testing.T) {
	// 1. **从载荷解析身份**
	payloadRaw := `{"job_id":"job-99","session_id":"sess-7"}`
	jobID, sessionID := ResolveJobIdentity(payloadRaw, "task-fallback")

	if jobID != "job-99" {
		t.Fatalf("作业 ID 不对：%q", jobID)
	}
	if sessionID != "sess-7" {
		t.Fatalf("会话 ID 不对：%q", sessionID)
	}

	// 2. **构造事件**
	timestamp := 9999.0
	event := BuildJobEventPayload(JobEventInput{
		Event: JobEventSettled, JobID: jobID, TaskType: "chat",
		Status: JobStCompleted, SessionID: sessionID, TenantID: 1,
		Timestamp: &timestamp,
	}, nil)

	// 3. **校验状态**
	status, _ := event["status"].(string)
	if !IsTerminalJobStatus(status) {
		t.Fatalf("应是终态：%q", status)
	}

	// 4. **通道**
	channel := JobEventsChannel()
	if !strings.Contains(channel, JobEventsChannelName) {
		t.Fatalf("通道不对：%q", channel)
	}

	// 5. **描述安全**
	desc := DescribeJobEventPayload(event)
	if !strings.Contains(desc, "job-99") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// PENDING 解析失败的完整链：**不裁剪**。
func TestQueuePendingUnknownEndToEnd(t *testing.T) {
	// Redis 出故障，XPENDING 返回无法解析的值
	summary := map[string]any{"unexpected": "shape"}

	count, ok := ParseQueuePendingCount(summary)

	// **有值且是 0**（缺 pending 字段）
	if !ok {
		t.Fatal("应有值")
	}
	if count != 0 {
		t.Fatalf("应是 0：%d", count)
	}

	// **对照：完全无法解析 → 无值 → 调用方不该裁剪**
	if _, ok := ParseQueuePendingCount(struct{}{}); ok {
		t.Fatal("应无值")
	}
}
