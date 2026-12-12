package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCrashConstants(t *testing.T) {
	if CrashEventTail != 20 {
		t.Fatalf("事件尾部条数不对：%d", CrashEventTail)
	}
	if CrashEventBuffer != 200 {
		t.Fatalf("缓冲容量不对：%d", CrashEventBuffer)
	}
	if CrashFieldLimit != 160 {
		t.Fatalf("字段上限不对：%d", CrashFieldLimit)
	}
	if CrashEventLineLimit != 320 {
		t.Fatalf("行上限应是 320：%d", CrashEventLineLimit)
	}
	if CrashSessionLimit != 50 {
		t.Fatalf("会话上限不对：%d", CrashSessionLimit)
	}
	if len(CrashKeyEnvNames) != 21 {
		t.Fatalf("关键环境变量应有 21 个：%d", len(CrashKeyEnvNames))
	}
	if len(CrashRedactHints) != 7 {
		t.Fatalf("脱敏提示应有 7 个：%d", len(CrashRedactHints))
	}
}

// ---------- 脱敏 ----------

// **子串大小写不敏感匹配**。
func TestShouldRedactKey(t *testing.T) {
	for _, key := range []string{
		"APP_SECRET", "app_secret", "INTERNAL_TOKEN", "DbPassword",
		"api_key", "ANTHROPIC_API_KEY", "POSTGRES_DSN", "passwd",
	} {
		if !ShouldRedactKey(key) {
			t.Errorf("%q 应脱敏", key)
		}
	}

	for _, key := range []string{"LOG_DIR", "HTTP_PORT", "platform", "kind", "uptime"} {
		if ShouldRedactKey(key) {
			t.Errorf("%q 不该脱敏", key)
		}
	}
}

// **先判脱敏再截断**。
func TestRedactCrashField(t *testing.T) {
	// 脱敏
	if got := RedactCrashField("APP_SECRET", "super-secret-value"); got != CrashRedactedPlaceholder {
		t.Fatalf("应脱敏：%q", got)
	}
	// **即使值很长也整个脱敏**（不是只截前 160）
	long := strings.Repeat("x", 500)
	if got := RedactCrashField("api_key", long); got != CrashRedactedPlaceholder {
		t.Fatalf("应整个脱敏：%q", got[:20])
	}

	// 正常值
	if got := RedactCrashField("kind", "startup"); got != "startup" {
		t.Fatalf("不该改：%q", got)
	}
}

// **截断按字符而不是字节**。
func TestRedactCrashFieldRuneTruncation(t *testing.T) {
	// 200 个中文字 = 200 字符 = 600 字节
	chinese := strings.Repeat("中", 200)

	got := RedactCrashField("kind", chinese)

	// **应是 160 字符 + 省略号**
	if len([]rune(got)) != CrashFieldLimit+1 {
		t.Fatalf("应按字符截到 160：%d", len([]rune(got)))
	}
	if !strings.HasSuffix(got, CrashTruncateSuffix) {
		t.Fatalf("应有省略号：%q", got)
	}

	// 恰好 160 不截
	exact := strings.Repeat("中", CrashFieldLimit)
	if got := RedactCrashField("kind", exact); len([]rune(got)) != CrashFieldLimit {
		t.Fatalf("恰好不截：%d", len([]rune(got)))
	}
}

// **换行替换成空格**。
func TestRedactCrashFieldNewlines(t *testing.T) {
	got := RedactCrashField("kind", "line1\nline2\rline3")

	if strings.Contains(got, "\n") || strings.Contains(got, "\r") {
		t.Fatalf("不该含换行：%q", got)
	}
	if got != "line1 line2 line3" {
		t.Fatalf("应替换成空格：%q", got)
	}
}

// ---------- 事件行 ----------

// **跳过空值字段 + 排序 + 脱敏**。
func TestFormatCrashEventLine(t *testing.T) {
	line := FormatCrashEventLine("forensics-installed",
		"2026-01-01T00:00:00.000Z",
		map[string]string{
			"dir":    "/var/log",
			"empty":  "",
			"secret": "hidden",
		})

	if !strings.HasPrefix(line, "2026-01-01T00:00:00.000Z forensics-installed") {
		t.Fatalf("前缀不对：%q", line)
	}
	// **空值字段不出现**
	if strings.Contains(line, "empty=") {
		t.Fatalf("空值不该出现：%q", line)
	}
	// **脱敏**
	if !strings.Contains(line, "secret=<redacted>") {
		t.Fatalf("应脱敏：%q", line)
	}
	// **排序后 dir 在 secret 前**
	if strings.Index(line, "dir=") > strings.Index(line, "secret=") {
		t.Fatalf("应排序：%q", line)
	}
}

// 无字段。
func TestFormatCrashEventLineNoFields(t *testing.T) {
	line := FormatCrashEventLine("kind", "ts", nil)

	if line != "ts kind" {
		t.Fatalf("不该有多余空格：%q", line)
	}
}

func TestFormatCrashTimestamp(t *testing.T) {
	moment := time.Date(2026, 1, 2, 3, 4, 5, 678_000_000, time.UTC)

	if got := FormatCrashTimestamp(moment); got != "2026-01-02T03:04:05.678Z" {
		t.Fatalf("毫秒格式不对：%q", got)
	}
	if got := FormatCrashSecondTimestamp(moment); got != "2026-01-02T03:04:05Z" {
		t.Fatalf("秒格式不对：%q", got)
	}
}

// ---------- 事件缓冲 ----------

// **超容量丢最旧的**。
func TestCrashEventBuffer(t *testing.T) {
	buffer := NewCrashEventBuffer()

	for index := 0; index < CrashEventBuffer+50; index++ {
		buffer.Record("event-" + itoa(index))
	}

	if buffer.Size() != CrashEventBuffer {
		t.Fatalf("应保持在容量：%d", buffer.Size())
	}
	// **保留最新的**
	tail := buffer.Tail(CrashEventTail)
	if len(tail) != CrashEventTail {
		t.Fatalf("应取 20 条：%d", len(tail))
	}
	// 最后一条是最新写的
	if tail[len(tail)-1] != "event-"+itoa(CrashEventBuffer+49) {
		t.Fatalf("最后一条不对：%q", tail[len(tail)-1])
	}
}

// limit <= 0 返回全部。
func TestCrashEventBufferTailLimits(t *testing.T) {
	buffer := NewCrashEventBuffer()
	for index := 0; index < 5; index++ {
		buffer.Record("e" + itoa(index))
	}

	if got := buffer.Tail(0); len(got) != 5 {
		t.Fatalf("0 应返回全部：%d", len(got))
	}
	if got := buffer.Tail(-1); len(got) != 5 {
		t.Fatalf("负数应返回全部：%d", len(got))
	}
	if got := buffer.Tail(100); len(got) != 5 {
		t.Fatalf("超量应返回全部：%d", len(got))
	}
}

// itoa 整数转字符串。
func itoa(value int) string {
	return formatInt(value)
}

// formatInt 整数转字符串。
func formatInt(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := make([]byte, 0, 8)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}

// ---------- 目录解析 ----------

// **六级回退顺序**。
func TestResolveCrashLogDir(t *testing.T) {
	// 1. 已设置
	if got := ResolveCrashLogDir(CrashLogDirOptions{
		Override: "/override", EnvOverride: "/env",
	}); got != "/override" {
		t.Fatalf("应用 override：%q", got)
	}

	// 2. 环境变量
	if got := ResolveCrashLogDir(CrashLogDirOptions{EnvOverride: "/env"}); got != "/env" {
		t.Fatalf("应用 env：%q", got)
	}

	// 3. 配置日志目录
	if got := ResolveCrashLogDir(CrashLogDirOptions{LogDir: "/cfg/log"}); got != "/cfg/log" {
		t.Fatalf("应用 logdir：%q", got)
	}

	// 4. 数据目录下的 logs
	if got := ResolveCrashLogDir(CrashLogDirOptions{DataDir: "/data"}); got != filepath.Join("/data", "logs") {
		t.Fatalf("应用 datadir：%q", got)
	}

	// 5. LOCALAPPDATA
	if got := ResolveCrashLogDir(CrashLogDirOptions{LocalAppData: "/appdata"}); got !=
		filepath.Join("/appdata", "chiron", "logs") {
		t.Fatalf("应用 localappdata：%q", got)
	}

	// 6. 家目录兜底
	if got := ResolveCrashLogDir(CrashLogDirOptions{HomeDir: "/home/user"}); got !=
		filepath.Join("/home/user", ".local", "share", "chiron", "logs") {
		t.Fatalf("应用家目录：%q", got)
	}

	// 全空也给出一个路径（不 panic）
	if got := ResolveCrashLogDir(CrashLogDirOptions{}); got == "" {
		t.Fatal("不该返回空")
	}
}

// 空白值跳过。
func TestResolveCrashLogDirSkipsBlanks(t *testing.T) {
	got := ResolveCrashLogDir(CrashLogDirOptions{
		Override: "  ", EnvOverride: "  ", LogDir: "  ",
		DataDir: "/data",
	})

	if got != filepath.Join("/data", "logs") {
		t.Fatalf("应跳过空白：%q", got)
	}
}

// ---------- 报告构建 ----------

// **完整结构**。
func TestBuildCrashReport(t *testing.T) {
	input := CrashReportInput{
		Kind:          "uncaught-exception",
		Timestamp:     "2026-01-01T00:00:00Z",
		PID:           4242,
		HasCode:       true,
		Code:          1,
		Signal:        "",
		UptimeSeconds: 12.3456,
		Runtime:       "3.14.0",
		Platform:      "win32",
		Argv0:         "engine",
		PresentEnv:    []string{"LOG_DIR", "HTTP_PORT"},
		MissingEnv:    []string{"REDIS_URL"},
		ActiveRuns:    []string{"session=s1 run=abc"},
		EventTail:     []string{"ts event dir=/x"},
		Traceback:     "Traceback (most recent call last):\n  boom\n",
	}

	report := BuildCrashReport(input)

	// **首尾**
	if !strings.HasPrefix(report, CrashReportHeader+"\n") {
		t.Fatalf("应以头部开始：%q", report[:60])
	}
	if !strings.HasSuffix(report, CrashReportFooter+"\n") {
		t.Fatalf("应以尾部结束：%q", report[len(report)-40:])
	}

	// 关键字段
	for _, expected := range []string{
		"time: 2026-01-01T00:00:00Z",
		"pid: 4242",
		"exit-type: uncaught-exception",
		"exit-code: 1",
		"signal: -",
		"uptime-s: 12.346",
		"python: 3.14.0",
		"platform: win32",
		"argv0: engine",
		"env-set(names-only): LOG_DIR, HTTP_PORT",
		"env-unset(names-only): REDIS_URL",
		"active-runs: session=s1 run=abc",
		"--- last 20 events ---",
		"--- traceback ---",
	} {
		if !strings.Contains(report, expected) {
			t.Errorf("应含 %q", expected)
		}
	}
	// **traceback 去掉尾部换行**
	if strings.Contains(report, "boom\n\n--- ") {
		t.Fatalf("不该有双换行")
	}
}

// **空值给占位**。
func TestBuildCrashReportEmptyFields(t *testing.T) {
	report := BuildCrashReport(CrashReportInput{Kind: "atexit"})

	for _, expected := range []string{
		"exit-code: -", "signal: -", "python: -", "platform: -", "argv0: -",
		"env-set(names-only): -", "env-unset(names-only): -", "active-runs: -",
	} {
		if !strings.Contains(report, expected) {
			t.Errorf("应含占位 %q", expected)
		}
	}
	// **无事件时给单破折号**
	if !strings.Contains(report, "--- last 20 events ---\n-") {
		t.Fatalf("无事件应给占位")
	}
	// **无 traceback 时不写该段**
	if strings.Contains(report, "--- traceback ---") {
		t.Fatal("不该有 traceback 段")
	}
}

// **事件行整行再截到 320**。
func TestBuildCrashReportEventTruncation(t *testing.T) {
	longEvent := strings.Repeat("x", 500)

	report := BuildCrashReport(CrashReportInput{
		Kind:      "atexit",
		EventTail: []string{longEvent},
	})

	// 找到事件行
	for _, line := range strings.Split(report, "\n") {
		if strings.HasPrefix(line, "xxx") {
			if len([]rune(line)) != CrashEventLineLimit {
				t.Fatalf("应截到 320：%d", len([]rune(line)))
			}
			return
		}
	}
	t.Fatal("没找到事件行")
}

// **报告以换行结尾**。
func TestBuildCrashReportTrailingNewline(t *testing.T) {
	report := BuildCrashReport(CrashReportInput{Kind: "atexit"})

	if !strings.HasSuffix(report, "\n") {
		t.Fatal("应以换行结尾")
	}
	if strings.HasSuffix(report, "\n\n") {
		t.Fatal("不该有双换行")
	}
}

// ---------- 报告路径 ----------

// **同一秒重名时加 pid**。
func TestCrashReportPath(t *testing.T) {
	moment := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	// 不存在 → 普通名
	path := CrashReportPath("/logs", moment, 100, func(string) bool { return false })
	if !strings.HasSuffix(path, "engine-crash-20260102T030405.log") {
		t.Fatalf("路径不对：%q", path)
	}

	// **已存在 → 加 pid**
	path = CrashReportPath("/logs", moment, 100, func(string) bool { return true })
	if !strings.HasSuffix(path, "engine-crash-20260102T030405-100.log") {
		t.Fatalf("应加 pid：%q", path)
	}

	// nil exists 安全
	path = CrashReportPath("/logs", moment, 100, nil)
	if !strings.HasSuffix(path, "engine-crash-20260102T030405.log") {
		t.Fatalf("nil 应普通名：%q", path)
	}
}

// ---------- 原子写 ----------

func TestAtomicWriteCrashFile(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "sub", "report.log")

	if err := AtomicWriteCrashFile(target, "报告内容\n"); err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("应已写入：%v", err)
	}
	if string(data) != "报告内容\n" {
		t.Fatalf("内容不对：%q", data)
	}

	// **无临时文件残留**
	entries, _ := os.ReadDir(filepath.Dir(target))
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), CrashAtomicTmpPrefix) {
			t.Fatalf("不该残留临时文件：%q", entry.Name())
		}
	}
}

// 覆盖已有文件。
func TestAtomicWriteCrashFileOverwrite(t *testing.T) {
	target := filepath.Join(t.TempDir(), "report.log")
	_ = os.WriteFile(target, []byte("旧内容"), 0o644)

	if err := AtomicWriteCrashFile(target, "新内容"); err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	data, _ := os.ReadFile(target)
	if string(data) != "新内容" {
		t.Fatalf("应覆盖：%q", data)
	}
}

// ---------- 退出判定 ----------

// **第二个条件：原因仍是 atexit**。
func TestDecideCrashGuard(t *testing.T) {
	// 正常崩溃：非 0 码 + 原因还是 atexit
	decision := DecideCrashGuard(1, true, CrashExitReasonAtexit)
	if !decision.IsCrash {
		t.Fatal("应判为崩溃")
	}
	if decision.NewReason != CrashExitReasonSystemExit {
		t.Fatalf("原因应更新：%q", decision.NewReason)
	}
	if !decision.ShouldReraise {
		t.Fatal("应重新抛出")
	}

	// **退出码 0 不算崩溃**
	if DecideCrashGuard(0, true, CrashExitReasonAtexit).IsCrash {
		t.Fatal("0 不该判崩溃")
	}
	// **没有退出码不算崩溃**
	if DecideCrashGuard(1, false, CrashExitReasonAtexit).IsCrash {
		t.Fatal("无码不该判崩溃")
	}

	// **原因已变（信号终止）不算崩溃**
	decision = DecideCrashGuard(1, true, "signal:SIGTERM")
	if decision.IsCrash {
		t.Fatal("信号终止不该再报崩溃")
	}
	// 原因保持不变
	if decision.NewReason != "signal:SIGTERM" {
		t.Fatalf("原因不该改：%q", decision.NewReason)
	}
	// 但退出码仍记录
	if decision.NewCode != 1 {
		t.Fatalf("退出码应记录：%d", decision.NewCode)
	}
}

// ---------- 活跃会话 ----------

func TestFormatCrashActiveRun(t *testing.T) {
	// **token 截到 8 位**
	got := FormatCrashActiveRun("sess-1", "abcdefghijklmnop")
	if got != "session=sess-1 run=abcdefgh" {
		t.Fatalf("格式不对：%q", got)
	}

	// 空 token 给占位
	got = FormatCrashActiveRun("sess-1", "")
	if got != "session=sess-1 run=-" {
		t.Fatalf("空 token 应占位：%q", got)
	}
}

// **模块来源优先**。
func TestMergeCrashActiveRuns(t *testing.T) {
	module := []CrashActiveSession{
		{SessionID: "s1", RunToken: "module-token"},
		{SessionID: "s2", RunToken: "m2"},
	}
	local := []CrashActiveSession{
		{SessionID: "s1", RunToken: "local-token"}, // 冲突
		{SessionID: "s3", RunToken: "l3"},
	}

	merged := MergeCrashActiveRuns(module, local)

	if len(merged) != 3 {
		t.Fatalf("应有 3 条：%v", merged)
	}
	// **模块来源的 token 优先**
	//
	// 注意 token 会被截到 8 位：`module-token` → `module-t`。
	// 第一版我断言完整 token，测试纠正。
	if !strings.Contains(merged[0], "module-t") {
		t.Fatalf("应优先模块来源：%q", merged[0])
	}
	// **不该是本地的**
	if strings.Contains(merged[0], "local-to") {
		t.Fatalf("不该用本地 token：%q", merged[0])
	}
	// s3 被补上
	joined := strings.Join(merged, "|")
	if !strings.Contains(joined, "s3") {
		t.Fatalf("应补上 s3：%v", merged)
	}
}

// **50 条上限**。
func TestMergeCrashActiveRunsLimit(t *testing.T) {
	module := make([]CrashActiveSession, 60)
	for index := range module {
		module[index] = CrashActiveSession{
			SessionID: "s" + itoa(index),
			RunToken:  "t",
		}
	}

	merged := MergeCrashActiveRuns(module, nil)

	if len(merged) > CrashSessionLimit {
		t.Fatalf("不该超 50：%d", len(merged))
	}
}

// 空 session 忽略。
func TestMergeCrashActiveRunsEmpty(t *testing.T) {
	merged := MergeCrashActiveRuns(
		[]CrashActiveSession{{SessionID: "", RunToken: "t"}},
		nil)

	if len(merged) != 0 {
		t.Fatalf("空 session 应忽略：%v", merged)
	}
}

// ---------- 退出记录 ----------

// **六个字段 + null 表示没有**。
func TestBuildCrashExitRecord(t *testing.T) {
	line, err := BuildCrashExitRecord("2026-01-01T00:00:00Z", 4242,
		CrashExitReasonAtexit, nil, "", 12.3456)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	var record map[string]any
	if jsonErr := json.Unmarshal([]byte(line), &record); jsonErr != nil {
		t.Fatalf("应是合法 JSON：%v", jsonErr)
	}

	if record["pid"] != float64(4242) {
		t.Fatalf("pid 不对：%v", record["pid"])
	}
	if record["reason"] != CrashExitReasonAtexit {
		t.Fatalf("原因不对：%v", record["reason"])
	}
	// **无码时为 null**
	if record["code"] != nil {
		t.Fatalf("无码应是 null：%v", record["code"])
	}
	if record["signal"] != nil {
		t.Fatalf("无信号应是 null：%v", record["signal"])
	}
	// 运行时长保留三位
	if record["uptime_s"] != 12.346 {
		t.Fatalf("运行时长不对：%v", record["uptime_s"])
	}

	// 有码
	code := 137
	line, _ = BuildCrashExitRecord("ts", 1, "signal:SIGKILL", &code, "SIGKILL", 1.0)
	_ = json.Unmarshal([]byte(line), &record)
	if record["code"] != float64(137) {
		t.Fatalf("码不对：%v", record["code"])
	}
	if record["signal"] != "SIGKILL" {
		t.Fatalf("信号不对：%v", record["signal"])
	}
}

// 空原因给默认。
func TestBuildCrashExitRecordDefaultReason(t *testing.T) {
	line, _ := BuildCrashExitRecord("ts", 1, "", nil, "", 0)

	var record map[string]any
	_ = json.Unmarshal([]byte(line), &record)

	if record["reason"] != CrashExitReasonAtexit {
		t.Fatalf("应用默认：%v", record["reason"])
	}
}

// ---------- 描述 ----------

func TestDescribeCrashReport(t *testing.T) {
	desc := DescribeCrashReport(CrashReportInput{
		Kind:      "uncaught-exception",
		HasCode:   true,
		Code:      1,
		EventTail: []string{"a", "b"},
		Traceback: "tb",
	})

	for _, expected := range []string{
		"type=uncaught-exception", "code=1", "events=2", "traceback=true",
	} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

// ---------- 端到端 ----------

// 事件记录 → 报告构建 → 原子写的完整链路。
func TestCrashForensicsEndToEnd(t *testing.T) {
	logDir := t.TempDir()

	// 1. 记录事件
	buffer := NewCrashEventBuffer()
	buffer.Record(FormatCrashEventLine("boot", "2026-01-01T00:00:00.000Z",
		map[string]string{"dir": logDir}))
	buffer.Record(FormatCrashEventLine("install", "2026-01-01T00:00:01.000Z",
		map[string]string{"secret": "must-not-leak", "port": "8080"}))

	// 2. 构建报告
	report := BuildCrashReport(CrashReportInput{
		Kind:          "uncaught-exception",
		Timestamp:     FormatCrashSecondTimestamp(time.Now()),
		PID:           1234,
		HasCode:       true,
		Code:          1,
		UptimeSeconds: 5.5,
		Runtime:       "3.14.0",
		Platform:      "linux",
		Argv0:         "engine",
		PresentEnv:    []string{"LOG_DIR"},
		EventTail:     buffer.Tail(CrashEventTail),
		Traceback:     "ValueError: boom\n",
	})

	// **密钥没泄漏**
	if strings.Contains(report, "must-not-leak") {
		t.Fatal("密钥不该出现在报告里")
	}
	if !strings.Contains(report, "secret=<redacted>") {
		t.Fatal("应显示脱敏标记")
	}

	// 3. 写文件
	moment := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	path := CrashReportPath(logDir, moment, 1234, func(candidate string) bool {
		_, err := os.Stat(candidate)
		return err == nil
	})
	if err := AtomicWriteCrashFile(path, report); err != nil {
		t.Fatalf("写入失败：%v", err)
	}

	// 4. 验证
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("应可读：%v", err)
	}
	if string(written) != report {
		t.Fatal("往返内容不一致")
	}

	// 5. **第二次写同名时加 pid**
	secondPath := CrashReportPath(logDir, moment, 999, func(candidate string) bool {
		_, err := os.Stat(candidate)
		return err == nil
	})
	if secondPath == path {
		t.Fatal("应避免覆盖")
	}
	if !strings.Contains(secondPath, "999") {
		t.Fatalf("应含 pid：%q", secondPath)
	}
}

// SystemExit 判定的完整链路。
func TestCrashGuardEndToEnd(t *testing.T) {
	logDir := t.TempDir()

	// 1. 信号处理器先改了原因
	reason := "signal:SIGTERM"

	// 2. 随后 SystemExit 抛出
	decision := DecideCrashGuard(128+15, true, reason)

	// 3. **不该报崩溃**
	if decision.IsCrash {
		t.Fatal("信号终止不该报崩溃")
	}
	if decision.NewReason != reason {
		t.Fatalf("原因不该改：%q", decision.NewReason)
	}

	// 4. 但退出记录仍应写
	code := decision.NewCode
	line, _ := BuildCrashExitRecord(FormatCrashSecondTimestamp(time.Now()),
		1234, decision.NewReason, &code, "SIGTERM", 30.0)
	if !strings.Contains(line, "SIGTERM") {
		t.Fatalf("应含信号：%s", line)
	}

	// 5. 对照：没有被信号改过的 SystemExit 才报崩溃
	decision = DecideCrashGuard(1, true, CrashExitReasonAtexit)
	if !decision.IsCrash {
		t.Fatal("普通 SystemExit 应报崩溃")
	}
	report := BuildCrashReport(CrashReportInput{
		Kind:      decision.NewReason,
		HasCode:   true,
		Code:      decision.NewCode,
		Timestamp: "ts",
	})
	if err := AtomicWriteCrashFile(filepath.Join(logDir, "crash.log"), report); err != nil {
		t.Fatalf("写入失败：%v", err)
	}
	if _, err := os.Stat(filepath.Join(logDir, "crash.log")); err != nil {
		t.Fatal("报告应存在")
	}
}
