package memory

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
)

// BackfillDefaultLimit 是回填的默认批量。对应 backfill.py:14。
//
// 200 条一批：够大以摊薄启动开销，又小到一次失败不会浪费太多工作。
const BackfillDefaultLimit = 200

// BackfillResult 是一次向量回填的结果。对应 BackfillResult。
type BackfillResult struct {
	// Considered 是扫到的缺向量条数。
	Considered int
	// Filled 是成功写入向量的条数。
	Filled int
	// Failed 是失败的条数。
	Failed int
	// DryRun 表示只统计不写入。
	DryRun bool
	// Errors 是失败原因的样本。
	Errors []string
}

// Dict 转成对外字典。
func (r BackfillResult) Dict() map[string]any {
	errors := r.Errors
	if errors == nil {
		errors = []string{}
	}
	return map[string]any{
		"considered": r.Considered,
		"filled":     r.Filled,
		"failed":     r.Failed,
		"dry_run":    r.DryRun,
		"errors":     errors,
	}
}

// Summary 返回一行摘要，便于日志。
func (r BackfillResult) Summary() string {
	return fmt.Sprintf("considered=%d filled=%d failed=%d dry_run=%v",
		r.Considered, r.Filled, r.Failed, r.DryRun)
}

// maxBackfillErrorSamples 是错误样本的保留条数。
//
// 保留前 3 条：失败的完整列表可能几百条，日志里只需要能看出
// 「大概是什么原因」，逐条打印会把日志淹掉。
const maxBackfillErrorSamples = 3

// AddError 记录一条失败原因（只保留前几条）。
func (r *BackfillResult) AddError(reason string) {
	r.Failed++
	if len(r.Errors) < maxBackfillErrorSamples {
		r.Errors = append(r.Errors, reason)
	}
}

// LogIfFailed 在有失败时打一条警告。
//
// 对应 backfill 结尾的 logger.warning。
func (r BackfillResult) LogIfFailed() {
	if r.Failed == 0 {
		return
	}
	slog.Warn("摘要向量回填有失败",
		"filled", r.Filled,
		"failed", r.Failed,
		"samples", strings.Join(r.Errors, "; "))
}

// TopicsOf 解析 topics 列。
//
// 对应 _topics_of。jsonb 列可能是数组、JSON 字符串或 nil。
// 损坏的数据返回空切片而不是报错——一条摘要的标签坏了
// 不该让回填整体停下。
func TopicsOf(raw any) []string {
	if raw == nil {
		return []string{}
	}

	switch typed := raw.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			out = append(out, fmt.Sprint(item))
		}
		return out
	case string:
		if strings.TrimSpace(typed) == "" {
			return []string{}
		}
		var parsed []string
		if err := json.Unmarshal([]byte(typed), &parsed); err != nil {
			return []string{}
		}
		return parsed
	default:
		return []string{}
	}
}

// BackfillRow 是一条待回填的记录。
type BackfillRow struct {
	ID        string
	TenantID  int64
	UserID    string
	SessionID string
	Content   string
	TopicsRaw any
}

// EntryFromBackfillRow 把待回填的记录转成摘要条目。
//
// 对应 backfill 循环里构造 SummaryEntry 的那段。
// 只填有意义的字段——回填只需要 id 与用于嵌入的文本。
func EntryFromBackfillRow(row BackfillRow) SummaryEntry {
	return SummaryEntry{
		ID:        row.ID,
		TenantID:  row.TenantID,
		UserID:    row.UserID,
		SessionID: row.SessionID,
		Content:   row.Content,
		Topics:    TopicsOf(row.TopicsRaw),
		Status:    MemoryStatusActive,
	}
}

// EmbedInput 返回回填时用于嵌入的文本。
//
// 直接用 SummaryEntry.EmbedText——它把主题词放在正文前面。
// 回填与新增必须用同一个函数，否则同一个模型会产出
// 「口径相同但语义位置不同」的向量，检索时会漏。
func EmbedInput(entry SummaryEntry) string {
	return entry.EmbedText()
}

// ValidateEmbedding 校验一次嵌入结果。
//
// 对应 backfill 里 `if not vector` 的检查。返回空串表示可用。
//
// 空向量必须拒绝：长度为 0 的向量写进去之后，那条摘要在语义检索里
// 永远排最后（相似度 0），表现为「明明有这条记忆却搜不到」。
func ValidateEmbedding(vector []float64) string {
	if len(vector) == 0 {
		return "empty vector"
	}
	return ""
}

// BackfillUpdate 是一次向量写入的参数。
type BackfillUpdate struct {
	Embedding []float64
	Model     string
	Dim       int
	ID        string
}

// BuildBackfillUpdate 构造写入参数。
//
// 对应 UPDATE 语句的三个绑定值。Dim 取向量长度而不是配置值——
// 以实际产出为准，配置写错时不会污染数据。
func BuildBackfillUpdate(id string, vector []float64, model string) BackfillUpdate {
	return BackfillUpdate{
		Embedding: vector,
		Model:     model,
		Dim:       len(vector),
		ID:        id,
	}
}

// ShouldSkipRow 判断该记录是否已在别的进程里被填过。
//
// 对应 UPDATE 里的 `AND embedding IS NULL` 条件。
//
// 这个条件在写入时重复检查一次很关键：回填可能跑很久，
// 期间正常写入路径已经把某条记录填上了。覆盖它等于用旧数据
// 盖掉新数据——虽然向量本身相同，但并发的写入可能已经更新了正文。
func ShouldSkipRow(embeddingAlreadySet bool) bool {
	return embeddingAlreadySet
}
