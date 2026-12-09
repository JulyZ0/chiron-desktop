package tools

import (
	"errors"
	"strings"
	"testing"
)

func TestPMConstants(t *testing.T) {
	if PMDefaultModel != "gpt-4o-mini" {
		t.Fatalf("默认模型不对：%q", PMDefaultModel)
	}
	if PMMaxTokens != 2048 {
		t.Fatalf("输出上限应为 2048，实际 %d", PMMaxTokens)
	}

	// 四个工具名
	names := []string{ToolPRDGenerate, ToolTechDesign, ToolTaskDecompose, ToolRequirementValidate}
	for _, name := range names {
		if name == "" {
			t.Error("工具名不该为空")
		}
	}

	// **降级前缀**
	if !strings.Contains(PMUnavailablePrefix, "unavailable") {
		t.Fatalf("前缀不对：%q", PMUnavailablePrefix)
	}
	if !strings.Contains(PMErrorPrefix, "error") {
		t.Fatalf("前缀不对：%q", PMErrorPrefix)
	}
}

// 四个系统提示都应包含关键结构。
func TestPMSystemPrompts(t *testing.T) {
	// PRD 的六个章节
	for _, section := range []string{"Overview", "Goals", "User Stories",
		"Functional Requirements", "Non-Functional", "Success Metrics"} {
		if !strings.Contains(PRDSystemPrompt, section) {
			t.Errorf("PRD 提示应含 %q", section)
		}
	}

	// 技术设计的七个章节
	for _, section := range []string{"Architecture", "Technology Stack", "API Design",
		"Data Model", "Module Breakdown", "Security", "Deployment"} {
		if !strings.Contains(TechDesignSystemPrompt, section) {
			t.Errorf("技术设计提示应含 %q", section)
		}
	}

	// 任务拆解的字段
	for _, field := range []string{"Task ID", "Priority", "Dependencies", "Acceptance Criteria"} {
		if !strings.Contains(TaskDecomposeSystemPrompt, field) {
			t.Errorf("拆解提示应含 %q", field)
		}
	}

	// 需求校验的三档结论
	for _, verdict := range []string{"PASS", "CONDITIONAL", "FAIL"} {
		if !strings.Contains(RequirementValidateSystemPrompt, verdict) {
			t.Errorf("校验提示应含 %q", verdict)
		}
	}
}

// ---------- LLM 调用与降级 ----------

// stubPMGateway 是测试用的网关。
type stubPMGateway struct {
	content       string
	finishReason  string
	err           error
	calls         int
	lastModel     string
	lastMaxTokens int
}

func (g *stubPMGateway) Chat(messages []map[string]string, model string, maxTokens int) (string, string, error) {
	g.calls++
	g.lastModel = model
	g.lastMaxTokens = maxTokens
	return g.content, g.finishReason, g.err
}

func TestCallPMLLMSuccess(t *testing.T) {
	gateway := &stubPMGateway{content: "生成的文档", finishReason: "stop"}
	provider := func() PMGateway { return gateway }

	got := CallPMLLM(provider, "系统", "用户", "")

	if got != "生成的文档" {
		t.Fatalf("应返回内容：%q", got)
	}
	if gateway.lastModel != PMDefaultModel {
		t.Fatalf("应用默认模型：%q", gateway.lastModel)
	}
	if gateway.lastMaxTokens != PMMaxTokens {
		t.Fatalf("应用输出上限：%d", gateway.lastMaxTokens)
	}
}

// **网关未绑定 → 返回用户提示原文**。
func TestCallPMLLMNilProvider(t *testing.T) {
	got := CallPMLLM(nil, "系统", "用户提示", "")

	if !strings.HasPrefix(got, PMUnavailablePrefix) {
		t.Fatalf("应带 unavailable 前缀：%q", got)
	}
	// **原文要保留**
	if !strings.Contains(got, "用户提示") {
		t.Fatalf("应含用户提示：%q", got)
	}
}

// provider 返回 nil 也一样。
func TestCallPMLLMNilGateway(t *testing.T) {
	provider := func() PMGateway { return nil }

	got := CallPMLLM(provider, "系统", "提示", "")

	if !strings.HasPrefix(got, PMUnavailablePrefix) {
		t.Fatalf("应带前缀：%q", got)
	}
}

// 调用出错 → error 前缀 + 原文。
func TestCallPMLLMError(t *testing.T) {
	gateway := &stubPMGateway{err: errors.New("超时")}
	provider := func() PMGateway { return gateway }

	got := CallPMLLM(provider, "系统", "用户提示", "")

	if !strings.HasPrefix(got, PMErrorPrefix) {
		t.Fatalf("应带 error 前缀：%q", got)
	}
	if !strings.Contains(got, "用户提示") {
		t.Fatalf("应含原文：%q", got)
	}
}

// finish_reason 是 error 也算失败。
func TestCallPMLLMFinishReasonError(t *testing.T) {
	gateway := &stubPMGateway{content: "半截", finishReason: "error"}
	provider := func() PMGateway { return gateway }

	got := CallPMLLM(provider, "系统", "提示", "")

	if !strings.HasPrefix(got, PMErrorPrefix) {
		t.Fatalf("应带 error 前缀：%q", got)
	}
	// 不该返回半截内容
	if strings.Contains(got, "半截") {
		t.Fatalf("不该含半截内容：%q", got)
	}
}

// 空内容也算失败。
func TestCallPMLLMEmptyContent(t *testing.T) {
	gateway := &stubPMGateway{content: "", finishReason: "stop"}
	provider := func() PMGateway { return gateway }

	got := CallPMLLM(provider, "系统", "提示", "")

	if !strings.HasPrefix(got, PMErrorPrefix) {
		t.Fatalf("空内容应是 error：%q", got)
	}
}

// 自定义模型会覆盖默认。
func TestCallPMLLMCustomModel(t *testing.T) {
	gateway := &stubPMGateway{content: "x", finishReason: "stop"}
	provider := func() PMGateway { return gateway }

	CallPMLLM(provider, "系统", "提示", "gpt-4o")

	if gateway.lastModel != "gpt-4o" {
		t.Fatalf("应用自定义模型：%q", gateway.lastModel)
	}
}

// ---------- 四个工具 ----------

func TestGeneratePRD(t *testing.T) {
	gateway := &stubPMGateway{content: "# PRD\n内容", finishReason: "stop"}
	provider := func() PMGateway { return gateway }

	result := GeneratePRD("一个待办应用", "面向个人用户", provider)

	if result.ErrMsg != "" {
		t.Fatalf("不该有错误：%q", result.ErrMsg)
	}
	// **output 与 prd 都有**
	if result.Output == "" {
		t.Fatal("应有 output")
	}
	if result.PRD == "" {
		t.Fatal("应有 prd")
	}
	if result.Output != result.PRD {
		t.Fatal("两者应相同")
	}

	dict := result.Dict()
	if dict["prd"] == nil {
		t.Fatalf("字典应含 prd：%v", dict)
	}
}

// description 必需。
func TestGeneratePRDMissingDescription(t *testing.T) {
	provider := func() PMGateway { return &stubPMGateway{} }

	for _, desc := range []string{"", "   "} {
		result := GeneratePRD(desc, "", provider)
		if result.ErrMsg == "" {
			t.Errorf("%q 应报错", desc)
		}
		if !strings.Contains(result.ErrMsg, "required") {
			t.Errorf("应说明必需：%q", result.ErrMsg)
		}
	}
}

// context 可选。
func TestGeneratePRDWithContext(t *testing.T) {
	var captured []map[string]string
	gateway := &captureGateway{capture: &captured}
	provider := func() PMGateway { return gateway }

	GeneratePRD("产品", "上下文内容", provider)

	if len(captured) != 2 {
		t.Fatalf("应有 2 条消息：%d", len(captured))
	}
	if !strings.Contains(captured[1]["content"], "上下文内容") {
		t.Fatalf("应含 context：%q", captured[1]["content"])
	}
}

// captureGateway 捕获消息内容。
type captureGateway struct {
	capture *[]map[string]string
}

func (g *captureGateway) Chat(messages []map[string]string, model string, maxTokens int) (string, string, error) {
	*g.capture = messages
	return "ok", "stop", nil
}

func TestGenerateTechDesign(t *testing.T) {
	provider := func() PMGateway { return &stubPMGateway{content: "# 设计", finishReason: "stop"} }

	result := GenerateTechDesign("# PRD 内容", provider)

	if result.ErrMsg != "" {
		t.Fatalf("不该有错误：%q", result.ErrMsg)
	}
	if result.Output == "" {
		t.Fatal("应有 output")
	}
	// 技术设计不返回 prd 键
	if result.PRD != "" {
		t.Fatalf("不该有 prd：%q", result.PRD)
	}
}

func TestGenerateTechDesignMissing(t *testing.T) {
	provider := func() PMGateway { return &stubPMGateway{} }

	result := GenerateTechDesign("", provider)
	if result.ErrMsg == "" {
		t.Fatal("应报错")
	}
	if !strings.Contains(result.ErrMsg, "prd content") {
		t.Fatalf("应说明：%q", result.ErrMsg)
	}
}

func TestDecomposeTasks(t *testing.T) {
	provider := func() PMGateway { return &stubPMGateway{content: "- 任务 1", finishReason: "stop"} }

	result := DecomposeTasks("# PRD", provider)

	if result.ErrMsg != "" {
		t.Fatalf("不该有错误：%q", result.ErrMsg)
	}
	if result.Output == "" {
		t.Fatal("应有 output")
	}
}

func TestDecomposeTasksMissing(t *testing.T) {
	provider := func() PMGateway { return &stubPMGateway{} }

	if result := DecomposeTasks("  ", provider); result.ErrMsg == "" {
		t.Fatal("应报错")
	}
}

func TestValidateRequirements(t *testing.T) {
	provider := func() PMGateway { return &stubPMGateway{content: "PASS", finishReason: "stop"} }

	result := ValidateRequirements("需求列表", provider)

	if result.ErrMsg != "" {
		t.Fatalf("不该有错误：%q", result.ErrMsg)
	}
	if result.Output != "PASS" {
		t.Fatalf("应返回结论：%q", result.Output)
	}
}

func TestValidateRequirementsMissing(t *testing.T) {
	provider := func() PMGateway { return &stubPMGateway{} }

	result := ValidateRequirements("", provider)
	if result.ErrMsg == "" {
		t.Fatal("应报错")
	}
	if !strings.Contains(result.ErrMsg, "requirements content") {
		t.Fatalf("应说明：%q", result.ErrMsg)
	}
}

func TestPMResultDict(t *testing.T) {
	// 成功
	result := PMResult{Output: "内容"}
	dict := result.Dict()
	if dict["output"] != "内容" {
		t.Fatalf("output 不对：%v", dict)
	}
	// 没有 prd 时不该有该键
	if _, exists := dict["prd"]; exists {
		t.Fatalf("不该有 prd：%v", dict)
	}

	// 失败时只输出 error
	failed := PMResult{ErrMsg: "出错了"}
	failedDict := failed.Dict()
	if failedDict["error"] != "出错了" {
		t.Fatalf("error 不对：%v", failedDict)
	}
	if len(failedDict) != 1 {
		t.Fatalf("失败时只该有 error：%v", failedDict)
	}
}

// ---------- 归档常量 ----------

func TestArchiveConstants(t *testing.T) {
	if ArchiveDefaultLimit != 8000 {
		t.Fatalf("默认限制应为 8000，实际 %d", ArchiveDefaultLimit)
	}
	// **64KB，比 read_tool_result 的 32KB 大**
	if ArchiveMaxLimit != 65536 {
		t.Fatalf("上限应为 65536，实际 %d", ArchiveMaxLimit)
	}
	if ArchiveMaxLimit <= MaxToolResultLimit {
		t.Fatalf("归档上限应大于工具结果上限：%d vs %d",
			ArchiveMaxLimit, MaxToolResultLimit)
	}
}

func TestClampArchiveSpan(t *testing.T) {
	if got := ClampArchiveSpan(0); got != ArchiveDefaultLimit {
		t.Fatalf("0 应用默认：%d", got)
	}
	if got := ClampArchiveSpan(-5); got != ArchiveDefaultLimit {
		t.Fatalf("负数应用默认：%d", got)
	}
	if got := ClampArchiveSpan(1000); got != 1000 {
		t.Fatalf("应保留：%d", got)
	}
	if got := ClampArchiveSpan(100000); got != ArchiveMaxLimit {
		t.Fatalf("应夹到 %d：%d", ArchiveMaxLimit, got)
	}
}

// **note 给出具体的下一个 offset 数值**。
func TestArchiveNote(t *testing.T) {
	note := ArchiveNote(8000)

	if !strings.Contains(note, "offset") {
		t.Fatalf("应提到 offset：%q", note)
	}
	if !strings.Contains(note, "8000") {
		t.Fatalf("应含具体数值：%q", note)
	}
}

func TestArchiveMissingMessage(t *testing.T) {
	msg := ArchiveMissingMessage("msg-123")

	if !strings.Contains(msg, "msg-123") {
		t.Fatalf("应含 ref：%q", msg)
	}
	if !strings.Contains(msg, "not found") {
		t.Fatalf("应说明找不到：%q", msg)
	}
}

// ---------- 归档读取 ----------

func TestBuildArchiveRead(t *testing.T) {
	result := BuildArchiveRead("msg-1", 0, 8000, "前 8000 字", 20000)

	// "前 8000 字" 是 8 个 rune（前/空/8/0/0/0/空/字）
	if result.Returned != 8 {
		t.Fatalf("应是 8 个字符：%d", result.Returned)
	}
	if !result.HasMore {
		t.Fatal("应还有内容")
	}

	dict := result.Dict()
	if dict["has_more"] != true {
		t.Fatalf("has_more 不对：%v", dict)
	}
	if dict["total_chars"] != 20000 {
		t.Fatalf("total 不对：%v", dict)
	}
}

// **Returned 与 HasMore 口径一致**。
func TestBuildArchiveReadConsistency(t *testing.T) {
	// 中文：7 个字符 21 字节
	chunk := "一二三四五六七"

	result := BuildArchiveRead("msg-1", 0, 100, chunk, 7)

	if result.Returned != 7 {
		t.Fatalf("应按 rune 计：%d", result.Returned)
	}
	// 恰好读完
	if result.HasMore {
		t.Fatal("读完了不该有更多")
	}
}

func TestBuildArchiveReadAtEnd(t *testing.T) {
	// "后 5 字" 是 5 个 rune，5 + 5 = 10 恰好到尾。
	result := BuildArchiveRead("msg-1", 5, 100, "后 5 字", 10)

	if result.HasMore {
		t.Fatal("恰好到尾不该有更多")
	}

	// 恰好到末尾
	result = BuildArchiveRead("msg-1", 5, 100, "五六七八九十", 10)
	if result.HasMore {
		t.Fatal("到末尾不该有更多")
	}
}

func TestBuildArchiveMissing(t *testing.T) {
	result := BuildArchiveMissing("msg-9")

	if result.ErrMsg == "" {
		t.Fatal("应有错误")
	}
	if !strings.Contains(result.ErrMsg, "msg-9") {
		t.Fatalf("应含 ref：%q", result.ErrMsg)
	}

	// 字典只输出 error
	dict := result.Dict()
	if len(dict) != 1 {
		t.Fatalf("只该有 error：%v", dict)
	}
}

func TestDescribeArchiveRead(t *testing.T) {
	// 成功
	desc := DescribeArchiveRead(BuildArchiveRead("msg-1", 0, 100, "内容", 10))
	if !strings.Contains(desc, "msg-1") {
		t.Fatalf("应含 ref：%q", desc)
	}

	// 失败
	desc = DescribeArchiveRead(BuildArchiveMissing("msg-9"))
	if !strings.Contains(desc, "error") {
		t.Fatalf("应说明错误：%q", desc)
	}
}

func TestItoa(t *testing.T) {
	cases := map[int]string{
		0: "0", 1: "1", 42: "42", 8000: "8000", -5: "-5",
	}
	for value, want := range cases {
		if got := itoa(value); got != want {
			t.Errorf("itoa(%d) = %q，期望 %q", value, got, want)
		}
	}
}

// ---------- 端到端 ----------

// 产品文档生成的完整链路：PRD → 技术设计 → 任务拆解。
func TestPMEndToEnd(t *testing.T) {
	gateway := &stubPMGateway{content: "# 生成的文档", finishReason: "stop"}
	provider := func() PMGateway { return gateway }

	// 1. 生成 PRD
	prd := GeneratePRD("一个待办应用", "", provider)
	if prd.ErrMsg != "" {
		t.Fatalf("PRD 失败：%q", prd.ErrMsg)
	}

	// 2. 用 PRD 生成技术设计
	design := GenerateTechDesign(prd.PRD, provider)
	if design.ErrMsg != "" {
		t.Fatalf("设计失败：%q", design.ErrMsg)
	}

	// 3. 用 PRD 拆解任务
	tasks := DecomposeTasks(prd.PRD, provider)
	if tasks.ErrMsg != "" {
		t.Fatalf("拆解失败：%q", tasks.ErrMsg)
	}

	// 4. 校验原始需求
	validation := ValidateRequirements("需求 A、需求 B", provider)
	if validation.ErrMsg != "" {
		t.Fatalf("校验失败：%q", validation.ErrMsg)
	}

	// 四次调用
	if gateway.calls != 4 {
		t.Fatalf("应调用 4 次：%d", gateway.calls)
	}
}

// 无网关时的降级链路。
func TestPMDegradedEndToEnd(t *testing.T) {
	// 没有网关
	prd := GeneratePRD("产品描述", "", nil)

	if prd.ErrMsg != "" {
		t.Fatalf("不该是参数错误：%q", prd.ErrMsg)
	}
	// **带 unavailable 前缀**
	if !strings.HasPrefix(prd.Output, PMUnavailablePrefix) {
		t.Fatalf("应降级：%q", prd.Output)
	}
	// **原文保留**
	if !strings.Contains(prd.Output, "产品描述") {
		t.Fatalf("应保留原文：%q", prd.Output)
	}
}

// 归档分批读取。
func TestArchiveEndToEnd(t *testing.T) {
	// 20000 字符的全文
	total := 20000

	// 1. 读第一段
	offset, span := 0, ArchiveDefaultLimit
	chunk1 := strings.Repeat("A", span)
	first := BuildArchiveRead("msg-1", offset, span, chunk1, total)

	if !first.HasMore {
		t.Fatal("应还有内容")
	}

	// 2. 用 note 里的下一个 offset 继续
	nextOffset := first.Offset + first.Returned
	note := ArchiveNote(nextOffset)
	if !strings.Contains(note, itoa(nextOffset)) {
		t.Fatalf("note 应给出下一个 offset：%q", note)
	}

	// 3. 读第二段
	chunk2 := strings.Repeat("B", ArchiveDefaultLimit)
	second := BuildArchiveRead("msg-1", nextOffset, ArchiveDefaultLimit, chunk2, total)

	if second.Offset != 8000 {
		t.Fatalf("第二段 offset 不对：%d", second.Offset)
	}

	// 4. 读到末尾
	lastOffset := total - 100
	chunkLast := strings.Repeat("C", 100)
	last := BuildArchiveRead("msg-1", lastOffset, ArchiveMaxLimit, chunkLast, total)

	if last.HasMore {
		t.Fatal("末尾不该有更多")
	}
}
