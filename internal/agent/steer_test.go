package agent

import (
	"strings"
	"testing"
	"time"
)

func TestSteerConstants(t *testing.T) {
	// 与 steer.py:12-18 一致
	if SteerTTLSeconds != 300 {
		t.Fatalf("TTL 应为 300，实际 %d", SteerTTLSeconds)
	}
	if MaxSteerPerMinute != 6 {
		t.Fatalf("每分钟上限应为 6，实际 %d", MaxSteerPerMinute)
	}
	if MaxSteerChars != 2000 {
		t.Fatalf("字符上限应为 2000，实际 %d", MaxSteerChars)
	}
	if MaxSteerQueue != 20 {
		t.Fatalf("队列深度应为 20，实际 %d", MaxSteerQueue)
	}
	if MaxChildSteerPerRun != 8 {
		t.Fatalf("子运行积压应为 8，实际 %d", MaxChildSteerPerRun)
	}
	if maxFinishedRuns != 4096 {
		t.Fatalf("已完成集合应为 4096，实际 %d", maxFinishedRuns)
	}
}

// ---------- 键构造 ----------

func TestSteerKeys(t *testing.T) {
	if got := SteerKey("s1"); got != "engine:steer:s1" {
		t.Fatalf("队列键不对：%q", got)
	}
	if got := SteerRateKey("s1"); got != "engine:steer:rate:s1" {
		t.Fatalf("速率键不对：%q", got)
	}
}

// ---------- 文本校验 ----------

func TestValidateSteerText(t *testing.T) {
	// 正常
	if reason := ValidateSteerText("请改用 PostgreSQL"); reason != "" {
		t.Fatalf("不该报错：%q", reason)
	}

	// 空白
	for _, text := range []string{"", "   ", "\n\t "} {
		if reason := ValidateSteerText(text); reason == "" {
			t.Errorf("%q 应被拒绝", text)
		}
	}

	// 超长（按 rune）
	long := strings.Repeat("中", MaxSteerChars+1)
	reason := ValidateSteerText(long)
	if reason == "" {
		t.Fatal("超长应被拒绝")
	}
	if !strings.Contains(reason, "too long") {
		t.Fatalf("原因应说明：%q", reason)
	}

	// 恰好上限可以
	exact := strings.Repeat("中", MaxSteerChars)
	if reason := ValidateSteerText(exact); reason != "" {
		t.Fatalf("恰好上限应通过：%q", reason)
	}
}

// **按 rune 计数**：2000 字符对中文是 2000 字，按字节算只有 666 字。
func TestValidateSteerTextCountsRunes(t *testing.T) {
	// 1500 个中文 = 1500 rune = 4500 字节
	// 按字节算会被拒，按 rune 算应该通过
	text := strings.Repeat("中", 1500)
	if reason := ValidateSteerText(text); reason != "" {
		t.Fatalf("1500 个中文应通过（按 rune 计）：%q", reason)
	}
}

// ---------- 子运行注册 ----------

func TestRegisterChildRun(t *testing.T) {
	queue := NewSteerQueue()
	queue.RegisterChildRun("run-1", "child-s1", "agent-parent")

	if got := queue.ChildSessionOf("run-1"); got != "child-s1" {
		t.Fatalf("子会话不对：%q", got)
	}
	if got := queue.ParentOf("run-1"); got != "agent-parent" {
		t.Fatalf("父 agent 不对：%q", got)
	}
	if got := queue.PendingCount("run-1"); got != 0 {
		t.Fatalf("初始积压应为 0，实际 %d", got)
	}
}

// 空参数被忽略。
func TestRegisterChildRunEmpty(t *testing.T) {
	queue := NewSteerQueue()

	queue.RegisterChildRun("", "child", "parent")
	queue.RegisterChildRun("run-1", "", "parent")

	if got := queue.ChildSessionOf("run-1"); got != "" {
		t.Fatalf("不该注册：%q", got)
	}
	if got := queue.ChildSessionOf(""); got != "" {
		t.Fatalf("不该注册：%q", got)
	}
}

// 未注册的查询返回空。
func TestUnregisteredQueries(t *testing.T) {
	queue := NewSteerQueue()

	if got := queue.ChildSessionOf("nope"); got != "" {
		t.Fatalf("应为空：%q", got)
	}
	if got := queue.ParentOf("nope"); got != "" {
		t.Fatalf("应为空：%q", got)
	}
	if got := queue.PendingCount("nope"); got != 0 {
		t.Fatalf("应为 0：%d", got)
	}
}

// ---------- 注销 ----------

func TestForgetChildRun(t *testing.T) {
	queue := NewSteerQueue()
	queue.RegisterChildRun("run-1", "child-s1", "parent")

	// 先投一条
	queue.Enqueue("child-s1", "插话", "user")

	queue.ForgetChildRun("run-1")

	// 注册信息应清掉
	if got := queue.ChildSessionOf("run-1"); got != "" {
		t.Fatalf("应被注销：%q", got)
	}
	// **本地队列也应清掉**：子运行结束了，队列里的插话没人消费
	if got := queue.DrainLocal("child-s1"); len(got) != 0 {
		t.Fatalf("本地队列应被清空：%v", got)
	}
}

// 注销后再 steer 返回 finished 而不是 not_found。
func TestSteerAfterForget(t *testing.T) {
	queue := NewSteerQueue()
	queue.RegisterChildRun("run-1", "child-s1", "parent")
	queue.ForgetChildRun("run-1")

	result := queue.SteerChild("run-1", "插话", "user")
	if result.Code != SteerRunFinished {
		t.Fatalf("应返回 finished，实际 %q", result.Code)
	}
}

// ---------- 给子运行发插话 ----------

func TestSteerChild(t *testing.T) {
	queue := NewSteerQueue()
	queue.RegisterChildRun("run-1", "child-s1", "parent")

	result := queue.SteerChild("run-1", "请改用 PostgreSQL", "user")
	if !result.OK {
		t.Fatalf("应成功：%+v", result)
	}
	if result.Code != SteerOK {
		t.Fatalf("码不对：%q", result.Code)
	}
	if result.ChildSession != "child-s1" {
		t.Fatalf("子会话不对：%q", result.ChildSession)
	}

	// 队列里应有一条
	drained := queue.DrainLocal("child-s1")
	if len(drained) != 1 {
		t.Fatalf("应有 1 条：%v", drained)
	}
	// 应带"来自父 Agent"前缀
	if !strings.Contains(drained[0][0], "来自父 Agent") {
		t.Fatalf("应带前缀：%q", drained[0][0])
	}
	// source 应是 parent:user
	if drained[0][1] != "parent:user" {
		t.Fatalf("source 不对：%q", drained[0][1])
	}
}

// 未注册的运行返回 not_found。
func TestSteerChildNotFound(t *testing.T) {
	queue := NewSteerQueue()
	result := queue.SteerChild("nope", "插话", "user")

	if result.Code != SteerRunNotFound {
		t.Fatalf("应返回 not_found，实际 %q", result.Code)
	}
}

// 空文本返回 invalid_message。
func TestSteerChildInvalid(t *testing.T) {
	queue := NewSteerQueue()
	queue.RegisterChildRun("run-1", "child-s1", "parent")

	result := queue.SteerChild("run-1", "   ", "user")
	if result.Code != SteerInvalidMessage {
		t.Fatalf("应返回 invalid，实际 %q", result.Code)
	}
	// 失败时也要给出子会话，便于前端处理
	if result.ChildSession != "child-s1" {
		t.Fatalf("应给出子会话：%q", result.ChildSession)
	}
}

// **积压上限是 8**。
func TestSteerChildQueueFull(t *testing.T) {
	queue := NewSteerQueue()
	queue.RegisterChildRun("run-1", "child-s1", "parent")

	// 投满
	for i := 0; i < MaxChildSteerPerRun; i++ {
		result := queue.SteerChild("run-1", "插话", "user")
		if !result.OK {
			t.Fatalf("第 %d 条应成功：%+v", i+1, result)
		}
	}

	// 再投应满
	result := queue.SteerChild("run-1", "插话", "user")
	if result.Code != SteerQueueFull {
		t.Fatalf("应返回 queue_full，实际 %q", result.Code)
	}
	if !strings.Contains(result.Reason, "queue full") {
		t.Fatalf("原因应说明：%q", result.Reason)
	}
}

// **取出后积压计数要减少**，否则重试几次队列就"满"了。
func TestSteerChildPendingReleased(t *testing.T) {
	queue := NewSteerQueue()
	queue.RegisterChildRun("run-1", "child-s1", "parent")

	for i := 0; i < 3; i++ {
		queue.SteerChild("run-1", "插话", "user")
	}
	if got := queue.PendingCount("run-1"); got != 3 {
		t.Fatalf("积压应为 3，实际 %d", got)
	}

	// 取出后释放
	drained := queue.DrainLocal("child-s1")
	queue.ReleasePending("child-s1", drained)

	if got := queue.PendingCount("run-1"); got != 0 {
		t.Fatalf("积压应归 0，实际 %d", got)
	}

	// 现在可以继续投了
	if result := queue.SteerChild("run-1", "插话", "user"); !result.OK {
		t.Fatalf("应能继续投：%+v", result)
	}
}

// **只有来自父 agent 的插话才占积压额度**。
func TestReleasePendingOnlyParent(t *testing.T) {
	queue := NewSteerQueue()
	queue.RegisterChildRun("run-1", "child-s1", "parent")

	queue.SteerChild("run-1", "父指令", "user")
	if got := queue.PendingCount("run-1"); got != 1 {
		t.Fatalf("应为 1，实际 %d", got)
	}

	// 用户自己发的插话
	queue.Enqueue("child-s1", "用户插话", "user")

	drained := queue.DrainLocal("child-s1")
	queue.ReleasePending("child-s1", drained)

	// 两条都取出，但只有一条来自 parent → 积压减 1
	if got := queue.PendingCount("run-1"); got != 0 {
		t.Fatalf("应只减来自 parent 的，实际 %d", got)
	}
}

// 积压不会减到负数。
func TestReleasePendingNoNegative(t *testing.T) {
	queue := NewSteerQueue()
	queue.RegisterChildRun("run-1", "child-s1", "parent")

	// 没有投递就释放
	queue.ReleasePending("child-s1", [][2]string{{"x", "parent:user"}})

	if got := queue.PendingCount("run-1"); got != 0 {
		t.Fatalf("不该是负数，实际 %d", got)
	}
}

// 未注册的会话释放时不动。
func TestReleasePendingUnknownSession(t *testing.T) {
	queue := NewSteerQueue()
	// 不该 panic
	queue.ReleasePending("nope", [][2]string{{"x", "parent:user"}})
}

// ---------- 本地队列 ----------

func TestEnqueueAndDrain(t *testing.T) {
	queue := NewSteerQueue()

	ok, reason := queue.Enqueue("s1", "第一条", "user")
	if !ok {
		t.Fatalf("应成功：%q", reason)
	}
	queue.Enqueue("s1", "第二条", "parent:agent")

	drained := queue.DrainLocal("s1")
	if len(drained) != 2 {
		t.Fatalf("应有 2 条：%v", drained)
	}
	// 按入队顺序
	if drained[0][0] != "第一条" || drained[1][0] != "第二条" {
		t.Fatalf("顺序不对：%v", drained)
	}

	// 取出后队列空
	if got := queue.DrainLocal("s1"); len(got) != 0 {
		t.Fatalf("应该空了：%v", got)
	}
}

func TestEnqueueEmptySession(t *testing.T) {
	queue := NewSteerQueue()
	ok, reason := queue.Enqueue("", "文本", "user")

	if ok {
		t.Fatal("空会话不该成功")
	}
	if !strings.Contains(reason, "session_id") {
		t.Fatalf("原因应说明：%q", reason)
	}
}

// **队列深度上限 20**，超出丢最老的。
func TestEnqueueQueueLimit(t *testing.T) {
	queue := NewSteerQueue()

	for i := 0; i < MaxSteerQueue+5; i++ {
		queue.Enqueue("s1", "第"+string(rune('A'+i))+"条", "user")
	}

	drained := queue.DrainLocal("s1")
	if len(drained) != MaxSteerQueue {
		t.Fatalf("应只保留 %d 条，实际 %d", MaxSteerQueue, len(drained))
	}
	// 最早的 5 条被丢了
	if drained[0][0] != "第F条" {
		t.Fatalf("应保留最新的，首条是 %q", drained[0][0])
	}
}

// ---------- 代次与清理 ----------

// 清空队列时代次递增，旧代条目失效。
func TestClearLocalGeneration(t *testing.T) {
	queue := NewSteerQueue()

	queue.Enqueue("s1", "旧插话", "user")
	queue.ClearLocal("s1")

	// 清空后再入队
	queue.Enqueue("s1", "新插话", "user")

	drained := queue.DrainLocal("s1")
	if len(drained) != 1 {
		t.Fatalf("应只有新的那条：%v", drained)
	}
	if drained[0][0] != "新插话" {
		t.Fatalf("内容不对：%q", drained[0][0])
	}
}

func TestClearLocalEmptySession(t *testing.T) {
	queue := NewSteerQueue()
	// 不该 panic
	queue.ClearLocal("")
}

// **过期的条目要被清理**。
func TestPruneExpiredEntries(t *testing.T) {
	queue := NewSteerQueue()

	// 注入一个可控时钟
	current := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	queue.now = func() time.Time { return current }

	queue.Enqueue("s1", "插话", "user")
	if got := queue.SteerQueueDepth("s1"); got != 1 {
		t.Fatalf("应为 1，实际 %d", got)
	}

	// 推进到 TTL 之后
	current = current.Add(time.Duration(SteerTTLSeconds+1) * time.Second)
	if got := queue.SteerQueueDepth("s1"); got != 0 {
		t.Fatalf("过期应被清理，实际 %d", got)
	}
}

// 恰好在 TTL 内不算过期。
func TestPruneBoundary(t *testing.T) {
	queue := NewSteerQueue()
	current := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	queue.now = func() time.Time { return current }

	queue.Enqueue("s1", "插话", "user")
	current = current.Add(time.Duration(SteerTTLSeconds) * time.Second)

	if got := queue.SteerQueueDepth("s1"); got != 1 {
		t.Fatalf("恰好 TTL 不该过期，实际 %d", got)
	}
}

// ---------- 编解码 ----------

func TestEncodeDecodePayload(t *testing.T) {
	encoded := EncodeSteerPayload("插话内容", "parent:agent")

	text, source := DecodeSteerPayload(encoded)
	if text != "插话内容" {
		t.Fatalf("文本不对：%q", text)
	}
	if source != "parent:agent" {
		t.Fatalf("source 不对：%q", source)
	}
}

// 中文不该被转义成 \uXXXX。
func TestEncodePlainUTF8(t *testing.T) {
	encoded := EncodeSteerPayload("中文", "user")
	if strings.Contains(encoded, `\u`) {
		t.Fatalf("不该转义中文：%q", encoded)
	}
}

// **解析失败时原样返回并把 source 当作 user**：旧版本可能写的是纯文本。
func TestDecodeLegacyPlainText(t *testing.T) {
	text, source := DecodeSteerPayload("这是纯文本插话")
	if text != "这是纯文本插话" {
		t.Fatalf("应原样返回：%q", text)
	}
	if source != "user" {
		t.Fatalf("source 应是 user：%q", source)
	}
}

// text 字段不是字符串时也原样返回。
func TestDecodeBadTextField(t *testing.T) {
	text, source := DecodeSteerPayload(`{"text":42,"source":"x"}`)
	if text != `{"text":42,"source":"x"}` {
		t.Fatalf("应原样返回：%q", text)
	}
	if source != "user" {
		t.Fatalf("source 应是 user：%q", source)
	}
}

// source 缺失时默认 user。
func TestDecodeMissingSource(t *testing.T) {
	text, source := DecodeSteerPayload(`{"text":"内容"}`)
	if text != "内容" {
		t.Fatalf("文本不对：%q", text)
	}
	if source != "user" {
		t.Fatalf("source 应默认 user：%q", source)
	}
}

// ---------- 结果字典 ----------

func TestSteerResultDict(t *testing.T) {
	result := SteerResult{OK: true, Code: SteerOK, ChildSession: "child-s1"}

	dict := result.Dict()
	if dict["ok"] != true {
		t.Fatalf("ok 不对：%v", dict)
	}
	if dict["code"] != SteerOK {
		t.Fatalf("code 不对：%v", dict)
	}
	if dict["child_session"] != "child-s1" {
		t.Fatalf("child_session 不对：%v", dict)
	}

	// 无子会话时该字段不出现
	noChild := SteerResult{OK: false, Code: SteerRunNotFound}
	if _, exists := noChild.Dict()["child_session"]; exists {
		t.Fatal("无子会话不该输出该字段")
	}
}

// ---------- 已完成集合的有界性 ----------

// 已完成集合超过上限要淘汰最老的。
func TestFinishedBounded(t *testing.T) {
	queue := NewSteerQueue()

	// 注册并注销 5000 个运行（超过 4096）
	for i := 0; i < maxFinishedRuns+100; i++ {
		runID := "run-" + string(rune('a'+i%26)) + string(rune('0'+i/26%10)) + string(rune('0'+i/260%10))
		queue.RegisterChildRun(runID, "child-"+runID, "parent")
		queue.ForgetChildRun(runID)
	}

	queue.mu.Lock()
	size := len(queue.finished)
	orderSize := len(queue.finishedOrder)
	queue.mu.Unlock()

	if size > maxFinishedRuns {
		t.Fatalf("已完成集合不该超过 %d，实际 %d", maxFinishedRuns, size)
	}
	// map 与顺序切片要保持一致
	if size != orderSize {
		t.Fatalf("map(%d) 与 order(%d) 大小应一致", size, orderSize)
	}
}

// ---------- 并发安全 ----------

func TestSteerConcurrency(t *testing.T) {
	queue := NewSteerQueue()
	queue.RegisterChildRun("run-1", "child-s1", "parent")

	done := make(chan struct{})
	for i := 0; i < 10; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			queue.SteerChild("run-1", "插话", "user")
			queue.PendingCount("run-1")
			queue.DrainLocal("child-s1")
		}()
	}
	for i := 0; i < 10; i++ {
		<-done
	}
}

// ---------- 会话级积压查询 ----------

func TestPendingCountBySession(t *testing.T) {
	queue := NewSteerQueue()
	queue.RegisterChildRun("run-1", "child-s1", "parent")

	queue.SteerChild("run-1", "插话", "user")
	if got := queue.PendingCountBySession("child-s1"); got != 1 {
		t.Fatalf("应为 1，实际 %d", got)
	}

	// 未知会话
	if got := queue.PendingCountBySession("nope"); got != 0 {
		t.Fatalf("应为 0，实际 %d", got)
	}
}
