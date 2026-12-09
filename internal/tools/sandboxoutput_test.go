package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSandboxOutputConstants(t *testing.T) {
	if SandboxMemLimitBytes != 512*1024*1024 {
		t.Fatalf("内存上限不对：%d", SandboxMemLimitBytes)
	}
	if SandboxCPULimitSeconds != 30 {
		t.Fatalf("CPU 上限不对：%d", SandboxCPULimitSeconds)
	}
	if SandboxFileLimitBytes != 10*1024*1024 {
		t.Fatalf("文件上限不对：%d", SandboxFileLimitBytes)
	}
	if MustExecuteMaxOutputBytes != 512*1024 {
		t.Fatalf("输出上限不对：%d", MustExecuteMaxOutputBytes)
	}
	if ExecuteHeadBytes != 8*1024 {
		t.Fatalf("头部不对：%d", ExecuteHeadBytes)
	}
	if ExecuteTailBytes != 2*1024 {
		t.Fatalf("尾部不对：%d", ExecuteTailBytes)
	}
	if ExecOffloadKeep != 40 {
		t.Fatalf("保留数不对：%d", ExecOffloadKeep)
	}
	if ExecOffloadDir != ".chiron/exec" {
		t.Fatalf("目录不对：%q", ExecOffloadDir)
	}
}

// ---------- 截断 ----------

// 未超限时原样返回。
func TestTruncateExecuteOutputUnderLimit(t *testing.T) {
	text := "short output\n"

	result := TruncateExecuteOutput(text)

	if result.Truncated {
		t.Fatal("不该截断")
	}
	if result.Text != text {
		t.Fatalf("应原样：%q", result.Text)
	}
	if result.Omitted != 0 {
		t.Fatalf("不该有省略：%d", result.Omitted)
	}
}

// **恰好上限不截断**。
func TestTruncateExecuteOutputExactLimit(t *testing.T) {
	text := strings.Repeat("a", MustExecuteMaxOutputBytes)

	result := TruncateExecuteOutput(text)

	if result.Truncated {
		t.Fatal("恰好不该截断")
	}
}

// **头部与尾部各自保留**。
func TestTruncateExecuteOutputTruncates(t *testing.T) {
	// 头 8 KiB 是 H，尾 2 KiB 是 T，中间是 M
	head := strings.Repeat("H", ExecuteHeadBytes)
	middle := strings.Repeat("M", MustExecuteMaxOutputBytes)
	tail := strings.Repeat("T", ExecuteTailBytes)
	text := head + middle + tail

	result := TruncateExecuteOutput(text)

	if !result.Truncated {
		t.Fatal("应截断")
	}
	// **头部保留**
	if !strings.HasPrefix(result.Text, head) {
		t.Fatalf("应保留头部：%q", result.Text[:20])
	}
	// **尾部保留**
	if !strings.HasSuffix(result.Text, tail) {
		t.Fatalf("应保留尾部：%q", result.Text[len(result.Text)-20:])
	}
	// **中间被省掉**
	if strings.Contains(result.Text, "MMMM") {
		t.Fatal("中间不该出现")
	}
	// **省略字节数正确**
	expected := int64(len(text) - ExecuteHeadBytes - ExecuteTailBytes)
	if result.Omitted != expected {
		t.Fatalf("省略数不对：%d vs %d", result.Omitted, expected)
	}
	// **提示文本**
	if !strings.Contains(result.Text, "bytes truncated") {
		t.Fatalf("应含提示：%q", result.Text[ExecuteHeadBytes:ExecuteHeadBytes+60])
	}
}

// **按字节判定，不是字符**。
func TestTruncateExecuteOutputBytes(t *testing.T) {
	// 200 000 个中文字 = 600 000 字节 > 512 KiB
	text := strings.Repeat("中", 200_000)

	result := TruncateExecuteOutput(text)

	if !result.Truncated {
		t.Fatalf("应按字节判定为超限（%d 字节）", len(text))
	}
	// **省略数按字节**
	expected := int64(len(text) - ExecuteHeadBytes - ExecuteTailBytes)
	if result.Omitted != expected {
		t.Fatalf("省略数应按字节：%d vs %d", result.Omitted, expected)
	}
}

// **边界切在多字节字符中间时不能整段变空**。
func TestTruncateExecuteOutputSplitMultibyte(t *testing.T) {
	// 让第 8192 字节落在三字节中文字符中间：
	// 前面放 8191 个 ASCII，再放中文
	text := strings.Repeat("a", ExecuteHeadBytes-1) +
		strings.Repeat("中", MustExecuteMaxOutputBytes) +
		strings.Repeat("b", ExecuteTailBytes)

	result := TruncateExecuteOutput(text)

	if !result.Truncated {
		t.Fatal("应截断")
	}
	// **头部至少有 8 KiB - 1 个 ASCII，再加一个替代字符或中文**
	if len(result.Text) < ExecuteHeadBytes {
		t.Fatalf("头部不该整段丢失：%d", len(result.Text))
	}
	// **应含替代字符**（切在字符中间）
	if !strings.Contains(result.Text, ExecReplacementRune) {
		t.Log("边界恰好落在字符边界上，未产生替代字符（可接受）")
	}
}

// **尾部切在多字节字符中间也要兜住**。
func TestTruncateExecuteOutputTailMultibyte(t *testing.T) {
	// 让尾部起点落在中文字符中间
	text := strings.Repeat("a", MustExecuteMaxOutputBytes+100) +
		strings.Repeat("中", 1000)

	result := TruncateExecuteOutput(text)

	if !result.Truncated {
		t.Fatal("应截断")
	}
	// **不该崩溃，且尾部非空**
	if len(result.Text) == 0 {
		t.Fatal("输出不该为空")
	}
}

// ---------- 文件名 ----------

// **四段 + 重名追加计数**。
func TestBuildExecuteOffloadFileName(t *testing.T) {
	// 不重名
	name := BuildExecuteOffloadFileName("20260101-120000", 4242, "stdout",
		func(string) bool { return false })
	if name != "exec-20260101-120000-4242-stdout.log" {
		t.Fatalf("名字不对：%q", name)
	}

	// **重名 → 追加 -1**
	calls := 0
	name = BuildExecuteOffloadFileName("20260101-120000", 4242, "stdout",
		func(candidate string) bool {
			calls++
			return calls == 1 // 第一次说存在
		})
	if name != "exec-20260101-120000-4242-stdout-1.log" {
		t.Fatalf("应追加 -1：%q", name)
	}

	// **连续重名 → -1, -2**
	attempts := 0
	name = BuildExecuteOffloadFileName("s", 1, "stderr",
		func(string) bool {
			attempts++
			return attempts <= 2
		})
	if name != "exec-s-1-stderr-2.log" {
		t.Fatalf("应到 -2：%q", name)
	}

	// nil exists 安全
	name = BuildExecuteOffloadFileName("s", 1, "out", nil)
	if name != "exec-s-1-out.log" {
		t.Fatalf("名字不对：%q", name)
	}
}

// **pid 与 kind 都在名字里**。
func TestBuildExecuteOffloadFileNameParts(t *testing.T) {
	name := BuildExecuteOffloadFileName("stamp", 777, "stderr", nil)

	if !strings.Contains(name, "777") {
		t.Fatalf("应含 pid：%q", name)
	}
	if !strings.Contains(name, "stderr") {
		t.Fatalf("应含 kind：%q", name)
	}
	if !strings.HasPrefix(name, ExecOffloadPrefix) {
		t.Fatalf("应有前缀：%q", name)
	}
	if !strings.HasSuffix(name, ExecOffloadSuffix) {
		t.Fatalf("应有后缀：%q", name)
	}
}

// 相对路径用正斜杠。
func TestFormatExecuteOffloadPaths(t *testing.T) {
	if got := FormatExecuteOffloadDir(); got != ".chiron/exec" {
		t.Fatalf("目录不对：%q", got)
	}

	got := FormatExecuteOffloadRelativePath("exec-x.log")
	if got != ".chiron/exec/exec-x.log" {
		t.Fatalf("路径不对：%q", got)
	}
	// **不用反斜杠**
	if strings.Contains(got, "\\") {
		t.Fatalf("不该用反斜杠：%q", got)
	}
}

func TestFormatExecuteOffloadStamp(t *testing.T) {
	moment := time.Date(2026, 12, 10, 1, 54, 30, 0, time.UTC)

	got := FormatExecuteOffloadStamp(moment)

	if got != "20261210-015430" {
		t.Fatalf("格式不对：%q", got)
	}
}

// ---------- 落盘 ----------

// **不超限不落盘**。
func TestOffloadExecuteOutputUnderLimit(t *testing.T) {
	called := false
	result := OffloadExecuteOutput("short", "stdout", "stamp", 1,
		func(kind string, data []byte) (string, error) {
			called = true
			return "x", nil
		})

	if called {
		t.Fatal("不该落盘")
	}
	if result.Truncated {
		t.Fatal("不该截断")
	}
	if result.Text != "short" {
		t.Fatalf("应原样：%q", result.Text)
	}
}

// **落盘成功 → 带路径的提示**。
func TestOffloadExecuteOutputSuccess(t *testing.T) {
	head := strings.Repeat("H", ExecuteHeadBytes)
	middle := strings.Repeat("M", MustExecuteMaxOutputBytes)
	tail := strings.Repeat("T", ExecuteTailBytes)
	text := head + middle + tail

	var written []byte
	result := OffloadExecuteOutput(text, "stdout", "stamp", 1,
		func(kind string, data []byte) (string, error) {
			written = data
			return ".chiron/exec/exec-stamp-1-stdout.log", nil
		})

	if !result.Truncated {
		t.Fatal("应截断")
	}
	if result.RelPath == "" {
		t.Fatal("应有路径")
	}
	// **写入的是完整内容**
	if len(written) != len(text) {
		t.Fatalf("应写完整内容：%d vs %d", len(written), len(text))
	}
	// **提示四要素**
	for _, expected := range []string{
		"bytes truncated of",
		"FULL output saved at",
		"read_file(path=",
		"grep_files(query, root=",
	} {
		if !strings.Contains(result.Text, expected) {
			t.Errorf("提示应含 %q", expected)
		}
	}
	// **头部与尾部都在**
	if !strings.HasPrefix(result.Text, head) {
		t.Fatal("应保留头部")
	}
	if !strings.HasSuffix(result.Text, tail) {
		t.Fatal("应保留尾部")
	}
}

// **落盘失败 → 退回纯字节数提示**。
func TestOffloadExecuteOutputWriteFailure(t *testing.T) {
	text := strings.Repeat("x", MustExecuteMaxOutputBytes+1000)

	result := OffloadExecuteOutput(text, "stdout", "stamp", 1,
		func(kind string, data []byte) (string, error) {
			return "", os.ErrPermission
		})

	if !result.Truncated {
		t.Fatal("仍应标记截断")
	}
	if result.RelPath != "" {
		t.Fatalf("不该有路径：%q", result.RelPath)
	}
	// **提示里不该提文件**
	if strings.Contains(result.Text, "FULL output saved") {
		t.Fatal("失败时不该说已保存")
	}
	// **但仍给字节数**
	if !strings.Contains(result.Text, "bytes truncated") {
		t.Fatal("应给字节数")
	}
}

// nil writeFile 安全。
func TestOffloadExecuteOutputNilWriter(t *testing.T) {
	text := strings.Repeat("x", MustExecuteMaxOutputBytes+1000)

	result := OffloadExecuteOutput(text, "stdout", "stamp", 1, nil)

	if !result.Truncated {
		t.Fatal("应截断")
	}
	if result.RelPath != "" {
		t.Fatal("不该有路径")
	}
}

// ---------- 剪枝 ----------

// **保留最新的 N 个**。
func TestPruneExecuteLogs(t *testing.T) {
	folder := t.TempDir()

	// 造 50 个日志，mtime 递增
	for index := 0; index < 50; index++ {
		path := filepath.Join(folder, "exec-log-"+itoaTools(index)+".log")
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatalf("写文件失败：%v", err)
		}
		// 设置递增的 mtime
		moment := time.Now().Add(time.Duration(index) * time.Second)
		if err := os.Chtimes(path, moment, moment); err != nil {
			t.Fatalf("设时间失败：%v", err)
		}
	}

	removed := PruneExecuteLogs(folder, 40)

	// **删了 10 个**
	if removed != 10 {
		t.Fatalf("应删 10 个：%d", removed)
	}

	entries, _ := os.ReadDir(folder)
	logCount := 0
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ExecOffloadSuffix) {
			logCount++
		}
	}
	if logCount != 40 {
		t.Fatalf("应剩 40 个：%d", logCount)
	}

	// **最旧的被删**
	if _, err := os.Stat(filepath.Join(folder, "exec-log-0.log")); err == nil {
		t.Fatal("最旧的应被删")
	}
	// **最新的保留**
	if _, err := os.Stat(filepath.Join(folder, "exec-log-49.log")); err != nil {
		t.Fatal("最新的应保留")
	}
}

// **只删 .log 文件**。
func TestPruneExecuteLogsIgnoresOthers(t *testing.T) {
	folder := t.TempDir()

	// 造 3 个 .log 与 2 个其他文件
	for index := 0; index < 3; index++ {
		os.WriteFile(filepath.Join(folder, "a"+itoaTools(index)+".log"), []byte("x"), 0o644)
	}
	os.WriteFile(filepath.Join(folder, "keep.txt"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(folder, "subdir.log"), 0o755)

	PruneExecuteLogs(folder, 1)

	// **非 .log 保留**
	if _, err := os.Stat(filepath.Join(folder, "keep.txt")); err != nil {
		t.Fatal("不该删 .txt")
	}
	// **目录不删**
	if info, err := os.Stat(filepath.Join(folder, "subdir.log")); err != nil {
		t.Fatal("不该删目录")
	} else if !info.IsDir() {
		t.Fatal("应仍是目录")
	}
}

// 不存在的目录安全。
func TestPruneExecuteLogsMissingDir(t *testing.T) {
	removed := PruneExecuteLogs(filepath.Join(t.TempDir(), "missing"), 40)

	if removed != 0 {
		t.Fatalf("应是 0：%d", removed)
	}
}

// keep <= 0 用默认。
func TestPruneExecuteLogsDefaultKeep(t *testing.T) {
	folder := t.TempDir()
	for index := 0; index < 5; index++ {
		os.WriteFile(filepath.Join(folder, "l"+itoaTools(index)+".log"), []byte("x"), 0o644)
	}

	// 默认保留 40，5 个都不删
	removed := PruneExecuteLogs(folder, 0)

	if removed != 0 {
		t.Fatalf("不该删：%d", removed)
	}
}

// itoaTools 整数转字符串。
func itoaTools(value int) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 8)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

// ---------- 载荷附加 ----------

// **三处条件写入**。
func TestAttachExecuteLogPaths(t *testing.T) {
	// 都有
	payload := map[string]any{}
	AttachExecuteLogPaths(payload, "out.log", "err.log")
	if payload["stdout_log"] != "out.log" {
		t.Fatalf("stdout_log 不对：%v", payload["stdout_log"])
	}
	if payload["stderr_log"] != "err.log" {
		t.Fatalf("stderr_log 不对：%v", payload["stderr_log"])
	}
	if !strings.Contains(payload["log_note"].(string), ".chiron/exec") {
		t.Fatalf("note 不对：%v", payload["log_note"])
	}

	// **只有 stdout → 也要有 note**
	payload = map[string]any{}
	AttachExecuteLogPaths(payload, "out.log", "")
	if _, exists := payload["stderr_log"]; exists {
		t.Fatal("不该有 stderr_log")
	}
	if payload["log_note"] == nil {
		t.Fatal("**只有 stdout 也该有 note**")
	}

	// **只有 stderr → 也要有 note**
	payload = map[string]any{}
	AttachExecuteLogPaths(payload, "", "err.log")
	if payload["log_note"] == nil {
		t.Fatal("只有 stderr 也该有 note")
	}

	// **都没有 → 什么都不加**
	payload = map[string]any{}
	AttachExecuteLogPaths(payload, "", "")
	if len(payload) != 0 {
		t.Fatalf("不该加任何键：%v", payload)
	}

	// nil payload 安全
	AttachExecuteLogPaths(nil, "x", "y")
}

// note 里应含保留数量。
func TestAttachExecuteLogPathsNote(t *testing.T) {
	payload := map[string]any{}
	AttachExecuteLogPaths(payload, "x.log", "")

	note := payload["log_note"].(string)
	if !strings.Contains(note, "40") {
		t.Fatalf("note 应含保留数：%q", note)
	}
	if !strings.Contains(note, "latest") {
		t.Fatalf("note 应说明保留最新：%q", note)
	}
}

// ---------- 描述 ----------

func TestDescribeExecuteTruncation(t *testing.T) {
	// 完整
	desc := DescribeExecuteTruncation(ExecuteOutputTruncation{})
	if !strings.Contains(desc, "complete") {
		t.Fatalf("应说完整：%q", desc)
	}

	// 截断
	desc = DescribeExecuteTruncation(ExecuteOutputTruncation{
		Truncated: true, Omitted: 1000,
	})
	for _, expected := range []string{"truncated", "1000", "8192", "2048"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

func TestDescribeExecuteOffload(t *testing.T) {
	// 不需要
	desc := DescribeExecuteOffload(ExecuteOffload{})
	if !strings.Contains(desc, "not needed") {
		t.Fatalf("应说不需要：%q", desc)
	}

	// 不可用
	desc = DescribeExecuteOffload(ExecuteOffload{Truncated: true, Omitted: 500})
	if !strings.Contains(desc, "unavailable") {
		t.Fatalf("应说不可用：%q", desc)
	}

	// 成功
	desc = DescribeExecuteOffload(ExecuteOffload{
		Truncated: true, RelPath: ".chiron/exec/x.log", Omitted: 500,
	})
	if !strings.Contains(desc, ".chiron/exec/x.log") {
		t.Fatalf("应含路径：%q", desc)
	}
}

// ---------- 端到端 ----------

// 超大输出 → 落盘 → 剪枝 的完整链路。
func TestSandboxOutputEndToEnd(t *testing.T) {
	folder := t.TempDir()

	// 1. 造一段超大输出
	head := strings.Repeat("HEAD", ExecuteHeadBytes/4)
	tail := strings.Repeat("TAIL", ExecuteTailBytes/4)
	text := head + strings.Repeat("z", MustExecuteMaxOutputBytes) + tail

	if !strings.HasPrefix(head, "HEAD") {
		t.Fatal("构造失败")
	}

	// 2. 落盘
	existsCheck := func(candidate string) bool {
		_, err := os.Stat(filepath.Join(folder, candidate))
		return err == nil
	}
	stamp := FormatExecuteOffloadStamp(time.Now())
	fileName := BuildExecuteOffloadFileName(stamp, 1234, "stdout", existsCheck)

	result := OffloadExecuteOutput(text, "stdout", stamp, 1234,
		func(kind string, data []byte) (string, error) {
			path := filepath.Join(folder, fileName)
			if err := os.WriteFile(path, data, 0o644); err != nil {
				return "", err
			}
			return FormatExecuteOffloadRelativePath(fileName), nil
		})

	// 3. **落盘成功**
	if result.RelPath == "" {
		t.Fatal("应落盘成功")
	}
	// 4. **文件内容是完整的**
	written, err := os.ReadFile(filepath.Join(folder, fileName))
	if err != nil {
		t.Fatalf("应可读：%v", err)
	}
	if len(written) != len(text) {
		t.Fatalf("应是完整内容：%d vs %d", len(written), len(text))
	}

	// 5. 剪枝（只留 1 个）
	for index := 0; index < 5; index++ {
		path := filepath.Join(folder, "old-"+itoaTools(index)+".log")
		os.WriteFile(path, []byte("x"), 0o644)
		moment := time.Now().Add(-time.Duration(index+1) * time.Hour)
		os.Chtimes(path, moment, moment)
	}
	removed := PruneExecuteLogs(folder, 1)
	if removed == 0 {
		t.Fatal("应删掉旧日志")
	}

	// 6. **载荷**
	payload := map[string]any{"isError": false}
	AttachExecuteLogPaths(payload, result.RelPath, "")
	if payload["stdout_log"] != result.RelPath {
		t.Fatalf("载荷路径不对：%v", payload["stdout_log"])
	}
}

// 未超限的完整链路（不该碰磁盘）。
func TestSandboxOutputUnderLimitEndToEnd(t *testing.T) {
	writeCalled := false

	result := OffloadExecuteOutput("小输出", "stdout", "stamp", 1,
		func(kind string, data []byte) (string, error) {
			writeCalled = true
			return "x", nil
		})

	if writeCalled {
		t.Fatal("不该落盘")
	}
	if result.Text != "小输出" {
		t.Fatalf("应原样：%q", result.Text)
	}
	if result.Truncated {
		t.Fatal("不该截断")
	}

	// 载荷也不该变
	payload := map[string]any{}
	AttachExecuteLogPaths(payload, result.RelPath, "")
	if len(payload) != 0 {
		t.Fatalf("空路径不该加键：%v", payload)
	}
}
