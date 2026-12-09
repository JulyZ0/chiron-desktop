package memory

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// 记忆类型。对应 MemoryType。
const (
	MemoryTypeProfile   = "profile"
	MemoryTypeSummary   = "summary"
	MemoryTypeTopic     = "topic"
	MemoryTypeLongTerm  = "long_term"
	MemoryTypeShortTerm = "short_term"
)

// MemoryTypes 是全部记忆类型。
var MemoryTypes = []string{
	MemoryTypeProfile, MemoryTypeSummary, MemoryTypeTopic,
	MemoryTypeLongTerm, MemoryTypeShortTerm,
}

// 入口渠道。对应 EntryChannel 的四个字面量。
const (
	// ChannelWeb 表示来自网页端。
	ChannelWeb = "web"
	// ChannelAPI 表示来自 API 调用。
	ChannelAPI = "api"
	// ChannelQuickExecute 表示来自快捷执行。
	ChannelQuickExecute = "quick_execute"
	// ChannelWorkflow 表示来自工作流。
	ChannelWorkflow = "workflow"
)

// SessionMeta 是一次会话的元信息。对应 SessionMeta。
type SessionMeta struct {
	SessionID      string
	TenantID       int64
	UserID         string
	EntryChannel   string
	Mode           string
	StartedAt      float64
	LastActiveAt   float64
	TurnCount      int
	TotalTokensIn  int64
	TotalTokensOut int64
	Degraded       bool
	Flags          map[string]any
}

// MarkTurnComplete 记录一轮完成。
//
// 对应 mark_turn_complete。LastActiveAt 用当前时间而不是调用方传入的，
// 因为「活跃」的定义就是「刚刚做了事」。
func (m *SessionMeta) MarkTurnComplete(tokensIn, tokensOut int64) {
	m.TurnCount++
	m.TotalTokensIn += tokensIn
	m.TotalTokensOut += tokensOut
	m.LastActiveAt = float64(time.Now().UnixNano()) / 1e9
}

// MarkDegraded 标记会话降级。
//
// 对应 mark_degraded。带原因时写进 Flags——
// 降级本身是个布尔值，但「为什么降级」只记在日志里就查不到了。
func (m *SessionMeta) MarkDegraded(reason string) {
	m.Degraded = true
	if reason == "" {
		return
	}
	if m.Flags == nil {
		m.Flags = map[string]any{}
	}
	m.Flags["degraded_reason"] = reason
}

// SessionContext 是会话启动时预取的内容。对应 SessionContext。
type SessionContext struct {
	Meta                *SessionMeta
	ProfileCached       bool
	SummariesPrefetched int
}

// Scope 是一次记忆操作的作用域。对应 Scope。
type Scope struct {
	TenantID  int64
	UserID    string
	SessionID string
	Project   string
}

// EnumValue 把可能为枚举的值转成字符串。
//
// 对应 enum_value。Go 里枚举就是字符串常量，所以只需要处理 nil 与其他类型。
func EnumValue(value any) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

// ToISO 把时间值格式化成 ISO 8601 字符串。
//
// 与 service.go 的 ISO 语义相同。两个文件各有一份是因为
// 源实现里 layers.py 与 service.py 也各有一份（`to_iso` 与 `_iso`）——
// 保持一一对应便于对照查错。
func ToISO(value any) *string { return ISO(value) }

// ProfileItem 是档案里的一条。对应 ProfileItem。
type ProfileItem struct {
	ID               string
	Slot             string
	ItemKey          string
	ItemValue        any
	Confidence       int
	Source           string
	Version          int
	ConfirmedAt      *float64
	LastReferencedAt *float64
	CreatedAt        float64
	UpdatedAt        float64
}

// Dict 转成对外字典。
//
// 对应 to_dict。ID 缺失时用 `slot:key` 兜底：
// 档案项的唯一性由这两者共同决定。
func (p ProfileItem) Dict() map[string]any {
	id := p.ID
	if id == "" {
		id = p.Slot + ":" + p.ItemKey
	}
	return map[string]any{
		"id":                 id,
		"slot":               p.Slot,
		"item_key":           p.ItemKey,
		"item_value":         p.ItemValue,
		"confidence":         p.Confidence,
		"source":             p.Source,
		"version":            p.Version,
		"confirmed_at":       p.ConfirmedAt,
		"last_referenced_at": p.LastReferencedAt,
		"created_at":         p.CreatedAt,
		"updated_at":         p.UpdatedAt,
	}
}

// ProfileUpdateResult 是一次档案更新的结果。对应 ProfileUpdateResult。
type ProfileUpdateResult struct {
	Success  bool
	Item     *ProfileItem
	Conflict *ConflictRef
}

// ConflictRef 是一条冲突的引用。对应 ConflictRef。
type ConflictRef struct {
	ConflictID     string
	Slot           string
	ItemKey        string
	OldValue       any
	NewValue       any
	OldSource      string
	OldConfirmedAt *float64
}

// Dict 转成对外字典。
func (c ConflictRef) Dict() map[string]any {
	return map[string]any{
		"conflict_id":      c.ConflictID,
		"slot":             c.Slot,
		"item_key":         c.ItemKey,
		"old_value":        c.OldValue,
		"new_value":        c.NewValue,
		"old_source":       c.OldSource,
		"old_confirmed_at": c.OldConfirmedAt,
		"status":           "pending",
	}
}

// SummaryEntry 是一条摘要。对应 SummaryEntry。
type SummaryEntry struct {
	ID             string
	TenantID       int64
	UserID         string
	SessionID      string
	Content        string
	Topics         []string
	Entities       map[string][]string
	TurnStart      int
	TurnEnd        int
	ContentHash    string
	AccessCount    int
	LastAccessedAt *float64
	Status         string
	CreatedAt      float64
	Embedding      []float64
	EmbeddingModel string
	EmbeddingDim   int
}

// EmbedText 返回用于向量化的文本。
//
// 对应 embed_text。**主题词要放在正文前面**：
// 向量检索对靠前的内容权重更高，而主题词是这段摘要最强的信号。
func (s SummaryEntry) EmbedText() string {
	if len(s.Topics) == 0 {
		return s.Content
	}
	return strings.Join(s.Topics, " ") + "\n" + s.Content
}

// Dict 转成对外字典。
func (s SummaryEntry) Dict() map[string]any {
	topics := s.Topics
	if topics == nil {
		topics = []string{}
	}
	entities := s.Entities
	if entities == nil {
		entities = map[string][]string{}
	}
	return map[string]any{
		"id":               s.ID,
		"session_id":       s.SessionID,
		"content":          s.Content,
		"topics":           topics,
		"entities":         entities,
		"turn_range":       []int{s.TurnStart, s.TurnEnd},
		"access_count":     s.AccessCount,
		"last_accessed_at": s.LastAccessedAt,
		"status":           s.Status,
		"created_at":       s.CreatedAt,
		"has_embedding":    s.Embedding != nil,
	}
}

// RecalledItem 是一条被召回的记忆。对应 RecalledItem。
type RecalledItem struct {
	ID             string
	Content        string
	Topics         []string
	Entities       map[string][]string
	TurnRange      TurnRange
	SessionID      string
	AccessCount    int
	LastAccessedAt float64
	CreatedAt      float64
	Score          float64
	Source         string
}

// RecallResult 是一次召回的结果。对应 RecallResult。
type RecallResult struct {
	ProfileBlock string
	SummaryItems []RecalledItem
}

// 档案块为空时的占位文案。对应源实现里判断的「暂无用户档案信息」。
const emptyProfileMarker = "暂无用户档案信息"

// HasContent 判断召回结果里有没有实质内容。
//
// 对应 has_content。**档案块要排除占位文案**：
// 「暂无用户档案信息」不是内容，把它当成有内容会让上层跳过摘要召回。
func (r RecallResult) HasContent() bool {
	trimmed := strings.TrimSpace(r.ProfileBlock)
	hasProfile := trimmed != "" && !strings.Contains(trimmed, emptyProfileMarker)
	return hasProfile || len(r.SummaryItems) > 0
}

// MemoryConflict 是一条待处理的冲突。对应 MemoryConflict。
type MemoryConflict struct {
	ConflictID string
	Slot       string
	ItemKey    string
	OldValue   any
	NewValue   any
	Source     string
	TenantID   int64
	UserID     string
	CreatedAt  float64
	Project    string
}

// MemoryRef 指向一条具体记忆。对应 MemoryRef。
type MemoryRef struct {
	MemoryType string
	Slot       string
	ItemKey    string
	MemoryID   string
}

// TokenUsage 是一次用量的统计。对应 TokenUsage。
type TokenUsage struct {
	PromptTokens     int64
	CompletionTokens int64
	TotalTokens      int64
}

// TokensIn 返回输入 token 数。
func (t TokenUsage) TokensIn() int64 { return t.PromptTokens }

// TokensOut 返回输出 token 数。
func (t TokenUsage) TokensOut() int64 { return t.CompletionTokens }

// ---------- 向量计算 ----------

// DotProduct 计算点积，长度不一致时返回 0。
//
// 对应 dot_product。返回 0 而不是报错：不同模型产生的向量混在一起时，
// 这条记录自然排到最后，比让整个检索失败好。
func DotProduct(a, b []float64) float64 {
	if len(a) != len(b) {
		return 0
	}
	var sum float64
	for i := range a {
		sum += a[i] * b[i]
	}
	return sum
}

// VectorNorm 计算向量的欧几里得范数。
func VectorNorm(vec []float64) float64 {
	return math.Sqrt(DotProduct(vec, vec))
}

// UnitVector 返回单位向量，无法归一化时返回 nil。
//
// 对应 unit_vector。空向量与零向量都返回 nil 而不是零向量——
// 零向量归一化后没有意义，用它算相似度会得到 NaN。
func UnitVector(vec []float64) []float64 {
	if len(vec) == 0 {
		return nil
	}
	norm := VectorNorm(vec)
	if norm == 0 {
		return nil
	}
	out := make([]float64, len(vec))
	for i, value := range vec {
		out[i] = value / norm
	}
	return out
}

// CosineScorer 是预计算查询范数的余弦打分器。对应 CosineScorer。
//
// 用于「一个查询对多条候选」的场景：查询的范数只算一次，
// 每条候选只算自己的范数与点积。批量检索时这是主要的优化点。
type CosineScorer struct {
	query []float64
	norm  float64
}

// NewCosineScorer 构造打分器。
//
// 复制查询向量：调用方之后修改原切片不该影响打分结果。
func NewCosineScorer(query []float64) *CosineScorer {
	copied := make([]float64, len(query))
	copy(copied, query)
	return &CosineScorer{query: copied, norm: VectorNorm(copied)}
}

// Score 计算与一条候选的余弦相似度。
func (s *CosineScorer) Score(candidate []float64) float64 {
	if s.norm == 0 || len(candidate) == 0 {
		return 0
	}
	candidateNorm := VectorNorm(candidate)
	if candidateNorm == 0 {
		return 0
	}
	return DotProduct(s.query, candidate) / (s.norm * candidateNorm)
}

// CosineSimilarity 计算两个向量的余弦相似度。
//
// 长度不一致、任一为零向量时返回 0。
func CosineSimilarity(a, b []float64) float64 {
	if len(a) != len(b) {
		return 0
	}
	normA := VectorNorm(a)
	normB := VectorNorm(b)
	if normA == 0 || normB == 0 {
		return 0
	}
	return DotProduct(a, b) / (normA * normB)
}

// ---------- 重排 ----------

// DefaultHalfLifeDays 是新近度衰减的半衰期。对应 recency_decay 的默认值。
//
// 60 天：两个月前的记忆权重减半。这个数字要足够长，
// 让长期偏好仍然有效；也要足够短，让过时的信息自然退场。
const DefaultHalfLifeDays = 60.0

// RecencyDecay 计算新近度权重（0 到 1）。
//
// 对应 recency_decay。指数衰减：`exp(-age / half_life)`。
//
// 三处特殊值：
//   - 时间为 nil → 0.5（中性值，不奖励也不惩罚）
//   - 半衰期 <= 0 → 0（禁用新近度）
//   - 未来时间 → 当作现在（age 取 0）
func RecencyDecay(when *time.Time, halfLifeDays float64) float64 {
	if when == nil {
		return 0.5
	}
	if halfLifeDays <= 0 {
		return 0
	}

	ageDays := time.Since(*when).Hours() / 24.0
	if ageDays < 0 {
		ageDays = 0
	}
	return math.Exp(-ageDays / halfLifeDays)
}

// 重排权重。对应 rerank_score 里的三个系数。
const (
	// WeightSimilarity 是相似度的权重。
	WeightSimilarity = 0.7
	// WeightConfidence 是置信度的权重。
	WeightConfidence = 0.2
	// WeightRecency 是新近度的权重。
	WeightRecency = 0.1
	// ArchivedPenalty 是归档条目的折扣。
	ArchivedPenalty = 0.5
)

// RerankScore 计算一条记忆的最终排序分。
//
// 对应 rerank_score。三个分量加权：
//   - 相似度 0.7：相关性最重要
//   - 置信度 0.2：用户确认过的比提炼出来的可靠
//   - 新近度 0.1：同等条件下新的优先
//
// 归档条目打五折而不是直接排除：归档不等于作废，
// 只是「不太可能还需要」，让它排在活跃条目后面就够了。
func RerankScore(similarity float64, confidence int, lastAccessedAt *time.Time, archived bool) float64 {
	clampedSimilarity := similarity
	if clampedSimilarity < 0 {
		clampedSimilarity = 0
	}
	if clampedSimilarity > 1 {
		clampedSimilarity = 1
	}

	clampedConfidence := confidence
	if clampedConfidence < 0 {
		clampedConfidence = 0
	}
	if clampedConfidence > 100 {
		clampedConfidence = 100
	}

	base := WeightSimilarity*clampedSimilarity +
		WeightConfidence*(float64(clampedConfidence)/100.0) +
		WeightRecency*RecencyDecay(lastAccessedAt, DefaultHalfLifeDays)

	if archived {
		return base * ArchivedPenalty
	}
	return base
}
