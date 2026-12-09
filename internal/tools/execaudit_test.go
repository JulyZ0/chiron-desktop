package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExecAuditConstants(t *testing.T) {
	// 与 exec_audit.py:17-28 一致
	if CommandMaxChars != 500 {
		t.Fatalf("命令上限应为 500，实际 %d", CommandMaxChars)
	}
	if ExecAuditFileName != "exec_audit.jsonl" {
		t.Fatalf("文件名不对：%q", ExecAuditFileName)
	}

	// 五个结果码
	outcomes := []string{
		ExecOutcomeOK, ExecOutcomeBlocked, ExecOutcomeTimeout,
		ExecOutcomeError, ExecOutcomeCancelled,
	}
	for _, want := range []string{"ok", "blocked", "timeout", "error", "cancelled"} {
		found := false
		for _, got := range outcomes {
			if got == want {
				found = true
			}
		}
		if !found {
			t.Errorf("缺少结果码 %q", want)
		}
	}

	// 发货常量
	if ShipBatchMax != 100 || ShipQueueMax != 1000 {
		t.Fatalf("批次或队列大小不对：%d / %d", ShipBatchMax, ShipQueueMax)
	}
	if ShipMaxAttempts != 3 {
		t.Fatalf("重试次数应为 3，实际 %d", ShipMaxAttempts)
	}
	if ShipTimeoutSeconds != 5.0 {
		t.Fatalf("超时应为 5.0，实际 %v", ShipTimeoutSeconds)
	}
}

// ---------- 命令摘要 ----------

// **脱敏必须在这里做**：日志写到磁盘后就扩散了。
func TestSummarizeCommandRedacts(t *testing.T) {
	redact := func(text string) string {
		return strings.ReplaceAll(text, "secret123", "[redacted]")
	}

	got := SummarizeCommand("curl -H 'Authorization: secret123'", redact)

	if strings.Contains(got, "secret123") {
		t.Fatalf("应脱敏：%q", got)
	}
	if !strings.Contains(got, "[redacted]") {
		t.Fatalf("应含脱敏标记：%q", got)
	}
}

// 截断到 500 字符并标注省略量。
func TestSummarizeCommandTruncates(t *testing.T) {
	long := strings.Repeat("x", 1000)
	got := SummarizeCommand(long, nil)

	// 500 字符 + 标注
	if !strings.HasPrefix(got, strings.Repeat("x", CommandMaxChars)) {
		t.Fatal("应保留前 500 字符")
	}
	if !strings.Contains(got, "truncated 500 chars") {
		t.Fatalf("应标注省略量：%q", got[len(got)-40:])
	}
	if len([]rune(got)) <= CommandMaxChars {
		t.Fatal("应比截断长度长（含标注）")
	}
}

func TestSummarizeCommandShort(t *testing.T) {
	got := SummarizeCommand("ls -la", nil)
	if got != "ls -la" {
		t.Fatalf("短命令应原样：%q", got)
	}
}

// 空命令。
func TestSummarizeCommandEmpty(t *testing.T) {
	if got := SummarizeCommand("", nil); got != "" {
		t.Fatalf("空命令应返回空：%q", got)
	}
}

// 中文字符按 rune 计。
func TestSummarizeCommandRunes(t *testing.T) {
	long := strings.Repeat("中", 1000)
	got := SummarizeCommand(long, nil)

	if !strings.Contains(got, "truncated 500 chars") {
		t.Fatalf("应按 rune 计：%q", got[len(got)-40:])
	}
}

// nil 脱敏函数时原样输出。
func TestSummarizeCommandNilRedact(t *testing.T) {
	got := SummarizeCommand("ls", nil)
	if got != "ls" {
		t.Fatalf("应原样：%q", got)
	}
}

// ---------- 审计记录 ----------

func TestNewAuditEntry(t *testing.T) {
	entry := NewAuditEntry("shell_exec", "ls -la", ExecOutcomeOK, "t1", "u1", "s1", nil)

	if entry.Tool != "shell_exec" {
		t.Fatalf("tool 不对：%q", entry.Tool)
	}
	if entry.Outcome != ExecOutcomeOK {
		t.Fatalf("outcome 不对：%q", entry.Outcome)
	}
	if entry.Tenant != "t1" || entry.User != "u1" || entry.Session != "s1" {
		t.Fatalf("身份字段不对：%+v", entry)
	}
	// 时间戳应有时区标记
	if !strings.HasSuffix(entry.Timestamp, "Z") {
		t.Fatalf("时间戳应是 UTC：%q", entry.Timestamp)
	}
}

func TestAuditEntryDict(t *testing.T) {
	entry := NewAuditEntry("shell_exec", "ls", ExecOutcomeOK, "t1", "u1", "s1", nil)

	dict := entry.Dict()
	if dict["tool"] != "shell_exec" {
		t.Fatalf("tool 不对：%v", dict)
	}
	// 可选的 exit_code 应为 nil
	if dict["exit_code"] != nil {
		t.Fatalf("exit_code 应为 nil：%v", dict["exit_code"])
	}
	// 空 reason 不出现
	if _, exists := dict["reason"]; exists {
		t.Fatalf("空 reason 不该出现：%v", dict)
	}
}

func TestAuditEntryDictWithOptional(t *testing.T) {
	exitCode := 1
	duration := 250

	entry := NewAuditEntry("shell_exec", "false", ExecOutcomeError, "t1", "u1", "s1", nil)
	entry.ExitCode = &exitCode
	entry.DurationMS = &duration
	entry.Reason = "命令返回非零"

	dict := entry.Dict()
	if dict["exit_code"] != 1 {
		t.Fatalf("exit_code 不对：%v", dict["exit_code"])
	}
	if dict["duration_ms"] != 250 {
		t.Fatalf("duration_ms 不对：%v", dict["duration_ms"])
	}
	if dict["reason"] != "命令返回非零" {
		t.Fatalf("reason 不对：%v", dict["reason"])
	}
}

// ---------- 发货载荷 ----------

// **字段名与本地日志不同**：要跟远端采集服务的 schema 对。
func TestShipPayload(t *testing.T) {
	exitCode := 0
	entry := NewAuditEntry("shell_exec", "ls", ExecOutcomeOK, "t1", "u1", "s1", nil)
	entry.ExitCode = &exitCode

	payload := entry.ShipPayload("host-1")

	// 字段名转换
	if payload["tenant_id"] != "t1" {
		t.Fatalf("tenant_id 不对：%v", payload)
	}
	if payload["user_id"] != "u1" {
		t.Fatalf("user_id 不对：%v", payload)
	}
	if payload["session_id"] != "s1" {
		t.Fatalf("session_id 不对：%v", payload)
	}
	// instance 是本机标识
	if payload["instance"] != "host-1" {
		t.Fatalf("instance 不对：%v", payload)
	}
	// duration_ms 缺省为 0（不是 nil）
	if payload["duration_ms"] != 0 {
		t.Fatalf("duration_ms 应默认 0：%v", payload["duration_ms"])
	}
}

// 未提供主机名时用 os.Hostname。
func TestShipPayloadDefaultHostname(t *testing.T) {
	entry := NewAuditEntry("tool", "cmd", ExecOutcomeOK, "", "", "", nil)
	payload := entry.ShipPayload("")

	// 至少不该 panic，且应有值（除非系统没有主机名）
	if payload["instance"] == nil {
		t.Fatal("instance 不该是 nil")
	}
}

// ---------- 发货器 ----------

func TestExecAuditShipperDisabled(t *testing.T) {
	shipper := NewExecAuditShipper("", nil)

	if shipper.Enabled() {
		t.Fatal("无地址不该启用")
	}

	// 入队应被忽略
	shipper.Enqueue(map[string]any{"a": 1})
	if shipper.Pending() != 0 {
		t.Fatalf("不该入队：%d", shipper.Pending())
	}
}

func TestShipperEnqueue(t *testing.T) {
	shipper := NewExecAuditShipper("http://example.com/ship", nil)

	shipper.Enqueue(map[string]any{"a": 1})
	shipper.Enqueue(map[string]any{"a": 2})

	if shipper.Pending() != 2 {
		t.Fatalf("应有 2 条：%d", shipper.Pending())
	}
	if shipper.Stats().Enqueued != 2 {
		t.Fatalf("enqueued 不对：%d", shipper.Stats().Enqueued)
	}
}

// **队列满时丢弃最老的并计数**：阻塞主流程去等发货不可接受。
func TestShipperQueueFull(t *testing.T) {
	shipper := NewExecAuditShipper("http://example.com/ship", nil)
	shipper.maxSize = 3

	for i := 0; i < 5; i++ {
		shipper.Enqueue(map[string]any{"i": i})
	}

	if shipper.Pending() != 3 {
		t.Fatalf("应只保留 3 条：%d", shipper.Pending())
	}
	if shipper.Stats().Dropped != 2 {
		t.Fatalf("应丢 2 条：%d", shipper.Stats().Dropped)
	}

	// 保留的应是最新的
	batch := shipper.Drain(10)
	if batch[0]["i"] != 2 {
		t.Fatalf("应保留最新的：%v", batch[0])
	}
}

func TestShipperDrain(t *testing.T) {
	shipper := NewExecAuditShipper("http://example.com/ship", nil)
	for i := 0; i < 5; i++ {
		shipper.Enqueue(map[string]any{"i": i})
	}

	// 按批次取
	batch := shipper.Drain(2)
	if len(batch) != 2 {
		t.Fatalf("应取 2 条：%d", len(batch))
	}
	if shipper.Pending() != 3 {
		t.Fatalf("应剩 3 条：%d", shipper.Pending())
	}

	// 取空
	shipper.Drain(100)
	if got := shipper.Drain(10); len(got) != 0 {
		t.Fatalf("空队列应返回 nil：%v", got)
	}
}

func TestShipperDrainDefault(t *testing.T) {
	shipper := NewExecAuditShipper("http://example.com/ship", nil)
	for i := 0; i < 150; i++ {
		shipper.Enqueue(map[string]any{"i": i})
	}

	// limit <= 0 用默认 100
	batch := shipper.Drain(0)
	if len(batch) != ShipBatchMax {
		t.Fatalf("应用默认批次 %d，实际 %d", ShipBatchMax, len(batch))
	}
}

// 成功的发货。
func TestShipLoopSuccess(t *testing.T) {
	sent := 0
	shipper := NewExecAuditShipper("http://example.com/ship", func(batch []map[string]any) bool {
		sent += len(batch)
		return true
	})

	for i := 0; i < 250; i++ {
		shipper.Enqueue(map[string]any{"i": i})
	}

	shipper.ShipLoop()

	if sent != 250 {
		t.Fatalf("应发 250 条，实际 %d", sent)
	}
	if shipper.Stats().Sent != 250 {
		t.Fatalf("sent 统计不对：%d", shipper.Stats().Sent)
	}
	if shipper.Pending() != 0 {
		t.Fatalf("应发完：%d", shipper.Pending())
	}
}

// **每批最多试 3 次，失败就丢弃**：卡住一批会让后面的全堵住。
func TestShipLoopRetriesThenDrops(t *testing.T) {
	attempts := 0
	shipper := NewExecAuditShipper("http://example.com/ship", func(batch []map[string]any) bool {
		attempts++
		return false
	})
	// 关掉真实 sleep
	shipper.sleepFn = func(time.Duration) {}

	for i := 0; i < 10; i++ {
		shipper.Enqueue(map[string]any{"i": i})
	}

	shipper.ShipLoop()

	if attempts != ShipMaxAttempts {
		t.Fatalf("应尝试 %d 次，实际 %d", ShipMaxAttempts, attempts)
	}
	stats := shipper.Stats()
	if stats.FailedBatches != 1 {
		t.Fatalf("failed_batches 应为 1：%d", stats.FailedBatches)
	}
	if stats.Dropped != 10 {
		t.Fatalf("应丢弃 10 条：%d", stats.Dropped)
	}
}

// 重试后成功。
func TestShipLoopRetryThenSuccess(t *testing.T) {
	attempts := 0
	shipper := NewExecAuditShipper("http://example.com/ship", func(batch []map[string]any) bool {
		attempts++
		return attempts >= 2 // 第二次才成功
	})
	shipper.sleepFn = func(time.Duration) {}

	shipper.Enqueue(map[string]any{"i": 1})
	shipper.ShipLoop()

	if attempts != 2 {
		t.Fatalf("应尝试 2 次，实际 %d", attempts)
	}
	if shipper.Stats().Sent != 1 {
		t.Fatalf("应成功发送：%d", shipper.Stats().Sent)
	}
	if shipper.Stats().Dropped != 0 {
		t.Fatalf("不该丢弃：%d", shipper.Stats().Dropped)
	}
}

// **Flush 不重试**：它是"进程退出前尽力发一次"。
func TestFlushNoRetry(t *testing.T) {
	attempts := 0
	shipper := NewExecAuditShipper("http://example.com/ship", func(batch []map[string]any) bool {
		attempts++
		return false
	})

	for i := 0; i < 10; i++ {
		shipper.Enqueue(map[string]any{"i": i})
	}

	sent := shipper.Flush()

	if sent != 0 {
		t.Fatalf("失败应发送 0 条：%d", sent)
	}
	// 只试一次
	if attempts != 1 {
		t.Fatalf("Flush 应只试 1 次，实际 %d", attempts)
	}
	if shipper.Stats().Dropped != 10 {
		t.Fatalf("应丢弃 10 条：%d", shipper.Stats().Dropped)
	}
}

func TestFlushSuccess(t *testing.T) {
	shipper := NewExecAuditShipper("http://example.com/ship", func(batch []map[string]any) bool {
		return true
	})

	for i := 0; i < 250; i++ {
		shipper.Enqueue(map[string]any{"i": i})
	}

	sent := shipper.Flush()
	if sent != 250 {
		t.Fatalf("应发 250 条，实际 %d", sent)
	}
	if shipper.Pending() != 0 {
		t.Fatalf("应发完：%d", shipper.Pending())
	}
}

func TestShipStatsDict(t *testing.T) {
	stats := ShipStats{Enqueued: 10, Sent: 8, Dropped: 2, FailedBatches: 1}
	dict := stats.Dict()

	for key, want := range map[string]int{
		"enqueued": 10, "sent": 8, "dropped": 2, "failed_batches": 1,
	} {
		if dict[key] != want {
			t.Errorf("%s 不对：%v", key, dict[key])
		}
	}
}

// ---------- 审计写入 ----------

// **失败只打日志**：审计失败不影响执行结果。
func TestAuditWriterWrite(t *testing.T) {
	dir := t.TempDir()
	writer := NewAuditWriter(dir, "", true)

	entry := NewAuditEntry("shell_exec", "ls", ExecOutcomeOK, "t1", "u1", "s1", nil)
	writer.Write(entry)

	// 文件应存在且有内容
	path := filepath.Join(dir, ExecAuditFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("应写入文件：%v", err)
	}
	if len(data) == 0 {
		t.Fatal("文件不该为空")
	}

	// 每行应是合法 JSON
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("应有 1 行：%d", len(lines))
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &parsed); err != nil {
		t.Fatalf("应是合法 JSON：%v", err)
	}
	if parsed["tool"] != "shell_exec" {
		t.Fatalf("内容不对：%v", parsed)
	}
}

// 多次写入追加而不是覆盖。
func TestAuditWriterAppends(t *testing.T) {
	dir := t.TempDir()
	writer := NewAuditWriter(dir, "", true)

	for i := 0; i < 3; i++ {
		entry := NewAuditEntry("tool", "cmd", ExecOutcomeOK, "t", "u", "s", nil)
		writer.Write(entry)
	}

	data, _ := os.ReadFile(filepath.Join(dir, ExecAuditFileName))
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("应有 3 行：%d", len(lines))
	}
}

// 目录不存在时自动创建。
func TestAuditWriterCreatesDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "logs")
	writer := NewAuditWriter(dir, "", true)

	entry := NewAuditEntry("tool", "cmd", ExecOutcomeOK, "", "", "", nil)
	writer.Write(entry)

	if _, err := os.Stat(filepath.Join(dir, ExecAuditFileName)); err != nil {
		t.Fatalf("应创建目录与文件：%v", err)
	}
}

// 禁用时不写。
func TestAuditWriterDisabled(t *testing.T) {
	dir := t.TempDir()
	writer := NewAuditWriter(dir, "", false)

	if writer.IsEnabled() {
		t.Fatal("不该启用")
	}

	entry := NewAuditEntry("tool", "cmd", ExecOutcomeOK, "", "", "", nil)
	writer.Write(entry)

	if _, err := os.Stat(filepath.Join(dir, ExecAuditFileName)); err == nil {
		t.Fatal("禁用时不该写文件")
	}
}

// 空目录不写。
func TestAuditWriterNoDir(t *testing.T) {
	writer := NewAuditWriter("", "", true)
	entry := NewAuditEntry("tool", "cmd", ExecOutcomeOK, "", "", "", nil)

	// 不该 panic
	writer.Write(entry)
}

func TestAuditWriterPath(t *testing.T) {
	writer := NewAuditWriter("/tmp/logs", "", true)
	path := writer.Path()

	if !strings.Contains(path, ExecAuditFileName) {
		t.Fatalf("路径应含文件名：%q", path)
	}

	// 空目录
	writer = NewAuditWriter("", "custom.jsonl", true)
	if writer.Path() != "custom.jsonl" {
		t.Fatalf("空目录应只返回文件名：%q", writer.Path())
	}
}

// ---------- 端到端 ----------

// 记录 → 落盘 → 发货，全链路。
func TestExecAuditEndToEnd(t *testing.T) {
	dir := t.TempDir()
	writer := NewAuditWriter(dir, "", true)

	received := 0
	shipper := NewExecAuditShipper("http://example.com/ship", func(batch []map[string]any) bool {
		received += len(batch)
		return true
	})

	redact := func(text string) string {
		return strings.ReplaceAll(text, "SECRET", "[redacted]")
	}

	// 记录一次执行
	entry := NewAuditEntry("shell_exec", "curl -H 'X: SECRET'", ExecOutcomeOK, "t1", "u1", "s1", redact)
	exitCode := 0
	entry.ExitCode = &exitCode

	writer.Write(entry)
	shipper.Enqueue(entry.ShipPayload("host-1"))
	shipper.ShipLoop()

	// 落盘成功且已脱敏
	data, _ := os.ReadFile(filepath.Join(dir, ExecAuditFileName))
	if strings.Contains(string(data), "SECRET") {
		t.Fatal("磁盘日志不该含密钥")
	}

	// 发货成功
	if received != 1 {
		t.Fatalf("应发 1 条：%d", received)
	}
}
