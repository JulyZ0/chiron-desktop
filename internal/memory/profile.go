// Package memory 是 python-engine/app/memory 的 Go 对等实现。
//
// memory 属于 SCC-5，按叶子文件推进：profile 只依赖同包的 MemoryEntry。
package memory

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
)

// MemoryColumns 是记忆表的完整列清单。对应 _COLUMNS。
//
// 列顺序与查询语句绑定，改这里必须同步改 SQL——否则 Scan 会对不上位置。
const MemoryColumns = "id, tenant_id, user_id, slot, item_key, item_value, confidence, source, " +
	"embedding, access_count, last_accessed_at, status, created_at, updated_at, project"

// EvictionColumns 是淘汰查询用的列清单。对应 _EVICTION_COLUMNS。
//
// 只取淘汰决策需要的四列：淘汰是个高频操作，把整行读出来没必要。
const EvictionColumns = "id, confidence, source, last_accessed_at"

// 记忆条目的状态。
const (
	// MemoryStatusActive 表示条目可用。
	MemoryStatusActive = "active"
	// MemoryStatusArchived 表示条目已归档。
	MemoryStatusArchived = "archived"
)

// entryIDPrefix 与 entryIDLength 决定 ID 的形状。对应 new_entry_id。
const (
	entryIDPrefix = "mem_"
	entryIDBytes  = 12 // 24 个十六进制字符
)

// MemoryEntry 是一条记忆。对应 MemoryEntry。
//
// Slot 与 Source 用 any：源实现里它们是 JSON 值，形状随写入方而变。
type MemoryEntry struct {
	ID             string
	TenantID       int64
	UserID         string
	Slot           any
	ItemKey        string
	ItemValue      any
	Confidence     int
	Source         any
	Embedding      []float64
	AccessCount    int
	LastAccessedAt any
	Status         string
	CreatedAt      any
	UpdatedAt      any
	Project        string
}

// EvictionRow 是淘汰决策需要的一行。对应 EvictionRow。
type EvictionRow struct {
	ID             string
	Confidence     int
	Source         any
	LastAccessedAt any
}

// UpsertResult 是一次写入的结果。对应 UpsertResult。
type UpsertResult struct {
	Entry    MemoryEntry
	Inserted bool
	// Protected 表示该条目受保护，未被覆盖。
	Protected bool
}

// ToJSONB 把值序列化成 jsonb 列的文本。
//
// 对应 _to_jsonb。nil 保持 nil 而不是写成 "null" 字符串——
// 数据库里 NULL 与字符串 "null" 是两回事。
func ToJSONB(value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("memory: 序列化 jsonb: %w", err)
	}
	return string(encoded), nil
}

// FromJSONB 把 jsonb 列的文本还原成值。
//
// 对应 _from_jsonb。**解析失败时返回原始字符串而不是报错**：
// 列类型是 jsonb，理论上不会失败；真失败了说明数据有问题，
// 但把整行读崩比返回原始文本更难排查。
func FromJSONB(value any) any {
	text, ok := value.(string)
	if !ok {
		return value
	}
	var decoded any
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		return value
	}
	return decoded
}

// RowToEntry 把一行查询结果映射成 MemoryEntry。
//
// 对应 _row_to_entry。三处要处理：
//   - embedding 可能是 JSON 字符串、数组或 NULL
//   - item_value 要 jsonb 解码
//   - project 的 NULL 要变成空串（否则下游拼字符串会变成 "<nil>"）
func RowToEntry(row map[string]any) (MemoryEntry, error) {
	id, _ := row["id"].(string)
	if id == "" {
		return MemoryEntry{}, fmt.Errorf("memory: 行缺少 id")
	}

	embedding, err := parseEmbedding(row["embedding"])
	if err != nil {
		return MemoryEntry{}, err
	}

	entry := MemoryEntry{
		ID:             id,
		TenantID:       toInt64(row["tenant_id"]),
		UserID:         toString(row["user_id"]),
		Slot:           FromJSONB(row["slot"]),
		ItemKey:        toString(row["item_key"]),
		ItemValue:      FromJSONB(row["item_value"]),
		Confidence:     int(toInt64(row["confidence"])),
		Source:         FromJSONB(row["source"]),
		Embedding:      embedding,
		AccessCount:    int(toInt64(row["access_count"])),
		LastAccessedAt: row["last_accessed_at"],
		Status:         toString(row["status"]),
		CreatedAt:      row["created_at"],
		UpdatedAt:      row["updated_at"],
		Project:        toString(row["project"]),
	}

	if entry.Status == "" {
		entry.Status = MemoryStatusActive
	}
	return entry, nil
}

// parseEmbedding 解析向量列。
//
// 对应 _row_to_entry 里 embedding 的三段处理：字符串要再解一次 JSON，
// 数组要逐个转 float。空数组与解析失败都返回 nil——
// 长度为 0 的向量在下游会让相似度计算除零。
func parseEmbedding(raw any) ([]float64, error) {
	if raw == nil {
		return nil, nil
	}

	value := raw
	if text, ok := raw.(string); ok {
		var decoded any
		if err := json.Unmarshal([]byte(text), &decoded); err != nil {
			return nil, nil
		}
		value = decoded
	}

	items, ok := value.([]any)
	if !ok {
		return nil, nil
	}

	embedding := make([]float64, 0, len(items))
	for _, item := range items {
		number, ok := toFloat64(item)
		if !ok {
			// 非数值元素说明向量损坏，整条都不用
			return nil, nil
		}
		embedding = append(embedding, number)
	}

	if len(embedding) == 0 {
		return nil, nil
	}
	return embedding, nil
}

// NewEntryID 生成一个记忆条目 ID。
//
// 对应 new_entry_id：`mem_` 加 24 位十六进制。
//
// 不用 UUID 的标准 8-4-4-4-12 形式是因为它要进 URL 与日志，
// 短一点更好读；24 位随机十六进制的碰撞概率对单租户足够低。
func NewEntryID() (string, error) {
	buffer := make([]byte, entryIDBytes)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("memory: 生成条目 ID: %w", err)
	}
	return entryIDPrefix + hex.EncodeToString(buffer), nil
}

// IsValidEntryID 判断 ID 形状是否合法。
func IsValidEntryID(id string) bool {
	if len(id) != len(entryIDPrefix)+entryIDBytes*2 {
		return false
	}
	if id[:len(entryIDPrefix)] != entryIDPrefix {
		return false
	}
	for _, char := range id[len(entryIDPrefix):] {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

// toInt64 把数据库返回的数值类型统一成 int64。
//
// 必须覆盖所有可能的数值类型：pgx 返回 int64，database/sql 返回 int64，
// 而 JSON 解码出来是 float64。漏一个就让整列静默变成 0。
func toInt64(value any) int64 {
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int32:
		return int64(typed)
	case int64:
		return typed
	case float64:
		return int64(typed)
	case float32:
		return int64(typed)
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

func toFloat64(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

func toString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case nil:
		return ""
	default:
		return fmt.Sprint(value)
	}
}

// CosineSimilarity 计算两个向量的余弦相似度。
//
// 放在这里是因为它是记忆检索的核心计算，且与存储无关。
// 长度不一致时返回 0 而不是报错：不同模型产生的向量混在一起时，
// 返回 0 让这条记录自然排在最后，比让整个查询失败好。
func CosineSimilarity(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}

	var dot, normA, normB float64
	for i := range a {
		dot += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}

	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

// NormalizeEmbedding 把向量归一化到单位长度。
//
// 归一化之后余弦相似度退化成点积，批量检索时能省掉每次的平方根。
func NormalizeEmbedding(vector []float64) []float64 {
	var norm float64
	for _, value := range vector {
		norm += value * value
	}
	if norm == 0 {
		return vector
	}

	scale := math.Sqrt(norm)
	out := make([]float64, len(vector))
	for i, value := range vector {
		out[i] = value / scale
	}
	return out
}
