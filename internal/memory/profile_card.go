package memory

import (
	"fmt"
	"time"
)

// 档案卡片的常量。对应 profile_card.py:19-21。
const (
	// ProfileCacheTTL 是档案缓存的存活时间（秒）。
	//
	// 60 秒：档案读取很频繁（每轮对话都可能读），缓存能省掉大量查询；
	// 而用户改档案后最多等一分钟就能看到，这个延迟可以接受。
	ProfileCacheTTL = 60
	// ArchiveThresholdDays 是低置信条目的归档阈值（天）。
	//
	// 180 天：半年没被引用过的低置信条目，基本可以认为不再需要了。
	ArchiveThresholdDays = 180
	// MaxProfileItems 是单个用户的档案条目上限。
	MaxProfileItems = 200
	// ArchiveConfidenceThreshold 是触发归档的置信度上限。
	//
	// 50：置信度不到一半说明这条记忆本身就不可靠。
	ArchiveConfidenceThreshold = 50
)

// ProfileCacheKeyPrefix 是档案缓存键的前缀。
const ProfileCacheKeyPrefix = "memory:profile:"

// ProfileCacheKey 返回档案缓存键。
//
// 对应 _cache_key。
func ProfileCacheKey(tenantID int64, userID string) string {
	return fmt.Sprintf("%s%d:%s", ProfileCacheKeyPrefix, tenantID, userID)
}

// ItemToDict 把档案项转成缓存用的字典。
//
// 对应 _item_to_dict。**不含 id 字段**：档案项的唯一性由
// (slot, item_key) 决定，而缓存里存的是整个列表，不需要额外的主键。
func ItemToDict(item ProfileItem) map[string]any {
	return map[string]any{
		"slot":               item.Slot,
		"item_key":           item.ItemKey,
		"item_value":         item.ItemValue,
		"confidence":         item.Confidence,
		"source":             item.Source,
		"version":            item.Version,
		"confirmed_at":       item.ConfirmedAt,
		"last_referenced_at": item.LastReferencedAt,
		"created_at":         item.CreatedAt,
		"updated_at":         item.UpdatedAt,
	}
}

// ItemsToDicts 把一组档案项转成缓存用的字典列表。
func ItemsToDicts(items []ProfileItem) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, ItemToDict(item))
	}
	return out
}

// ArchiveCutoff 返回归档判定的时间下限。
//
// 对应 archive_low_confidence 里的 `time.time() - 180*24*3600`。
// 返回 Unix 秒数，与数据库里的 epoch 列可以直接比较。
func ArchiveCutoff(now time.Time) float64 {
	return float64(now.Add(-ArchiveThresholdDays * 24 * time.Hour).Unix())
}

// ShouldArchive 判断一条档案项是否该被归档删除。
//
// 对应 archive_low_confidence 的 WHERE 条件。三个条件必须**同时**成立：
//  1. 从未被引用，或上次引用早于阈值
//  2. 置信度低于阈值
//  3. **来源不是用户确认**
//
// 第 3 条是硬约束：用户亲手确认的东西不该因为"很久没提及"就被删掉。
// 用户可能只是这半年没聊到那个话题。
func ShouldArchive(item ProfileItem, now time.Time) bool {
	if item.Source == SourceUserConfirmed {
		return false
	}
	if item.Confidence >= ArchiveConfidenceThreshold {
		return false
	}

	cutoff := ArchiveCutoff(now)
	if item.LastReferencedAt == nil {
		// 从未被引用过——满足条件
		return true
	}
	return *item.LastReferencedAt < cutoff
}

// EvictionScore 计算淘汰排序用的分数。
//
// 对应 evict_over_query 里的排序表达式：
//
//	confidence * CASE WHEN last_referenced_at IS NULL THEN 0
//	                  ELSE EXTRACT(EPOCH FROM last_referenced_at) END
//
// **是乘积不是加权和**。两个性质的后果：
//   - 从未引用过的条目分数是 0 → 排最前 → 最优先删除
//   - 置信度为 0 的条目分数也是 0 → 同样优先删除
//
// 分数越低越该删。
func EvictionScore(item ProfileItem) float64 {
	if item.LastReferencedAt == nil {
		return 0
	}
	return float64(item.Confidence) * *item.LastReferencedAt
}

// SortForEviction 按淘汰优先级排序（最该删的在前）。
//
// 对应 SQL 的 `ORDER BY score ASC`。**用户确认的条目要排除在外**：
// 它们不参与淘汰，混进排序只会让「要删几个」算错。
func SortForEviction(items []ProfileItem) []ProfileItem {
	candidates := make([]ProfileItem, 0, len(items))
	for _, item := range items {
		if item.Source == SourceUserConfirmed {
			continue
		}
		candidates = append(candidates, item)
	}

	// 插入排序：档案列表最多几百条，够用且不必引入 sort 包的回调开销
	for i := 1; i < len(candidates); i++ {
		current := candidates[i]
		currentScore := EvictionScore(current)
		j := i - 1
		for j >= 0 && EvictionScore(candidates[j]) > currentScore {
			candidates[j+1] = candidates[j]
			j--
		}
		candidates[j+1] = current
	}
	return candidates
}

// EvictionPlan 是一次淘汰计算的计划。
type EvictionPlan struct {
	// Excess 是超出上限的条数。
	Excess int
	// Victims 是应该被删除的条目（按优先级排序）。
	Victims []ProfileItem
}

// PlanEviction 计算某个用户该淘汰哪些条目。
//
// 对应 evict_over_limit 里的 excess 计算与排序。
//
// 只有非用户确认的条目参与计数——用户确认的再多也不该触发淘汰，
// 那是用户自己攒下的东西。
func PlanEviction(items []ProfileItem, limit int) EvictionPlan {
	if limit <= 0 {
		limit = MaxProfileItems
	}

	candidates := SortForEviction(items)
	if len(candidates) <= limit {
		return EvictionPlan{}
	}

	excess := len(candidates) - limit
	return EvictionPlan{
		Excess:  excess,
		Victims: candidates[:excess],
	}
}

// ProfileCacheEntry 是缓存里的一条记录。用于反序列化。
//
// 字段与 ItemToDict 对应。缓存是 JSON，数字会变成 float64，
// 所以时间字段用指针浮点而不是 time.Time。
type ProfileCacheEntry struct {
	Slot             string   `json:"slot"`
	ItemKey          string   `json:"item_key"`
	ItemValue        any      `json:"item_value"`
	Confidence       int      `json:"confidence"`
	Source           string   `json:"source"`
	Version          int      `json:"version"`
	ConfirmedAt      *float64 `json:"confirmed_at"`
	LastReferencedAt *float64 `json:"last_referenced_at"`
	CreatedAt        float64  `json:"created_at"`
	UpdatedAt        float64  `json:"updated_at"`
}

// EntryFromCache 把缓存条目还原成档案项。
func EntryFromCache(entry ProfileCacheEntry) ProfileItem {
	return ProfileItem{
		Slot:             entry.Slot,
		ItemKey:          entry.ItemKey,
		ItemValue:        entry.ItemValue,
		Confidence:       entry.Confidence,
		Source:           entry.Source,
		Version:          entry.Version,
		ConfirmedAt:      entry.ConfirmedAt,
		LastReferencedAt: entry.LastReferencedAt,
		CreatedAt:        entry.CreatedAt,
		UpdatedAt:        entry.UpdatedAt,
	}
}

// EntriesFromCache 批量还原。
func EntriesFromCache(entries []ProfileCacheEntry) []ProfileItem {
	out := make([]ProfileItem, 0, len(entries))
	for _, entry := range entries {
		out = append(out, EntryFromCache(entry))
	}
	return out
}

// SortProfileItems 按 (slot, item_key) 排序，与数据库查询的 ORDER BY 一致。
//
// 稳定顺序让缓存与数据库的结果顺序相同——否则同一份数据
// 从缓存读与从库读会得到不同顺序，前端渲染会抖动。
func SortProfileItems(items []ProfileItem) []ProfileItem {
	sorted := make([]ProfileItem, len(items))
	copy(sorted, items)

	for i := 1; i < len(sorted); i++ {
		current := sorted[i]
		j := i - 1
		for j >= 0 && lessProfileItem(current, sorted[j]) {
			sorted[j+1] = sorted[j]
			j--
		}
		sorted[j+1] = current
	}
	return sorted
}

func lessProfileItem(a, b ProfileItem) bool {
	if a.Slot != b.Slot {
		return a.Slot < b.Slot
	}
	return a.ItemKey < b.ItemKey
}
