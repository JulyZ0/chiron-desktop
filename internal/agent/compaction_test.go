package agent

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCompactionConstants(t *testing.T) {
	// 与 compaction.py:19-41 一致
	if MaxContextTokens != 8192 {
		t.Fatalf("默认窗口应为 8192，实际 %d", MaxContextTokens)
	}
	if SnipThreshold != 0.70 || PruneThreshold != 0.85 {
		t.Fatalf("阈值不对：%v %v", SnipThreshold, PruneThreshold)
	}
	if ReserveTokens != 16_000 || ReserveMaxWindowRatio != 0.25 {
		t.Fatalf("预留参数不对：%d %v", ReserveTokens, ReserveMaxWindowRatio)
	}
	if ToolResultMaxChars != 16000 || ToolResultHead != 2000 || ToolResultTail != 1000 {
		t.Fatal("工具结果截断参数不对")
	}
}

// ---------- 触发阈值 ----------

func TestTriggerTokens(t *testing.T) {
	// 大窗口：reserve 取 0.25 倍（小于 16000）
	// window=32000, ratio=0.85 → byRatio=27200, reserve=min(16000, 8000)=8000
	// ceiling=24000 → 结果 24000
	if got := TriggerTokens(32000, 0.85); got != 24000 {
		t.Fatalf("应为 24000，实际 %d", got)
	}

	// 超大窗口：reserve 固定 16000
	// window=200000, ratio=0.85 → byRatio=170000, ceiling=184000 → 结果 170000
	if got := TriggerTokens(200000, 0.85); got != 170000 {
		t.Fatalf("应为 170000，实际 %d", got)
	}
}

// 小窗口不能按 16000 预留：那会把阈值压到负数。
func TestTriggerTokensSmallWindow(t *testing.T) {
	// window=1000, reserve=min(16000, 250)=250, ceiling=750
	// byRatio=850 → 取 750
	if got := TriggerTokens(1000, 0.85); got != 750 {
		t.Fatalf("应为 750，实际 %d", got)
	}
	if got := TriggerTokens(1000, 0.85); got <= 0 {
		t.Fatalf("不该返回非正数：%d", got)
	}
}

func TestTriggerTokensGuards(t *testing.T) {
	if got := TriggerTokens(0, 0.85); got != 0 {
		t.Fatalf("窗口为 0 应返回 0，实际 %d", got)
	}
	if got := TriggerTokens(-100, 0.85); got != 0 {
		t.Fatalf("负窗口应返回 0，实际 %d", got)
	}
	if got := TriggerTokens(1000, 0); got != 0 {
		t.Fatalf("比例为 0 应返回 0，实际 %d", got)
	}
}

// 阈值永不小于 1。
func TestTriggerTokensMinimum(t *testing.T) {
	if got := TriggerTokens(1, 0.85); got < 1 {
		t.Fatalf("阈值应至少为 1，实际 %d", got)
	}
}

// ---------- 配置 ----------

func TestDefaultCompactionConfig(t *testing.T) {
	config := DefaultCompactionConfig()

	if config.Strategy != "auto" {
		t.Fatalf("默认策略应为 auto，实际 %q", config.Strategy)
	}
	if config.MaxMessages != MaxMessages {
		t.Fatalf("默认消息上限不对：%d", config.MaxMessages)
	}
	if config.ThresholdRatio != PruneThreshold || config.SnipeRatio != SnipThreshold {
		t.Fatal("默认阈值不对")
	}
	if config.ToolResultMaxChars != ToolResultMaxChars {
		t.Fatal("默认截断参数不对")
	}
}

// ---------- 摘要 ----------

// 键顺序不同的同一份数据要得到同一个摘要，否则脏检查永远命中不了。
func TestDigestPayloadOrderIndependent(t *testing.T) {
	first, err := DigestPayload(map[string]any{"a": 1, "b": 2})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	second, err := DigestPayload(map[string]any{"b": 2, "a": 1})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if first != second {
		t.Fatalf("键顺序不该影响摘要：%s vs %s", first, second)
	}
}

func TestDigestPayloadDeterministic(t *testing.T) {
	payload := []map[string]any{{"role": "user", "content": "hello"}}
	first, _ := DigestPayload(payload)
	second, _ := DigestPayload(payload)
	if first != second {
		t.Fatal("同一载荷应得到同一摘要")
	}

	// 内容变了摘要就要变
	changed, _ := DigestPayload([]map[string]any{{"role": "user", "content": "hello!"}})
	if changed == first {
		t.Fatal("内容变化应改变摘要")
	}
}

func TestDigestPayloadFormat(t *testing.T) {
	digest, err := DigestPayload(map[string]any{"x": 1})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(digest) != 64 {
		t.Fatalf("应为 64 位十六进制，实际 %d：%s", len(digest), digest)
	}
	if !IsValidPrefixDigest(digest) {
		t.Fatalf("应识别为合法摘要：%s", digest)
	}
}

// 嵌套结构也要能稳定摘要。
func TestDigestPayloadNested(t *testing.T) {
	payload := map[string]any{
		"b": []any{map[string]any{"z": 1, "a": 2}},
		"a": "text",
	}
	first, _ := DigestPayload(payload)
	// 换了嵌套里的键顺序
	payload2 := map[string]any{
		"a": "text",
		"b": []any{map[string]any{"a": 2, "z": 1}},
	}
	second, _ := DigestPayload(payload2)
	if first != second {
		t.Fatal("嵌套结构的键顺序不该影响摘要")
	}
}

func TestCoveredPrefixDigest(t *testing.T) {
	messages := []map[string]any{
		{"role": "system", "content": "sys", "seq": 0},
		{"role": "user", "content": "a", "seq": 1},
		{"role": "assistant", "content": "b", "seq": 2},
		{"role": "user", "content": "c", "seq": 3},
	}

	// 只覆盖 [1,3)：seq 1 和 2
	digest, err := CoveredPrefixDigest(messages, 1, 3)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// 区间外的消息变了，摘要不该变
	changed := []map[string]any{
		{"role": "system", "content": "DIFFERENT", "seq": 0},
		{"role": "user", "content": "a", "seq": 1},
		{"role": "assistant", "content": "b", "seq": 2},
		{"role": "user", "content": "CHANGED", "seq": 3},
	}
	same, _ := CoveredPrefixDigest(changed, 1, 3)
	if digest != same {
		t.Fatal("区间外的变动不该影响摘要")
	}

	// 区间内的变了就要变
	insideChanged := []map[string]any{
		{"role": "user", "content": "a", "seq": 1},
		{"role": "assistant", "content": "CHANGED", "seq": 2},
	}
	different, _ := CoveredPrefixDigest(insideChanged, 1, 3)
	if digest == different {
		t.Fatal("区间内的变动应改变摘要")
	}
}

func TestOrderedNonSystem(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": "b", "seq": 2},
		{"role": "system", "content": "sys", "seq": 0},
		{"role": "user", "content": "a", "seq": 1},
	}

	ordered := OrderedNonSystem(messages)
	if len(ordered) != 2 {
		t.Fatalf("system 应被排除，实际 %d 条", len(ordered))
	}
	// 按 seq 排序
	if ordered[0]["content"] != "a" || ordered[1]["content"] != "b" {
		t.Fatalf("排序不对：%v", ordered)
	}
}

// ---------- token 估算 ----------

func TestEstimateTokens(t *testing.T) {
	// 空列表
	if got := EstimateTokens(nil); got != 0 {
		t.Fatalf("空列表应为 0，实际 %d", got)
	}

	// 单条消息：基础 4 + role 4 字符 /4 = 1 + content 8 字符 /4 = 2 + 每条 2
	messages := []map[string]any{{"role": "user", "content": "12345678"}}
	got := EstimateTokens(messages)
	// 4 + 1 + 2 + 2 = 9（role 字段也要计入）
	if got != 9 {
		t.Fatalf("应为 9，实际 %d", got)
	}
}

// **关键**：用 rune 计数而不是字节数。
// 中文一个字 3 字节，按字节算会高估 3 倍，压缩触发得太早。
func TestEstimateTokensUsesRunes(t *testing.T) {
	// 8 个中文字符 = 8 rune（24 字节）
	messages := []map[string]any{{"role": "user", "content": "一二三四五六七八"}}
	got := EstimateTokens(messages)

	// 按 rune：4 + role(4)/4=1 + content(8)/4=2 + 2 = 9
	// 按字节：4 + role(4)/4=1 + content(24)/4=6 + 2 = 13
	// 相差 4——内容越长差异越大，这就是必须用 rune 的原因
	if got != 9 {
		t.Fatalf("应按 rune 计数得 9，实际 %d", got)
	}
}

func TestEstimateTokensWithList(t *testing.T) {
	messages := []map[string]any{{
		"role":    "user",
		"content": "hi",
		"parts":   []any{"a", "b"},
	}}
	got := EstimateTokens(messages)
	// parts 的 JSON 是 `["a","b"]` = 9 字符 → 9/4 = 2
	// 4 + (2/4=0) + (4/4=1) + 2 = 7
	if got < 7 {
		t.Fatalf("应计入列表的 JSON 长度，实际 %d", got)
	}
}

func TestToolsTokens(t *testing.T) {
	if got := ToolsTokens(nil); got != 0 {
		t.Fatalf("无工具应为 0，实际 %d", got)
	}
	if got := ToolsTokens([]map[string]any{}); got != 0 {
		t.Fatalf("空列表应为 0，实际 %d", got)
	}

	tools := []map[string]any{{"name": "search", "description": "web search"}}
	if got := ToolsTokens(tools); got <= 0 {
		t.Fatalf("应估算出正数，实际 %d", got)
	}
}

// ---------- 输入预算 ----------

func TestInputBudget(t *testing.T) {
	// window=100000, maxOutput=0 → reserve=1024
	// ceiling = 95000 - 1024 = 93976
	if got := InputBudget(100000, 0); got != 93976 {
		t.Fatalf("应为 93976，实际 %d", got)
	}

	// maxOutput 大于预留时用 maxOutput
	// window=100000, maxOutput=4096 → ceiling = 95000 - 4096 = 90904
	if got := InputBudget(100000, 4096); got != 90904 {
		t.Fatalf("应为 90904，实际 %d", got)
	}

	// maxOutput 小于预留时仍用 1024
	if got := InputBudget(100000, 100); got != 93976 {
		t.Fatalf("小 maxOutput 应仍按 1024 预留，实际 %d", got)
	}
}

func TestInputBudgetGuards(t *testing.T) {
	if got := InputBudget(0, 0); got != 0 {
		t.Fatalf("窗口为 0 应返回 0，实际 %d", got)
	}
	// 极小窗口也不能返回 0 或负数
	if got := InputBudget(100, 5000); got < 1 {
		t.Fatalf("应至少为 1，实际 %d", got)
	}
}

// ---------- 截断 ----------

func TestTruncateTextShort(t *testing.T) {
	// 不超限时原样返回
	text := "short"
	if got := TruncateText(text, 100, 10, 10, ""); got != text {
		t.Fatalf("不该截断：%q", got)
	}
}

// 头尾都保留：日志的结论通常在最后，只截头部会让用户看不到错误。
func TestTruncateTextKeepsHeadAndTail(t *testing.T) {
	text := strings.Repeat("H", 100) + strings.Repeat("M", 1000) + strings.Repeat("T", 100)
	got := TruncateText(text, 500, 100, 100, "")

	if !strings.HasPrefix(got, strings.Repeat("H", 100)) {
		t.Fatal("应保留头 100 字符")
	}
	if !strings.HasSuffix(got, strings.Repeat("T", 100)) {
		t.Fatal("应保留尾 100 字符")
	}
	if !strings.Contains(got, "truncated") {
		t.Fatalf("应有截断标记：%q", got)
	}
	// 中间部分应该被省略
	if strings.Contains(got, strings.Repeat("M", 100)) {
		t.Fatal("中间内容应被省略")
	}
}

func TestTruncateTextRecallHint(t *testing.T) {
	text := strings.Repeat("x", 1000)
	got := TruncateText(text, 100, 40, 40, "ref-123")
	if !strings.Contains(got, "read_tool_result") {
		t.Fatalf("应给出召回提示：%q", got)
	}
	if !strings.Contains(got, "ref-123") {
		t.Fatalf("提示应含引用 id：%q", got)
	}

	// 无引用时不带提示
	got = TruncateText(text, 100, 40, 40, "")
	if strings.Contains(got, "read_tool_result") {
		t.Fatalf("无引用不该有提示：%q", got)
	}
}

// 中文截断不能切碎字符。
func TestTruncateTextRuneSafe(t *testing.T) {
	text := strings.Repeat("中", 1000)
	got := TruncateText(text, 100, 40, 40, "")

	if !utf8.ValidString(got) {
		t.Fatal("截断后必须是合法 UTF-8")
	}
	// 头尾各 40 个中文字
	if !strings.HasPrefix(got, strings.Repeat("中", 40)) {
		t.Fatal("头部应保留 40 个字符")
	}
}

// ---------- 序列化 ----------

func TestSerializeForRecall(t *testing.T) {
	message := map[string]any{
		"role":    "assistant",
		"content": "hello",
		"id":      "msg-1",
	}
	got := SerializeForRecall(message)
	if !strings.Contains(got, "## assistant") {
		t.Fatalf("应含角色标题：%q", got)
	}
	if !strings.Contains(got, "ref=msg-1") {
		t.Fatalf("应含引用 id：%q", got)
	}
	if !strings.Contains(got, "hello") {
		t.Fatalf("应含内容：%q", got)
	}
}

func TestSerializeForRecallToolCalls(t *testing.T) {
	message := map[string]any{
		"role":       "assistant",
		"tool_calls": []any{map[string]any{"name": "search"}},
	}
	got := SerializeForRecall(message)
	if !strings.Contains(got, "[tool_calls]") {
		t.Fatalf("应含工具调用：%q", got)
	}
	if !strings.Contains(got, "search") {
		t.Fatalf("应含工具名：%q", got)
	}
}

func TestSerializeForRecallNoContent(t *testing.T) {
	got := SerializeForRecall(map[string]any{"role": "user"})
	if got != "## user" {
		t.Fatalf("无内容时只输出标题：%q", got)
	}
	// 缺 role 时用 unknown
	got = SerializeForRecall(map[string]any{})
	if got != "## unknown" {
		t.Fatalf("缺角色应用 unknown：%q", got)
	}
}

// ---------- 辅助 ----------

func TestIsValidPrefixDigest(t *testing.T) {
	valid := strings.Repeat("a", 64)
	if !IsValidPrefixDigest(valid) {
		t.Fatal("64 位小写十六进制应合法")
	}

	invalid := []string{
		strings.Repeat("a", 63), // 太短
		strings.Repeat("a", 65), // 太长
		strings.Repeat("A", 64), // 大写
		strings.Repeat("g", 64), // 非十六进制
		"",
	}
	for _, value := range invalid {
		if IsValidPrefixDigest(value) {
			t.Errorf("%q 不该合法", value)
		}
	}
}

func TestTruncateToolResult(t *testing.T) {
	result := map[string]any{"output": strings.Repeat("x", 10000)}
	got := TruncateToolResult(result, 500, 100, 100, "ref-1")
	if !strings.Contains(got, "truncated") {
		t.Fatalf("应被截断：%q", got[:100])
	}
}

func TestExcerptOf(t *testing.T) {
	if got := ExcerptOf("short", 10); got != "short" {
		t.Fatalf("不超限应原样返回：%q", got)
	}
	if got := ExcerptOf("0123456789", 5); got != "01234…" {
		t.Fatalf("应截断并加省略号：%q", got)
	}
	// 中文按 rune 截
	if got := ExcerptOf("一二三四五", 3); got != "一二三…" {
		t.Fatalf("应保留 3 个字符：%q", got)
	}
	if got := ExcerptOf("anything", 0); got != "" {
		t.Fatalf("上限 0 应返回空：%q", got)
	}
}

func TestJoinNonEmpty(t *testing.T) {
	if got := JoinNonEmpty(", ", "a", "", "b", "  ", "c"); got != "a, b, c" {
		t.Fatalf("应跳过空片段：%q", got)
	}
	if got := JoinNonEmpty(", ", "", "  "); got != "" {
		t.Fatalf("全空应返回空：%q", got)
	}
}
