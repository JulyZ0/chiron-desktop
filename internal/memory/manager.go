package memory

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
)

// 记忆类型的选择器。对应 manager.py 里 query_memory 的 memory_type 参数。
const (
	// MemoryTypeAll 表示短长期都查。
	MemoryTypeAll = "all"
)

// ShortTermRelevance 是短期记忆的固定相关性分数。
//
// 对应 _query_short_term 里硬编码的 `"relevance": 0.8`。
//
// **这是一个假分数**：短期记忆存在 Redis 列表里，没有语义检索，
// 无从计算真实相关性。给 0.8 是为了让混合排序时短期记忆
// 排在中等位置——太高会盖掉真正的语义匹配，太低会让它永远出不来。
const ShortTermRelevance = 0.8

// maxShortTermKeys 是短期记忆扫描的会话数上限。
//
// 对应 `keys[:5]`。一个用户可能有很多会话，全扫会很慢；
// 前 5 个通常已经覆盖最近的上下文。
const maxShortTermKeys = 5

// MemoryItem 是一条记忆的对外形态。
type MemoryItem struct {
	MemoryID   string
	Content    string
	Relevance  float64
	CreatedAt  string
	MemoryType string
	Metadata   map[string]any
}

// Dict 转成对外字典。
func (m MemoryItem) Dict() map[string]any {
	metadata := m.Metadata
	if metadata == nil {
		metadata = map[string]any{}
	}
	return map[string]any{
		"memory_id":   m.MemoryID,
		"content":     m.Content,
		"relevance":   m.Relevance,
		"created_at":  m.CreatedAt,
		"memory_type": m.MemoryType,
		"metadata":    metadata,
	}
}

// ShortTermKey 返回短期记忆的 Redis 键。
//
// 对应 `rkey(f"memory:{tenant_id}:{user_id}:{session_id}")`。
func ShortTermKey(tenantID int64, userID, sessionID string) string {
	return fmt.Sprintf("memory:%d:%s:%s", tenantID, userID, sessionID)
}

// ShortTermPattern 返回某用户全部会话的扫描模式。
//
// 对应 `rkey(f"memory:{tenant_id}:{user_id}:*")`。
func ShortTermPattern(tenantID int64, userID string) string {
	return fmt.Sprintf("memory:%d:%s:*", tenantID, userID)
}

// ShortTermRecord 是写进 Redis 列表的一条记录。
type ShortTermRecord struct {
	ID        string         `json:"id"`
	Content   string         `json:"content"`
	CreatedAt string         `json:"created_at"`
	Metadata  map[string]any `json:"metadata"`
}

// BuildShortTermRecord 构造一条待写入的记录。
//
// 对应 _save_short_term 里的 data 字典。**metadata 为 nil 时写空对象
// 而不是 null**：读取方统一按对象处理，null 会多一层判断。
func BuildShortTermRecord(memoryID, content, createdAt string, metadata map[string]any) ShortTermRecord {
	if metadata == nil {
		metadata = map[string]any{}
	}
	return ShortTermRecord{
		ID:        memoryID,
		Content:   content,
		CreatedAt: createdAt,
		Metadata:  metadata,
	}
}

// EncodeShortTermRecord 把记录序列化成可写入 Redis 的字符串。
func EncodeShortTermRecord(record ShortTermRecord) (string, error) {
	encoded, err := json.Marshal(record)
	if err != nil {
		return "", fmt.Errorf("memory: 序列化短期记忆: %w", err)
	}
	return string(encoded), nil
}

// ParseShortTermRecords 解析 Redis 列表里的记录。
//
// 对应 _query_short_term 里的解析循环。**单条解析失败只跳过那一条**：
// 列表里混进一条坏数据不该让整个查询返回空。
func ParseShortTermRecords(raws []string) []MemoryItem {
	items := make([]MemoryItem, 0, len(raws))

	for _, raw := range raws {
		var record ShortTermRecord
		if err := json.Unmarshal([]byte(raw), &record); err != nil {
			slog.Debug("短期记忆记录损坏，跳过", "err", err)
			continue
		}
		// id 与 content 是必需的
		if record.ID == "" || record.Content == "" {
			continue
		}

		metadata := record.Metadata
		if metadata == nil {
			metadata = map[string]any{}
		}

		items = append(items, MemoryItem{
			MemoryID:   record.ID,
			Content:    record.Content,
			Relevance:  ShortTermRelevance,
			CreatedAt:  record.CreatedAt,
			MemoryType: MemoryTypeShortTerm,
			Metadata:   metadata,
		})
	}
	return items
}

// MergeAndRank 合并多次查询的结果并排序截断。
//
// 对应 query_memory 尾部的 `results.sort(...)` 与 `[:top_k]`。
//
// 排序是**稳定**的：相关性相同的两条，先入的排前面。
// 不稳定的话同一份数据两次查询会得到不同顺序，前端会抖动。
func MergeAndRank(items []MemoryItem, topK int) []MemoryItem {
	if topK <= 0 {
		topK = 5
	}

	sorted := make([]MemoryItem, len(items))
	copy(sorted, items)

	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Relevance > sorted[j].Relevance
	})

	if len(sorted) > topK {
		return sorted[:topK]
	}
	return sorted
}

// ShouldQueryType 判断某种记忆类型是否该被查询。
//
// 对应 query_memory 里两处 `if memory_type in (...)`
// 与 `_query_short_term` / `_query_long_term` 的分派。
//
// `all` 查两者；只指定一种时只查那一种。
func ShouldQueryType(requested, candidate string) bool {
	if requested == MemoryTypeAll {
		return true
	}
	return requested == candidate
}

// SaveResult 是一次保存的结果。对应 save_memory 的返回。
type SaveResult struct {
	MemoryID string
	// Status 是 "saved" 或 "failed"。
	Status string
	Error  string
}

// Dict 转成对外字典。
func (s SaveResult) Dict() map[string]any {
	out := map[string]any{
		"memory_id": s.MemoryID,
		"status":    s.Status,
	}
	if s.Error != "" {
		out["error"] = s.Error
	}
	return out
}

// SavedResult 构造一条成功的结果。
func SavedResult(memoryID string) SaveResult {
	return SaveResult{MemoryID: memoryID, Status: "saved"}
}

// FailedResult 构造一条失败的结果。
//
// **保存失败返回失败结果而不是抛错**：记忆写入是旁路操作，
// 它失败不该让主对话失败。调用方拿到 status=failed 自己决定要不要提示。
func FailedResult(memoryID string, err error) SaveResult {
	message := ""
	if err != nil {
		message = err.Error()
	}
	return SaveResult{MemoryID: memoryID, Status: "failed", Error: message}
}

// IsSupportedMemoryType 判断记忆类型是否被支持。
func IsSupportedMemoryType(memoryType string) bool {
	for _, known := range MemoryTypes {
		if memoryType == known {
			return true
		}
	}
	return false
}

// NormalizeMemoryType 归一化记忆类型，未知时退到短期。
//
// 对应 save_memory 里 `if memory_type == "short_term" ... else ...`。
// 源实现的 else 会把任何未知类型都当长期处理——那会让一个拼错的
// 类型名静默写进 Milvus。这里显式归一化到短期，至少数据在 Redis 里
// 还能被看到。
func NormalizeMemoryType(memoryType string) string {
	trimmed := strings.ToLower(strings.TrimSpace(memoryType))
	if IsSupportedMemoryType(trimmed) {
		return trimmed
	}
	return MemoryTypeShortTerm
}
