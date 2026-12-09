package context

import (
	"errors"
	"strconv"
	"strings"
	"testing"
)

func TestCondenseConstants(t *testing.T) {
	if MinCompressibleMessages != 3 {
		t.Fatalf("下限不对：%d", MinCompressibleMessages)
	}
	if DefaultKeepTail != 4 {
		t.Fatalf("缺省保留数不对：%d", DefaultKeepTail)
	}
	if SummaryMaxChars != 4000 {
		t.Fatalf("摘要上限不对：%d", SummaryMaxChars)
	}
	// **提示词上限远大于摘要上限**
	if PromptMaxChars <= SummaryMaxChars {
		t.Fatal("提示词上限应大于摘要上限")
	}
	if CondenseLLMMaxTokens != 1500 {
		t.Fatalf("token 上限不对：%d", CondenseLLMMaxTokens)
	}
}

// **提示词的四段结构与三条规则**。
func TestBranchSummaryPrompt(t *testing.T) {
	prompt := BranchSummaryPrompt

	// **四段固定标题**
	for _, section := range []string{"## 目标", "## 已完成", "## 关键事实", "## 待办"} {
		if !strings.Contains(prompt, section) {
			t.Errorf("应含 %q", section)
		}
	}

	// **逐字保留标识符**
	if !strings.Contains(prompt, "逐字保留") {
		t.Fatal("应要求逐字保留")
	}
	for _, item := range []string{"文件路径", "函数/类名", "错误码", "配置项"} {
		if !strings.Contains(prompt, item) {
			t.Errorf("应列出 %q", item)
		}
	}

	// **可丢弃项**
	if !strings.Contains(prompt, "可以丢弃") {
		t.Fatal("应说明可丢弃项")
	}
	if !strings.Contains(prompt, "寒暄") {
		t.Fatal("应提到寒暄")
	}

	// **禁止解释**
	if !strings.Contains(prompt, "不要解释你在做什么") {
		t.Fatal("应禁止解释")
	}
}

// **后续走向必须单独一段**。
func TestFuturePromptSuffix(t *testing.T) {
	suffix := FuturePromptSuffix

	if !strings.Contains(suffix, "## 后续走向") {
		t.Fatal("应指定单独段落")
	}
	if !strings.Contains(suffix, "不要把它混进上面四段") {
		t.Fatal("应禁止混入")
	}
	if !strings.Contains(suffix, "<后续>") {
		t.Fatal("应提到包裹标记")
	}
	// **80 字上限**
	if !strings.Contains(suffix, "80") {
		t.Fatal("应有长度上限")
	}
}

// ---------- 头尾切分 ----------

// **三支**。
func TestSplitHeadTail(t *testing.T) {
	messages := makeMessages(10)

	// 1. **keepTail <= 0 → 全部是头**
	for _, keepTail := range []int{0, -1, -100} {
		head, tail := SplitHeadTail(messages, keepTail)
		if len(head) != 10 {
			t.Errorf("keepTail=%d 应全在头：%d", keepTail, len(head))
		}
		if len(tail) != 0 {
			t.Errorf("keepTail=%d 尾应是空：%d", keepTail, len(tail))
		}
	}

	// 2. **keepTail >= len → 全部是尾**
	for _, keepTail := range []int{10, 11, 100} {
		head, tail := SplitHeadTail(messages, keepTail)
		if len(head) != 0 {
			t.Errorf("keepTail=%d 头应是空：%d", keepTail, len(head))
		}
		if len(tail) != 10 {
			t.Errorf("keepTail=%d 尾应是全部：%d", keepTail, len(tail))
		}
	}

	// 3. 正常切分
	head, tail := SplitHeadTail(messages, 4)
	if len(head) != 6 {
		t.Fatalf("头应是 6：%d", len(head))
	}
	if len(tail) != 4 {
		t.Fatalf("尾应是 4：%d", len(tail))
	}
	// **顺序保持**
	if head[0].Content != "msg-0" {
		t.Fatalf("头首不对：%q", head[0].Content)
	}
	if tail[0].Content != "msg-6" {
		t.Fatalf("尾首不对：%q", tail[0].Content)
	}
	if tail[3].Content != "msg-9" {
		t.Fatalf("尾末不对：%q", tail[3].Content)
	}
}

// nil 消息。
func TestSplitHeadTailNil(t *testing.T) {
	head, tail := SplitHeadTail(nil, 4)

	if len(head) != 0 || len(tail) != 0 {
		t.Fatalf("都应是空：%d %d", len(head), len(tail))
	}
	// **不该是 nil**（避免调用方 nil 解引用）
	if head == nil {
		t.Fatal("应是空切片不是 nil")
	}
}

// helper：造 n 条消息。
func makeMessages(count int) []CondenseMessage {
	out := make([]CondenseMessage, count)
	for index := 0; index < count; index++ {
		out[index] = CondenseMessage{
			Role:    "user",
			Content: "msg-" + itoa(index),
		}
	}
	return out
}

// itoa 是 strconv.Itoa 的别名。
//
// **不手写**——这是同一类错误的第五次（前四次是
// sortStrings / itoaHook / sortStringsInPlace / isPositiveInfinity）。
func itoa(value int) string {
	return strconv.Itoa(value)
}

// ---------- 渲染 ----------

// **三步**。
func TestRenderCondenseMessages(t *testing.T) {
	messages := []CondenseMessage{
		{Role: "user", Content: "hello"},
		{Role: "assistant", Content: "  hi there  "},
	}

	text := RenderCondenseMessages(messages, 1000)

	// **格式是 `[role] content`**
	if !strings.Contains(text, "[user] hello") {
		t.Fatalf("格式不对：%q", text)
	}
	// **content 被 strip**
	if !strings.Contains(text, "[assistant] hi there") {
		t.Fatalf("应 strip：%q", text)
	}
	// **按行连接**
	if strings.Count(text, "\n") != 1 {
		t.Fatalf("应是两行：%q", text)
	}
}

// **空内容跳过**。
func TestRenderCondenseMessagesSkipEmpty(t *testing.T) {
	messages := []CondenseMessage{
		{Role: "user", Content: "keep"},
		{Role: "user", Content: ""},
		{Role: "user", Content: "   "},
		{Role: "user", Content: "\n\t"},
		{Role: "user", Content: "keep2"},
	}

	text := RenderCondenseMessages(messages, 1000)

	// **只保留两条**
	if strings.Count(text, "\n") != 1 {
		t.Fatalf("应只有两行：%q", text)
	}
	if !strings.Contains(text, "keep") || !strings.Contains(text, "keep2") {
		t.Fatalf("应含两条：%q", text)
	}
}

// **超限时保留头尾**。
func TestRenderCondenseMessagesTruncate(t *testing.T) {
	// 一条很长的消息
	long := strings.Repeat("x", 1000)
	messages := []CondenseMessage{{Role: "user", Content: long}}

	text := RenderCondenseMessages(messages, 100)

	// **有省略标记**
	if !strings.Contains(text, "中段省略") {
		t.Fatalf("应有省略标记：%q", text)
	}
	// **头尾都在**
	parts := strings.Split(text, "中段省略")
	if len(parts) != 2 {
		t.Fatalf("应有两段：%d", len(parts))
	}
	// **各占一半左右**
	if len(parts[0]) < 40 || len(parts[1]) < 40 {
		t.Fatalf("头尾各应约一半：%d / %d", len(parts[0]), len(parts[1]))
	}
}

// **不切断中文字符**。
func TestRenderCondenseMessagesCJK(t *testing.T) {
	long := strings.Repeat("中文", 500) // 1000 字符，3000 字节
	messages := []CondenseMessage{{Role: "user", Content: long}}

	text := RenderCondenseMessages(messages, 100)

	// **结果是合法 UTF-8**
	if !isValidUTF8(text) {
		t.Fatal("应合法 UTF-8")
	}
	if !strings.Contains(text, "中段省略") {
		t.Fatal("应有标记")
	}
}

// 空消息列表。
func TestRenderCondenseMessagesEmpty(t *testing.T) {
	text := RenderCondenseMessages(nil, 1000)

	if text != "" {
		t.Fatalf("应是空：%q", text)
	}
}

// **role 缺省 user**。
func TestRenderCondenseMessagesDefaultRole(t *testing.T) {
	text := RenderCondenseMessages([]CondenseMessage{{Content: "x"}}, 1000)

	if !strings.HasPrefix(text, "[user]") {
		t.Fatalf("应缺省 user：%q", text)
	}
}

// ---------- 提取式摘要 ----------

// **三步**。
func TestExtractiveSummary(t *testing.T) {
	messages := []CondenseMessage{
		{Role: "user", Content: "First line\nsecond line\nthird"},
		{Role: "assistant", Content: "Only one line"},
	}

	summary := ExtractiveSummary(messages, 10000)

	// **含固定标题**
	if !strings.Contains(summary, "提取式降级摘要") {
		t.Fatalf("应有标题：%q", summary)
	}
	if !strings.Contains(summary, "模型不可用") {
		t.Fatal("应说明原因")
	}
	// **只取首行**
	if !strings.Contains(summary, "First line") {
		t.Fatalf("应含首行：%q", summary)
	}
	if strings.Contains(summary, "second line") {
		t.Fatalf("不该含第二行：%q", summary)
	}
	// **格式**
	if !strings.Contains(summary, "- [user] First line") {
		t.Fatalf("格式不对：%q", summary)
	}
}

// **先取首行再截 200**。
func TestExtractiveSummaryFirstLineThenTruncate(t *testing.T) {
	// 首行只有 5 字符，第二行很长
	messages := []CondenseMessage{
		{Content: "short\n" + strings.Repeat("y", 500)},
	}

	summary := ExtractiveSummary(messages, 10000)

	// **含完整首行**
	if !strings.Contains(summary, "short") {
		t.Fatalf("应含首行：%q", summary)
	}
	// **不含第二行**
	if strings.Contains(summary, "yyy") {
		t.Fatalf("不该含第二行：%q", summary)
	}
}

// **首行超 200 字符被截**。
func TestExtractiveSummaryLongFirstLine(t *testing.T) {
	messages := []CondenseMessage{{Content: strings.Repeat("z", 500)}}

	summary := ExtractiveSummary(messages, 10000)

	// **200 个 z**
	if strings.Count(summary, "z") != 200 {
		t.Fatalf("应截到 200：%d", strings.Count(summary, "z"))
	}
}

// **无内容时的占位**。
func TestExtractiveSummaryEmpty(t *testing.T) {
	for _, messages := range [][]CondenseMessage{
		nil,
		{{Content: ""}},
		{{Content: "   "}},
	} {
		summary := ExtractiveSummary(messages, 10000)
		if !strings.Contains(summary, "无可提取内容") {
			t.Errorf("应有占位：%q", summary)
		}
	}
}

// **总长度上限**。
func TestExtractiveSummaryMaxChars(t *testing.T) {
	messages := makeMessages(100)

	summary := ExtractiveSummary(messages, 100)

	if len([]rune(summary)) > 100 {
		t.Fatalf("应截到 100：%d", len([]rune(summary)))
	}
}

// ---------- 用量 ----------

func TestCondenseUsageDict(t *testing.T) {
	usage := CondenseUsage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}
	dict := usage.Dict()

	if len(dict) != 3 {
		t.Fatalf("应有 3 个字段：%d", len(dict))
	}
	if dict["total_tokens"] != 15 {
		t.Fatalf("总数不对：%v", dict["total_tokens"])
	}

	// **零值字段不出现**
	empty := CondenseUsage{}.Dict()
	if len(empty) != 0 {
		t.Fatalf("应是空：%v", empty)
	}
}

// ---------- 压缩编排 ----------

// **五步**。
func TestCondenseMessagesTooSmall(t *testing.T) {
	// **头只有 2 条**（10 条消息，保留尾巴 8 条）
	messages := makeMessages(10)

	result := CondenseMessages(CondenseRequest{
		Messages: messages,
		KeepTail: 8,
	}, nil)

	// **不压缩**
	if result.Condensed {
		t.Fatal("不该压缩")
	}
	if result.Reason != "compressible_too_small" {
		t.Fatalf("原因不对：%q", result.Reason)
	}
	if result.SourceMessages != 2 {
		t.Fatalf("源消息数不对：%d", result.SourceMessages)
	}
}

// **头恰好 3 条 → 压缩**。
func TestCondenseMessagesExactMinimum(t *testing.T) {
	messages := makeMessages(7)

	result := CondenseMessages(CondenseRequest{
		Messages: messages,
		KeepTail: 4, // 头 = 3 条
	}, nil)

	if !result.Condensed {
		t.Fatalf("应压缩：%q", result.Reason)
	}
	if result.SourceMessages != 3 {
		t.Fatalf("源消息数不对：%d", result.SourceMessages)
	}
}

// **LLM 成功**。
func TestCondenseMessagesWithSummarizer(t *testing.T) {
	messages := makeMessages(10)

	var gotSystem, gotUser string
	summarize := func(system, user string) (string, CondenseUsage, error) {
		gotSystem, gotUser = system, user
		return "## 目标\n做某事", CondenseUsage{PromptTokens: 100, TotalTokens: 150}, nil
	}

	result := CondenseMessages(CondenseRequest{
		Messages: messages,
		KeepTail: 4,
	}, summarize)

	// **用 LLM 的摘要**
	if !strings.Contains(result.Summary, "## 目标") {
		t.Fatalf("应用 LLM 摘要：%q", result.Summary)
	}
	// **不降级**
	if result.Degraded {
		t.Fatal("不该降级")
	}
	if !result.Condensed {
		t.Fatal("应标记已压缩")
	}
	// **提示词正确**
	if gotSystem != BranchSummaryPrompt {
		t.Fatalf("系统提示不对：%q", gotSystem[:40])
	}
	if !strings.Contains(gotUser, "msg-0") {
		t.Fatalf("用户提示应含头内容：%q", gotUser)
	}
	// **不该含尾部内容**
	if strings.Contains(gotUser, "msg-9") {
		t.Fatalf("不该含尾部：%q", gotUser)
	}
	// **用量被记录**
	if result.Usage["total_tokens"] != 150 {
		t.Fatalf("用量不对：%v", result.Usage)
	}
}

// **LLM 失败 → 降级**。
func TestCondenseMessagesLLMFailure(t *testing.T) {
	messages := makeMessages(10)

	summarize := func(system, user string) (string, CondenseUsage, error) {
		return "", CondenseUsage{}, errors.New("provider down")
	}

	result := CondenseMessages(CondenseRequest{
		Messages: messages,
		KeepTail: 4,
	}, summarize)

	// **降级到提取式**
	if !result.Degraded {
		t.Fatal("应降级")
	}
	// **Condensed 仍为 true**（确实需要压缩）
	if !result.Condensed {
		t.Fatal("Condensed 应仍为 true")
	}
	// **摘要是提取式**
	if !strings.Contains(result.Summary, "提取式降级摘要") {
		t.Fatalf("应用提取式：%q", result.Summary)
	}
}

// **LLM 返回空 → 降级**。
func TestCondenseMessagesEmptySummary(t *testing.T) {
	messages := makeMessages(10)

	summarize := func(system, user string) (string, CondenseUsage, error) {
		return "   \n\t  ", CondenseUsage{}, nil
	}

	result := CondenseMessages(CondenseRequest{
		Messages: messages,
		KeepTail: 4,
	}, summarize)

	if !result.Degraded {
		t.Fatal("空摘要应降级")
	}
}

// **无 summarizer → 直接用提取式**。
func TestCondenseMessagesNoSummarizer(t *testing.T) {
	messages := makeMessages(10)

	result := CondenseMessages(CondenseRequest{
		Messages: messages,
		KeepTail: 4,
	}, nil)

	if !result.Degraded {
		t.Fatal("应降级")
	}
	if !result.Condensed {
		t.Fatal("应压缩")
	}
	if !strings.Contains(result.Summary, "提取式") {
		t.Fatalf("应用提取式：%q", result.Summary)
	}
}

// **KeepTail 缺省 4**。
func TestCondenseMessagesDefaultKeepTail(t *testing.T) {
	messages := makeMessages(10)

	result := CondenseMessages(CondenseRequest{
		Messages: messages,
		KeepTail: 0, // 缺省
	}, nil)

	// **头 = 10 - 4 = 6**
	if result.SourceMessages != 6 {
		t.Fatalf("应保留 4 条尾巴：%d", result.SourceMessages)
	}
}

// **后续走向**。
func TestCondenseMessagesWithFuture(t *testing.T) {
	messages := makeMessages(10)
	future := []CondenseMessage{{Role: "user", Content: "later question"}}

	var gotSystem, gotUser string
	summarize := func(system, user string) (string, CondenseUsage, error) {
		gotSystem, gotUser = system, user
		return "## 目标\nx", CondenseUsage{}, nil
	}

	CondenseMessages(CondenseRequest{
		Messages:       messages,
		KeepTail:       4,
		IncludeFuture:  true,
		FutureMessages: future,
	}, summarize)

	// **系统提示追加了后缀**
	if !strings.Contains(gotSystem, "## 后续走向") {
		t.Fatalf("应追加后缀：%q", gotSystem[len(gotSystem)-100:])
	}
	// **用户提示含后续包裹**
	if !strings.Contains(gotUser, "<后续>") {
		t.Fatalf("应含包裹标记：%q", gotUser[len(gotUser)-80:])
	}
	if !strings.Contains(gotUser, "later question") {
		t.Fatalf("应含后续内容：%q", gotUser[len(gotUser)-80:])
	}
}

// **无后续消息时不加后缀**。
func TestCondenseMessagesFutureEmpty(t *testing.T) {
	messages := makeMessages(10)

	var gotSystem string
	summarize := func(system, user string) (string, CondenseUsage, error) {
		gotSystem = system
		return "x", CondenseUsage{}, nil
	}

	CondenseMessages(CondenseRequest{
		Messages:       messages,
		KeepTail:       4,
		IncludeFuture:  true,
		FutureMessages: nil,
	}, summarize)

	if strings.Contains(gotSystem, "后续走向") {
		t.Fatal("无后续消息不该加后缀")
	}
}

// **摘要最终被截到 4000**。
func TestCondenseMessagesSummaryCap(t *testing.T) {
	messages := makeMessages(10)

	summarize := func(system, user string) (string, CondenseUsage, error) {
		return strings.Repeat("s", 10000), CondenseUsage{}, nil
	}

	result := CondenseMessages(CondenseRequest{
		Messages: messages,
		KeepTail: 4,
	}, summarize)

	if len([]rune(result.Summary)) > SummaryMaxChars {
		t.Fatalf("应截到 4000：%d", len([]rune(result.Summary)))
	}
}

// ---------- 描述 ----------

func TestDescribeCondenseResult(t *testing.T) {
	// 未压缩
	desc := DescribeCondenseResult(CondenseResult{Reason: "compressible_too_small"})
	if !strings.Contains(desc, "skipped") {
		t.Fatalf("应说跳过：%q", desc)
	}

	// 降级
	desc = DescribeCondenseResult(CondenseResult{
		Condensed: true, Degraded: true, SourceMessages: 6,
		Summary: "some summary",
	})
	if !strings.Contains(desc, "degraded") {
		t.Fatalf("应说降级：%q", desc)
	}
	// **不含摘要内容**
	if strings.Contains(desc, "some summary") {
		t.Fatalf("不该含内容：%q", desc)
	}

	// 正常
	desc = DescribeCondenseResult(CondenseResult{
		Condensed: true, SourceMessages: 6, Summary: "x",
	})
	if !strings.Contains(desc, "6 message") {
		t.Fatalf("应报消息数：%q", desc)
	}
}

func TestDescribeCondenseSplit(t *testing.T) {
	head, tail := SplitHeadTail(makeMessages(10), 4)
	desc := DescribeCondenseSplit(head, tail)

	if !strings.Contains(desc, "head=6") || !strings.Contains(desc, "tail=4") {
		t.Fatalf("描述不对：%q", desc)
	}
}

func TestSortedCondenseRoles(t *testing.T) {
	roles := SortedCondenseRoles([]CondenseMessage{
		{Role: "user"}, {Role: "assistant"}, {Role: "user"}, {Role: ""},
	})

	// **按角色聚合**（不是逐个列出）
	//
	// 4 条消息：2 个 "user" + 1 个 "assistant" + 1 个空串。
	// 空串归一成 "user"，所以 user 计 3 次。
	want := []string{"assistant=1", "user=3"}
	if len(roles) != len(want) {
		t.Fatalf("数量不对：%v", roles)
	}
	for index := range want {
		if roles[index] != want[index] {
			t.Fatalf("内容不对：%v vs %v", roles, want)
		}
	}
	// **排序稳定**
	for iteration := 0; iteration < 10; iteration++ {
		again := SortedCondenseRoles([]CondenseMessage{
			{Role: "user"}, {Role: "assistant"}, {Role: "user"}, {Role: ""},
		})
		for index := range want {
			if again[index] != roles[index] {
				t.Fatalf("排序不稳定：%v vs %v", roles, again)
			}
		}
	}
}

// ---------- 端到端 ----------

// 一次完整压缩的链。
func TestCondenseEndToEnd(t *testing.T) {
	// **20 条消息的历史**
	messages := make([]CondenseMessage, 20)
	for index := range messages {
		role := "user"
		if index%2 == 1 {
			role = "assistant"
		}
		messages[index] = CondenseMessage{
			Role:    role,
			Content: "turn " + itoa(index),
		}
	}

	// 1. **切分**
	head, tail := SplitHeadTail(messages, DefaultKeepTail)
	if len(head) != 16 || len(tail) != 4 {
		t.Fatalf("切分不对：%d / %d", len(head), len(tail))
	}

	// 2. **渲染头**
	rendered := RenderCondenseMessages(head, PromptMaxChars)
	if !strings.Contains(rendered, "turn 0") {
		t.Fatalf("应含首条：%q", rendered[:50])
	}
	if strings.Contains(rendered, "turn 19") {
		t.Fatal("不该含尾部")
	}

	// 3. **压缩（用假 summarizer）**
	summarize := func(system, user string) (string, CondenseUsage, error) {
		return "## 目标\n完成重构\n\n## 已完成\n迁移了 5 个包",
			CondenseUsage{PromptTokens: 500, CompletionTokens: 100, TotalTokens: 600}, nil
	}
	result := CondenseMessages(CondenseRequest{
		Messages: messages,
		KeepTail: DefaultKeepTail,
	}, summarize)

	// 4. **检查结果**
	if !result.Condensed || result.Degraded {
		t.Fatalf("应是正常压缩：%+v", result)
	}
	if result.SourceMessages != 16 {
		t.Fatalf("源消息数不对：%d", result.SourceMessages)
	}
	if !strings.Contains(result.Summary, "完成重构") {
		t.Fatalf("摘要不对：%q", result.Summary)
	}

	// 5. **Dict 形状**
	dict := result.Dict()
	if len(dict) != 6 {
		t.Fatalf("应有 6 个字段：%d", len(dict))
	}
	if _, ok := dict["usage"].(map[string]any); !ok {
		t.Fatalf("usage 应是对象：%T", dict["usage"])
	}
}

// 降级路径的完整链。
func TestCondenseDegradedEndToEnd(t *testing.T) {
	messages := makeMessages(10)

	// **summarizer 全部失败**
	summarize := func(system, user string) (string, CondenseUsage, error) {
		return "", CondenseUsage{}, errors.New("timeout")
	}

	result := CondenseMessages(CondenseRequest{
		Messages: messages,
		KeepTail: 4,
	}, summarize)

	// 1. **降级但仍是压缩过的**
	if !result.Degraded {
		t.Fatal("应降级")
	}
	if !result.Condensed {
		t.Fatal("仍应是已压缩")
	}

	// 2. **提取式摘要保留了每条的首行**
	for index := 0; index < 6; index++ {
		expected := "msg-" + itoa(index)
		if !strings.Contains(result.Summary, expected) {
			t.Errorf("应含 %q：%q", expected, result.Summary)
		}
	}

	// 3. **不含尾部消息**
	if strings.Contains(result.Summary, "msg-9") {
		t.Fatal("不该含尾部")
	}

	// 4. 描述
	if !strings.Contains(DescribeCondenseResult(result), "degraded") {
		t.Fatal("描述不对")
	}
}
