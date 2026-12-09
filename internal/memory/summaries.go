package memory

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// SummaryColumns 是摘要表的列清单。对应 _COLUMNS。
const SummaryColumns = "id, tenant_id, user_id, session_id, content, topics, entities, " +
	"turn_start, turn_end, content_hash, access_count, last_accessed_at, " +
	"status, created_at"

// SummaryColumnsWithVector 是带向量列的清单。对应 _COLUMNS_WITH_VECTOR。
//
// 单独一份是为了让不需要向量的查询不读大字段——
// 一条 768 维向量的文本形式有好几 KB。
const SummaryColumnsWithVector = SummaryColumns + ", embedding, embedding_model, embedding_dim"

// MilvusCollection 是摘要向量的集合名。对应 _MILVUS_COLLECTION。
const MilvusCollection = "memory_store"

// summaryIDPrefix 与字节数是摘要 ID 的形状。对应 new_summary_id。
const (
	summaryIDPrefix = "sms_"
	summaryIDBytes  = 10 // 20 个十六进制字符
)

// hashPrefix 是内容哈希的算法标识前缀。对应 compute_hash。
//
// 把算法写进哈希值里：将来换成别的算法时，
// 存量数据与新增数据能被区分开，不需要迁移全部历史。
const hashPrefix = "sha256:"

// hashHexLength 是哈希保留的十六进制字符数。
//
// 40 个字符（160 位）而不是完整的 64 个：这个哈希用于去重，
// 160 位的碰撞概率已经远低于实际风险，而短一点能省不少存储。
const hashHexLength = 40

// NewSummaryID 生成一个摘要 ID。
//
// 对应 `f"sms_{uuid.uuid4().hex[:20]}"`。
func NewSummaryID() (string, error) {
	buffer := make([]byte, summaryIDBytes)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("memory: 生成摘要 ID: %w", err)
	}
	return summaryIDPrefix + hex.EncodeToString(buffer), nil
}

// ComputeHash 计算摘要内容的去重哈希。
//
// 对应 compute_hash。**租户与用户参与哈希**：不同用户写下的相同内容
// 不该被当成重复——那是两条独立的记忆，各自的访问计数与置信度都要单独记。
func ComputeHash(tenantID int64, userID, content string) string {
	raw := fmt.Sprintf("%d:%s:%s", tenantID, userID, content)
	sum := sha256.Sum256([]byte(raw))
	encoded := hex.EncodeToString(sum[:])
	if len(encoded) > hashHexLength {
		encoded = encoded[:hashHexLength]
	}
	return hashPrefix + encoded
}

// IsValidSummaryID 判断摘要 ID 形状是否合法。
func IsValidSummaryID(id string) bool {
	if len(id) != len(summaryIDPrefix)+summaryIDBytes*2 {
		return false
	}
	if !strings.HasPrefix(id, summaryIDPrefix) {
		return false
	}
	for _, char := range id[len(summaryIDPrefix):] {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

// RowToSummaryEntry 把一行查询结果转成摘要条目。
//
// 对应 _row_to_entry。两处双重形态处理：
//   - topics 与 entities 在 jsonb 列里可能是字符串也可能是已解析的对象
//   - 向量列经 ParseVector 统一（空向量返回 nil）
func RowToSummaryEntry(row map[string]any) (SummaryEntry, error) {
	id, _ := row["id"].(string)
	if id == "" {
		return SummaryEntry{}, fmt.Errorf("memory: 摘要行缺少 id")
	}

	entry := SummaryEntry{
		ID:          id,
		TenantID:    toInt64Value(row["tenant_id"]),
		UserID:      stringValue(row["user_id"]),
		SessionID:   stringValue(row["session_id"]),
		Content:     stringValue(row["content"]),
		Topics:      parseStringList(row["topics"]),
		Entities:    parseStringMap(row["entities"]),
		TurnStart:   int(toInt64Value(row["turn_start"])),
		TurnEnd:     int(toInt64Value(row["turn_end"])),
		ContentHash: stringValue(row["content_hash"]),
		AccessCount: int(toInt64Value(row["access_count"])),
		Status:      stringValue(row["status"]),
		CreatedAt:   floatValue(row["created_at"]),
		Embedding:   ParseVector(row["embedding"]),
	}
	if entry.Status == "" {
		entry.Status = MemoryStatusActive
	}

	if value, ok := row["last_accessed_at"]; ok && value != nil {
		lastAccessed := floatValue(value)
		entry.LastAccessedAt = &lastAccessed
	}
	if value, ok := row["embedding_model"]; ok && value != nil {
		entry.EmbeddingModel = stringValue(value)
	}
	if value, ok := row["embedding_dim"]; ok && value != nil {
		entry.EmbeddingDim = int(toInt64Value(value))
	}

	return entry, nil
}

// parseStringList 解析字符串数组列。
func parseStringList(value any) []string {
	if value == nil {
		return []string{}
	}

	if text, ok := value.(string); ok {
		if strings.TrimSpace(text) == "" {
			return []string{}
		}
		var decoded []string
		if err := json.Unmarshal([]byte(text), &decoded); err != nil {
			return []string{}
		}
		return decoded
	}

	if items, ok := value.([]string); ok {
		return items
	}
	if items, ok := value.([]any); ok {
		out := make([]string, 0, len(items))
		for _, item := range items {
			out = append(out, fmt.Sprint(item))
		}
		return out
	}
	return []string{}
}

// parseStringMap 解析「字符串到字符串数组」的映射列。
func parseStringMap(value any) map[string][]string {
	if value == nil {
		return map[string][]string{}
	}

	if text, ok := value.(string); ok {
		if strings.TrimSpace(text) == "" {
			return map[string][]string{}
		}
		var decoded map[string][]string
		if err := json.Unmarshal([]byte(text), &decoded); err != nil {
			return map[string][]string{}
		}
		return decoded
	}

	if entities, ok := value.(map[string][]string); ok {
		return entities
	}
	if raw, ok := value.(map[string]any); ok {
		out := make(map[string][]string, len(raw))
		for key, item := range raw {
			out[key] = parseStringList(item)
		}
		return out
	}
	return map[string][]string{}
}

// toInt64Value 把数据库返回的数值类型统一成 int64。
func toInt64Value(value any) int64 {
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

func floatValue(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case float32:
		return float64(typed)
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

func stringValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case nil:
		return ""
	case []byte:
		return string(typed)
	default:
		return fmt.Sprint(value)
	}
}
