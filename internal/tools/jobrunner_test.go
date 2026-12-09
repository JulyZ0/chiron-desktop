package tools

import (
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"
)

func TestJobConstants(t *testing.T) {
	// 与 job_runner.py:15-19 一致
	if JobResultTTL != 86400 {
		t.Fatalf("结果 TTL 应为 1 天，实际 %d", JobResultTTL)
	}
	if JobKillTTL != 120 {
		t.Fatalf("kill TTL 应为 120，实际 %d", JobKillTTL)
	}
	if KillPollInterval != 0.5 {
		t.Fatalf("轮询间隔应为 0.5，实际 %v", KillPollInterval)
	}
	if JobTimeout != 3600 {
		t.Fatalf("超时应为 1 小时，实际 %d", JobTimeout)
	}
	if JobMaxOutputBytes != 8<<20 {
		t.Fatalf("输出上限应为 8MB，实际 %d", JobMaxOutputBytes)
	}
	if ReadChunkSize != 64*1024 {
		t.Fatalf("块大小应为 64KB，实际 %d", ReadChunkSize)
	}
}

// ---------- 键 ----------

func TestJobKeys(t *testing.T) {
	if got := JobMetaKey("j1"); got != "job:meta:j1" {
		t.Fatalf("meta 键不对：%q", got)
	}
	if got := JobResultKey("j1"); got != "job:result:j1" {
		t.Fatalf("result 键不对：%q", got)
	}
	if got := JobKillKey("j1"); got != "job:kill:j1" {
		t.Fatalf("kill 键不对：%q", got)
	}
}

// ---------- shell 前缀 ----------

// **用环境变量而不是硬编码**：容器里的 shell 路径经常不是默认值。
func TestShellArgv(t *testing.T) {
	argv := ShellArgv()

	if len(argv) != 2 {
		t.Fatalf("应是 2 个元素：%v", argv)
	}

	if runtime.GOOS == "windows" {
		if argv[1] != "/c" {
			t.Fatalf("Windows 应用 /c：%v", argv)
		}
	} else {
		if argv[1] != "-c" {
			t.Fatalf("POSIX 应用 -c：%v", argv)
		}
	}
}

// 环境变量优先。
func TestShellArgvFromEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Setenv("COMSPEC", `C:\custom\cmd.exe`)
		argv := ShellArgv()
		if argv[0] != `C:\custom\cmd.exe` {
			t.Fatalf("应用环境变量：%v", argv)
		}
	} else {
		t.Setenv("SHELL", "/usr/local/bin/zsh")
		argv := ShellArgv()
		if argv[0] != "/usr/local/bin/zsh" {
			t.Fatalf("应用环境变量：%v", argv)
		}
	}
}

// ---------- kill 标记 ----------

// **要处理三种形态**：字节、字符串、整数。
func TestKillFlagSet(t *testing.T) {
	set := []any{
		[]byte("1"),
		"1",
		1,
		int64(1),
	}
	for _, value := range set {
		if !KillFlagSet(value) {
			t.Errorf("%v（%T）应判定为已设置", value, value)
		}
	}

	notSet := []any{
		nil,
		[]byte("0"),
		"0",
		0,
		int64(0),
		"true",
		[]byte(""),
		"",
	}
	for _, value := range notSet {
		if KillFlagSet(value) {
			t.Errorf("%v（%T）不该判定为已设置", value, value)
		}
	}
}

// ---------- 消息构造 ----------

func TestOverflowMessage(t *testing.T) {
	msg := OverflowMessage(1024)
	if !strings.Contains(msg, "1024 bytes") {
		t.Fatalf("应含上限：%q", msg)
	}
	if !strings.Contains(msg, "process killed") {
		t.Fatalf("应说明进程被杀：%q", msg)
	}
	// 换行开头：接在输出后面
	if !strings.HasPrefix(msg, "\n") {
		t.Fatalf("应以换行开头：%q", msg)
	}

	// 默认上限
	msg = OverflowMessage(0)
	if !strings.Contains(msg, "8388608") {
		t.Fatalf("应用默认上限：%q", msg)
	}
}

func TestTimeoutMessage(t *testing.T) {
	msg := TimeoutMessage(30)
	if !strings.Contains(msg, "timed out after 30") {
		t.Fatalf("应含超时时间：%q", msg)
	}
	// 浮点格式
	msg = TimeoutMessage(0.5)
	if !strings.Contains(msg, "0.5") {
		t.Fatalf("应正确格式化：%q", msg)
	}
}

func TestBlockedMessage(t *testing.T) {
	msg := BlockedMessage("危险命令")
	if !strings.Contains(msg, "危险命令") {
		t.Fatalf("应含原因：%q", msg)
	}
	if !strings.Contains(msg, "not allowed in sandbox") {
		t.Fatalf("应说明：%q", msg)
	}
}

func TestIsolationUnavailableMessage(t *testing.T) {
	msg := IsolationUnavailableMessage(errors.New("helper 未就绪"))
	if !strings.Contains(msg, "isolation unavailable") {
		t.Fatalf("应说明：%q", msg)
	}
	if !strings.Contains(msg, "helper 未就绪") {
		t.Fatalf("应含原始错误：%q", msg)
	}

	// nil 错误
	msg = IsolationUnavailableMessage(nil)
	if !strings.Contains(msg, "isolation unavailable") {
		t.Fatalf("应说明：%q", msg)
	}
}

// ---------- 结果状态机 ----------

// **顺序有意义**：超时优先于溢出，溢出优先于退出码。
func TestClassifyJobOutcome(t *testing.T) {
	cases := []struct {
		name       string
		exitCode   int
		killed     bool
		overflowed bool
		timedOut   bool
		want       string
	}{
		// 正常完成
		{"正常完成", 0, false, false, false, JobStatusCompleted},

		// 超时（即使溢出了）
		{"超时", 0, false, false, true, JobStatusFailed},
		{"超时且溢出", 0, false, true, true, JobStatusFailed},

		// 溢出
		{"溢出", 0, false, true, false, JobStatusFailed},

		// **退出码 < 0 且有 kill 标记 → cancelled**
		{"被杀且有标记", -1, true, false, false, JobStatusCancelled},
		{"被杀但无标记", -1, false, false, false, JobStatusFailed},

		// 退出码 != 0
		{"失败", 1, false, false, false, JobStatusFailed},
		{"失败 2", 2, true, false, false, JobStatusFailed}, // 正退出码即使有标记也是 failed
	}

	for _, c := range cases {
		got := ClassifyJobOutcome(c.exitCode, c.killed, c.overflowed, c.timedOut)
		if got != c.want {
			t.Errorf("%s：应为 %q，实际 %q", c.name, c.want, got)
		}
	}
}

// **只看 kill 标记不够**：标记可能是上一次运行残留的。
func TestClassifyKillRequiresNegativeExit(t *testing.T) {
	// 退出码 0 + kill 标记 → 仍是 completed
	got := ClassifyJobOutcome(0, true, false, false)
	if got != JobStatusCompleted {
		t.Fatalf("退出码 0 应是 completed，实际 %q", got)
	}

	// 退出码 1 + kill 标记 → failed（不是 cancelled）
	got = ClassifyJobOutcome(1, true, false, false)
	if got != JobStatusFailed {
		t.Fatalf("正退出码应是 failed，实际 %q", got)
	}
}

// ---------- 审计映射 ----------

func TestAuditOutcomeFor(t *testing.T) {
	// **timed_out 优先于 status**
	if got := AuditOutcomeFor(JobStatusCompleted, true); got != ExecOutcomeTimeout {
		t.Fatalf("超时应映射成 timeout，实际 %q", got)
	}

	cases := map[string]string{
		JobStatusCompleted: ExecOutcomeOK,
		JobStatusCancelled: ExecOutcomeCancelled,
		JobStatusFailed:    ExecOutcomeError,
		JobStatusBlocked:   ExecOutcomeBlocked,
	}
	for status, want := range cases {
		if got := AuditOutcomeFor(status, false); got != want {
			t.Errorf("%q 应映射成 %q，实际 %q", status, want, got)
		}
	}

	// 未知状态归 error
	if got := AuditOutcomeFor("bogus", false); got != ExecOutcomeError {
		t.Fatalf("未知状态应归 error，实际 %q", got)
	}
}

// **只有失败与超时记原因**：成功的任务不需要原因。
func TestAuditReasonFor(t *testing.T) {
	// 失败记原因
	reason := AuditReasonFor(ExecOutcomeError, "错误详情")
	if reason != "错误详情" {
		t.Fatalf("应记原因：%q", reason)
	}

	// 超时记原因
	reason = AuditReasonFor(ExecOutcomeTimeout, "超时详情")
	if reason != "超时详情" {
		t.Fatalf("应记原因：%q", reason)
	}

	// 成功不记
	if reason := AuditReasonFor(ExecOutcomeOK, "输出"); reason != "" {
		t.Fatalf("成功不该记原因：%q", reason)
	}
	// 取消不记
	if reason := AuditReasonFor(ExecOutcomeCancelled, "输出"); reason != "" {
		t.Fatalf("取消不该记原因：%q", reason)
	}

	// 截断到 200 字符
	long := strings.Repeat("x", 500)
	reason = AuditReasonFor(ExecOutcomeError, long)
	if len([]rune(reason)) != 200 {
		t.Fatalf("应截到 200，实际 %d", len([]rune(reason)))
	}
}

// ---------- 输出裁剪 ----------

func TestCapOutput(t *testing.T) {
	// 未超限
	chunks := [][]byte{[]byte("abc"), []byte("def")}
	out, overflowed := CapOutput(chunks, 100)

	if overflowed {
		t.Fatal("不该溢出")
	}
	if string(out) != "abcdef" {
		t.Fatalf("内容不对：%q", out)
	}

	// 超限
	out, overflowed = CapOutput(chunks, 4)
	if !overflowed {
		t.Fatal("应溢出")
	}
	if string(out) != "abcd" {
		t.Fatalf("应截到 4 字节：%q", out)
	}

	// 恰好等于上限不溢出
	out, overflowed = CapOutput(chunks, 6)
	if overflowed {
		t.Fatal("恰好等于不该溢出")
	}
	if len(out) != 6 {
		t.Fatalf("应有 6 字节：%d", len(out))
	}
}

func TestCapOutputEmpty(t *testing.T) {
	out, overflowed := CapOutput(nil, 100)
	if overflowed || len(out) != 0 {
		t.Fatalf("空输入应返回空：%v %v", out, overflowed)
	}
}

// 默认上限。
func TestCapOutputDefaultLimit(t *testing.T) {
	chunks := [][]byte{[]byte("x")}
	_, overflowed := CapOutput(chunks, 0)
	if overflowed {
		t.Fatal("小输入不该溢出")
	}
}

// ---------- 流式读取 ----------

func TestReadCapped(t *testing.T) {
	// 未超限
	reader := strings.NewReader("hello world")
	out, overflowed := ReadCapped(reader, 100)

	if overflowed {
		t.Fatal("不该溢出")
	}
	if string(out) != "hello world" {
		t.Fatalf("内容不对：%q", out)
	}

	// 超限
	reader = strings.NewReader(strings.Repeat("x", 1000))
	out, overflowed = ReadCapped(reader, 100)

	if !overflowed {
		t.Fatal("应溢出")
	}
	if len(out) != 100 {
		t.Fatalf("应截到 100 字节：%d", len(out))
	}
}

// 读到 EOF 不报错。
func TestReadCappedEOF(t *testing.T) {
	reader := strings.NewReader("")
	out, overflowed := ReadCapped(reader, 100)

	if overflowed {
		t.Fatal("空输入不该溢出")
	}
	if len(out) != 0 {
		t.Fatalf("应是空：%q", out)
	}
}

// 读取错误时返回已读内容。
func TestReadCappedError(t *testing.T) {
	reader := &errorReader{content: []byte("部分内容"), failAfter: 1}
	out, _ := ReadCapped(reader, 1000)

	if string(out) != "部分内容" {
		t.Fatalf("应返回已读内容：%q", out)
	}
}

// errorReader 读完指定次数后返回错误。
type errorReader struct {
	content   []byte
	failAfter int
	reads     int
}

func (r *errorReader) Read(buffer []byte) (int, error) {
	if r.reads >= r.failAfter {
		return 0, io.ErrUnexpectedEOF
	}
	r.reads++
	n := copy(buffer, r.content)
	return n, nil
}

// ---------- 结果结构 ----------

func TestBlockedResult(t *testing.T) {
	result := BlockedResult("j1", "危险命令", false)

	if result.Status != JobStatusBlocked {
		t.Fatalf("状态不对：%q", result.Status)
	}
	if result.ExitCode != -1 {
		t.Fatalf("退出码应为 -1：%d", result.ExitCode)
	}
	if !strings.Contains(result.Output, "危险命令") {
		t.Fatalf("应含原因：%q", result.Output)
	}

	// 隔离不可用
	result = BlockedResult("j2", "helper 未就绪", true)
	if !strings.Contains(result.Output, "isolation unavailable") {
		t.Fatalf("应说明隔离不可用：%q", result.Output)
	}
}

func TestJobResultDict(t *testing.T) {
	result := JobResult{
		JobID:    "j1",
		Status:   JobStatusCompleted,
		Output:   "输出",
		ExitCode: 0,
	}

	dict := result.Dict()
	if dict["job_id"] != "j1" {
		t.Fatalf("job_id 不对：%v", dict)
	}
	if dict["status"] != JobStatusCompleted {
		t.Fatalf("status 不对：%v", dict)
	}
	if dict["exit_code"] != 0 {
		t.Fatalf("exit_code 不对：%v", dict)
	}
}

func TestFormatJobSummary(t *testing.T) {
	result := JobResult{
		JobID:    "j1",
		Status:   JobStatusCompleted,
		Output:   "第一行\n第二行",
		ExitCode: 0,
	}

	summary := FormatJobSummary(result)
	if !strings.Contains(summary, "j1") {
		t.Fatalf("应含 ID：%q", summary)
	}
	// 换行应被替换
	if strings.Contains(summary, "\n") {
		t.Fatalf("换行应被替换：%q", summary)
	}

	// 长输出截断
	result.Output = strings.Repeat("x", 200)
	summary = FormatJobSummary(result)
	if !strings.Contains(summary, "…") {
		t.Fatalf("应截断：%q", summary)
	}
}

// ---------- 端到端 ----------

// 完整的状态流转：运行 → 完成/失败/取消/超时。
func TestJobLifecycle(t *testing.T) {
	cases := []struct {
		name     string
		exitCode int
		killed   bool
		overflow bool
		timeout  bool
		status   string
		audit    string
	}{
		{"成功", 0, false, false, false, JobStatusCompleted, ExecOutcomeOK},
		{"退出码非零", 1, false, false, false, JobStatusFailed, ExecOutcomeError},
		{"被杀", -1, true, false, false, JobStatusCancelled, ExecOutcomeCancelled},
		{"超时", -1, false, false, true, JobStatusFailed, ExecOutcomeTimeout},
		{"输出溢出", 0, false, true, false, JobStatusFailed, ExecOutcomeError},
	}

	for _, c := range cases {
		status := ClassifyJobOutcome(c.exitCode, c.killed, c.overflow, c.timeout)
		if status != c.status {
			t.Errorf("%s：状态应为 %q，实际 %q", c.name, c.status, status)
		}

		audit := AuditOutcomeFor(status, c.timeout)
		if audit != c.audit {
			t.Errorf("%s：审计应为 %q，实际 %q", c.name, c.audit, audit)
		}
	}
}
