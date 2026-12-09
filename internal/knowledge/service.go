package knowledge

import (
	"encoding/json"
	"fmt"
	"strings"
)

// 服务层的两个专用错误。对应 KnowledgeBaseDisabledError / KnowledgeAccessDeniedError。
var (
	// ErrKnowledgeDisabled 表示知识库已停用。
	ErrKnowledgeDisabled = fmt.Errorf("%w: 知识库已停用", ErrKnowledge)
	// ErrKnowledgeAccessDenied 表示调用方无权访问。
	ErrKnowledgeAccessDenied = fmt.Errorf("%w: 无权访问该知识库", ErrKnowledge)
)

// AccessDeniedReasonRequiresIdentity 是缺少调用方身份时的原因。
const AccessDeniedReasonRequiresIdentity = "knowledge access requires a caller identity"

// AccessDeniedReasonNotAccessible 是无权访问时的原因。
const AccessDeniedReasonNotAccessible = "knowledge base is not accessible to this caller"

// DisabledMessage 是停用知识库的完整提示。
//
// 提示要带「去哪里重新启用」——只说「已停用」用户还得自己找入口。
const DisabledMessage = "该知识库已停用；请在知识库详情页重新启用后再检索"

// AsDict 把配置值转成 map。
//
// 对应 _as_dict。jsonb 列在不同驱动下可能返回 map、JSON 字符串或字节，
// 三种都要处理。解析失败返回空 map 而不是报错——
// 配置坏了应该退回默认行为，不是让整个知识库不可用。
func AsDict(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case []byte:
		return parseJSONObject(string(typed))
	case string:
		return parseJSONObject(typed)
	default:
		return map[string]any{}
	}
}

func parseJSONObject(text string) map[string]any {
	if text == "" {
		return map[string]any{}
	}
	var parsed any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return map[string]any{}
	}
	object, ok := parsed.(map[string]any)
	if !ok {
		return map[string]any{}
	}
	return object
}

// ContextFromRow 把知识库行转成 provider 上下文。
//
// 对应 _context。tenant_id 走 to_tenant_int 的等价逻辑——
// 数据库可能返回字符串形式的整数。
func ContextFromRow(row map[string]any, docIDs []string) ProviderContext {
	return ProviderContext{
		KBID:     toString(row["id"]),
		TenantID: toTenantInt(row["tenant_id"]),
		UserID:   toString(row["user_id"]),
		IndexRef: toString(row["index_ref"]),
		Config:   AsDict(row["config"]),
		DocIDs:   docIDs,
	}
}

// toTenantInt 把租户 ID 转成 int64。
//
// 对应 to_tenant_int。空值或非法值归 0 而不是报错：
// 租户 ID 为 0 在下游会被当作「无租户」，是合理的降级。
func toTenantInt(value any) int64 {
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int32:
		return int64(typed)
	case int64:
		return typed
	case float64:
		return int64(typed)
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return 0
		}
		var parsed int64
		if _, err := fmt.Sscan(trimmed, &parsed); err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

// KBEnabled 判断知识库是否启用。
//
// 对应 kb_enabled。**三态处理**：
//   - 行里没有 enabled 字段 → true（老数据没这个字段，视为启用）
//   - 字段为 NULL → true（视为未设置）
//   - 字段有值 → 按布尔值
//
// 把「字段缺失」当停用会让所有老数据一夜之间不可用。
func KBEnabled(row map[string]any) bool {
	value, exists := row["enabled"]
	if !exists {
		return true
	}
	if value == nil {
		return true
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	case string:
		lower := strings.ToLower(strings.TrimSpace(typed))
		return lower == "true" || lower == "t" || lower == "1"
	default:
		return true
	}
}

// RequireEnabled 在知识库停用时返回错误。
func RequireEnabled(row map[string]any) error {
	if KBEnabled(row) {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrKnowledgeDisabled, DisabledMessage)
}

// AccessChecker 判断某个知识库能否被指定调用方访问。
//
// 注入而不是直接调用：访问控制规则（同租户？同用户？共享？）
// 属于另一个模块，服务层只负责「先问再放行」。
type AccessChecker func(row map[string]any, callerUserID string, callerTenantID int64) bool

// RequireCallerAccess 校验调用方访问权限。
//
// 对应 _require_caller_access。**两类拒绝给不同的错误**：
//   - 没有身份 → 「需要调用方身份」
//   - 有身份但无权限 → 「无权访问」
//
// 分开的理由：前者是调用方的问题（忘了传身份），
// 后者是被访问对象的问题（权限配置）。给同一个错误会让人查错方向。
func RequireCallerAccess(row map[string]any, callerUserID string, callerTenantID int64, checker AccessChecker) error {
	trimmed := strings.TrimSpace(callerUserID)
	if trimmed == "" {
		return fmt.Errorf("%w: %s", ErrKnowledgeAccessDenied, AccessDeniedReasonRequiresIdentity)
	}
	if checker == nil {
		// 没有检查器时放行：这通常意味着调用方已经在上层做过鉴权
		return nil
	}
	if !checker(row, trimmed, callerTenantID) {
		return fmt.Errorf("%w: %s", ErrKnowledgeAccessDenied, AccessDeniedReasonNotAccessible)
	}
	return nil
}

// SerializedAnswer 是问答结果的对外形态。
type SerializedAnswer struct {
	Answer    string     `json:"answer"`
	Citations []Citation `json:"citations"`
}

// SerializeAnswer 把问答结果转成对外形态。
//
// 对应 serialize_answer。answer 要 TrimSpace：
// 模型常返回带前后空白的文本，不处理会让前端渲染出多余的空行。
func SerializeAnswer(result AnswerResult) SerializedAnswer {
	citations := result.Citations
	if citations == nil {
		citations = []Citation{}
	}
	return SerializedAnswer{
		Answer:    strings.TrimSpace(result.Answer),
		Citations: citations,
	}
}

// WorkerStatusInput 是索引状态修正的输入。
type WorkerStatusInput struct {
	// Provider 是知识库用的 provider 名。
	Provider string
	// Stale 表示知识库记录超过阈值没有更新。
	Stale bool
	// WorkerAlive 为 nil 表示查不到心跳（不是「死了」）。
	WorkerAlive *bool
}

// ApplyWorkerStatus 根据执行器心跳修正索引进度。
//
// 对应 index_status 尾部那段。解决的是「索引卡住」：
// 状态显示 indexing，但执行器已经死了，记录也不再更新。
// 没有这个修正的话，界面会永远转圈。
//
// 三个条件同时成立才改判：
//  1. 当前状态是 indexing
//  2. 记录已过期（超过 120 秒没更新）
//  3. 心跳明确报告 false（nil 表示查不到，不能据此判死）
//
// 第 3 条里 nil 与 false 的区别很关键：Redis 暂时连不上时
// 心跳是 nil，此时改判会把正常运行中的索引标成失败。
func ApplyWorkerStatus(progress Progress, input WorkerStatusInput) Progress {
	// 云端模式没有本地执行器，worker_alive 恒为 nil
	if input.Provider == ProviderCloud {
		return progress
	}

	if progress.Status != StatusIndexing {
		return progress
	}
	if !input.Stale {
		return progress
	}
	if input.WorkerAlive == nil || *input.WorkerAlive {
		return progress
	}

	progress.Status = StatusError
	progress.Active = false
	progress.ErrorMessage = "索引执行器未运行（pageindex-worker 没有心跳），索引任务已中断；" +
		"请重启知识库服务后点「重试」。"
	return progress
}

// WorkerAliveForCloud 返回云端模式的 worker 状态。
//
// 云端没有本地 worker，用 nil 表示「不适用」而不是 false——
// false 会让前端显示「执行器挂了」。
func WorkerAliveForCloud() *bool { return nil }

// StaleThresholdSeconds 是判断记录过期的阈值。对应 SQL 里的 `interval '120 seconds'`。
const StaleThresholdSeconds = 120.0

// AnswerOutcome 是一次问答的结果与来源。
type AnswerOutcome struct {
	Result       AnswerResult
	ProviderName string
}

// RetrievalMetrics 是一次检索要记录的指标。
//
// 分成功与失败两条路径，字段不同：
// 失败时没有 hits，成功时才有。
type RetrievalMetrics struct {
	KBID      string
	UserID    string
	Hits      int
	ZeroHit   bool
	LatencyMS int
	Err       error
}

// BuildSuccessMetrics 构造成功路径的指标。
//
// 对应 answer_question 成功分支。zero_hit 的判定是
// **既没有引用也没有答案**——只有其中一个说明检索到了东西。
func BuildSuccessMetrics(kbID, userID string, result AnswerResult, latencyMS int) RetrievalMetrics {
	citations := len(result.Citations)
	answer := strings.TrimSpace(result.Answer)

	return RetrievalMetrics{
		KBID:      kbID,
		UserID:    userID,
		Hits:      citations,
		ZeroHit:   citations == 0 && answer == "",
		LatencyMS: latencyMS,
	}
}

// BuildFailureMetrics 构造失败路径的指标。
func BuildFailureMetrics(kbID, userID string, err error, latencyMS int) RetrievalMetrics {
	return RetrievalMetrics{
		KBID:      kbID,
		UserID:    userID,
		LatencyMS: latencyMS,
		Err:       err,
	}
}
