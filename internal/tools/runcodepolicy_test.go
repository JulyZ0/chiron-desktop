package tools

import (
	"strings"
	"testing"
)

func TestRunCodeConstants(t *testing.T) {
	if RunCodeDefaultTimeoutSeconds != 60 {
		t.Fatalf("默认超时不对：%d", RunCodeDefaultTimeoutSeconds)
	}
	if RunCodeMaxLogChars != 20_000 {
		t.Fatalf("日志上限不对：%d", RunCodeMaxLogChars)
	}
	if RunCodeMinTimeoutSeconds != 1 {
		t.Fatalf("超时下界不对：%d", RunCodeMinTimeoutSeconds)
	}
	if RunCodeMaxTimeoutSeconds != 300 {
		t.Fatalf("超时上界不对：%d", RunCodeMaxTimeoutSeconds)
	}
	if RunCodeAuditReasonMaxChars != 200 {
		t.Fatalf("审计原因上限不对：%d", RunCodeAuditReasonMaxChars)
	}
}

// ---------- 嵌套调用错误 ----------

// **工具名要能单独取出**。
func TestToolCallError(t *testing.T) {
	err := ToolCallError{ToolName: "read_file", Message: "path escapes workspace"}

	// **格式是 ToolCallError(name): message**
	if err.Error() != "ToolCallError(read_file): path escapes workspace" {
		t.Fatalf("格式不对：%q", err.Error())
	}
	// **字段可取**
	if err.ToolName != "read_file" {
		t.Fatalf("工具名不对：%q", err.ToolName)
	}
	if err.Message != "path escapes workspace" {
		t.Fatalf("消息不对：%q", err.Message)
	}

	// 可作为 error 使用
	var asError error = err
	if !strings.Contains(asError.Error(), "read_file") {
		t.Fatalf("应含工具名：%q", asError.Error())
	}
}

// ---------- 参数归一 ----------

// **只有单个 dict 位置参数且无 kwargs 时才用那个 dict**。
func TestNormalizeSDKToolArgs(t *testing.T) {
	// 单 dict + 无 kwargs → 用 dict
	dict := map[string]any{"path": "a.go"}
	got := NormalizeSDKToolArgs([]any{dict}, nil)
	if got["path"] != "a.go" {
		t.Fatalf("应用 dict：%v", got)
	}

	// 单 dict + 有 kwargs → **用 kwargs**
	got = NormalizeSDKToolArgs([]any{dict}, map[string]any{"other": 1})
	if got["other"] != 1 {
		t.Fatalf("应用 kwargs：%v", got)
	}
	if _, exists := got["path"]; exists {
		t.Fatalf("不该用 dict：%v", got)
	}

	// **两个位置参数 → 用 kwargs（位置参数被丢弃）**
	got = NormalizeSDKToolArgs([]any{dict, dict}, map[string]any{"k": 2})
	if got["k"] != 2 {
		t.Fatalf("应用 kwargs：%v", got)
	}

	// 单个非 dict 位置参数 + 无 kwargs → 空映射
	got = NormalizeSDKToolArgs([]any{"not a dict"}, nil)
	if len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}

	// 全空
	got = NormalizeSDKToolArgs(nil, nil)
	if got == nil {
		t.Fatal("不该返回 nil")
	}
	if len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// ---------- SDK 说明 ----------

// **工具名排序**。
func TestBuildSDKUsageText(t *testing.T) {
	text := BuildSDKUsageText([]string{"grep_files", "read_file", "write_file"})

	// 应含排序后的列表
	//
	// **只检查 "Available tools: " 之后的部分**：示例文本里也有
	// `read_file`，用全文下标会把示例的位置当成列表的位置。
	_, listPart, found := strings.Cut(text, "Available tools: ")
	if !found {
		t.Fatal("应有工具列表段")
	}
	indexGrep := strings.Index(listPart, "grep_files")
	indexRead := strings.Index(listPart, "read_file")
	indexWrite := strings.Index(listPart, "write_file")
	if !(indexGrep < indexRead && indexRead < indexWrite) {
		t.Fatalf("应排序：grep=%d read=%d write=%d", indexGrep, indexRead, indexWrite)
	}

	// **关键说明都要有**
	for _, expected := range []string{
		"`tools` namespace",
		"async callable",
		"ToolCallError",
		"JSON-serializable",
		"refused (and audited)",
	} {
		if !strings.Contains(text, expected) {
			t.Errorf("应含 %q：%q", expected, text)
		}
	}

	// 空列表
	empty := BuildSDKUsageText(nil)
	if !strings.HasSuffix(empty, "Available tools: ") {
		t.Fatalf("空列表结尾不对：%q", empty)
	}

	// **不改原切片**
	original := []string{"z", "a"}
	BuildSDKUsageText(original)
	if original[0] != "z" {
		t.Fatal("不该改原切片")
	}
}

// ---------- 结果渲染 ----------

// **四类直通**。
func TestRenderRunCodeResultPrimitives(t *testing.T) {
	cases := []any{
		nil, "text", true, false, 0, 42, -7, 3.14, int64(9), float32(1.5),
	}
	for _, value := range cases {
		if got := RenderRunCodeResult(value); got != value {
			t.Errorf("%v 应直通：%v", value, got)
		}
	}
}

// **复合类型走 JSON 往返**。
func TestRenderRunCodeResultComposite(t *testing.T) {
	// 数组
	got := RenderRunCodeResult([]any{1, "two", true})
	list, ok := got.([]any)
	if !ok {
		t.Fatalf("应是数组：%T", got)
	}
	if len(list) != 3 {
		t.Fatalf("应有 3 项：%v", list)
	}

	// 映射
	got = RenderRunCodeResult(map[string]any{"a": 1})
	dict, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("应是映射：%T", got)
	}
	if dict["a"] != float64(1) {
		t.Fatalf("JSON 往返后数字是 float64：%v", dict["a"])
	}
}

// **中文不转义**。
func TestRenderRunCodeResultChinese(t *testing.T) {
	got := RenderRunCodeResult(map[string]any{"msg": "完成"})

	dict, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("应是映射：%T", got)
	}
	if dict["msg"] != "完成" {
		t.Fatalf("中文应保留：%v", dict["msg"])
	}
}

// **不可序列化 → 占位字符串**。
func TestRenderRunCodeResultUnserializable(t *testing.T) {
	// 函数类型无法序列化
	value := map[string]any{"fn": func() {}}

	got := RenderRunCodeResult(value)

	// **应是固定占位**
	if got != RunCodeUnserializablePlaceholder {
		t.Fatalf("应是占位：%T %v", got, got)
	}
}

// **循环引用 不能崩溃**。
//
// 这个用例捕到了一个真实 bug：第一版用
// `fmt.Sprint(value)` 做兜底，而 Go 的 fmt 对循环引用的
// map/slice **不做环检测**，会一路递归到栈溢出。
// 栈溢出是进程级崩溃，比丢一个结果严重得多。
func TestRenderRunCodeResultCircular(t *testing.T) {
	circular := map[string]any{}
	circular["self"] = circular

	got := RenderRunCodeResult(circular)

	// **应返回固定占位而不是崩溃**
	if got != RunCodeUnserializablePlaceholder {
		t.Fatalf("应是占位：%T %v", got, got)
	}
}

// **循环的 slice 也要拦住**。
func TestRenderRunCodeResultCircularSlice(t *testing.T) {
	circular := make([]any, 1)
	circular[0] = circular

	got := RenderRunCodeResult(circular)

	if got != RunCodeUnserializablePlaceholder {
		t.Fatalf("应是占位：%T %v", got, got)
	}
}

// 嵌套结构。
func TestRenderRunCodeResultNested(t *testing.T) {
	got := RenderRunCodeResult(map[string]any{
		"items": []any{
			map[string]any{"name": "a", "count": 1},
			map[string]any{"name": "b", "count": 2},
		},
	})

	dict, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("应是映射：%T", got)
	}
	items, ok := dict["items"].([]any)
	if !ok {
		t.Fatalf("items 应是数组：%T", dict["items"])
	}
	if len(items) != 2 {
		t.Fatalf("应有 2 项：%v", items)
	}
}

// ---------- 流读取 ----------

// **缓冲区里有换行就直接切**。
func TestReadRunCodeStreamLineBuffered(t *testing.T) {
	takeCalled := false
	take := func() string {
		takeCalled = true
		return ""
	}

	buffer, result := ReadRunCodeStreamLine("hello\nworld\n", take, false)

	if result.Line != "hello\n" {
		t.Fatalf("应切出第一行：%q", result.Line)
	}
	if buffer != "world\n" {
		t.Fatalf("剩余不对：%q", buffer)
	}
	// **有换行时不该调 take**
	if takeCalled {
		t.Fatal("不该调 take")
	}
}

// **无换行时追加**。
func TestReadRunCodeStreamLineAppend(t *testing.T) {
	calls := 0
	take := func() string {
		calls++
		if calls == 1 {
			return " appended\n"
		}
		return ""
	}

	buffer, result := ReadRunCodeStreamLine("partial", take, false)

	// **应返回追加后的缓冲，等下一次调用再切**
	if result.Line != "" {
		t.Fatalf("本次不该给行：%q", result.Line)
	}
	if buffer != "partial appended\n" {
		t.Fatalf("缓冲不对：%q", buffer)
	}
}

// **进程未退出 → 睡一会**。
func TestReadRunCodeStreamLineNotExited(t *testing.T) {
	_, result := ReadRunCodeStreamLine("partial", func() string { return "" }, false)

	if !result.NeedSleep {
		t.Fatal("应建议睡眠")
	}
	if result.SleepSeconds != RunCodeReaderPollSleepSeconds {
		t.Fatalf("睡眠时长不对：%v", result.SleepSeconds)
	}
	if result.Done {
		t.Fatal("不该说结束")
	}
}

// **进程已退出 → 先补读尾巴**。
func TestReadRunCodeStreamLineExitTail(t *testing.T) {
	calls := 0
	take := func() string {
		calls++
		if calls == 1 {
			return "tail\n" // 补读拿到尾巴
		}
		return ""
	}

	buffer, result := ReadRunCodeStreamLine("partial", take, true)

	// **补读成功 → 缓冲里有了，不结束**
	if result.Done {
		t.Fatal("不该结束")
	}
	if buffer != "partialtail\n" {
		t.Fatalf("缓冲不对：%q", buffer)
	}
}

// **进程已退出且补读为空 → 剩余当最后一行**。
func TestReadRunCodeStreamLineExitRemaining(t *testing.T) {
	_, result := ReadRunCodeStreamLine("last line no newline",
		func() string { return "" }, true)

	if result.Line != "last line no newline" {
		t.Fatalf("应返回剩余：%q", result.Line)
	}
	if !result.Done {
		t.Fatal("应标记结束")
	}
}

// **进程已退出且缓冲空 → 结束无内容**。
func TestReadRunCodeStreamLineExitEmpty(t *testing.T) {
	_, result := ReadRunCodeStreamLine("", func() string { return "" }, true)

	if result.Line != "" {
		t.Fatalf("不该有内容：%q", result.Line)
	}
	if !result.Done {
		t.Fatal("应标记结束")
	}
}

// nil take 安全。
func TestReadRunCodeStreamLineNilTake(t *testing.T) {
	_, result := ReadRunCodeStreamLine("", nil, true)
	if !result.Done {
		t.Fatal("应结束")
	}

	_, result = ReadRunCodeStreamLine("x", nil, true)
	if result.Line != "x" {
		t.Fatalf("应返回缓冲：%q", result.Line)
	}

	_, result = ReadRunCodeStreamLine("", nil, false)
	if !result.NeedSleep {
		t.Fatal("未退出应睡眠")
	}
}

// ---------- 超时 ----------

// **下界 1 上界 300**。
func TestClampRunCodeTimeout(t *testing.T) {
	cases := map[int]int{
		60:   60,
		1:    1,
		300:  300,
		0:    1,   // **下界**
		-5:   1,   // **负数**
		301:  300, // **上界**
		9999: 300,
	}
	for input, want := range cases {
		if got := ClampRunCodeTimeout(input); got != want {
			t.Errorf("%d 应得 %d：%d", input, want, got)
		}
	}
}

// ---------- 审计 ----------

// **三支，顺序固定**。
func TestClassifyRunCodeOutcome(t *testing.T) {
	// 1. nil → 沙箱不可用
	entry := ClassifyRunCodeOutcome(nil)
	if entry.Outcome != RunCodeOutcomeError {
		t.Fatalf("应是错误：%q", entry.Outcome)
	}
	if entry.Reason != RunCodeSandboxUnavailableReason {
		t.Fatalf("原因不对：%q", entry.Reason)
	}
	if entry.Tool != "run_code" {
		t.Fatalf("工具名不对：%q", entry.Tool)
	}

	// 2. isError → 取 message
	entry = ClassifyRunCodeOutcome(&RunCodeSubprocessResult{
		IsError: true, Message: "ValueError: boom",
	})
	if entry.Outcome != RunCodeOutcomeError {
		t.Fatalf("应是错误：%q", entry.Outcome)
	}
	if entry.Reason != "ValueError: boom" {
		t.Fatalf("原因不对：%q", entry.Reason)
	}

	// 3. 成功
	entry = ClassifyRunCodeOutcome(&RunCodeSubprocessResult{IsError: false})
	if entry.Outcome != RunCodeOutcomeOK {
		t.Fatalf("应是成功：%q", entry.Outcome)
	}
	if entry.Reason != "" {
		t.Fatalf("成功时不该有原因：%q", entry.Reason)
	}
}

// **原因截到 200 字符**。
func TestClassifyRunCodeOutcomeTruncates(t *testing.T) {
	long := strings.Repeat("x", 500)

	entry := ClassifyRunCodeOutcome(&RunCodeSubprocessResult{
		IsError: true, Message: long,
	})

	if len([]rune(entry.Reason)) != RunCodeAuditReasonMaxChars {
		t.Fatalf("应截到 200：%d", len([]rune(entry.Reason)))
	}

	// **按字符而不是字节**
	chinese := strings.Repeat("错", 500)
	entry = ClassifyRunCodeOutcome(&RunCodeSubprocessResult{
		IsError: true, Message: chinese,
	})
	if len([]rune(entry.Reason)) != RunCodeAuditReasonMaxChars {
		t.Fatalf("中文也应截到 200 字符：%d", len([]rune(entry.Reason)))
	}
}

// **message 为空时原因是空串而不是 nil**。
func TestClassifyRunCodeOutcomeEmptyMessage(t *testing.T) {
	entry := ClassifyRunCodeOutcome(&RunCodeSubprocessResult{IsError: true})

	if entry.Outcome != RunCodeOutcomeError {
		t.Fatalf("应是错误：%q", entry.Outcome)
	}
	if entry.Reason != "" {
		t.Fatalf("应是空原因：%q", entry.Reason)
	}
	// **描述里给占位**
	if !strings.Contains(DescribeRunCodeAudit(entry), "reason=-") {
		t.Fatalf("描述应给占位：%q", DescribeRunCodeAudit(entry))
	}
}

// ---------- 结果兜底 ----------

// **永不返回 nil**。
func TestFinalizeRunCodeResult(t *testing.T) {
	// 有结果 → 原样
	result := FinalizeRunCodeResult(&RunCodeSubprocessResult{IsError: false, Logs: "x"})
	if result.IsError {
		t.Fatal("不该是错误")
	}
	if result.Logs != "x" {
		t.Fatalf("日志不对：%q", result.Logs)
	}

	// **nil → 不可用结果**
	result = FinalizeRunCodeResult(nil)
	if !result.IsError {
		t.Fatal("应是错误")
	}
	if !strings.Contains(result.Message, "refusing to run in host process") {
		t.Fatalf("应说明拒绝降级：%q", result.Message)
	}
}

// ---------- 输入校验 ----------

// **空白也算空**。
func TestValidateRunCodeInput(t *testing.T) {
	// 通过
	if err := ValidateRunCodeInput("print(1)"); err != nil {
		t.Fatalf("应通过：%v", err)
	}
	if err := ValidateRunCodeInput("x = 1"); err != nil {
		t.Fatalf("应通过：%v", err)
	}

	// **空白**
	for _, blank := range []string{"", "   ", "\n\n", "\t", "  \n  \t  "} {
		err := ValidateRunCodeInput(blank)
		if err == nil {
			t.Errorf("%q 应被拒", blank)
		}
		if !strings.Contains(err.Error(), RunCodeCodeRequiredMessage) {
			t.Errorf("%q 消息不对：%v", blank, err)
		}
	}
}

// ---------- 日志截断 ----------

// **保留头部**。
func TestTruncateRunCodeLogs(t *testing.T) {
	// 短日志原样
	if got := TruncateRunCodeLogs("short"); got != "short" {
		t.Fatalf("不该改：%q", got)
	}

	// 恰好上限
	exact := strings.Repeat("a", RunCodeMaxLogChars)
	if got := TruncateRunCodeLogs(exact); got != exact {
		t.Fatal("恰好不该改")
	}

	// **超限截断 + 说明**
	long := strings.Repeat("a", RunCodeMaxLogChars+100)
	got := TruncateRunCodeLogs(long)
	if !strings.HasPrefix(got, strings.Repeat("a", RunCodeMaxLogChars)) {
		t.Fatal("应保留头部")
	}
	if !strings.Contains(got, "log truncated at 20000 chars") {
		t.Fatalf("应含说明：%q", got[len(got)-60:])
	}
	if !strings.Contains(got, "original 20100") {
		t.Fatalf("应含原始长度")
	}
}

// **按字符而不是字节**。
func TestTruncateRunCodeLogsRunes(t *testing.T) {
	chinese := strings.Repeat("日", RunCodeMaxLogChars+50)

	got := TruncateRunCodeLogs(chinese)

	body := strings.SplitN(got, "\n[...", 2)[0]
	if len([]rune(body)) != RunCodeMaxLogChars {
		t.Fatalf("应按字符截断：%d", len([]rune(body)))
	}
}

// ---------- 描述 ----------

func TestDescribeRunCodeAudit(t *testing.T) {
	desc := DescribeRunCodeAudit(RunCodeAuditEntry{
		Outcome: RunCodeOutcomeOK, DurationMS: 1234,
	})

	if !strings.Contains(desc, "outcome=ok") {
		t.Fatalf("应含结果：%q", desc)
	}
	if !strings.Contains(desc, "1234ms") {
		t.Fatalf("应含耗时：%q", desc)
	}
}

func TestDescribeRunCodeTimeout(t *testing.T) {
	// 未钳制
	desc := DescribeRunCodeTimeout(60, 60)
	if strings.Contains(desc, "clamped") {
		t.Fatalf("不该说钳制：%q", desc)
	}

	// **钳制**
	desc = DescribeRunCodeTimeout(9999, 300)
	if !strings.Contains(desc, "clamped") {
		t.Fatalf("应说钳制：%q", desc)
	}
	if !strings.Contains(desc, "requested=9999s") {
		t.Fatalf("应含请求值：%q", desc)
	}
	if !strings.Contains(desc, "applied=300s") {
		t.Fatalf("应含实际值：%q", desc)
	}
}

// ---------- 端到端 ----------

// run_code 的完整判定链路。
func TestRunCodeEndToEnd(t *testing.T) {
	// 1. 输入校验
	if err := ValidateRunCodeInput("result = await tools.read_file(path='a.go')"); err != nil {
		t.Fatalf("应通过：%v", err)
	}
	// **空白被拒**
	if err := ValidateRunCodeInput("   "); err == nil {
		t.Fatal("空白应被拒")
	}

	// 2. 超时钳制
	applied := ClampRunCodeTimeout(9999)
	if applied != RunCodeMaxTimeoutSeconds {
		t.Fatalf("应钳到 300：%d", applied)
	}

	// 3. 子进程成功
	result := FinalizeRunCodeResult(&RunCodeSubprocessResult{
		IsError: false,
		Logs:    "启动\n完成\n",
		Result:  map[string]any{"ok": true},
	})
	if result.IsError {
		t.Fatal("不该是错误")
	}

	// 4. 审计
	entry := ClassifyRunCodeOutcome(&result)
	if entry.Outcome != RunCodeOutcomeOK {
		t.Fatalf("审计应是成功：%q", entry.Outcome)
	}

	// 5. 日志截断
	logs := TruncateRunCodeLogs(strings.Repeat("日", 25_000))
	if len([]rune(strings.SplitN(logs, "\n[...", 2)[0])) != RunCodeMaxLogChars {
		t.Fatal("日志应截断")
	}

	// 6. 结果渲染
	rendered := RenderRunCodeResult(map[string]any{"items": []any{1, 2}})
	if _, ok := rendered.(map[string]any); !ok {
		t.Fatalf("应渲染成映射：%T", rendered)
	}
}

// 沙箱不可用的完整链路。
func TestRunCodeSandboxUnavailableEndToEnd(t *testing.T) {
	// 1. 子进程返回 nil
	result := FinalizeRunCodeResult(nil)

	// 2. **应是错误且拒绝降级**
	if !result.IsError {
		t.Fatal("应是错误")
	}
	if !strings.Contains(result.Message, "refusing to run in host process") {
		t.Fatalf("应拒绝宿主进程：%q", result.Message)
	}

	// 3. 审计记录
	entry := ClassifyRunCodeOutcome(nil)
	if entry.Outcome != RunCodeOutcomeError {
		t.Fatalf("应是错误：%q", entry.Outcome)
	}
	if entry.Reason != RunCodeSandboxUnavailableReason {
		t.Fatalf("原因不对：%q", entry.Reason)
	}

	// 4. 描述
	desc := DescribeRunCodeAudit(entry)
	if !strings.Contains(desc, "outcome=error") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// 流读取的完整链路：多行 + 进程退出补读。
func TestRunCodeStreamEndToEnd(t *testing.T) {
	// 模拟：分两次产出，然后进程退出
	chunks := []string{"line1\nline2\n", "line3", ""}
	index := 0
	take := func() string {
		if index >= len(chunks) {
			return ""
		}
		chunk := chunks[index]
		index++
		return chunk
	}

	var lines []string
	buffer := ""
	exited := false
	iterations := 0

	for iterations < 100 {
		iterations++
		var result RunCodeStreamLine
		buffer, result = ReadRunCodeStreamLine(buffer, take, exited)

		if result.Line != "" {
			lines = append(lines, result.Line)
			continue
		}
		if result.Done {
			break
		}
		if result.NeedSleep {
			// **第一次睡眠后标记进程退出**
			exited = true
		}
	}

	// **应拿到三行**
	if len(lines) != 3 {
		t.Fatalf("应拿到 3 行：%v", lines)
	}
	if lines[0] != "line1\n" {
		t.Fatalf("第一行不对：%q", lines[0])
	}
	if lines[1] != "line2\n" {
		t.Fatalf("第二行不对：%q", lines[1])
	}
	// **最后一行没有换行**（进程退出时缓冲里的剩余）
	if lines[2] != "line3" {
		t.Fatalf("最后一行不对：%q", lines[2])
	}
}
