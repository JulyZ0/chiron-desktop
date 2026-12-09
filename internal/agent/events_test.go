package agent

import (
	"strings"
	"testing"
	"time"
)

func TestEventConstants(t *testing.T) {
	// 十个事件类型，与 event_sink.py:13-22 一致
	types := []string{
		"subagent.started", "subagent.status", "subagent.reasoning",
		"subagent.text", "subagent.notice", "subagent.approval",
		"subagent.ask", "subagent.done", "subagent.tool_call", "subagent.tool_result",
	}
	for _, want := range types {
		found := false
		for _, got := range []string{
			EventStarted, EventStatus, EventReasoning, EventText, EventNotice,
			EventApproval, EventAsk, EventDone, EventToolCall, EventToolResult,
		} {
			if got == want {
				found = true
			}
		}
		if !found {
			t.Errorf("缺少事件类型 %q", want)
		}
	}
}

func TestEventCategories(t *testing.T) {
	// 四个 preview
	if len(PreviewEvents) != 4 {
		t.Fatalf("preview 应有 4 个，实际 %d", len(PreviewEvents))
	}
	for _, eventType := range []string{EventStatus, EventReasoning, EventText, EventNotice} {
		if !IsPreviewEvent(eventType) {
			t.Errorf("%q 应是 preview", eventType)
		}
	}

	// 两个 terminal
	if len(TerminalEvents) != 2 {
		t.Fatalf("terminal 应有 2 个，实际 %d", len(TerminalEvents))
	}

	// 六个 important
	if len(ImportantEvents) != 6 {
		t.Fatalf("important 应有 6 个，实际 %d", len(ImportantEvents))
	}
	for _, eventType := range []string{
		EventStarted, EventDone, EventApproval, EventAsk, EventToolCall, EventToolResult,
	} {
		if !IsImportantEvent(eventType) {
			t.Errorf("%q 应是 important", eventType)
		}
	}
}

// **important 与 preview 不该重叠**：一条事件要么可丢要么不可丢。
func TestEventCategoriesDisjoint(t *testing.T) {
	for eventType := range PreviewEvents {
		if _, overlap := ImportantEvents[eventType]; overlap {
			t.Errorf("%q 同时是 preview 与 important", eventType)
		}
	}
}

func TestQueueConstants(t *testing.T) {
	if DefaultQueueMaxSize != 256 {
		t.Fatalf("队列上限应为 256，实际 %d", DefaultQueueMaxSize)
	}
	if DefaultMergeWindow != 0.25 {
		t.Fatalf("合并窗口应为 0.25，实际 %v", DefaultMergeWindow)
	}
	if DefaultPerRunBudget != 20 {
		t.Fatalf("预算应为 20，实际 %d", DefaultPerRunBudget)
	}
	if DefaultBufferBytes != 8192 {
		t.Fatalf("缓冲应为 8KB，实际 %d", DefaultBufferBytes)
	}
	if DefaultDeliverQueue != 1024 {
		t.Fatalf("投递队列应为 1024，实际 %d", DefaultDeliverQueue)
	}
}

// ---------- 事件负载 ----------

// **只输出非空字段**：每条 payload 都是一个 SSE 帧。
func TestEventDictOmitsEmpty(t *testing.T) {
	event := SubagentEvent{Type: EventStatus, RunID: "run-1"}

	dict := event.Dict(nil)

	// 必有的三个
	if dict["type"] != EventStatus || dict["run_id"] != "run-1" || dict["depth"] != 1 {
		t.Fatalf("基础字段不对：%v", dict)
	}
	// 空字段不该出现
	for _, key := range []string{"session_id", "parent_run_id", "profile", "status",
		"content", "usage", "summary", "tool_name", "error"} {
		if _, exists := dict[key]; exists {
			t.Errorf("%q 不该出现：%v", key, dict)
		}
	}
}

// **content / tool_arguments / error 要脱敏**。
func TestEventDictRedacts(t *testing.T) {
	redact := func(text string) string {
		return strings.ReplaceAll(text, "secret", "[redacted]")
	}

	event := SubagentEvent{
		Type:          EventToolResult,
		RunID:         "run-1",
		Content:       "结果是 secret",
		ToolArguments: `{"key":"secret"}`,
		Error:         "错误含 secret",
	}

	dict := event.Dict(redact)

	if strings.Contains(dict["content"].(string), "secret") {
		t.Fatalf("content 应脱敏：%v", dict["content"])
	}
	if strings.Contains(dict["tool_arguments"].(string), "secret") {
		t.Fatalf("tool_arguments 应脱敏：%v", dict["tool_arguments"])
	}
	if strings.Contains(dict["error"].(string), "secret") {
		t.Fatalf("error 应脱敏：%v", dict["error"])
	}
}

// nil 脱敏函数时原样输出。
func TestEventDictNilRedact(t *testing.T) {
	event := SubagentEvent{Type: EventText, RunID: "r", Content: "原文"}
	dict := event.Dict(nil)

	if dict["content"] != "原文" {
		t.Fatalf("应原样：%v", dict["content"])
	}
}

// **ask 事件特殊**：question 是 content 的别名，加 options 与 allow_free_text。
func TestEventDictAsk(t *testing.T) {
	event := SubagentEvent{
		Type:          EventAsk,
		RunID:         "run-1",
		Content:       "选哪个？",
		Options:       []string{"A", "B"},
		AllowFreeText: true,
	}

	dict := event.Dict(nil)

	if dict["question"] != "选哪个？" {
		t.Fatalf("question 应是 content：%v", dict["question"])
	}
	options := dict["options"].([]string)
	if len(options) != 2 {
		t.Fatalf("options 不对：%v", options)
	}
	if dict["allow_free_text"] != true {
		t.Fatalf("allow_free_text 不对：%v", dict["allow_free_text"])
	}
}

// ask 的 options 为 nil 时要变成空数组。
func TestEventDictAskNilOptions(t *testing.T) {
	event := SubagentEvent{Type: EventAsk, RunID: "r", Content: "问"}

	dict := event.Dict(nil)
	options, ok := dict["options"].([]string)
	if !ok || len(options) != 0 {
		t.Fatalf("应是空数组：%v", dict["options"])
	}
}

// depth 为 0 时默认 1。
func TestEventDictDefaultDepth(t *testing.T) {
	event := SubagentEvent{Type: EventStatus, RunID: "r"}
	if event.Dict(nil)["depth"] != 1 {
		t.Fatalf("depth 应默认 1")
	}
}

func TestEventDictDropped(t *testing.T) {
	event := SubagentEvent{
		Type:    EventDone,
		RunID:   "r",
		Dropped: map[string]int{"preview": 5},
	}

	dict := event.Dict(nil)
	dropped, ok := dict["dropped"].(map[string]int)
	if !ok || dropped["preview"] != 5 {
		t.Fatalf("dropped 不对：%v", dict["dropped"])
	}
}

// ---------- 队列推送 ----------

func TestPushBasic(t *testing.T) {
	sink := NewEventSink("session-1", nil)

	sink.Push(SubagentEvent{Type: EventStarted, RunID: "run-1"}, true)

	if got := sink.PendingCount(); got != 1 {
		t.Fatalf("应有 1 条，实际 %d", got)
	}

	drained := sink.Drain()
	if len(drained) != 1 {
		t.Fatalf("取出应有 1 条：%v", drained)
	}
	// session_id 应被补上
	if drained[0].SessionID != "session-1" {
		t.Fatalf("应补 session_id：%q", drained[0].SessionID)
	}
	// 取出后队列空
	if got := sink.PendingCount(); got != 0 {
		t.Fatalf("应清空，实际 %d", got)
	}
}

// **important 事件不消耗预算**。
func TestPushImportantNoBudget(t *testing.T) {
	sink := NewEventSink("s", nil)
	current := 1000.0
	sink.SetClock(func() float64 { return current })

	// 推 50 条 important（远超预算 20）
	for i := 0; i < 50; i++ {
		sink.Push(SubagentEvent{Type: EventToolCall, RunID: "run-1"}, false)
	}

	if got := sink.PendingCount(); got != 50 {
		t.Fatalf("important 不该被丢，实际 %d", got)
	}
	if sink.Stats()["dropped"] != 0 {
		t.Fatalf("不该有丢弃：%v", sink.Stats())
	}
}

// **preview 事件受预算限制**。
func TestPushPreviewBudget(t *testing.T) {
	sink := NewEventSink("s", nil)
	current := 1000.0
	sink.SetClock(func() float64 { return current })

	// 推 30 条 preview（预算 20/秒）
	for i := 0; i < 30; i++ {
		sink.Push(SubagentEvent{Type: EventText, RunID: "run-1"}, false)
	}

	// 应有 20 条入队，10 条被丢
	if got := sink.PendingCount(); got != DefaultPerRunBudget {
		t.Fatalf("应入队 %d 条，实际 %d", DefaultPerRunBudget, got)
	}
	if got := sink.Stats()["dropped"]; got != 10 {
		t.Fatalf("应丢 10 条，实际 %d", got)
	}
}

// **预算每秒重置**。
func TestPushBudgetResets(t *testing.T) {
	sink := NewEventSink("s", nil)
	current := 1000.0
	sink.SetClock(func() float64 { return current })

	// 用光预算
	for i := 0; i < DefaultPerRunBudget; i++ {
		sink.Push(SubagentEvent{Type: EventText, RunID: "run-1"}, false)
	}
	// 再推应被丢
	sink.Push(SubagentEvent{Type: EventText, RunID: "run-1"}, false)
	if sink.Stats()["dropped"] != 1 {
		t.Fatal("应被丢")
	}

	// 推进 1 秒，预算重置
	current += 1.0
	sink.Push(SubagentEvent{Type: EventText, RunID: "run-1"}, false)

	if sink.Stats()["dropped"] != 1 {
		t.Fatalf("重置后不该再丢，实际 %v", sink.Stats())
	}
}

// **预算按 run_id 独立**：一个子代理刷屏不影响别的。
func TestPushBudgetPerRun(t *testing.T) {
	sink := NewEventSink("s", nil)
	current := 1000.0
	sink.SetClock(func() float64 { return current })

	// run-1 用光预算
	for i := 0; i < DefaultPerRunBudget; i++ {
		sink.Push(SubagentEvent{Type: EventText, RunID: "run-1"}, false)
	}
	sink.Push(SubagentEvent{Type: EventText, RunID: "run-1"}, false) // 被丢

	// run-2 的预算不受影响
	sink.Push(SubagentEvent{Type: EventText, RunID: "run-2"}, false)

	if sink.Stats()["dropped"] != 1 {
		t.Fatalf("run-2 不该被影响：%v", sink.Stats())
	}
}

// **队列满时丢最老的 preview**。
func TestPushDropsOldestPreview(t *testing.T) {
	sink := NewEventSink("s", nil)
	current := 1000.0
	sink.SetClock(func() float64 { return current })
	sink.maxSize = 3
	sink.budget = 1000 // 关掉预算限制

	// 塞满 preview
	for i := 0; i < 3; i++ {
		sink.Push(SubagentEvent{Type: EventText, RunID: "run-1", Content: "x"}, false)
	}

	// 再推一条 important：应丢最老的 preview
	sink.Push(SubagentEvent{Type: EventToolCall, RunID: "run-1"}, false)

	if got := sink.PendingCount(); got != 3 {
		t.Fatalf("应保持 3 条，实际 %d", got)
	}
	// 最后一条应是 important
	drained := sink.Drain()
	last := drained[len(drained)-1]
	if last.Type != EventToolCall {
		t.Fatalf("最后应是 tool_call：%q", last.Type)
	}
}

// 队列里全是 important 时退化成丢最老的。
func TestPushDropsOldestWhenAllImportant(t *testing.T) {
	sink := NewEventSink("s", nil)
	current := 1000.0
	sink.SetClock(func() float64 { return current })
	sink.maxSize = 2

	sink.Push(SubagentEvent{Type: EventToolCall, RunID: "r", ToolCallID: "1"}, false)
	sink.Push(SubagentEvent{Type: EventToolCall, RunID: "r", ToolCallID: "2"}, false)
	// 再推：队列满且全是 important，丢最老的
	sink.Push(SubagentEvent{Type: EventToolCall, RunID: "r", ToolCallID: "3"}, false)

	drained := sink.Drain()
	if len(drained) != 2 {
		t.Fatalf("应有 2 条：%v", drained)
	}
	// 最老的（id=1）应被丢
	if drained[0].ToolCallID != "2" {
		t.Fatalf("最老的应被丢，首条是 %q", drained[0].ToolCallID)
	}
}

// 丢弃统计按类型分开。
func TestDroppedByKind(t *testing.T) {
	sink := NewEventSink("s", nil)
	current := 1000.0
	sink.SetClock(func() float64 { return current })

	// 用光预算
	for i := 0; i < DefaultPerRunBudget+5; i++ {
		sink.Push(SubagentEvent{Type: EventText, RunID: "r"}, false)
	}

	byKind := sink.DroppedByKind()
	if byKind["preview"] != 5 {
		t.Fatalf("preview 应丢 5 条，实际 %v", byKind)
	}
}

// ---------- 持久化投递 ----------

func TestAttachPersistent(t *testing.T) {
	sink := NewEventSink("s", nil)

	var received []map[string]any
	sink.AttachPersistent(func(payload map[string]any) {
		received = append(received, payload)
	})

	sink.Push(SubagentEvent{Type: EventStarted, RunID: "r"}, true)

	if len(received) != 1 {
		t.Fatalf("应投递 1 条，实际 %d", len(received))
	}
	if received[0]["type"] != EventStarted {
		t.Fatalf("投递内容不对：%v", received[0])
	}
}

// 投递的回调在锁外执行（否则慢回调会阻塞整个 sink）。
func TestDeliverOutsideLock(t *testing.T) {
	sink := NewEventSink("s", nil)

	sink.AttachPersistent(func(map[string]any) {
		// 回调里再查状态：如果持锁会死锁
		done := make(chan struct{})
		go func() {
			sink.Stats()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(time.Second):
			panic("投递回调在锁内执行")
		}
	})

	sink.Push(SubagentEvent{Type: EventStarted, RunID: "r"}, true)
}

// ---------- 流式合并 ----------

func TestMergeProgress(t *testing.T) {
	sink := NewEventSink("s", nil)
	current := 1000.0
	sink.SetClock(func() float64 { return current })

	sink.MergeProgress("run-1", EventText, "第一段", "", 1, "")
	sink.MergeProgress("run-1", EventText, "第二段", "", 1, "")

	// 还没到窗口，不该发出
	sink.FlushPending("", false)
	if sink.PendingCount() != 0 {
		t.Fatal("未到窗口不该发出")
	}

	// 推进过窗口
	current += DefaultMergeWindow + 0.01
	sink.FlushPending("", false)

	if sink.PendingCount() != 1 {
		t.Fatalf("应发出 1 条：%d", sink.PendingCount())
	}

	drained := sink.Drain()
	if drained[0].Content != "第一段第二段" {
		t.Fatalf("应合并：%q", drained[0].Content)
	}
}

// **reasoning 与 text 是两个独立的流**，不能合并到一起。
func TestMergeProgressSeparateChannels(t *testing.T) {
	sink := NewEventSink("s", nil)
	current := 1000.0
	sink.SetClock(func() float64 { return current })

	sink.MergeProgress("run-1", EventText, "正文", "", 1, "")
	sink.MergeProgress("run-1", EventReasoning, "思考", "", 1, "")

	// force 立即刷
	sink.FlushPending("", true)

	drained := sink.Drain()
	if len(drained) != 2 {
		t.Fatalf("应是 2 条独立事件：%v", drained)
	}

	seen := map[string]string{}
	for _, event := range drained {
		seen[event.Type] = event.Content
	}
	if seen[EventText] != "正文" {
		t.Fatalf("text 内容不对：%v", seen)
	}
	if seen[EventReasoning] != "思考" {
		t.Fatalf("reasoning 内容不对：%v", seen)
	}
}

// **超出缓冲时保留尾部**：流式输出里最新的内容更重要。
func TestMergeProgressTailTruncation(t *testing.T) {
	sink := NewEventSink("s", nil)
	current := 1000.0
	sink.SetClock(func() float64 { return current })
	sink.bufferBytes = 20

	sink.MergeProgress("run-1", EventText, strings.Repeat("A", 20), "", 1, "")
	sink.MergeProgress("run-1", EventText, "尾部标记", "", 1, "")

	sink.FlushPending("", true)
	drained := sink.Drain()

	if !strings.Contains(drained[0].Content, "尾部标记") {
		t.Fatalf("应保留尾部：%q", drained[0].Content)
	}
	if !drained[0].Truncated {
		t.Fatal("应标记截断")
	}
}

// 空参数被忽略。
func TestMergeProgressEmpty(t *testing.T) {
	sink := NewEventSink("s", nil)

	sink.MergeProgress("", EventText, "内容", "", 1, "")
	sink.MergeProgress("run-1", "", "内容", "", 1, "")
	sink.MergeProgress("run-1", EventText, "", "", 1, "")

	sink.FlushPending("", true)
	if sink.PendingCount() != 0 {
		t.Fatal("空参数不该产生事件")
	}
}

// 按 run_id 过滤刷。
func TestFlushPendingByRun(t *testing.T) {
	sink := NewEventSink("s", nil)
	current := 1000.0
	sink.SetClock(func() float64 { return current })

	sink.MergeProgress("run-1", EventText, "一", "", 1, "")
	sink.MergeProgress("run-2", EventText, "二", "", 1, "")

	sink.FlushPending("run-1", true)

	// 只应刷出 run-1
	drained := sink.Drain()
	if len(drained) != 1 || drained[0].RunID != "run-1" {
		t.Fatalf("应只刷 run-1：%v", drained)
	}
}

// force 为 true 时不等窗口。
func TestFlushPendingForce(t *testing.T) {
	sink := NewEventSink("s", nil)
	current := 1000.0
	sink.SetClock(func() float64 { return current })

	sink.MergeProgress("run-1", EventText, "内容", "", 1, "")
	sink.FlushPending("", true)

	if sink.PendingCount() != 1 {
		t.Fatalf("应立即刷出：%d", sink.PendingCount())
	}
}

// ---------- 字节截断 ----------

// **必须 UTF-8 安全**：从中间切会损坏字符。
func TestTailBytes(t *testing.T) {
	// 短串原样
	if got := TailBytes("abc", 10); got != "abc" {
		t.Fatalf("短串应原样：%q", got)
	}

	// 精确截断
	if got := TailBytes("abcdef", 3); got != "def" {
		t.Fatalf("应保留尾部：%q", got)
	}

	// 中文：每个字 3 字节
	text := "中文字"
	// 截 4 字节会落在第二个字中间
	got := TailBytes(text, 4)
	// 应该只剩最后一个完整的字
	if !utf8ValidString(got) {
		t.Fatalf("应保持 UTF-8 有效：%q", got)
	}
	if got != "字" {
		t.Fatalf("应保留最后一个完整字符，实际 %q", got)
	}
}

func utf8ValidString(text string) bool {
	for _, char := range text {
		if char == '\uFFFD' {
			return false
		}
	}
	return true
}

func TestTailBytesZero(t *testing.T) {
	for _, limit := range []int{0, -1} {
		if got := TailBytes("abc", limit); got != "" {
			t.Errorf("limit=%d 应返回空：%q", limit, got)
		}
	}
}

func TestHeadBytes(t *testing.T) {
	if got := HeadBytes("abcdef", 3); got != "abc" {
		t.Fatalf("应保留头部：%q", got)
	}

	// 中文截断
	got := HeadBytes("中文字", 4)
	if !utf8ValidString(got) {
		t.Fatalf("应保持 UTF-8 有效：%q", got)
	}
	if got != "中" {
		t.Fatalf("应保留第一个完整字符，实际 %q", got)
	}

	if got := HeadBytes("abc", 0); got != "" {
		t.Fatalf("limit=0 应返回空：%q", got)
	}
}

// ---------- 统计 ----------

func TestStats(t *testing.T) {
	sink := NewEventSink("s", nil)

	sink.Push(SubagentEvent{Type: EventStarted, RunID: "r"}, true)
	sink.Push(SubagentEvent{Type: EventText, RunID: "r"}, false)

	stats := sink.Stats()
	if stats["queued"] != 2 {
		t.Fatalf("queued 不对：%v", stats)
	}
	if stats["delivered"] != 2 {
		t.Fatalf("delivered 不对：%v", stats)
	}
	if stats["dropped"] != 0 {
		t.Fatalf("dropped 不对：%v", stats)
	}
}

// ---------- 描述 ----------

func TestDescribeEvent(t *testing.T) {
	// 工具事件
	desc := DescribeEvent(SubagentEvent{Type: EventToolCall, RunID: "r", ToolName: "shell_exec"})
	if !strings.Contains(desc, "shell_exec") {
		t.Fatalf("应含工具名：%q", desc)
	}

	// 状态事件
	desc = DescribeEvent(SubagentEvent{Type: EventStatus, RunID: "r", Status: StatusRunning})
	if !strings.Contains(desc, "running") {
		t.Fatalf("应含状态：%q", desc)
	}

	// 内容事件
	desc = DescribeEvent(SubagentEvent{Type: EventText, RunID: "r", Content: "中文"})
	if !strings.Contains(desc, "2字符") {
		t.Fatalf("应含字符数：%q", desc)
	}

	// 基础
	desc = DescribeEvent(SubagentEvent{Type: EventStarted, RunID: "r"})
	if !strings.Contains(desc, "started") {
		t.Fatalf("应含类型：%q", desc)
	}
}

// ---------- 并发安全 ----------

func TestEventSinkConcurrency(t *testing.T) {
	sink := NewEventSink("s", nil)
	done := make(chan struct{})

	for i := 0; i < 10; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			sink.Push(SubagentEvent{Type: EventText, RunID: "r"}, false)
			sink.MergeProgress("r", EventText, "x", "", 1, "")
			sink.Stats()
			sink.PendingCount()
		}()
	}
	for i := 0; i < 10; i++ {
		<-done
	}
}
