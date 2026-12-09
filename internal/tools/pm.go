package tools

import (
	"strings"
)

// 产品工具常量。对应 pm.py:10。
const (
	// PMDefaultModel 是产品工具的默认模型。
	//
	// gpt-4o-mini：这类任务是「写结构化文档」，不需要最强的模型，
	// 但需要稳定的格式遵循能力。
	PMDefaultModel = "gpt-4o-mini"
	// PMMaxTokens 是产品工具的输出上限。
	//
	// 2048：PRD 与技术设计都比较长，比通用的 800 大得多。
	PMMaxTokens = 2048
)

// 四个工具名。
const (
	ToolPRDGenerate         = "prd_generate"
	ToolTechDesign          = "tech_design"
	ToolTaskDecompose       = "task_decompose"
	ToolRequirementValidate = "requirement_validate"
)

// 两种降级前缀。对应 _call_llm 的两处 fallback。
//
// **降级时把用户提示原样返回**：比返回空串有用——调用方至少
// 能看到「本该让模型处理什么」，也能据此判断是否要重试。
const (
	// PMUnavailablePrefix 表示网关未绑定。
	PMUnavailablePrefix = "[LLM unavailable]"
	// PMErrorPrefix 表示调用出错。
	PMErrorPrefix = "[LLM error]"
)

// PRDSystemPrompt 是 PRD 生成的系统提示。
const PRDSystemPrompt = "You are a senior product manager. " +
	"Generate a comprehensive Product Requirements Document (PRD) in Markdown.\n\n" +
	"Include these sections:\n" +
	"1. **Overview**\n2. **Goals & Objectives**\n3. **User Stories**\n" +
	"4. **Functional Requirements**\n" +
	"5. **Non-Functional Requirements**\n6. **Success Metrics**\n\n" +
	"Be specific, actionable, and well-structured. Output only the PRD content in Markdown."

// TechDesignSystemPrompt 是技术设计的系统提示。
const TechDesignSystemPrompt = "You are a senior software architect. " +
	"Generate a detailed Technical Design Document in Markdown based on the provided PRD.\n\n" +
	"Include:\n1. **Architecture Overview**\n2. **Technology Stack**\n3. **API Design**\n" +
	"4. **Data Model**\n5. **Module Breakdown**\n6. **Security Considerations**\n" +
	"7. **Deployment Strategy**\n\n" +
	"Output only the technical design in Markdown."

// TaskDecomposeSystemPrompt 是任务拆解的系统提示。
const TaskDecomposeSystemPrompt = "You are a senior engineering manager. " +
	"Decompose the given PRD into a structured set of development tasks.\n\n" +
	"For each task include:\n- Task ID and Title\n- Description\n- Priority\n- Dependencies\n" +
	"- Estimated Effort\n- Acceptance Criteria\n\n" +
	"Group tasks by phase or milestone. Output in Markdown."

// RequirementValidateSystemPrompt 是需求校验的系统提示。
//
// **要求给出 PASS/CONDITIONAL/FAIL 三档结论**：只要一句
// 「有问题」的方案没有可操作性。
const RequirementValidateSystemPrompt = "You are a requirements analyst. " +
	"Validate the given requirements for completeness and consistency.\n\n" +
	"Check for:\n1. Clarity\n2. Completeness\n3. Consistency\n4. Feasibility\n5. Testability\n\n" +
	"For each issue provide Severity / Description / Recommendation. " +
	"Output a Markdown validation report with summary score (PASS/CONDITIONAL/FAIL)."

// PMGateway 是产品工具用的模型接口。
type PMGateway interface {
	Chat(messages []map[string]string, model string, maxTokens int) (string, string, error)
}

// PMGatewayProvider 返回当前绑定的网关（可能为 nil）。
type PMGatewayProvider func() PMGateway

// CallPMLLM 调用一次模型，处理两种降级。
//
// 对应 _call_llm。**两种失败都返回用户提示原文**：
//   - 网关未绑定 → `[LLM unavailable]` + 提示
//   - 调用出错或空内容 → `[LLM error]` + 提示
//
// 为什么不返回空：一个空的 PRD 会让调用方以为任务完成了。
// 带着前缀的原文至少能让它看出「模型没干活」并决定重试。
func CallPMLLM(provider PMGatewayProvider, system, user, model string) string {
	if provider == nil {
		return PMUnavailablePrefix + "\n\n" + user
	}

	gateway := provider()
	if gateway == nil {
		return PMUnavailablePrefix + "\n\n" + user
	}

	if model == "" {
		model = PMDefaultModel
	}

	content, finishReason, err := gateway.Chat([]map[string]string{
		{"role": "system", "content": system},
		{"role": "user", "content": user},
	}, model, PMMaxTokens)

	if err != nil || finishReason == "error" || content == "" {
		return PMErrorPrefix + "\n\n" + user
	}
	return content
}

// PMResult 是产品工具的返回。对应各处 `{"output": ...}`。
type PMResult struct {
	Output string
	// PRD 只有 prd_generate 会额外返回。
	PRD string
	// ErrMsg 表示参数错误。
	ErrMsg string
}

// Dict 转成对外字典。
func (r PMResult) Dict() map[string]any {
	if r.ErrMsg != "" {
		return map[string]any{"error": r.ErrMsg}
	}
	out := map[string]any{"output": r.Output}
	if r.PRD != "" {
		out["prd"] = r.PRD
	}
	return out
}

// GeneratePRD 生成 PRD。
//
// 对应 prd_generate。**description 必需**：没有产品描述
// 就无从生成需求文档。
func GeneratePRD(description, context string, provider PMGatewayProvider) PMResult {
	if strings.TrimSpace(description) == "" {
		return PMResult{ErrMsg: "description is required"}
	}

	user := "Product: " + description
	if context != "" {
		user += "\nContext: " + context
	}

	output := CallPMLLM(provider, PRDSystemPrompt, user, "")
	// **PRD 同时以 output 与 prd 两个键返回**：不同调用方用不同的键
	return PMResult{Output: output, PRD: output}
}

// GenerateTechDesign 生成技术设计。
func GenerateTechDesign(prd string, provider PMGatewayProvider) PMResult {
	if strings.TrimSpace(prd) == "" {
		return PMResult{ErrMsg: "prd content is required"}
	}

	user := "Based on this PRD, generate a technical design:\n\n" + prd
	return PMResult{Output: CallPMLLM(provider, TechDesignSystemPrompt, user, "")}
}

// DecomposeTasks 拆解任务。
func DecomposeTasks(prd string, provider PMGatewayProvider) PMResult {
	if strings.TrimSpace(prd) == "" {
		return PMResult{ErrMsg: "prd content is required"}
	}

	user := "Decompose this PRD into development tasks:\n\n" + prd
	return PMResult{Output: CallPMLLM(provider, TaskDecomposeSystemPrompt, user, "")}
}

// ValidateRequirements 校验需求。
func ValidateRequirements(requirements string, provider PMGatewayProvider) PMResult {
	if strings.TrimSpace(requirements) == "" {
		return PMResult{ErrMsg: "requirements content is required"}
	}

	user := "Validate these requirements:\n\n" + requirements
	return PMResult{Output: CallPMLLM(provider, RequirementValidateSystemPrompt, user, "")}
}

// 归档读取的常量。对应 archive.py:11-12。
const (
	// ArchiveDefaultLimit 是默认返回字符数。
	ArchiveDefaultLimit = 8000
	// ArchiveMaxLimit 是返回字符数上限。
	//
	// **64KB**：比 read_tool_result 的 32KB 大。归档读的是
	// 持久化的消息原文，没有 Redis 的过期压力。
	ArchiveMaxLimit = 64 * 1024
)

// ArchiveNote 构造翻页提示。
//
// 对应 archive 的 note。**给出具体的下一个 offset 数值**：
// 只说「增大 offset」会让调用方自己算，算错就跳过了内容。
func ArchiveNote(nextOffset int) string {
	return "这是原文片段；若还要后面的内容，把 offset 设为 " +
		itoa(nextOffset) + " 继续取。"
}

// ArchiveMissingMessage 是归档找不到的消息。
func ArchiveMissingMessage(ref string) string {
	return "archive not found or not accessible: " + ref
}

// ClampArchiveSpan 把读取长度夹到 1..64KB。
//
// 与 ClampToolResultSpan 同样的语义，但上限不同。
func ClampArchiveSpan(span int) int {
	if span <= 0 {
		return ArchiveDefaultLimit
	}
	if span < 1 {
		return 1
	}
	if span > ArchiveMaxLimit {
		return ArchiveMaxLimit
	}
	return span
}

// ArchiveReadResult 是一次归档读取的结果。
type ArchiveReadResult struct {
	Ref      string
	Offset   int
	Limit    int
	Returned int
	Total    int
	HasMore  bool
	Content  string
	ErrMsg   string
}

// Dict 转成对外字典。
func (r ArchiveReadResult) Dict() map[string]any {
	if r.ErrMsg != "" {
		return map[string]any{"error": r.ErrMsg}
	}
	return map[string]any{
		"ref":            r.Ref,
		"offset":         r.Offset,
		"limit":          r.Limit,
		"returned_chars": r.Returned,
		"total_chars":    r.Total,
		"has_more":       r.HasMore,
		"content":        r.Content,
		"note":           ArchiveNote(r.Offset + r.Returned),
	}
}

// BuildArchiveRead 构造读取结果。
//
// 对应 read_archive 的成功分支。**Returned 用 rune 数**，
// **HasMore 用 rune 比较**：两者口径必须一致，
// 否则会出现「说还有内容但再取是空」。
func BuildArchiveRead(ref string, offset, span int, chunk string, total int) ArchiveReadResult {
	returned := len([]rune(chunk))
	return ArchiveReadResult{
		Ref:      ref,
		Offset:   offset,
		Limit:    span,
		Returned: returned,
		Total:    total,
		HasMore:  offset+returned < total,
		Content:  chunk,
	}
}

// BuildArchiveMissing 构造「找不到」的结果。
func BuildArchiveMissing(ref string) ArchiveReadResult {
	return ArchiveReadResult{ErrMsg: ArchiveMissingMessage(ref)}
}

// itoa 是 strconv.Itoa 的包装（避免测试文件重复导入）。
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := make([]byte, 0, 12)
	for value > 0 {
		digits = append(digits, byte('0'+value%10))
		value /= 10
	}
	if negative {
		digits = append(digits, '-')
	}
	// 反转
	for left, right := 0, len(digits)-1; left < right; left, right = left+1, right-1 {
		digits[left], digits[right] = digits[right], digits[left]
	}
	return string(digits)
}

// DescribeArchiveRead 返回一行描述。
func DescribeArchiveRead(result ArchiveReadResult) string {
	if result.ErrMsg != "" {
		return "archive error: " + result.ErrMsg
	}
	return "read archive ref=" + result.Ref +
		" offset=" + itoa(result.Offset) +
		" returned=" + itoa(result.Returned) +
		"/" + itoa(result.Total)
}

// ExpandPMError 返回产品工具的错误。
func ExpandPMError(message string) PMResult {
	return PMResult{ErrMsg: message}
}
