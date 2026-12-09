package memory

import (
	"fmt"
	"math"
	"time"
)

// 摘要检索的常量。对应 summary_store.py:34-42。
const (
	// QueryCacheTTL 是查询结果缓存的存活时间（5 分钟）。
	QueryCacheTTL = 300
	// EmbeddingCacheTTL 是查询向量缓存的存活时间（30 分钟）。
	//
	// 30 分钟比结果缓存长得多：同一个查询的向量不会变，
	// 而结果会随着新摘要写入而变。
	EmbeddingCacheTTL = 1800
	// DefaultTopK 是默认返回条数。
	DefaultTopK = 5
	// CandidateLimit 是候选集上限。
	CandidateLimit = 200
)

// 终分的三个权重。对应 FINAL_SCORE_WEIGHT_*。
//
// **注意与 layers.go 的 RerankScore 不同**：那是档案项的排序
// （相似度 0.7 / 置信度 0.2 / 新近度 0.1），这是摘要召回的排序
// （新近度 0.4 / 访问次数 0.3 / 相似度 0.3）。
//
// 方向相反是有意的：档案项看重「这条对不对」，摘要回忆看重
// 「这段对话还新不新」。用户问「上次我们聊的那个」时，
// 三天前的对话比三年前的更可能相关。
const (
	// WeightFinalRecency 是新近度的权重。
	WeightFinalRecency = 0.4
	// WeightFinalAccess 是访问次数的权重。
	WeightFinalAccess = 0.3
	// WeightFinalSimilarity 是相似度的权重。
	WeightFinalSimilarity = 0.3
)

// recencyWindowHours 是新近度归零的时间窗（30 天）。
//
// 对应 `age_hours / 720`。30 天：一个月前的对话在「上次我们聊的」
// 这个语境下已经不算近期了。
const recencyWindowHours = 720

// accessSaturationDivisor 是访问次数分量的分母。
//
// 对应 `math.log1p(access_count) / 5.0`。**它不是饱和次数**：
// 分母 5 意味着要 `log1p(n) = 5`、即 n ≈ 147 次访问才到满分。
//
// 用对数而不是线性：第 1 次到第 2 次的增量，比第 50 次到第 51 次
// 重要得多。绝大多数的摘要被访问 0-3 次，对数刻度让这个区间
// 有足够的区分度；而线性刻度下它们全都挤在 0 附近。
const accessSaturationDivisor = 5.0

// accessSaturationCount 是访问次数分量的实际饱和点。
//
// 由 `log1p(n)/5 = 1` 解出：n = e^5 - 1 ≈ 147。
const accessSaturationCount = 147

// QueryCacheKey 返回查询结果缓存的键。
//
// 对应 _query_cache_key。**查询文本参与哈希**：
// 直接把查询拼进键名会让键过长且含特殊字符。
func QueryCacheKey(tenantID int64, userID, query string) string {
	return fmt.Sprintf("memory:query:%d:%s:%s", tenantID, userID, hashQuery(query))
}

// EmbeddingCacheKey 返回查询向量缓存的键。
//
// 对应 _embedding_cache_key。向量只与查询文本有关，
// 不含租户与用户——同一句话的向量对所有人都一样。
func EmbeddingCacheKey(query string) string {
	return "memory:embedding:" + hashQuery(query)
}

// hashQuery 计算查询文本的短哈希。
func hashQuery(query string) string {
	sum := ComputeHash(0, "", query)
	// ComputeHash 返回 "sha256:xxxx"，去掉前缀只留十六进制
	if len(sum) > len("sha256:") {
		return sum[len("sha256:"):]
	}
	return sum
}

// ComputeFinalScores 计算召回项的终分。
//
// 对应 _compute_final_scores。三个分量：
//
//	recency   = max(0, 1 - min(age_hours/720, 1))   线性衰减，30 天归零
//	access    = min(log1p(count)/5, 1)              对数，5 次饱和
//	similarity= score 在 [0,1] 内则用它，否则 0.5
//
// 最后加权求和：0.4*recency + 0.3*access + 0.3*similarity。
//
// similarity 越界时用 0.5 而不是夹取：越界说明数据有问题
// （比如向量检索返回了 >1 的分数），用一个中性值比夹到边界更诚实。
func ComputeFinalScores(items []RecalledItem, now time.Time) []RecalledItem {
	nowSeconds := float64(now.Unix())

	for i := range items {
		ageHours := (nowSeconds - items[i].CreatedAt) / 3600
		recency := 1.0 - math.Min(ageHours/recencyWindowHours, 1.0)
		if recency < 0 {
			recency = 0
		}

		access := math.Log1p(float64(items[i].AccessCount)) / accessSaturationDivisor
		if access > 1 {
			access = 1
		}

		similarity := 0.5
		if items[i].Score >= 0 && items[i].Score <= 1 {
			similarity = items[i].Score
		}

		items[i].Score = WeightFinalRecency*recency +
			WeightFinalAccess*access +
			WeightFinalSimilarity*similarity
	}
	return items
}

// ApplyTokenBudget 按字符预算截断召回项。
//
// 对应 _apply_token_budget。**逐条累加直到超预算就停**，
// 不是挑最长的删。
//
// 字符到 token 的换算用 `chars * 2`：这是源实现的保守估计
// （中文约 1.5-2 token/字，英文约 0.25 token/字，取上限保证不超）。
func ApplyTokenBudget(items []RecalledItem, budgetTokens int) []RecalledItem {
	if budgetTokens <= 0 {
		return items
	}

	totalChars := 0
	result := make([]RecalledItem, 0, len(items))

	for _, item := range items {
		itemChars := len([]rune(item.Content)) * 2
		if totalChars+itemChars > budgetTokens {
			break
		}
		totalChars += itemChars
		result = append(result, item)
	}
	return result
}

// EstimatedTokens 估算一段文本的 token 数。
//
// 与 ApplyTokenBudget 用同一套换算，避免预算算一套、实际用另一套。
func EstimatedTokens(text string) int {
	return len([]rune(text)) * 2
}

// RecalledFromRow 把一行查询结果转成召回项。
//
// 对应 _row_to_recalled。三处默认值：
//   - last_accessed_at 为 nil → 0（从未访问过）
//   - created_at 为 nil → 当前时间（而不是 0，那会让新近度永远为 0）
//   - topics / entities 为 nil → 空集合
func RecalledFromRow(row map[string]any, score float64, source string, now time.Time) RecalledItem {
	lastAccessed := floatValue(row["last_accessed_at"])

	createdAt := floatValue(row["created_at"])
	if createdAt == 0 {
		// 没有创建时间时当作「刚刚」而不是「很久以前」
		createdAt = float64(now.Unix())
	}

	return RecalledItem{
		ID:             stringValue(row["id"]),
		Content:        stringValue(row["content"]),
		Topics:         parseStringList(row["topics"]),
		Entities:       parseStringMap(row["entities"]),
		TurnRange:      TurnRange{Start: int(toInt64Value(row["turn_start"])), End: int(toInt64Value(row["turn_end"]))},
		SessionID:      stringValue(row["session_id"]),
		AccessCount:    int(toInt64Value(row["access_count"])),
		LastAccessedAt: lastAccessed,
		CreatedAt:      createdAt,
		Score:          score,
		Source:         source,
	}
}

// RecallSources 是召回来源的标识。
const (
	// SourceMilvus 表示来自向量检索。
	SourceMilvus = "milvus"
	// SourcePGVector 表示来自 PG 的向量检索。
	SourcePGVector = "pgvector"
	// SourceRecent 表示来自「最近摘要」的兜底。
	SourceRecent = "recent"
)

// DedupeByID 按 ID 去重，保留首次出现的项。
//
// 对应 recall 里合并多路结果时的去重。**保留首次出现**：
// 调用方按优先级传（向量检索在前、最近摘要兜底在后），
// 先出现的来源更可信。
func DedupeByID(items []RecalledItem) []RecalledItem {
	seen := make(map[string]struct{}, len(items))
	out := make([]RecalledItem, 0, len(items))

	for _, item := range items {
		if _, exists := seen[item.ID]; exists {
			continue
		}
		seen[item.ID] = struct{}{}
		out = append(out, item)
	}
	return out
}

// RecallCandidateColumns 是召回查询的列清单。对应 _RECALL_COLUMNS。
//
// 不含 embedding：召回时向量只在数据库端参与相似度计算，
// 不需要把几 KB 的向量传回来。
const RecallCandidateColumns = "id, content, topics, entities, turn_start, turn_end, " +
	"session_id, access_count, last_accessed_at, created_at"

// Milvus 字段名。对应 MILVUS_FIELD_*。
const (
	// MilvusFieldSummaryID 是主键字段。
	MilvusFieldSummaryID = "summary_id"
	// MilvusFieldTenantID 是租户字段。
	MilvusFieldTenantID = "tenant_id"
	// MilvusFieldUserID 是用户字段。
	MilvusFieldUserID = "user_id"
	// MilvusFieldSessionID 是会话字段。
	MilvusFieldSessionID = "session_id"
	// MilvusFieldContent 是正文字段。
	MilvusFieldContent = "content"
	// MilvusFieldMemoryType 是记忆类型字段。
	MilvusFieldMemoryType = "memory_type"
	// MilvusFieldVector 是向量字段。
	MilvusFieldVector = "embedding"
	// MilvusFieldCreatedAt 是创建时间字段。
	MilvusFieldCreatedAt = "created_at"
	// MilvusFieldMetadata 是元数据字段。
	MilvusFieldMetadata = "metadata"
)

// BuildRecallFilter 构造向量检索的标量过滤表达式。
//
// 对应 Milvus search 的 expr 参数。**租户与用户都必须过滤**：
// 少一个就会跨租户召回，那是数据泄露而不只是排序错误。
func BuildRecallFilter(tenantID int64, userID string) string {
	return fmt.Sprintf("%s == %d && %s == \"%s\"",
		MilvusFieldTenantID, tenantID, MilvusFieldUserID, escapeMilvusString(userID))
}

// escapeMilvusString 转义字符串里的双引号与反斜杠。
//
// 不转义的话，一个含双引号的 userID 就能闭合字符串字面量，
// 把过滤条件改成恒真——那是注入。
func escapeMilvusString(value string) string {
	replacer := map[rune]string{'\\': `\\`, '"': `\"`}
	var out []rune
	for _, char := range value {
		if replacement, ok := replacer[char]; ok {
			out = append(out, []rune(replacement)...)
			continue
		}
		out = append(out, char)
	}
	return string(out)
}
